package community

import (
	"context"
	"encoding/json"
	"math"
	"os"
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

func TestAuthStatusAndLogoutContract(t *testing.T) {
	tmp := t.TempDir()
	authPath := filepath.Join(tmp, "auth.json")
	supaURL := "https://contract-test.supabase.co"
	webURL := "https://contract.example.com"
	t.Setenv("INFERYARD_AUTH_PATH", authPath)
	t.Setenv("INFERYARD_SUPABASE_URL", supaURL)
	t.Setenv("INFERYARD_COMMUNITY_WEBSITE_URL", webURL)

	// 1. Unauthenticated status.
	st0 := CLIAuthStatus()
	if st0.Authenticated || st0.CredentialsPath != authPath {
		t.Fatalf("unexpected unauthenticated status: %+v", st0)
	}

	// 2. Logout when file absent (removed: false).
	lo0, err := LogoutWithResult()
	if err != nil || lo0.Removed || lo0.CredentialsPath != authPath {
		t.Fatalf("unexpected logout(missing): out=%+v err=%v", lo0, err)
	}

	// 3. Authenticated with empty optional strings: avatar_url and updated_at MUST still be emitted in JSON.
	credsEmptyOpt := Credentials{
		SchemaVersion: 1,
		SupabaseURL:   supaURL,
		AccessToken:   "tok-contract-1",
		RefreshToken:  "ref-contract-1",
		UserID:        "11111111-1111-1111-1111-111111111111",
		GitHubLogin:   "contract_user",
	}
	if err := writeCredsAtomic(authPath, credsEmptyOpt); err != nil {
		t.Fatal(err)
	}
	st1 := CLIAuthStatus()
	raw1, err := json.Marshal(st1)
	if err != nil {
		t.Fatal(err)
	}
	var m1 map[string]any
	if err := json.Unmarshal(raw1, &m1); err != nil {
		t.Fatal(err)
	}
	if !st1.Authenticated || st1.GitHubLogin != "contract_user" {
		t.Fatalf("unexpected auth status (empty opt): %+v", st1)
	}
	if _, ok := m1["avatar_url"]; !ok {
		t.Fatalf("expected avatar_url key in serialized status: %s", raw1)
	}
	if _, ok := m1["updated_at"]; !ok {
		t.Fatalf("expected updated_at key in serialized status: %s", raw1)
	}

	// 4. Authenticated with full fields populated.
	credsFull := credsEmptyOpt
	credsFull.AvatarURL = "https://avatars.githubusercontent.com/u/1?v=4"
	credsFull.UpdatedAt = "2026-12-10T10:00:00+00:00"
	if err := writeCredsAtomic(authPath, credsFull); err != nil {
		t.Fatal(err)
	}
	st2 := CLIAuthStatus()
	if !st2.Authenticated || st2.AvatarURL != credsFull.AvatarURL || st2.UpdatedAt != credsFull.UpdatedAt {
		t.Fatalf("unexpected auth status (full): %+v", st2)
	}

	// 5. Logout when file present (removed: true).
	lo1, err := LogoutWithResult()
	if err != nil || !lo1.Removed || lo1.CredentialsPath != authPath {
		t.Fatalf("unexpected logout(present): out=%+v err=%v", lo1, err)
	}
	if CLIAuthStatus().Authenticated {
		t.Fatal("expected unauthenticated after logout")
	}
}

func TestSubmitDryRunStudioSummaryAndFlags(t *testing.T) {
	tmp := t.TempDir()
	cacheDir := filepath.Join(tmp, "empty-cache")
	t.Setenv("INFERYARD_CATALOG_CACHE_DIR", cacheDir)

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
		t.Fatalf("SubmitRunDir studio: %v", err)
	}
	if goRes.Status != "previewed" || goRes.Submission.Visibility != "anonymous" || goRes.Submission.Note != "AC power" {
		t.Fatalf("unexpected studio dry-run payload: %+v", goRes)
	}
	if goRes.Submission.PassRate == nil || math.Abs(*goRes.Submission.PassRate-0.538462) > 1e-6 {
		t.Fatalf("pass_rate = %v, want 0.538462", goRes.Submission.PassRate)
	}
	rawSub, err := json.Marshal(goRes)
	if err != nil {
		t.Fatalf("marshal studio result: %v", err)
	}
	if _, err := canonicaljson.ParseStrict(rawSub); err != nil {
		t.Fatalf("canonical parse studio result: %v", err)
	}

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
		t.Fatalf("SubmitRunDir custom models-dir: %v", err)
	}
	if goCustom.Submission.ArtifactID != "custom-art-1" {
		t.Fatalf("artifact_id = %q, want custom-art-1", goCustom.Submission.ArtifactID)
	}

	// Case 3: >280 UTF-16 note ("😀"*141) rejected.
	longNote := strings.Repeat("😀", 141)
	if _, err := SubmitRunDir(context.Background(), runStudio, ProjectOptions{Note: longNote}, true, nil); err == nil || !strings.Contains(err.Error(), "280 UTF-16") {
		t.Fatalf("expected >280 UTF-16 note rejection, got %v", err)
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
		t.Fatalf("SubmitRunDir summary fallback: %v", err)
	}
	if goSum.Submission.SpeedMetric != "output_tps" || goSum.Submission.SpeedTPS == nil || *goSum.Submission.SpeedTPS != 64.25 || goSum.Submission.ReasoningMode != "off" {
		t.Fatalf("unexpected summary fallback payload: %+v", goSum.Submission)
	}
}
