package provisioning

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"inferyard/internal/catalog"
	"inferyard/internal/evidence"
)

func findCLIDir(t *testing.T) string {
	t.Helper()
	wd, err := os.Getwd()
	if err != nil {
		t.Skip("cannot resolve cwd")
	}
	dir := wd
	for range 8 {
		cand := filepath.Join(dir, "cli")
		if info, err := os.Stat(filepath.Join(cand, "pyproject.toml")); err == nil && !info.IsDir() {
			return cand
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	t.Skip("cli/ directory not found; skipping Python parity test")
	return ""
}

func runPythonCLI(t *testing.T, cliDir string, extraEnv []string, args ...string) (int, map[string]any, string) {
	t.Helper()
	var cmd *exec.Cmd
	venvExe := filepath.Join(cliDir, ".venv", "bin", "inferyard")
	if runtime.GOOS == "windows" {
		venvExe = filepath.Join(cliDir, ".venv", "Scripts", "inferyard.exe")
	}
	if info, err := os.Stat(venvExe); err == nil && !info.IsDir() {
		cmd = exec.Command(venvExe, args...)
	} else {
		uvPath, err := exec.LookPath("uv")
		if err != nil {
			t.Skip("neither cli/.venv/bin/inferyard nor uv found; skipping Python parity test")
		}
		uvArgs := append([]string{"run", "--frozen", "--project", cliDir, "inferyard"}, args...)
		cmd = exec.Command(uvPath, uvArgs...)
	}
	cmd.Env = append(os.Environ(), "INFERYARD_NO_SYSTEM_PROXY=1")
	cmd.Env = append(cmd.Env, extraEnv...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	exitCode := 0
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			exitCode = exitErr.ExitCode()
		} else {
			t.Skipf("python inferyard unavailable (%v)", err)
		}
	}
	var doc map[string]any
	if stdout.Len() > 0 {
		dec := json.NewDecoder(bytes.NewReader(stdout.Bytes()))
		dec.UseNumber()
		_ = dec.Decode(&doc)
	}
	return exitCode, doc, stderr.String()
}

func writeCertPEM(t *testing.T, srv *httptest.Server) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "test-ca.pem")
	raw := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw})
	if err := os.WriteFile(p, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

// runPythonLiveHTTPS invokes Python's resolve_model_url / acquire directly with an httpx.Client
// trusting the local httptest TLS CA (since inferyard's default httpx.Client sets trust_env=False).
func runPythonLiveHTTPS(t *testing.T, cliDir, hfEndpoint, certPath, op, source, outDir string) map[string]any {
	t.Helper()
	script := `import json, sys, httpx
from inferyard.provisioning.model_resolve import resolve_model_url
from inferyard.provisioning.model_source_download import acquire
cert, op, src, out_dir = sys.argv[1:5]
with httpx.Client(verify=cert, trust_env=False, follow_redirects=True) as client:
    res = resolve_model_url(src, client=client) if op == "resolve" else acquire(src, out_dir, client=client)
print(json.dumps(res))`
	var cmd *exec.Cmd
	venvPy := filepath.Join(cliDir, ".venv", "bin", "python")
	if runtime.GOOS == "windows" {
		venvPy = filepath.Join(cliDir, ".venv", "Scripts", "python.exe")
	}
	if info, err := os.Stat(venvPy); err == nil && !info.IsDir() {
		cmd = exec.Command(venvPy, "-c", script, certPath, op, source, outDir)
	} else {
		uvPath, err := exec.LookPath("uv")
		if err != nil {
			t.Skip("neither cli/.venv python nor uv found")
		}
		cmd = exec.Command(uvPath, "run", "--frozen", "--project", cliDir, "python", "-c", script, certPath, op, source, outDir)
	}
	cmd.Env = append(os.Environ(), "INFERYARD_NO_SYSTEM_PROXY=1", "HF_ENDPOINT="+hfEndpoint)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("python live %s failed (%v): stderr=%s", op, err, stderr.String())
	}
	var doc map[string]any
	dec := json.NewDecoder(bytes.NewReader(stdout.Bytes()))
	dec.UseNumber()
	if err := dec.Decode(&doc); err != nil {
		t.Fatalf("decode python %s json failed (%v): out=%s", op, err, stdout.String())
	}
	return doc
}

func TestModelResolveAndAcquireOfflineErrorParityWithPython(t *testing.T) {
	cliDir := findCLIDir(t)
	rev := strings.Repeat("a", 40)

	resolveCases := []struct {
		name string
		opts ModelResolveOptions
		args []string
	}{
		{"http-rejected", ModelResolveOptions{URL: "http://huggingface.co/org/repo/blob/main/m.gguf"}, []string{"model", "resolve", "--source", "http://huggingface.co/org/repo/blob/main/m.gguf"}},
		{"unknown-host", ModelResolveOptions{URL: "https://example.com/org/repo/blob/main/m.gguf"}, []string{"model", "resolve", "--source", "https://example.com/org/repo/blob/main/m.gguf"}},
		{"bad-ext", ModelResolveOptions{URL: "https://huggingface.co/org/repo/blob/main/m.bin", Kind: "gguf"}, []string{"model", "resolve", "--source", "https://huggingface.co/org/repo/blob/main/m.bin", "--kind", "gguf"}},
		{"bad-token-env", ModelResolveOptions{URL: "https://huggingface.co/org/repo/blob/main/m.gguf", TokenEnv: "123BAD"}, []string{"model", "resolve", "--source", "https://huggingface.co/org/repo/blob/main/m.gguf", "--token-env", "123BAD"}},
		{"missing-token-val", ModelResolveOptions{URL: "https://huggingface.co/org/repo/blob/main/m.gguf", TokenEnv: "INFERYARD_PARITY_MISSING_TOK"}, []string{"model", "resolve", "--source", "https://huggingface.co/org/repo/blob/main/m.gguf", "--token-env", "INFERYARD_PARITY_MISSING_TOK"}},
		{"bad-proxy", ModelResolveOptions{URL: "https://huggingface.co/org/repo/blob/main/m.gguf", ProxyOrigin: "socks5://127.0.0.1:1080"}, []string{"model", "resolve", "--source", "https://huggingface.co/org/repo/blob/main/m.gguf", "--proxy-origin", "socks5://127.0.0.1:1080"}},
	}
	for _, tc := range resolveCases {
		t.Run("resolve/"+tc.name, func(t *testing.T) {
			pyCode, pyDoc, _ := runPythonCLI(t, cliDir, nil, tc.args...)
			_, goErr := ResolveModelURL(context.Background(), tc.opts)
			var prep *PreparationError
			if !errors.As(goErr, &prep) {
				t.Fatalf("expected PreparationError, got %v", goErr)
			}
			if pyCode != prep.Code {
				t.Fatalf("exit code mismatch: go=%d python=%d (doc=%v)", prep.Code, pyCode, pyDoc)
			}
			lims, _ := pyDoc["limitations"].([]any)
			if len(lims) != 1 || lims[0] != prep.Reason {
				t.Fatalf("reason mismatch: go=%q python=%v", prep.Reason, lims)
			}
			pyDetails, _ := pyDoc["details"].(map[string]any)
			if prep.Details != nil {
				if pyDetails["failure_stage"] != prep.Details["failure_stage"] || pyDetails["failure_cause"] != prep.Details["failure_cause"] {
					t.Fatalf("details mismatch: go=%v python=%v", prep.Details, pyDetails)
				}
			}
		})
	}

	// Acquire offline errors: unpinned (strict CLI mode), kind mismatch, output_exists.
	existingDir := filepath.Join(t.TempDir(), "already-there")
	_ = os.MkdirAll(existingDir, 0o755)
	pinnedGGUF := fmt.Sprintf("https://huggingface.co/org/repo/blob/%s/model.gguf", rev)
	acquireCases := []struct {
		name string
		opts ModelAcquireOptions
		args []string
	}{
		{"unpinned-strict", ModelAcquireOptions{Source: "https://huggingface.co/org/repo/blob/main/model.gguf", OutDir: filepath.Join(t.TempDir(), "u"), RequirePinned: true}, []string{"model", "acquire", "--source", "https://huggingface.co/org/repo/blob/main/model.gguf", "--out", filepath.Join(t.TempDir(), "u2")}},
		{"kind-mismatch", ModelAcquireOptions{Source: pinnedGGUF, OutDir: filepath.Join(t.TempDir(), "k"), Kind: "ninfer", RequirePinned: true}, []string{"model", "acquire", "--source", pinnedGGUF, "--out", filepath.Join(t.TempDir(), "k2"), "--kind", "ninfer"}},
		{"output-exists", ModelAcquireOptions{Source: pinnedGGUF, OutDir: existingDir, RequirePinned: true}, []string{"model", "acquire", "--source", pinnedGGUF, "--out", existingDir}},
	}
	for _, tc := range acquireCases {
		t.Run("acquire/"+tc.name, func(t *testing.T) {
			pyCode, pyDoc, _ := runPythonCLI(t, cliDir, nil, tc.args...)
			_, goErr := AcquireModel(context.Background(), tc.opts)
			var prep *PreparationError
			if !errors.As(goErr, &prep) {
				t.Fatalf("expected PreparationError, got %v", goErr)
			}
			lims, _ := pyDoc["limitations"].([]any)
			if pyCode != prep.Code || len(lims) != 1 || lims[0] != prep.Reason {
				t.Fatalf("mismatch: go=(%d,%q) python=(%d,%v)", prep.Code, prep.Reason, pyCode, lims)
			}
		})
	}
}

func TestModelResolveAndAcquireLiveHTTPSParityWithPython(t *testing.T) {
	cliDir := findCLIDir(t)
	rev := strings.Repeat("e", 40)
	ggufPayload := distinctPayload(96 * 1024)
	dirFiles := map[string][]byte{
		"config.json":           []byte(`{"model_type":"llama"}` + "\n"),
		"tokenizer.json":        []byte(`{"version":"1.0"}` + "\n"),
		"model.safetensors":     append([]byte("ST_"), distinctPayload(16*1024)...),
	}

	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/models/org/repo/revision/main":
			_, _ = fmt.Fprintf(w, `{"sha":"%s"}`, rev)
		case "/org/repo/resolve/" + rev + "/tiny.gguf":
			w.Header().Set("Content-Length", strconv.Itoa(len(ggufPayload)))
			w.WriteHeader(http.StatusOK)
			if r.Method != http.MethodHead {
				_, _ = w.Write(ggufPayload)
			}
		case "/api/models/org/dirrepo/tree/" + rev:
			var list []map[string]any
			for rel, body := range dirFiles {
				list = append(list, map[string]any{
					"type": "file", "path": rel, "size": len(body),
					"lfs": map[string]any{"oid": testSHA256(body), "size": len(body)},
				})
			}
			_ = json.NewEncoder(w).Encode(list)
		default:
			if strings.HasPrefix(r.URL.Path, "/org/dirrepo/resolve/"+rev+"/") {
				rel := strings.TrimPrefix(r.URL.Path, "/org/dirrepo/resolve/"+rev+"/")
				if body, ok := dirFiles[rel]; ok {
					w.Header().Set("Content-Length", strconv.Itoa(len(body)))
					w.WriteHeader(http.StatusOK)
					if r.Method != http.MethodHead {
						_, _ = w.Write(body)
					}
					return
				}
			}
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	certPath := writeCertPEM(t, srv)
	t.Setenv("HF_ENDPOINT", srv.URL)
	goClient, err := NewHTTPClientWithTransport("", 15*time.Second, srv.Client().Transport)
	if err != nil {
		t.Fatal(err)
	}

	// 1. Live `model resolve` parity.
	rawURL := "https://huggingface.co/org/repo/blob/main/tiny.gguf"
	pyDetails := runPythonLiveHTTPS(t, cliDir, srv.URL, certPath, "resolve", rawURL, "")
	goResolve, err := ResolveModelURL(context.Background(), ModelResolveOptions{URL: rawURL, Client: goClient})
	if err != nil {
		t.Fatalf("go ResolveModelURL failed: %v", err)
	}
	for _, k := range []string{"definition", "platform", "repository", "revision", "path", "pinned_url", "download_url", "filename", "already_pinned"} {
		if !reflect.DeepEqual(goResolve[k], pyDetails[k]) {
			t.Fatalf("resolve[%s] mismatch: go=%#v python=%#v", k, goResolve[k], pyDetails[k])
		}
	}
	if bNum, _ := pyDetails["bytes"].(json.Number); bNum.String() != strconv.FormatInt(goResolve["bytes"].(int64), 10) {
		t.Fatalf("resolve[bytes] mismatch: go=%v python=%v", goResolve["bytes"], pyDetails["bytes"])
	}

	// 2. Live `model acquire` single GGUF parity.
	pinnedGGUF := goResolve["pinned_url"].(string)
	goOut, pyOut := filepath.Join(t.TempDir(), "go-gguf"), filepath.Join(t.TempDir(), "py-gguf")
	pyAcq := runPythonLiveHTTPS(t, cliDir, srv.URL, certPath, "acquire", pinnedGGUF, pyOut)
	goAcq, err := AcquireModel(context.Background(), ModelAcquireOptions{Source: pinnedGGUF, OutDir: goOut, Client: goClient})
	if err != nil {
		t.Fatalf("go AcquireModel GGUF failed: %v", err)
	}
	if goAcq["sha256"] != pyAcq["sha256"] || strconv.FormatInt(goAcq["bytes"].(int64), 10) != pyAcq["bytes"].(json.Number).String() {
		t.Fatalf("single acquire mismatch: go=%v python=%v", goAcq, pyAcq)
	}

	// 3. Live `model acquire` directory Safetensors parity (verifies canonical manifest sha256 + model-assets.json!).
	treeURL := fmt.Sprintf("https://huggingface.co/org/dirrepo/tree/%s", rev)
	goDirOut, pyDirOut := filepath.Join(t.TempDir(), "go-dir"), filepath.Join(t.TempDir(), "py-dir")
	pyDirAcq := runPythonLiveHTTPS(t, cliDir, srv.URL, certPath, "acquire", treeURL, pyDirOut)
	goDirAcq, err := AcquireModel(context.Background(), ModelAcquireOptions{Source: treeURL, OutDir: goDirOut, Client: goClient})
	if err != nil {
		t.Fatalf("go AcquireModel dir failed: %v", err)
	}
	if goDirAcq["sha256"] != pyDirAcq["sha256"] || goDirAcq["kind"] != pyDirAcq["kind"] {
		t.Fatalf("dir acquire parity mismatch: go=%v python=%v", goDirAcq, pyDirAcq)
	}
	goManifest, err1 := os.ReadFile(filepath.Join(goDirOut, "model-assets.json"))
	pyManifest, err2 := os.ReadFile(filepath.Join(pyDirOut, "model-assets.json"))
	if err1 != nil || err2 != nil {
		t.Fatalf("read model-assets.json failed: go=%v py=%v", err1, err2)
	}
	var goM, pyM map[string]any
	_ = json.Unmarshal(goManifest, &goM)
	_ = json.Unmarshal(pyManifest, &pyM)
	wantGoDir, _ := filepath.EvalSymlinks(goDirOut)
	wantPyDir, _ := filepath.EvalSymlinks(pyDirOut)
	if goM["path"] != wantGoDir || pyM["path"] != wantPyDir {
		t.Fatalf("manifest path mismatch: go=%v (want %s) py=%v (want %s)", goM["path"], wantGoDir, pyM["path"], wantPyDir)
	}
	delete(goM, "path")
	delete(pyM, "path")
	if !reflect.DeepEqual(goM, pyM) {
		t.Fatalf("model-assets.json mismatch:\ngo=%s\npy=%s", goManifest, pyManifest)
	}
	for _, pair := range [][2]string{{goOut, pyOut}, {goDirOut, pyDirOut}} {
		var goSrc, pySrc map[string]any
		b1, e1 := os.ReadFile(filepath.Join(pair[0], "source.json"))
		b2, e2 := os.ReadFile(filepath.Join(pair[1], "source.json"))
		if e1 != nil || e2 != nil {
			t.Fatalf("read source.json failed: go=%v py=%v", e1, e2)
		}
		_ = json.Unmarshal(b1, &goSrc)
		_ = json.Unmarshal(b2, &pySrc)
		delete(goSrc, "retrieved_at")
		delete(pySrc, "retrieved_at")
		if !reflect.DeepEqual(goSrc, pySrc) {
			t.Fatalf("source.json mismatch:\ngo=%v\npy=%v", goSrc, pySrc)
		}
	}

	// 4. PolyStrata catalog artifact rejection parity.
	doc, _, _, err := catalog.LoadBestCatalog()
	if err == nil && doc != nil {
		for _, m := range doc.Models {
			for _, a := range m.Artifacts {
				hf, _, ms, _ := catalog.ArtifactURLs(a)
				if hf == "" && ms == "" && a.Sources.Polystrata != nil && a.Sources.Polystrata.Family != "" {
					pyCode, _, pyStderr := runPythonCLI(t, cliDir, nil, "model", "acquire", "--source", a.ID, "--out", filepath.Join(t.TempDir(), "ps-py"))
					_, goErr := AcquireModel(context.Background(), ModelAcquireOptions{Source: a.ID, OutDir: filepath.Join(t.TempDir(), "ps-go")})
					var ce *evidence.ContractError
					if pyCode == 0 || !strings.Contains(pyStderr, "acquire-polystrata") || !errors.As(goErr, &ce) || !strings.Contains(ce.Reason, "acquire-polystrata") {
						t.Fatalf("PolyStrata rejection parity mismatch for %s: py=(%d,%q) go=%v", a.ID, pyCode, pyStderr, goErr)
					}
					return
				}
			}
		}
	}
}
