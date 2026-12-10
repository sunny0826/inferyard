package community

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"inferyard/internal/contracts/canonicaljson"
)

func repoRootForTest(t *testing.T) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("cannot resolve caller path")
	}
	return filepath.Clean(filepath.Join(filepath.Dir(file), "..", ".."))
}

func requireUV(t *testing.T) string {
	t.Helper()
	uvPath, err := exec.LookPath("uv")
	if err != nil {
		t.Skipf("uv not available for cross-language parity test: %v", err)
	}
	return uvPath
}

func runPythonCLI(t *testing.T, extraEnv []string, args ...string) (string, string, error) {
	t.Helper()
	uvPath := requireUV(t)
	root := repoRootForTest(t)
	cliDir := filepath.Join(root, "cli")
	fullArgs := append([]string{"run", "--directory", cliDir, "--frozen", "inferyard"}, args...)
	cmd := exec.Command(uvPath, fullArgs...)
	cmd.Dir = root
	cmd.Env = append(os.Environ(), extraEnv...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	return stdout.String(), stderr.String(), err
}

func canonicalizeJSONBytes(t *testing.T, raw []byte) []byte {
	t.Helper()
	val, err := canonicaljson.ParseStrict(raw)
	if err != nil {
		t.Fatalf("ParseStrict(%s): %v", string(raw), err)
	}
	out, err := canonicaljson.Marshal(val, canonicaljson.Options{})
	if err != nil {
		t.Fatalf("canonicaljson.Marshal: %v", err)
	}
	return out
}

func extractPythonCLIDetails(t *testing.T, stdout string) []byte {
	t.Helper()
	var env struct {
		Details json.RawMessage `json:"details"`
	}
	if err := json.Unmarshal([]byte(strings.TrimSpace(stdout)), &env); err != nil {
		t.Fatalf("decode python CLI output %q: %v", stdout, err)
	}
	return canonicalizeJSONBytes(t, env.Details)
}

func marshalGoCanonical(t *testing.T, v any) []byte {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("json.Marshal: %v", err)
	}
	return canonicalizeJSONBytes(t, raw)
}

func assertParityBytes(t *testing.T, label string, goCanon, pyCanon []byte) {
	t.Helper()
	if !bytes.Equal(goCanon, pyCanon) {
		t.Fatalf("%s parity mismatch:\n  Go:     %s\n  Python: %s", label, goCanon, pyCanon)
	}
}

func TestParityAuthStatusAndLogout(t *testing.T) {
	tmp := t.TempDir()
	authPath := filepath.Join(tmp, "auth.json")
	supaURL := "https://parity-test.supabase.co"
	webURL := "https://parity.example.com"
	t.Setenv("INFERYARD_AUTH_PATH", authPath)
	t.Setenv("INFERYARD_SUPABASE_URL", supaURL)
	t.Setenv("INFERYARD_COMMUNITY_WEBSITE_URL", webURL)
	env := []string{
		"INFERYARD_AUTH_PATH=" + authPath,
		"INFERYARD_SUPABASE_URL=" + supaURL,
		"INFERYARD_COMMUNITY_WEBSITE_URL=" + webURL,
	}

	// 1. Unauthenticated status.
	pyOut, pyErr, err := runPythonCLI(t, env, "auth", "status")
	if err != nil {
		t.Fatalf("python auth status failed: %v stderr=%s", err, pyErr)
	}
	assertParityBytes(t, "auth status (unauthenticated)", marshalGoCanonical(t, CLIAuthStatus()), extractPythonCLIDetails(t, pyOut))

	// 2. Logout when file absent (removed: false).
	pyOut, pyErr, err = runPythonCLI(t, env, "auth", "logout")
	if err != nil {
		t.Fatalf("python auth logout (missing) failed: %v stderr=%s", err, pyErr)
	}
	goLogoutMissing, err := LogoutWithResult()
	if err != nil {
		t.Fatalf("Go LogoutWithResult: %v", err)
	}
	assertParityBytes(t, "auth logout (removed=false)", marshalGoCanonical(t, goLogoutMissing), extractPythonCLIDetails(t, pyOut))

	// 3. Authenticated with empty optional strings (avatar_url, updated_at must still be emitted!).
	credsEmptyOpt := Credentials{
		SchemaVersion: 1,
		SupabaseURL:   supaURL,
		AccessToken:   "tok-parity-1",
		RefreshToken:  "ref-parity-1",
		UserID:        "11111111-1111-1111-1111-111111111111",
		GitHubLogin:   "parity_user",
	}
	if err := writeCredsAtomic(authPath, credsEmptyOpt); err != nil {
		t.Fatal(err)
	}
	pyOut, pyErr, err = runPythonCLI(t, env, "auth", "status")
	if err != nil {
		t.Fatalf("python auth status (auth empty opt) failed: %v stderr=%s", err, pyErr)
	}
	assertParityBytes(t, "auth status (authenticated empty opts)", marshalGoCanonical(t, CLIAuthStatus()), extractPythonCLIDetails(t, pyOut))

	// 4. Authenticated with full fields populated.
	credsFull := credsEmptyOpt
	credsFull.AvatarURL = "https://avatars.githubusercontent.com/u/1?v=4"
	credsFull.UpdatedAt = "2026-12-10T10:00:00+00:00"
	if err := writeCredsAtomic(authPath, credsFull); err != nil {
		t.Fatal(err)
	}
	pyOut, pyErr, err = runPythonCLI(t, env, "auth", "status")
	if err != nil {
		t.Fatalf("python auth status (auth full) failed: %v stderr=%s", err, pyErr)
	}
	assertParityBytes(t, "auth status (authenticated full)", marshalGoCanonical(t, CLIAuthStatus()), extractPythonCLIDetails(t, pyOut))

	// 5. Logout when file present (removed: true) — compare on separate copies so both delete a real file.
	authPathPy := filepath.Join(tmp, "auth-py.json")
	if err := writeCredsAtomic(authPathPy, credsFull); err != nil {
		t.Fatal(err)
	}
	envPy := []string{
		"INFERYARD_AUTH_PATH=" + authPathPy,
		"INFERYARD_SUPABASE_URL=" + supaURL,
		"INFERYARD_COMMUNITY_WEBSITE_URL=" + webURL,
	}
	pyOut, pyErr, err = runPythonCLI(t, envPy, "auth", "logout")
	if err != nil {
		t.Fatalf("python auth logout (present) failed: %v stderr=%s", err, pyErr)
	}
	goLogoutPresent, err := LogoutWithResult()
	if err != nil {
		t.Fatalf("Go LogoutWithResult (present): %v", err)
	}
	// Normalize credentials_path in Python output to match authPath for byte comparison.
	pyAdjusted := strings.ReplaceAll(pyOut, authPathPy, authPath)
	assertParityBytes(t, "auth logout (removed=true)", marshalGoCanonical(t, goLogoutPresent), extractPythonCLIDetails(t, pyAdjusted))
}

func TestParitySubmitDryRunStudioSummaryAndFlags(t *testing.T) {
	tmp := t.TempDir()
	cacheDir := filepath.Join(tmp, "empty-cache")
	t.Setenv("INFERYARD_CATALOG_CACHE_DIR", cacheDir)
	env := []string{"INFERYARD_CATALOG_CACHE_DIR=" + cacheDir}

	// Case 1: report/studio.json with 7/13 rounding (0.538462), --visibility anonymous, --note.
	runStudio := filepath.Join(tmp, "run-studio-7-13")
	writeTestSealedRun(t, runStudio, testSealedRunOpts{
		artifactID:  "SmolLM2 135M Instruct",
		mode:        "",
		bundleLabel: "zh-core-v3 · 3.1.0",
		complete:    true,
		passed:      7,
		total:       13,
		inputsDoc: map[string]any{
			"documents": map[string]any{
				"run": map[string]any{"payload": map[string]any{"definition_versions": map[string]any{"scoring": "phase2.v2"}}},
				"config": map[string]any{
					"payload": map[string]any{
						"generation": map[string]any{"reasoning_mode": "on"},
						"model": map[string]any{
							"display_name": "SmolLM2 135M Instruct",
							"local_path":   "/Users/alice/models/SmolLM2-135M-Instruct-Q4_K_M.gguf",
							"repo":         "local",
						},
					},
				},
			},
		},
	})
	goRes, err := SubmitRunDir(context.Background(), runStudio, ProjectOptions{Visibility: "anonymous", Note: "  AC power  "}, true, nil)
	if err != nil {
		t.Fatalf("Go SubmitRunDir studio: %v", err)
	}
	pyOut, pyErr, err := runPythonCLI(t, env, "submit", "--run", runStudio, "--visibility", "anonymous", "--note", "  AC power  ", "--dry-run")
	if err != nil {
		t.Fatalf("python submit studio failed: %v stderr=%s", err, pyErr)
	}
	assertParityBytes(t, "submit --dry-run (studio.json 7/13)", marshalGoCanonical(t, goRes), extractPythonCLIDetails(t, pyOut))

	// Case 2: --models-dir and --artifact-id override.
	modelsDir := filepath.Join(tmp, "custom-models")
	if err := os.MkdirAll(modelsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	customCat := `{"schema_version":1,"definition":"model-catalog.v1","models":[{"id":"fam-custom","artifacts":[{"id":"custom-art-1","sources":{"hf":{"path":"custom-art.gguf"}}}]}]}`
	if err := os.WriteFile(filepath.Join(modelsDir, "catalog.json"), []byte(customCat), 0o644); err != nil {
		t.Fatal(err)
	}
	goCustom, err := SubmitRunDir(context.Background(), runStudio, ProjectOptions{ArtifactID: "custom-art-1", ModelsDir: modelsDir}, true, nil)
	if err != nil {
		t.Fatalf("Go SubmitRunDir custom models-dir: %v", err)
	}
	pyOut, pyErr, err = runPythonCLI(t, env, "submit", "--run", runStudio, "--artifact-id", "custom-art-1", "--models-dir", modelsDir, "--dry-run")
	if err != nil {
		t.Fatalf("python submit custom models-dir failed: %v stderr=%s", err, pyErr)
	}
	assertParityBytes(t, "submit --dry-run (--artifact-id + --models-dir)", marshalGoCanonical(t, goCustom), extractPythonCLIDetails(t, pyOut))

	// Case 3: >280 UTF-16 note ("😀"*141) rejected by BOTH Go and Python.
	longNote := strings.Repeat("😀", 141)
	if _, err := SubmitRunDir(context.Background(), runStudio, ProjectOptions{Note: longNote}, true, nil); err == nil || !strings.Contains(err.Error(), "280 UTF-16") {
		t.Fatalf("expected Go to reject >280 UTF-16 note, got %v", err)
	}
	pyOut, _, pyExitErr := runPythonCLI(t, env, "submit", "--run", runStudio, "--note", longNote, "--dry-run")
	if pyExitErr == nil || !strings.Contains(pyOut, "280 UTF-16") {
		t.Fatalf("expected Python to reject >280 UTF-16 note, got err=%v out=%s", pyExitErr, pyOut)
	}

	// Case 4: summary.json fallback (no report/studio.json and no events.jsonl).
	runSummary := filepath.Join(tmp, "run-summary-fallback")
	if err := os.MkdirAll(runSummary, 0o755); err != nil {
		t.Fatal(err)
	}
	inputsRaw := []byte(`{"documents":{"config":{"payload":{"engine":{"family":"llama-cpp","backend":"metal"},"generation":{"reasoning_mode":"off"},"model":{"local_path":"/tmp/SmolLM2-135M-Instruct-Q4_K_M.gguf"}}}}}`)
	summaryRaw := []byte(`{"hardware_label":"Apple M4 Max · 64GB","selection":{"bundle":"zh-core","bundle_version":"3.1.0","scorer_version":"phase2.v2"},"performance":{"output_tokens_per_second":64.25},"quality_summary":{"passed":7,"total":13}}`)
	_ = os.WriteFile(filepath.Join(runSummary, "inputs.json"), inputsRaw, 0o644)
	_ = os.WriteFile(filepath.Join(runSummary, "summary.json"), summaryRaw, 0o644)
	sumMan, _ := json.Marshal(map[string]any{
		"schema_version": 3,
		"run_id":         "run-summary-fallback",
		"sealed":         true,
		"files": map[string]any{
			"inputs.json":  map[string]any{"sha256": hashBytesHex(inputsRaw), "bytes": len(inputsRaw), "derived": false},
			"summary.json": map[string]any{"sha256": hashBytesHex(summaryRaw), "bytes": len(summaryRaw), "derived": true},
		},
	})
	_ = os.WriteFile(filepath.Join(runSummary, "manifest.json"), sumMan, 0o644)

	goSum, err := SubmitRunDir(context.Background(), runSummary, ProjectOptions{}, true, nil)
	if err != nil {
		t.Fatalf("Go SubmitRunDir summary fallback: %v", err)
	}
	pyOut, pyErr, err = runPythonCLI(t, env, "submit", "--run", runSummary, "--dry-run")
	if err != nil {
		t.Fatalf("python submit summary fallback failed: %v stderr=%s", err, pyErr)
	}
	assertParityBytes(t, "submit --dry-run (summary.json fallback)", marshalGoCanonical(t, goSum), extractPythonCLIDetails(t, pyOut))
}
