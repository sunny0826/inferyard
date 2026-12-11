package progress

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"inferyard/internal/evidence"
)

func TestInspectWorkspaceFreshAndShlex(t *testing.T) {
	base := t.TempDir()
	ws := filepath.Join(base, "my 'ws' 01")
	initTestWorkspace(t, ws)

	doc := inspectWorkspaceOK(t, "fresh-default-workspace", InspectOptions{Workspace: ws})
	if doc["next_action"] != "device_check" {
		t.Fatalf("expected next_action=device_check, got %v", doc["next_action"])
	}
	if doc["default_scope_complete"] != false {
		t.Fatalf("expected default_scope_complete=false, got %v", doc["default_scope_complete"])
	}

	cases := []struct {
		in   string
		want string
	}{
		{"", "''"},
		{"simple/path_1.2:3@4%5+6=7,8-9", "simple/path_1.2:3@4%5+6=7,8-9"},
		{"with space", "'with space'"},
		{"it's quoted", `'it'"'"'s quoted'`},
		{`dollar$sign"and\slash`, `'dollar$sign"and\slash'`},
		{"中文路径/测试", "'中文路径/测试'"},
	}
	for _, tc := range cases {
		if got := shlexQuote(tc.in); got != tc.want {
			t.Fatalf("shlexQuote(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestInspectWorkspacePreflightCandidatesBindingsAndLegacySync(t *testing.T) {
	base := t.TempDir()
	ws := filepath.Join(base, "ws")
	initTestWorkspace(t, ws)

	directPF := filepath.Join(ws, "preflight", "device-preflight.json")
	writeJSONFile(t, directPF, map[string]any{
		"kind":           "device_preflight.v1",
		"hardware":       map[string]any{"platform": "Windows"},
		"recommendation": map[string]any{"status": "blocked", "reason": "insufficient_vram"},
	})
	winDoc := inspectWorkspaceOK(t, "windows-blocked-preflight", InspectOptions{Workspace: ws})
	if winDoc["next_action"] != "prepare_candidate" {
		t.Fatalf("unexpected next_action for blocked Windows preflight: %v", winDoc["next_action"])
	}

	linuxPF := filepath.Join(ws, "preflight", "device-1", "device-preflight.json")
	writeJSONFile(t, linuxPF, map[string]any{
		"kind":           "device_preflight.v1",
		"hardware":       map[string]any{"platform": "Linux"},
		"recommendation": map[string]any{"status": "recommended"},
	})
	now := time.Now()
	_ = os.Chtimes(directPF, now.Add(-10*time.Second), now.Add(-10*time.Second))
	_ = os.Chtimes(linuxPF, now.Add(-5*time.Second), now.Add(-5*time.Second))
	inspectWorkspaceOK(t, "linux-unsupported-preflight", InspectOptions{Workspace: ws})

	darwinPF := filepath.Join(ws, "preflight", "device-2", "device-preflight.json")
	writeJSONFile(t, darwinPF, map[string]any{
		"kind":           "device_preflight.v1",
		"hardware":       map[string]any{"platform": "Darwin"},
		"recommendation": map[string]any{"status": "recommended"},
	})
	_ = os.Chtimes(darwinPF, now, now)
	darwinDoc := inspectWorkspaceOK(t, "darwin-recommended-preflight", InspectOptions{Workspace: ws})
	if darwinDoc["next_action"] != "prepare_candidate" {
		t.Fatalf("expected prepare_candidate after Darwin preflight, got %v", darwinDoc["next_action"])
	}

	coreBundlePath := filepath.Join(ws, "bundles", "zh-core.json")
	badVerCand := filepath.Join(ws, "candidates", "zh-core-1", "candidate.toml")
	writeTextFile(t, badVerCand, "[bundle]\nversion = \"0.0.0-mismatch\"\n")
	writeJSONFile(t, filepath.Join(ws, "candidates", "zh-core-1", "preparation.json"), map[string]any{
		"kind":           "config_candidate.v1",
		"schema_version": 3,
		"bundle":         coreBundlePath,
		"candidate":      badVerCand,
	})
	mismatchDoc := inspectWorkspaceOK(t, "mismatched-candidate-version-filtered", InspectOptions{Workspace: ws})
	if b0 := mismatchDoc["bundles"].([]map[string]any)[0]; b0["phase"] != "candidate_missing" {
		t.Fatalf("expected mismatched candidate version filtered out (candidate_missing), got %v", b0["phase"])
	}

	rawCand := filepath.Join(ws, "candidates", "zh-core-2", "candidate.toml")
	writeTextFile(t, rawCand, "not = [valid toml\n")
	writeJSONFile(t, filepath.Join(ws, "candidates", "zh-core-2", "preparation.json"), map[string]any{
		"kind":           "local-engine-candidate.v1",
		"schema_version": 3,
		"bundle":         coreBundlePath,
		"candidate":      rawCand,
	})
	unparseDoc := inspectWorkspaceOK(t, "unparseable-toml-candidate-accepted", InspectOptions{Workspace: ws})
	if b0 := unparseDoc["bundles"].([]map[string]any)[0]; b0["phase"] != "bound_missing" {
		t.Fatalf("expected unparseable TOML candidate accepted (bound_missing), got %v", b0["phase"])
	}

	boundCfg := filepath.Join(ws, "bound", "zh-core-1", "config.toml")
	writeTextFile(t, boundCfg, "# bound config placeholder\n")
	writeJSONFile(t, filepath.Join(ws, "bound", "zh-core-1", "preparation.json"), map[string]any{
		"kind":           "local-engine-binding-output.v1",
		"schema_version": 3,
		"candidate":      rawCand,
		"config":         boundCfg,
	})
	boundDoc := inspectWorkspaceOK(t, "bound-config-run-missing", InspectOptions{Workspace: ws})
	if b0 := boundDoc["bundles"].([]map[string]any)[0]; b0["phase"] != "run_missing" {
		t.Fatalf("expected run_missing after binding, got %v", b0["phase"])
	}

	coreRaw, err := os.ReadFile(coreBundlePath)
	if err != nil {
		t.Fatalf("read zh-core.json: %v", err)
	}
	var coreDoc map[string]any
	if err := json.Unmarshal(coreRaw, &coreDoc); err != nil {
		t.Fatalf("unmarshal zh-core.json: %v", err)
	}
	coreDoc["version"] = "2.0.0-draft.1"
	writeJSONFile(t, coreBundlePath, coreDoc)
	newCoreBytes, err := os.ReadFile(coreBundlePath)
	if err != nil {
		t.Fatalf("re-read zh-core.json: %v", err)
	}
	newSHA := evidence.SHA256Bytes(newCoreBytes)

	prepPath := filepath.Join(ws, "preparation.json")
	prepRaw, err := os.ReadFile(prepPath)
	if err != nil {
		t.Fatalf("read preparation.json: %v", err)
	}
	var prepDoc map[string]any
	if err := json.Unmarshal(prepRaw, &prepDoc); err != nil {
		t.Fatalf("unmarshal preparation.json: %v", err)
	}
	prepDoc["bundle_sha256"] = newSHA
	for _, rawEntry := range prepDoc["bundles"].([]any) {
		entry := rawEntry.(map[string]any)
		if entry["bundle"] == "zh-core" {
			entry["bundle_sha256"] = newSHA
			entry["bundle_source"] = "builtin"
		}
	}
	writeJSONFile(t, prepPath, prepDoc)

	doc := inspectWorkspaceOK(t, "legacy-builtin-pending-sync-invalidates-candidate", InspectOptions{Workspace: ws})
	firstBundle := doc["bundles"].([]map[string]any)[0]
	if firstBundle["phase"] != "candidate_missing" || firstBundle["candidate_path"] != nil {
		t.Fatalf("expected stale candidate invalidated, got phase=%v candidate_path=%v", firstBundle["phase"], firstBundle["candidate_path"])
	}
}

func TestInspectWorkspaceRunsExternalResultsAndReports(t *testing.T) {
	setupBoundSmokeWS := func(t *testing.T) (string, string, string) {
		t.Helper()
		base := t.TempDir()
		ws := filepath.Join(base, "ws")
		extRes := filepath.Join(base, "ext-results")
		extRep := filepath.Join(base, "ext-reports")
		initTestWorkspace(t, ws, "zh-smoke")
		writeJSONFile(t, filepath.Join(ws, "preflight", "device-1", "device-preflight.json"), map[string]any{
			"kind":           "device_preflight.v1",
			"hardware":       map[string]any{"platform": "Darwin"},
			"recommendation": map[string]any{"status": "recommended"},
		})
		candPath := filepath.Join(ws, "candidates", "zh-smoke-1", "candidate.toml")
		writeTextFile(t, candPath, "# candidate\n")
		writeJSONFile(t, filepath.Join(ws, "candidates", "zh-smoke-1", "preparation.json"), map[string]any{
			"kind":           "config_candidate.v1",
			"schema_version": 3,
			"bundle":         filepath.Join(ws, "bundles", "zh-smoke.json"),
			"candidate":      candPath,
		})
		cfgPath := filepath.Join(ws, "bound", "zh-smoke-1", "config.toml")
		writeTextFile(t, cfgPath, "# bound\n")
		writeJSONFile(t, filepath.Join(ws, "bound", "zh-smoke-1", "preparation.json"), map[string]any{
			"kind":           "config_binding.v1",
			"schema_version": 3,
			"candidate":      candPath,
			"config":         cfgPath,
		})
		return ws, extRes, extRep
	}

	t.Run("single-partial-unsealed", func(t *testing.T) {
		ws, extRes, extRep := setupBoundSmokeWS(t)
		buildProgressRunFixture(t, ws, extRes, extRep, "single_partial_unsealed")
		doc := inspectWorkspaceOK(t, "single-partial-unsealed", InspectOptions{Workspace: ws})
		b := doc["bundles"].([]map[string]any)[0]
		if b["phase"] != "run_incomplete" || b["blocked_reason"] != "single_run_resume_not_supported" {
			t.Fatalf("unexpected single partial state: %#v", b)
		}
	})

	t.Run("single-unsealed-fallback-no-events", func(t *testing.T) {
		ws, extRes, extRep := setupBoundSmokeWS(t)
		buildProgressRunFixture(t, ws, extRes, extRep, "single_unsealed_no_events")
		doc := inspectWorkspaceOK(t, "single-unsealed-no-events", InspectOptions{Workspace: ws})
		b := doc["bundles"].([]map[string]any)[0]
		runs := b["runs"].([]map[string]any)
		if len(runs) != 1 || runs[0]["sealed"] != false || runs[0]["complete"] != false {
			t.Fatalf("expected 1 unsealed incomplete run, got %#v", runs)
		}
	})

	t.Run("batch-resumable", func(t *testing.T) {
		ws, extRes, extRep := setupBoundSmokeWS(t)
		buildProgressRunFixture(t, ws, extRes, extRep, "batch_resumable")
		doc := inspectWorkspaceOK(t, "batch-resumable", InspectOptions{Workspace: ws})
		b := doc["bundles"].([]map[string]any)[0]
		if b["next_action"] != "resume" || doc["next_action"] != "run" {
			t.Fatalf("expected bundle next_action=resume and top next_action=run, got %v / %v", b["next_action"], doc["next_action"])
		}
	})

	t.Run("batch-trial-pending", func(t *testing.T) {
		ws, extRes, extRep := setupBoundSmokeWS(t)
		buildProgressRunFixture(t, ws, extRes, extRep, "batch_trial_pending")
		doc := inspectWorkspaceOK(t, "batch-trial-pending", InspectOptions{Workspace: ws})
		b := doc["bundles"].([]map[string]any)[0]
		if b["blocked_reason"] != "batch_plan_not_finished" {
			t.Fatalf("expected batch_plan_not_finished, got %v", b["blocked_reason"])
		}
	})

	t.Run("external-results-and-matching-report", func(t *testing.T) {
		ws, extRes, extRep := setupBoundSmokeWS(t)
		buildProgressRunFixture(t, ws, extRes, extRep, "complete_external_and_report")
		before := inspectWorkspaceOK(t, "external-results-before-report", InspectOptions{
			Workspace: ws, Results: extRes,
		})
		if before["next_action"] != "report" || before["default_scope_complete"] != false {
			t.Fatalf("expected next_action=report before report, got %v / %v", before["next_action"], before["default_scope_complete"])
		}
		after := inspectWorkspaceOK(t, "external-results-with-report", InspectOptions{
			Workspace: ws, Results: extRes, Reports: extRep,
		})
		if after["next_action"] != "done" || after["default_scope_complete"] != true {
			t.Fatalf("expected done + complete with matching studio.json, got %v / %v", after["next_action"], after["default_scope_complete"])
		}
	})
}

func TestInspectWorkspaceCorruptedArtifactsAndCancellation(t *testing.T) {
	t.Run("broken-preparation-json", func(t *testing.T) {
		ws := filepath.Join(t.TempDir(), "ws")
		writeTextFile(t, filepath.Join(ws, "preparation.json"), "{not json")
		inspectWorkspaceFails(t, "broken-preparation-json", InspectOptions{Workspace: ws})
	})

	t.Run("invalid-preflight-json", func(t *testing.T) {
		ws := filepath.Join(t.TempDir(), "ws")
		initTestWorkspace(t, ws, "zh-smoke")
		writeJSONFile(t, filepath.Join(ws, "preflight", "device-1", "device-preflight.json"), map[string]any{
			"kind":     "wrong_kind.v1",
			"hardware": map[string]any{"platform": "Darwin"},
		})
		inspectWorkspaceFails(t, "invalid-preflight-json", InspectOptions{Workspace: ws})
	})

	t.Run("missing-candidate-target", func(t *testing.T) {
		ws := filepath.Join(t.TempDir(), "ws")
		initTestWorkspace(t, ws, "zh-smoke")
		writeJSONFile(t, filepath.Join(ws, "candidates", "zh-smoke-1", "preparation.json"), map[string]any{
			"kind":           "config_candidate.v1",
			"schema_version": 3,
			"bundle":         filepath.Join(ws, "bundles", "zh-smoke.json"),
			"candidate":      filepath.Join(ws, "candidates", "zh-smoke-1", "missing.toml"),
		})
		inspectWorkspaceFails(t, "missing-candidate-target", InspectOptions{Workspace: ws})
	})

	t.Run("corrupt-studio-report", func(t *testing.T) {
		ws := filepath.Join(t.TempDir(), "ws")
		initTestWorkspace(t, ws, "zh-smoke")
		writeTextFile(t, filepath.Join(ws, "reports", "summary-1", "studio.json"), "{broken")
		inspectWorkspaceFails(t, "corrupt-studio-report", InspectOptions{Workspace: ws})
	})

	t.Run("corrupt-batch-json", func(t *testing.T) {
		ws := filepath.Join(t.TempDir(), "ws")
		initTestWorkspace(t, ws, "zh-smoke")
		if err := os.MkdirAll(filepath.Join(ws, "results", "b1", "runs"), 0o755); err != nil {
			t.Fatal(err)
		}
		writeTextFile(t, filepath.Join(ws, "results", "b1", "batch.json"), "{broken")
		inspectWorkspaceFails(t, "corrupt-batch-json", InspectOptions{Workspace: ws})
	})

	t.Run("context-canceled", func(t *testing.T) {
		ws := filepath.Join(t.TempDir(), "ws")
		initTestWorkspace(t, ws, "zh-smoke")
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		_, err := InspectWorkspace(ctx, InspectOptions{Workspace: ws})
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled, got %v", err)
		}
	})
}
