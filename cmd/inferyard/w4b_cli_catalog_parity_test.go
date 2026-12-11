package main

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	jsonschema "github.com/santhosh-tekuri/jsonschema/v6"

	"inferyard/internal/contracts/schemas"
)

func w4bStartLocalTLSServer(t *testing.T, dir string, h http.Handler) (*httptest.Server, string) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "127.0.0.1"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(24 * time.Hour),
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
		IsCA:                  true,
		IPAddresses:           []net.IP{net.ParseIP("127.0.0.1")},
		DNSNames:              []string{"localhost"},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})
	tlsCert, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewUnstartedServer(h)
	srv.TLS = &tls.Config{
		Certificates: []tls.Certificate{tlsCert},
		MaxVersion:   tls.VersionTLS12,
	}
	srv.StartTLS()
	certPath := filepath.Join(dir, "w4b-ca.pem")
	if err := os.WriteFile(certPath, certPEM, 0o600); err != nil {
		t.Fatal(err)
	}
	return srv, certPath
}

func assertMatrixPlanSchema(t *testing.T, label string, raw []byte) {
	t.Helper()
	sch, err := schemas.Compile("matrix_plan")
	if err != nil {
		t.Fatalf("compile matrix_plan schema: %v", err)
	}
	doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("%s invalid JSON: %v", label, err)
	}
	if err := sch.Validate(doc); err != nil {
		t.Fatalf("%s failed matrix_plan.schema.json validation: %v\nraw=%s", label, err, raw)
	}
}

func TestW4bCatalogCuration(t *testing.T) {
	root := repoRoot(t)
	goBin := buildGoCLI(t, root)
	tmp := canonicalTempDir(t)

	// 1. catalog plan-matrix (planned + --out + schema validation + empty).
	baseCatRaw, err := os.ReadFile(filepath.Join(root, "models", "catalog.json"))
	if err != nil {
		t.Fatal(err)
	}
	modelsDir := filepath.Join(tmp, "models-plan")
	if err := os.MkdirAll(filepath.Join(modelsDir, "evidence"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(modelsDir, "catalog.json"), baseCatRaw, 0o600); err != nil {
		t.Fatal(err)
	}
	hwPath := filepath.Join(tmp, "hw.json")
	if err := os.WriteFile(hwPath, []byte(`{"platform":"Darwin","backend":"metal","ram_total_bytes":68719476736,"disk_free_bytes":214748364800}`), 0o600); err != nil {
		t.Fatal(err)
	}
	emptyModelsDir := filepath.Join(tmp, "models-empty")
	if err := os.MkdirAll(emptyModelsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(emptyModelsDir, "catalog.json"), []byte(`{"schema_version":1,"definition":"model-catalog.v1","models":[]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	env := w2bEnvWithOverrides(map[string]string{
		"INFERYARD_NO_DAEMON":         "1",
		"INFERYARD_CATALOG_CACHE_DIR": filepath.Join(tmp, "empty-cache"),
	})

	goPlanOut := filepath.Join(tmp, "go-matrix-plan.json")
	goCode, goOut, goErr := runCLI(t, root, env, goBin,
		"catalog", "plan-matrix", "--node", "mac-node", "--hardware-json", hwPath,
		"--suite", "zh-core", "--reasoning-mode", "off", "--models-dir", modelsDir, "--out", goPlanOut)
	if goCode != 0 {
		t.Fatalf("plan-matrix failed: code=%d (%s) out=%s", goCode, goErr, goOut)
	}
	planDoc := decodeJSONMap(t, "plan-matrix", goOut)
	if planDoc["command"] != "catalog plan-matrix" || planDoc["status"] != "planned" {
		t.Fatalf("unexpected plan-matrix envelope: %s", goOut)
	}
	diskPlan, err := os.ReadFile(goPlanOut)
	if err != nil {
		t.Fatalf("read written matrix plan: %v", err)
	}
	assertMatrixPlanSchema(t, "written matrix plan", diskPlan)

	// Empty catalog -> status "empty", exit 0.
	goECode, goEOut, goEErr := runCLI(t, root, env, goBin, "catalog", "plan-matrix", "--hardware-json", hwPath, "--models-dir", emptyModelsDir)
	if goECode != 0 {
		t.Fatalf("plan-matrix empty failed: code=%d (%s) out=%s", goECode, goEErr, goEOut)
	}
	if emptyDoc := decodeJSONMap(t, "plan-matrix empty", goEOut); emptyDoc["status"] != "empty" {
		t.Fatalf("expected status=empty, got %s", goEOut)
	}

	// 2. catalog import-evidence (imported exit 0 + rejected exit 2).
	var parsedCat struct {
		Models []struct {
			Artifacts []struct {
				ID string `json:"id"`
			} `json:"artifacts"`
		} `json:"models"`
	}
	if err := json.Unmarshal(baseCatRaw, &parsedCat); err != nil || len(parsedCat.Models) == 0 || len(parsedCat.Models[0].Artifacts) == 0 {
		t.Fatal("repo catalog.json has no artifacts")
	}
	knownAID := parsedCat.Models[0].Artifacts[0].ID
	summaryReport := filepath.Join(tmp, "matrix-summary.json")
	reportDoc := map[string]any{
		"run_id": "w4b-matrix-01",
		"node":   "Mac Studio",
		"suite":  "zh-core",
		"trials": []any{map[string]any{
			"model": knownAID, "engine_family": "llama-cpp", "backend": "metal",
			"status": "done", "passed": 96, "total": 120, "decode_tps": 88.5,
			"peak_rss_bytes": int64(4) << 30, "below_speed_floor": false,
		}},
	}
	rRaw, _ := json.Marshal(reportDoc)
	if err := os.WriteFile(summaryReport, rRaw, 0o600); err != nil {
		t.Fatal(err)
	}
	goEvModels := filepath.Join(tmp, "ev-go")
	_ = os.MkdirAll(goEvModels, 0o755)
	_ = os.WriteFile(filepath.Join(goEvModels, "catalog.json"), baseCatRaw, 0o600)
	giCode, giOut, giErr := runCLI(t, root, env, goBin, "catalog", "import-evidence", "--report", summaryReport, "--models-dir", goEvModels)
	if giCode != 0 {
		t.Fatalf("import-evidence failed: code=%d (%s) out=%s", giCode, giErr, giOut)
	}
	if impDoc := decodeJSONMap(t, "import-evidence", giOut); impDoc["status"] != "imported" {
		t.Fatalf("expected status=imported, got %s", giOut)
	}
	if _, err := os.Stat(filepath.Join(goEvModels, "evidence", knownAID+".json")); err != nil {
		t.Fatalf("expected evidence file created for %s: %v", knownAID, err)
	}
	grCode, grOut, _ := runCLI(t, root, env, goBin, "catalog", "import-evidence", "--report", summaryReport, "--artifact-id", "unknown-id-xyz", "--models-dir", goEvModels)
	if grCode != 2 {
		t.Fatalf("import-evidence rejected code=%d, want 2 (out=%s)", grCode, grOut)
	}

	// 3. catalog add against local fake TLS HuggingFace server.
	if runtime.GOOS == "windows" {
		return
	}
	rev := strings.Repeat("a", 40)
	hfSrv, certPath := w4bStartLocalTLSServer(t, tmp, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "/api/models/unsloth/Demo-GGUF/revision/main") {
			w.Header().Set("Content-Type", "application/json")
			_, _ = fmt.Fprintf(w, `{"sha":%q}`, rev)
			return
		}
		if r.Method == http.MethodHead && strings.Contains(r.URL.Path, "/resolve/"+rev+"/Demo-Q4_K_M.gguf") {
			w.Header().Set("Content-Length", "2500000000")
			w.WriteHeader(http.StatusOK)
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer hfSrv.Close()
	netEnv := w2bEnvWithOverrides(map[string]string{
		"INFERYARD_NO_DAEMON":       "1",
		"INFERYARD_NO_SYSTEM_PROXY": "1",
		"HF_ENDPOINT":               hfSrv.URL,
		"SSL_CERT_FILE":             certPath,
	})
	goAddDir := filepath.Join(tmp, "add-go")
	_ = os.MkdirAll(goAddDir, 0o755)
	_ = os.WriteFile(filepath.Join(goAddDir, "catalog.json"), []byte(`{"schema_version":1,"definition":"model-catalog.v1","models":[]}`), 0o600)
	hfURL := "https://huggingface.co/unsloth/Demo-GGUF/blob/main/Demo-Q4_K_M.gguf"
	gaCode, gaOut, gaErr := runCLI(t, root, netEnv, goBin,
		"catalog", "add", "--source", hfURL, "--no-mirror-probe", "--model", "demo-7b",
		"--artifact-id", "model-demo-7b-q4km", "--quantization", "Q4_K_M", "--models-dir", goAddDir)
	if gaCode != 0 {
		t.Fatalf("catalog add failed: exit=%d stderr=%s stdout=%s", gaCode, gaErr, gaOut)
	}
	var addEnvDoc struct {
		Command      string         `json:"command"`
		Status       string         `json:"status"`
		Completeness string         `json:"completeness"`
		Details      map[string]any `json:"details"`
	}
	if err := json.Unmarshal(gaOut, &addEnvDoc); err != nil {
		t.Fatalf("invalid catalog add JSON: %v\n%s", err, gaOut)
	}
	if addEnvDoc.Command != "catalog add" || addEnvDoc.Status != "added" || addEnvDoc.Completeness != "complete" || addEnvDoc.Details["artifact_id"] != "model-demo-7b-q4km" {
		t.Fatalf("unexpected catalog add envelope: %s", gaOut)
	}
	// Resulting catalog.json must pass `catalog verify` and show up in `catalog pending`.
	assertGoCLIExpect(t, root, goBin, env, []string{"catalog", "verify", "--models-dir", goAddDir}, 0, false)
	pendCanon, _ := assertGoCLIExpect(t, root, goBin, env, []string{"catalog", "pending", "--suite", "zh-core", "--models-dir", goAddDir}, 0, false)
	if !strings.Contains(pendCanon, "model-demo-7b-q4km") {
		t.Errorf("expected newly added artifact in catalog pending: %s", pendCanon)
	}

	// Duplicate artifact ContractError (exit 2).
	dupCode, dupOut, _ := runCLI(t, root, netEnv, goBin,
		"catalog", "add", "--source", hfURL, "--no-mirror-probe", "--model", "demo-7b",
		"--artifact-id", "model-demo-7b-q4km", "--models-dir", goAddDir)
	if dupCode != 2 || !strings.Contains(string(dupOut), "already exists") {
		t.Fatalf("duplicate catalog add expected exit 2 already exists, got code=%d out=%s", dupCode, dupOut)
	}

	// Offline preparation errors (invalid URL, bad proxy, missing token env).
	for _, errArgs := range [][]string{
		{"catalog", "add", "--source", "https://example.invalid/bad.gguf", "--no-mirror-probe", "--model", "demo-bad", "--models-dir", goAddDir},
		{"catalog", "add", "--source", hfURL, "--no-mirror-probe", "--proxy-origin", "ftp://bad-proxy", "--model", "demo-bad", "--models-dir", goAddDir},
		{"catalog", "add", "--source", hfURL, "--no-mirror-probe", "--token-env", "W4B_MISSING_TOKEN_ENV", "--model", "demo-bad", "--models-dir", goAddDir},
	} {
		assertGoCLIExpect(t, root, goBin, netEnv, errArgs, 2, true)
	}
}

func TestW4bCatalogAddSIGINTExitCode130(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX SIGINT test")
	}
	root := repoRoot(t)
	goBin := buildGoCLI(t, root)
	proxyURL, connected := startHangingConnectProxy(t)
	modelsDir := filepath.Join(t.TempDir(), "models")
	if err := os.MkdirAll(modelsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(modelsDir, "catalog.json"), []byte(`{"schema_version":1,"definition":"model-catalog.v1","models":[]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	env := w2bEnvWithOverrides(map[string]string{
		"INFERYARD_NO_DAEMON":       "1",
		"INFERYARD_NO_SYSTEM_PROXY": "1",
		"HF_ENDPOINT":               "",
	})
	cmd := exec.Command(goBin, "catalog", "add",
		"--source", "https://huggingface.co/unsloth/Demo-GGUF/blob/main/Demo-Q4_K_M.gguf",
		"--no-mirror-probe", "--proxy-origin", proxyURL,
		"--model", "demo-sigint", "--models-dir", modelsDir,
	)
	cmd.Dir = root
	cmd.Env = env
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Start(); err != nil {
		t.Fatalf("start catalog add: %v", err)
	}
	select {
	case <-connected:
	case <-time.After(5 * time.Second):
		_ = cmd.Process.Kill()
		t.Fatalf("catalog add did not hit hanging proxy; stderr=%q", stderr.String())
	}
	if err := cmd.Process.Signal(os.Interrupt); err != nil {
		_ = cmd.Process.Kill()
		t.Fatalf("send SIGINT: %v", err)
	}
	waitErr := cmd.Wait()
	var exitErr *exec.ExitError
	if !errors.As(waitErr, &exitErr) || exitErr.ExitCode() != 130 {
		t.Fatalf("catalog add SIGINT exit err=%v (want 130), stdout=%s stderr=%q", waitErr, stdout.String(), stderr.String())
	}
	var payload map[string]any
	if err := json.Unmarshal(stdout.Bytes(), &payload); err != nil {
		t.Fatalf("invalid stdout JSON: %v\nraw=%s", err, stdout.String())
	}
	lims, _ := payload["limitations"].([]any)
	if payload["command"] != "catalog add" || payload["status"] != "interrupted" || len(lims) != 1 || lims[0] != "cancelled" {
		t.Fatalf("unexpected SIGINT payload: %+v", payload)
	}
}
