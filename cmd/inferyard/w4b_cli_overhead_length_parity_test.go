package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"inferyard/internal/contracts/canonicaljson"
	"inferyard/internal/evidence"
)

func TestW4bOverheadAndPrepareLengthLiveCLI(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("live overhead and prepare-length not supported on Windows")
	}
	root := repoRoot(t)
	goBin := buildGoCLI(t, root)
	tmp := canonicalTempDir(t)
	env := w2bEnvWithOverrides(map[string]string{
		"INFERYARD_NO_DAEMON":     "1",
		"INFERYARD_HOST_LOCK_DIR": filepath.Join(tmp, "locks"),
	})

	modelPath, tmplPath, bundlePath, _ := w4aWriteLiveAssets(t, tmp)
	srv := w4bStartPrismServer(t, tmp, modelPath, evidence.PrismBuild, 1, false)
	cfgPath, cfgSHA := w4aWriteLivePrismConfig(t, tmp, "live.toml", modelPath, tmplPath, bundlePath, filepath.Join(tmp, "runs"), srv)
	bundleRaw, _ := os.ReadFile(bundlePath)

	// 1. Freeze a 1-workload plan and run `overhead` via built Go CLI binary -> cross-verify with Go & Python `verify`.
	expDoc := map[string]any{
		"schema_version": int64(3), "experiment_id": "w4b-oh-exp", "name": "W4b overhead test",
		"definition_versions": map[string]any{"comparison": "phase2.v1", "measurement": "phase2.v1", "scoring": "phase2.v3"},
		"execution":           map[string]any{"concurrency": int64(1), "order": "fixed", "seed": nil, "automatic_retries": int64(0), "service_transition": "operator_verified"},
		"comparison":          map[string]any{"mode": "model", "factor": nil},
		"budget":              map[string]any{"max_requests": int64(2), "max_wall_seconds": int64(120), "min_disk_bytes": int64(1 << 30), "min_available_memory_bytes": int64(1 << 30)},
		"workloads": []any{map[string]any{
			"workload_id": "wl-oh", "purpose": "quality",
			"config": map[string]any{"path": filepath.Base(cfgPath), "sha256": cfgSHA},
			"bundle": map[string]any{"path": filepath.Base(bundlePath), "sha256": evidence.SHA256Bytes(bundleRaw)},
			"protocol": map[string]any{"kind": "fixed", "case_ids": []any{"math-01", "math-02"}},
			"repeats": int64(1), "timeout_seconds": int64(30), "overhead_budget_seconds": int64(60),
			"input_target_tokens": nil, "output_budget_tokens": int64(64),
		}},
	}
	expRaw, _ := canonicaljson.MarshalCompact(expDoc)
	expPath := filepath.Join(tmp, "exp.json")
	_ = os.WriteFile(expPath, expRaw, 0o600)
	planDir := filepath.Join(tmp, "oh-plan")
	pCode, pOut, pErr := runCLI(t, root, env, goBin, "plan", "--experiment", expPath, "--out", planDir)
	if pCode != 0 {
		t.Fatalf("plan failed: code=%d stderr=%s stdout=%s", pCode, pErr, pOut)
	}
	var planEnv struct {
		Details struct {
			Trials []struct {
				TrialID string `json:"trial_id"`
			} `json:"trials"`
		} `json:"details"`
	}
	if err := json.Unmarshal(pOut, &planEnv); err != nil || len(planEnv.Details.Trials) == 0 {
		t.Fatalf("no trials in frozen plan: %s", pOut)
	}
	trialID := planEnv.Details.Trials[0].TrialID
	ohOutDir := filepath.Join(tmp, "oh-out")
	ohCode, ohOut, ohErr := runCLI(t, root, env, goBin,
		"overhead", "--plan", planDir, "--trial", trialID,
		"--tolerance-ratio", "0.25", "--max-wall-seconds", "120",
		"--output-root", ohOutDir, "--boundary-observer")
	if ohCode != 0 && ohCode != 3 {
		t.Fatalf("overhead failed unexpectedly: code=%d stderr=%s stdout=%s", ohCode, ohErr, ohOut)
	}
	for _, f := range []string{"protocol.json", "trials.json", "result.json"} {
		if _, err := os.Stat(filepath.Join(ohOutDir, f)); err != nil {
			t.Fatalf("overhead missing %s: %v", f, err)
		}
	}
	// Cross-verify overhead directory with BOTH Go & Python `verify`.
	goVCode, goVOut, goVErr := runCLI(t, root, env, goBin, "verify", "--path", ohOutDir)
	pyVCode, pyVOut, pyVErr := runW2bPythonCLI(t, root, env, "verify", "--path", ohOutDir)
	if goVCode != pyVCode || (goVCode != 0 && goVCode != 3) {
		t.Fatalf("overhead verify parity mismatch: go=%d (%s) py=%d (%s)", goVCode, goVErr, pyVCode, pyVErr)
	}
	if canonicalizeJSON(t, "go oh verify", goVOut) != canonicalizeJSON(t, "py oh verify", pyVOut) {
		t.Fatalf("overhead verify JSON mismatch:\nGO: %s\nPY: %s", goVOut, pyVOut)
	}

	// 2. `prepare-length` via built Go CLI binary -> matched status + all sealed artifacts.
	lenSpec := map[string]any{
		"prefix": "START:", "suffix": ":END", "padding_unit": "pad ",
		"target_tokens": int64(100), "tolerance_tokens": int64(2),
		"max_repetitions": int64(200), "max_probes": int64(32),
		"max_characters": int64(4096), "max_wall_seconds": int64(30),
	}
	lenSpecRaw, _ := canonicaljson.MarshalCompact(lenSpec)
	lenSpecPath := filepath.Join(tmp, "length-spec.json")
	_ = os.WriteFile(lenSpecPath, lenSpecRaw, 0o600)
	lenOutDir := filepath.Join(tmp, "length-out")
	plCode, plOut, plErr := runCLI(t, root, env, goBin,
		"prepare-length", "--config", cfgPath, "--spec", lenSpecPath, "--out", lenOutDir)
	if plCode != 0 {
		t.Fatalf("prepare-length failed: code=%d stderr=%s stdout=%s", plCode, plErr, plOut)
	}
	var plEnv struct {
		Command      string  `json:"command"`
		Status       string  `json:"status"`
		Completeness string  `json:"completeness"`
		EvidenceDir  *string `json:"evidence_dir"`
	}
	if err := json.Unmarshal(plOut, &plEnv); err != nil {
		t.Fatalf("invalid prepare-length JSON: %v\n%s", err, plOut)
	}
	if plEnv.Command != "prepare-length" || plEnv.Status != "matched" || plEnv.Completeness != "complete" || plEnv.EvidenceDir == nil {
		t.Fatalf("unexpected prepare-length envelope: %s", plOut)
	}
	for _, f := range []string{"spec.json", "config.frozen.json", "probes.json", "prompt.txt", "result.json", "preparation-manifest.json"} {
		if _, err := os.Stat(filepath.Join(*plEnv.EvidenceDir, f)); err != nil {
			t.Fatalf("prepare-length missing %s: %v", f, err)
		}
	}
}
