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

	"inferyard/internal/contracts/canonicaljson"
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

func TestW4bCatalogCurationParity(t *testing.T) {
	root := repoRoot(t)
	goBin := buildGoCLI(t, root)
	tmp := canonicalTempDir(t)

	// 1. catalog plan-matrix parity (planned + --out + empty).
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
	pyPlanOut := filepath.Join(tmp, "py-matrix-plan.json")
	normPlan := func(t *testing.T, raw []byte, outFile string) string {
		t.Helper()
		var doc map[string]any
		if err := json.Unmarshal(raw, &doc); err != nil {
			t.Fatalf("invalid JSON: %v\n%s", err, raw)
		}
		if det, ok := doc["details"].(map[string]any); ok {
			if mp, ok := det["matrix_plan"].(map[string]any); ok {
				mp["run_id"] = "<RUN_ID>"
			}
			if _, has := det["written_plan_path"]; has {
				det["written_plan_path"] = "<OUT>"
			}
		}
		b, _ := canonicaljson.MarshalCompact(doc)
		return strings.ReplaceAll(string(b), outFile, "<OUT>")
	}
	goCode, goOut, goErr := runCLI(t, root, env, goBin,
		"catalog", "plan-matrix", "--node", "mac-node", "--hardware-json", hwPath,
		"--suite", "zh-core", "--reasoning-mode", "off", "--models-dir", modelsDir, "--out", goPlanOut)
	pyCode, pyOut, pyErr := runW2bPythonCLI(t, root, env,
		"catalog", "plan-matrix", "--node", "mac-node", "--hardware-json", hwPath,
		"--suite", "zh-core", "--reasoning-mode", "off", "--models-dir", modelsDir, "--out", pyPlanOut)
	if goCode != 0 || pyCode != 0 {
		t.Fatalf("plan-matrix failed: go=%d (%s) py=%d (%s)", goCode, goErr, pyCode, pyErr)
	}
	if normPlan(t, goOut, goPlanOut) != normPlan(t, pyOut, pyPlanOut) {
		t.Fatalf("plan-matrix mismatch:\nGO: %s\nPY: %s", goOut, pyOut)
	}
	// Empty catalog -> status "empty", exit 0.
	goECode, goEOut, _ := runCLI(t, root, env, goBin, "catalog", "plan-matrix", "--hardware-json", hwPath, "--models-dir", emptyModelsDir)
	pyECode, pyEOut, _ := runW2bPythonCLI(t, root, env, "catalog", "plan-matrix", "--hardware-json", hwPath, "--models-dir", emptyModelsDir)
	if goECode != 0 || pyECode != 0 || normPlan(t, goEOut, "") != normPlan(t, pyEOut, "") {
		t.Fatalf("plan-matrix empty mismatch: go=%d (%s) py=%d (%s)", goECode, goEOut, pyECode, pyEOut)
	}

	// 2. catalog import-evidence parity (imported exit 0 + rejected exit 2).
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
	pyEvModels := filepath.Join(tmp, "ev-py")
	for _, d := range []string{goEvModels, pyEvModels} {
		_ = os.MkdirAll(d, 0o755)
		_ = os.WriteFile(filepath.Join(d, "catalog.json"), baseCatRaw, 0o600)
	}
	giCode, giOut, giErr := runCLI(t, root, env, goBin, "catalog", "import-evidence", "--report", summaryReport, "--models-dir", goEvModels)
	piCode, piOut, piErr := runW2bPythonCLI(t, root, env, "catalog", "import-evidence", "--report", summaryReport, "--models-dir", pyEvModels)
	if giCode != 0 || piCode != 0 {
		t.Fatalf("import-evidence failed: go=%d (%s) py=%d (%s)", giCode, giErr, piCode, piErr)
	}
	if normalizeInitEnvelope(t, "go", giOut, goEvModels) != normalizeInitEnvelope(t, "py", piOut, pyEvModels) {
		t.Fatalf("import-evidence mismatch:\nGO: %s\nPY: %s", giOut, piOut)
	}
	grCode, grOut, _ := runCLI(t, root, env, goBin, "catalog", "import-evidence", "--report", summaryReport, "--artifact-id", "unknown-id-xyz", "--models-dir", goEvModels)
	prCode, prOut, _ := runW2bPythonCLI(t, root, env, "catalog", "import-evidence", "--report", summaryReport, "--artifact-id", "unknown-id-xyz", "--models-dir", pyEvModels)
	if grCode != 2 || prCode != 2 {
		t.Fatalf("import-evidence rejected codes: go=%d py=%d, want 2", grCode, prCode)
	}
	if normalizeInitEnvelope(t, "go", grOut, goEvModels) != normalizeInitEnvelope(t, "py", prOut, pyEvModels) {
		t.Fatalf("import-evidence rejected mismatch:\nGO: %s\nPY: %s", grOut, prOut)
	}

	// 3. catalog add parity against local fake TLS HuggingFace server.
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
		t.Fatalf("go catalog add failed: exit=%d stderr=%s stdout=%s", gaCode, gaErr, gaOut)
	}
	var addEnvDoc struct {
		Command      string         `json:"command"`
		Status       string         `json:"status"`
		Completeness string         `json:"completeness"`
		Details      map[string]any `json:"details"`
	}
	if err := json.Unmarshal(gaOut, &addEnvDoc); err != nil {
		t.Fatalf("invalid go catalog add JSON: %v\n%s", err, gaOut)
	}
	if addEnvDoc.Command != "catalog add" || addEnvDoc.Status != "added" || addEnvDoc.Completeness != "complete" || addEnvDoc.Details["artifact_id"] != "model-demo-7b-q4km" {
		t.Fatalf("unexpected go catalog add envelope: %s", gaOut)
	}
	// Resulting catalog.json must pass BOTH Go & Python `catalog verify` and `catalog pending` with identical JSON.
	assertW3aParityMatch(t, root, goBin, env, []string{"catalog", "verify", "--models-dir", goAddDir}, 0, true)
	assertW3aParityMatch(t, root, goBin, env, []string{"catalog", "pending", "--suite", "zh-core", "--models-dir", goAddDir}, 0, true)

	// Duplicate artifact ContractError on Go CLI (exit 2, field=catalog_add).
	dupCode, dupOut, _ := runCLI(t, root, netEnv, goBin,
		"catalog", "add", "--source", hfURL, "--no-mirror-probe", "--model", "demo-7b",
		"--artifact-id", "model-demo-7b-q4km", "--models-dir", goAddDir)
	if dupCode != 2 || !strings.Contains(string(dupOut), "already exists") {
		t.Fatalf("duplicate catalog add expected exit 2 already exists, got code=%d out=%s", dupCode, dupOut)
	}

	// Offline Go-vs-Python CLI parity on catalog add preparation errors (invalid URL, bad proxy, missing token env).
	for _, errArgs := range [][]string{
		{"catalog", "add", "--source", "https://example.invalid/bad.gguf", "--no-mirror-probe", "--model", "demo-bad", "--models-dir", goAddDir},
		{"catalog", "add", "--source", hfURL, "--no-mirror-probe", "--proxy-origin", "ftp://bad-proxy", "--model", "demo-bad", "--models-dir", goAddDir},
		{"catalog", "add", "--source", hfURL, "--no-mirror-probe", "--token-env", "W4B_MISSING_TOKEN_ENV", "--model", "demo-bad", "--models-dir", goAddDir},
	} {
		assertW3aParityMatch(t, root, goBin, netEnv, errArgs, 2, true)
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
