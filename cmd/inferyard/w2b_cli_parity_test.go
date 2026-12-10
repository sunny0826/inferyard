package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	jsonschema "github.com/santhosh-tekuri/jsonschema/v6"

	"inferyard/internal/contracts/canonicaljson"
	"inferyard/internal/contracts/schemas"
)

func w2bPythonExe(t *testing.T, root string) (string, bool) {
	t.Helper()
	cliDir := filepath.Join(root, "cli")
	venvPy := filepath.Join(cliDir, ".venv", "bin", "python")
	if runtime.GOOS == "windows" {
		venvPy = filepath.Join(cliDir, ".venv", "Scripts", "python.exe")
	}
	if st, err := os.Stat(venvPy); err == nil && !st.IsDir() {
		return venvPy, true
	}
	return "", false
}

func w2bPythonCLIArgs(t *testing.T, root string, args ...string) (string, []string) {
	t.Helper()
	if venvPy, ok := w2bPythonExe(t, root); ok {
		return venvPy, append([]string{"-m", "inferyard"}, args...)
	}
	uvPath, err := exec.LookPath("uv")
	if err != nil {
		t.Skip("neither cli/.venv nor uv available for Python parity check")
	}
	cliDir := filepath.Join(root, "cli")
	return uvPath, append([]string{"run", "--frozen", "--project", cliDir, "inferyard"}, args...)
}

func runW2bPythonCLI(t *testing.T, root string, env []string, args ...string) (int, []byte, []byte) {
	t.Helper()
	exe, fullArgs := w2bPythonCLIArgs(t, root, args...)
	return runCLI(t, root, env, exe, fullArgs...)
}

func w2bEnvWithOverrides(overrides map[string]string) []string {
	base := os.Environ()
	out := make([]string, 0, len(base)+len(overrides))
	for _, entry := range base {
		k, _, ok := strings.Cut(entry, "=")
		if ok {
			if _, skip := overrides[k]; skip {
				continue
			}
		}
		out = append(out, entry)
	}
	for k, v := range overrides {
		out = append(out, k+"="+v)
	}
	return out
}

func assertW2bEngineCheckSchema(t *testing.T, label string, raw []byte) {
	t.Helper()
	sch, err := schemas.Compile("engine_check")
	if err != nil {
		t.Fatalf("compile engine_check schema: %v", err)
	}
	doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("%s invalid JSON for schema check: %v\nraw=%s", label, err, raw)
	}
	if err := sch.Validate(doc); err != nil {
		t.Fatalf("%s failed engine_check.schema.json validation: %v\nraw=%s", label, err, raw)
	}
}

func TestW2bMissingSubcommandsAndHelpParity(t *testing.T) {
	root := repoRoot(t)
	goBin := buildGoCLI(t, root)
	env := w2bEnvWithOverrides(map[string]string{"INFERYARD_NO_DAEMON": "1"})

	badCases := [][]string{
		{"assets"},
		{"assets", "unknown"},
		{"assets", "scan", "--", "--help"},
		{"assets", "scan", "--include-engine-meta=false"},
		{"assets", "scan", "extra"},
		{"service"},
		{"service", "unknown"},
		{"service", "discover", "--unknown"},
		{"service", "discover", "extra"},
		{"engine"},
		{"engine", "unknown"},
		{"engine", "detect", "extra"},
		{"engine", "check", "--", "--help"},
		{"engine", "init-installation", "extra"},
		{"engine-fit"},
		{"engine-fit", "unknown"},
		{"engine-fit", "engines", "--unknown"},
		{"engine-fit", "engines", "extra"},
	}
	for _, args := range badCases {
		goCode, goOut, goErr := runCLI(t, root, env, goBin, args...)
		pyCode, _, pyErr := runW2bPythonCLI(t, root, env, args...)
		if goCode != 2 || pyCode != 2 {
			t.Errorf("%v codes: go=%d (%s) py=%d (%s), want 2", args, goCode, goErr, pyCode, pyErr)
			continue
		}
		var doc struct {
			Status       string   `json:"status"`
			Completeness string   `json:"completeness"`
			Limitations  []string `json:"limitations"`
		}
		if err := json.Unmarshal(goOut, &doc); err != nil {
			t.Errorf("%v invalid go JSON: %v\n%s", args, err, goOut)
			continue
		}
		if doc.Status != "blocked" || doc.Completeness != "incomplete" ||
			len(doc.Limitations) != 1 || doc.Limitations[0] != "invalid_input" {
			t.Errorf("%v unexpected go envelope: %s", args, goOut)
		}
	}

	helpCases := [][]string{
		{"assets", "--help"},
		{"assets", "-h"},
		{"assets", "scan", "--help"},
		{"assets", "scan", "-h"},
		{"assets", "scan", "--models-root", "x", "--help"},
		{"service", "--help"},
		{"service", "-h"},
		{"service", "discover", "--help"},
		{"service", "discover", "-h"},
		{"engine", "--help"},
		{"engine", "-h"},
		{"engine", "detect", "--help"},
		{"engine", "detect", "-h"},
		{"engine", "check", "--help"},
		{"engine", "check", "-h"},
		{"engine", "check", "--engine", "x", "-h"},
		{"engine", "init-installation", "--help"},
		{"engine", "init-installation", "-h"},
		{"engine-fit", "--help"},
		{"engine-fit", "-h"},
		{"engine-fit", "engines", "--help"},
		{"engine-fit", "engines", "-h"},
	}
	for _, args := range helpCases {
		goCode, goOut, goErr := runCLI(t, root, env, goBin, args...)
		pyCode, _, pyErr := runW2bPythonCLI(t, root, env, args...)
		if goCode != 0 || pyCode != 0 {
			t.Errorf("%v help codes: go=%d (%s) py=%d (%s), want 0", args, goCode, goErr, pyCode, pyErr)
		}
		if strings.TrimSpace(string(goOut)) == "" {
			t.Errorf("%v expected usage text on stdout", args)
		}
	}
}

func normalizeAssetScanDiskFree(t *testing.T, label string, raw []byte) string {
	t.Helper()
	val, err := canonicaljson.ParseStrict(raw)
	if err != nil {
		t.Fatalf("%s invalid JSON: %v\nraw=%s", label, err, raw)
	}
	doc := val.(map[string]any)
	if det, ok := doc["details"].(map[string]any); ok {
		if roots, ok := det["roots"].([]any); ok {
			for _, item := range roots {
				if r, ok := item.(map[string]any); ok && r["disk_free_bytes"] != nil {
					r["disk_free_bytes"] = "<DISK_FREE>"
				}
			}
		}
	}
	out, err := canonicaljson.MarshalCompact(doc)
	if err != nil {
		t.Fatalf("%s marshal: %v", label, err)
	}
	return string(out)
}

func TestW2bAssetsScanCLIParity(t *testing.T) {
	root := repoRoot(t)
	goBin := buildGoCLI(t, root)
	tmp := canonicalTempDir(t)
	env := w2bEnvWithOverrides(map[string]string{
		"INFERYARD_NO_DAEMON": "1",
		"HOME":                filepath.Join(tmp, "empty-home"),
	})
	_ = os.MkdirAll(filepath.Join(tmp, "empty-home"), 0o755)

	modelsDirName := "models "
	if runtime.GOOS == "windows" {
		modelsDirName = "models"
	}
	modelsRoot := filepath.Join(tmp, modelsDirName)
	engineRoot := filepath.Join(tmp, "engines")
	if err := os.MkdirAll(modelsRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(engineRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(modelsRoot, "tiny.gguf"), minimalGGUFBytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	dirModel := filepath.Join(modelsRoot, "qwen-dir")
	if err := os.MkdirAll(dirModel, 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(dirModel, "config.json"), []byte(`{"model_type":"qwen3","max_position_embeddings":32768}`), 0o600)
	_ = os.WriteFile(filepath.Join(dirModel, "tokenizer.json"), []byte(`{}`), 0o600)
	_ = os.WriteFile(filepath.Join(dirModel, "chat_template.jinja"), []byte(`{{ messages }}`), 0o600)
	_ = os.WriteFile(filepath.Join(dirModel, "model.safetensors"), []byte("ST"), 0o600)

	exeName := "llama-server"
	if runtime.GOOS == "windows" {
		exeName += ".exe"
	}
	llamaPath := filepath.Join(engineRoot, "llama-b10743", exeName)
	if err := os.MkdirAll(filepath.Dir(llamaPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(llamaPath, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	// 1. Models (trailing-space dir) + engines + --include-engine-meta parity.
	args := []string{
		"assets", "scan",
		"--models-root", modelsRoot,
		"--engine-root", engineRoot,
		"--include-engine-meta",
	}
	goCode, goOut, goErr := runCLI(t, root, env, goBin, args...)
	pyCode, pyOut, pyErr := runW2bPythonCLI(t, root, env, args...)
	if goCode != 0 || pyCode != 0 {
		t.Fatalf("assets scan codes: go=%d (%s) py=%d (%s)", goCode, goErr, pyCode, pyErr)
	}
	goNorm := normalizeAssetScanDiskFree(t, "go assets scan", goOut)
	pyNorm := normalizeAssetScanDiskFree(t, "py assets scan", pyOut)
	if goNorm != pyNorm {
		t.Errorf("assets scan canonical mismatch:\nGO: %s\nPY: %s", goNorm, pyNorm)
	}
	if !strings.Contains(goNorm, "tiny.gguf") || !strings.Contains(goNorm, "qwen-dir") {
		t.Errorf("expected models from trailing-space root %q in output: %s", modelsRoot, goNorm)
	}

	// 2. Non-directory root -> exit 4 io_error + stderr "asset scan failed: io_error".
	fileRoot := filepath.Join(tmp, "not-a-dir.txt")
	if err := os.WriteFile(fileRoot, []byte("plain"), 0o600); err != nil {
		t.Fatal(err)
	}
	badArgs := []string{"assets", "scan", "--models-root", fileRoot}
	gErrCode, gErrOut, gErrStderr := runCLI(t, root, env, goBin, badArgs...)
	pErrCode, pErrOut, pErrStderr := runW2bPythonCLI(t, root, env, badArgs...)
	if gErrCode != 4 || pErrCode != 4 {
		t.Fatalf("non-dir root codes: go=%d (%s) py=%d (%s), want 4", gErrCode, gErrStderr, pErrCode, pErrStderr)
	}
	if canonicalizeJSON(t, "go non-dir", gErrOut) != canonicalizeJSON(t, "py non-dir", pErrOut) {
		t.Errorf("non-dir root envelope mismatch:\nGO: %s\nPY: %s", gErrOut, pErrOut)
	}
	if !strings.Contains(string(gErrStderr), "asset scan failed: io_error") {
		t.Errorf("go stderr=%q, want 'asset scan failed: io_error'", gErrStderr)
	}
}

func jsonInt64(v any) (int64, bool) {
	switch n := v.(type) {
	case json.Number:
		parsed, err := n.Int64()
		return parsed, err == nil
	case int64:
		return n, true
	case int:
		return int64(n), true
	default:
		return 0, false
	}
}

func findDiscoveredService(t *testing.T, label string, raw []byte, pid int, targetURL string) (map[string]any, map[string]any) {
	t.Helper()
	val, err := canonicaljson.ParseStrict(raw)
	if err != nil {
		t.Fatalf("%s invalid JSON: %v\nraw=%s", label, err, raw)
	}
	doc := val.(map[string]any)
	det := doc["details"].(map[string]any)
	if reqs, ok := jsonInt64(det["model_requests_sent"]); !ok || reqs != 0 {
		t.Fatalf("%s model_requests_sent=%v want 0", label, det["model_requests_sent"])
	}
	for _, item := range det["services"].([]any) {
		svc := item.(map[string]any)
		if _, leaked := svc["executable"]; leaked {
			t.Fatalf("%s leaked executable field: %+v", label, svc)
		}
		gotPID, ok := jsonInt64(svc["pid"])
		if !ok || int(gotPID) != pid {
			continue
		}
		for _, epRaw := range svc["endpoints"].([]any) {
			ep := epRaw.(map[string]any)
			if ep["url"] == targetURL {
				return svc, ep
			}
		}
	}
	t.Fatalf("%s did not discover pid=%d url=%s in %s", label, pid, targetURL, raw)
	return nil, nil
}

func TestW2bServiceDiscoverCLIParity(t *testing.T) {
	root := repoRoot(t)
	goBin := buildGoCLI(t, root)
	env := w2bEnvWithOverrides(map[string]string{"INFERYARD_NO_DAEMON": "1"})

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/health":
			_, _ = w.Write([]byte(`{"service":"strata","loaded":true,"max_context":32768}`))
		case "/v1/models":
			_, _ = w.Write([]byte(`{"data":[{"id":"qwen3-8b"},{"id":"qwen3-8b"},{"id":"gemma-4b"}]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	goCode, goOut, goErr := runCLI(t, root, env, goBin, "service", "discover")
	pyCode, pyOut, pyErr := runW2bPythonCLI(t, root, env, "service", "discover")
	if (goCode != 0 && goCode != 3) || (pyCode != 0 && pyCode != 3) {
		t.Fatalf("service discover codes: go=%d (%s) py=%d (%s)", goCode, goErr, pyCode, pyErr)
	}

	myPID := os.Getpid()
	goSvc, goEp := findDiscoveredService(t, "go service discover", goOut, myPID, srv.URL)
	pySvc, pyEp := findDiscoveredService(t, "py service discover", pyOut, myPID, srv.URL)

	if goSvc["pid"] != pySvc["pid"] || goSvc["process_start_ticks"] != pySvc["process_start_ticks"] {
		t.Errorf("service identity mismatch:\nGO: %+v\nPY: %+v", goSvc, pySvc)
	}
	goEpBytes, _ := canonicaljson.MarshalCompact(goEp)
	pyEpBytes, _ := canonicaljson.MarshalCompact(pyEp)
	if !bytes.Equal(goEpBytes, pyEpBytes) {
		t.Errorf("discovered endpoint mismatch:\nGO: %s\nPY: %s", goEpBytes, pyEpBytes)
	}
}
