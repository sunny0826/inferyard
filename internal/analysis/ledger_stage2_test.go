package analysis

import (
	"os"
	"path/filepath"
	"testing"

	"inferyard/internal/contracts/canonicaljson"
	"inferyard/internal/evidence"
)

func TestVerifyRunRejectsIncompleteLayoutManifest(t *testing.T) {
	dir := t.TempDir()
	inputsBytes, _ := canonicaljson.MarshalCompact(map[string]any{
		"schema_version":          3,
		"evidence_layout_version": 2,
		"run_id":                  "partial-1",
		"documents":               map[string]any{},
	})
	if err := os.WriteFile(filepath.Join(dir, "inputs.json"), inputsBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	manifestBytes, _ := canonicaljson.MarshalCompact(map[string]any{
		"schema_version":          3,
		"evidence_layout_version": 2,
		"run_id":                  "partial-1",
		"sealed":                  true,
		"files": map[string]any{
			"inputs.json": map[string]any{
				"sha256":  evidence.SHA256Bytes(inputsBytes),
				"bytes":   len(inputsBytes),
				"derived": false,
			},
		},
	})
	if err := os.WriteFile(filepath.Join(dir, "manifest.json"), manifestBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := VerifyRun(dir); !evidence.IsEvidenceCode(err, "incomplete_layout_manifest") {
		t.Fatalf("expected incomplete_layout_manifest, got %v", err)
	}
}

func TestReadTrialRejectsUnsealedWhenDisallowed(t *testing.T) {
	dir := t.TempDir()
	if _, err := ReadTrial(dir, ReadTrialOptions{AllowUnsealed: false}); !evidence.IsEvidenceCode(err, "manifest_missing_unsealed_run") {
		t.Fatalf("expected manifest_missing_unsealed_run, got %v", err)
	}
}

func TestValidateSamplesRejectsInvalidAndMismatch(t *testing.T) {
	run := map[string]any{
		"run_id":        "r1",
		"trial_id":      "t1",
		"experiment_id": "e1",
	}
	validSample := map[string]any{
		"schema_version":      3,
		"experiment_id":       "e1",
		"trial_id":            "t1",
		"run_id":              "r1",
		"seq":                 1,
		"clock_id":            "clk-1",
		"utc":                 "2026-01-01T00:00:00Z",
		"phase":               "formal",
		"request_id":          "req-1",
		"metric_name":         "system_mem_available",
		"value":               1024,
		"unit":                "bytes",
		"source":              "fixture",
		"read_started_ns":     100,
		"read_finished_ns":    110,
		"server_pid":          nil,
		"process_start_ticks": nil,
		"missing_reason":      nil,
	}
	if err := ValidateSamples([]map[string]any{validSample}, run, "clk-1", true); err != nil {
		t.Fatalf("expected valid sample to pass, got %v", err)
	}

	badClock := shallowCopyMap(validSample)
	badClock["clock_id"] = "clk-other"
	if err := ValidateSamples([]map[string]any{badClock}, run, "clk-1", true); !evidence.IsEvidenceCode(err, "sample_trial_identity_mismatch") {
		t.Fatalf("expected sample_trial_identity_mismatch, got %v", err)
	}

	badTime := shallowCopyMap(validSample)
	badTime["read_finished_ns"] = 50
	if err := ValidateSamples([]map[string]any{badTime}, run, "clk-1", true); !evidence.IsEvidenceCode(err, "invalid_sample") {
		t.Fatalf("expected invalid_sample for reversed timestamps, got %v", err)
	}
}

func TestResumeSelectionAndPlanProgress(t *testing.T) {
	td := &TrialData{
		Run: map[string]any{
			"run_id":      "run-1",
			"trial_id":    "trial-1",
			"plan_sha256": "abc",
			"relation":    "initial",
		},
		Requests: []map[string]any{
			{"case_id": "c1", "execution_state": "completed"},
			{"case_id": "c2", "execution_state": "failed"},
			{"case_id": "c3", "execution_state": "not_executed"},
		},
		Summary: map[string]any{
			"completeness": "incomplete",
			"counts":       map[string]any{"planned": 3, "executed": 2},
		},
	}
	sel, err := ResumeSelection(td)
	if err != nil || len(sel) != 1 || sel[0] != "c3" {
		t.Fatalf("ResumeSelection = (%v, %v), want ([c3], nil)", sel, err)
	}

	plan := map[string]any{
		"plan_sha256": "abc",
		"trials": []map[string]any{
			{"trial_id": "trial-1"},
			{"trial_id": "trial-2"},
		},
	}
	prog, err := PlanProgress(plan, []*TrialData{td})
	if err != nil {
		t.Fatalf("PlanProgress: %v", err)
	}
	if len(prog) != 2 || prog[0]["status"] != "incomplete" || prog[1]["status"] != "not_started" {
		t.Fatalf("unexpected PlanProgress: %#v", prog)
	}
}
