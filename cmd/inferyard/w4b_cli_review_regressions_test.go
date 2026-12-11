package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"inferyard/internal/config"
	"inferyard/internal/contracts/canonicaljson"
	"inferyard/internal/evidence"
)

func TestW4bReviewTotalObserverControlV2PublicCLI(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("live total_observer_control.v2 requires Linux/macOS")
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
	tomlPath, _ := w4aWriteLivePrismConfig(t, tmp, "v2.toml", modelPath, tmplPath, bundlePath, filepath.Join(tmp, "runs"), srv)
	loadedCfg, err := config.LoadConfig(tomlPath)
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	cfgBytes, err := canonicaljson.MarshalCompact(loadedCfg)
	if err != nil {
		t.Fatal(err)
	}
	cfgPath := filepath.Join(tmp, "v2.json")
	if err := os.WriteFile(cfgPath, cfgBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	cfgSHA := evidence.SHA256Bytes(cfgBytes)
	bundleRaw, err := os.ReadFile(bundlePath)
	if err != nil {
		t.Fatal(err)
	}

	// 1. Freeze the underlying trial plan via public CLI.
	expDoc := map[string]any{
		"schema_version": int64(3), "experiment_id": "w4b-v2-exp", "name": "W4b v2 control test",
		"definition_versions": map[string]any{"comparison": "phase2.v1", "measurement": "phase2.v1", "scoring": "phase2.v3"},
		"execution":           map[string]any{"concurrency": int64(1), "order": "fixed", "seed": nil, "automatic_retries": int64(0), "service_transition": "operator_verified"},
		"comparison":          map[string]any{"mode": "model", "factor": nil},
		"budget":              map[string]any{"max_requests": int64(2), "max_wall_seconds": int64(120), "min_disk_bytes": int64(1 << 20), "min_available_memory_bytes": int64(1 << 20)},
		"workloads": []any{map[string]any{
			"workload_id": "wl-v2", "purpose": "quality",
			"config": map[string]any{"path": filepath.Base(cfgPath), "sha256": cfgSHA},
			"bundle": map[string]any{"path": filepath.Base(bundlePath), "sha256": evidence.SHA256Bytes(bundleRaw)},
			"protocol": map[string]any{"kind": "fixed", "case_ids": []any{"math-01", "math-02"}},
			"repeats": int64(1), "timeout_seconds": int64(30), "overhead_budget_seconds": int64(60),
			"input_target_tokens": nil, "output_budget_tokens": int64(64),
		}},
	}
	expRaw, _ := canonicaljson.MarshalCompact(expDoc)
	expPath := filepath.Join(tmp, "v2-exp.json")
	if err := os.WriteFile(expPath, expRaw, 0o600); err != nil {
		t.Fatal(err)
	}
	trialPlanDir := filepath.Join(tmp, "v2-trial-plan")
	pCode, pOut, pErr := runCLI(t, root, env, goBin, "plan", "--experiment", expPath, "--out", trialPlanDir)
	if pCode != 0 {
		t.Fatalf("plan failed: code=%d stderr=%s stdout=%s", pCode, pErr, pOut)
	}
	var planEnv struct {
		Details struct {
			PlanSHA256 string `json:"plan_sha256"`
			Trials     []struct {
				TrialID string `json:"trial_id"`
			} `json:"trials"`
		} `json:"details"`
	}
	if err := json.Unmarshal(pOut, &planEnv); err != nil || len(planEnv.Details.Trials) == 0 {
		t.Fatalf("invalid plan output: %s", pOut)
	}

	// 2. Freeze total_observer_control.v2 spec via public CLI.
	specDoc := map[string]any{
		"schema_version":    int64(evidence.SchemaVersion),
		"definition":        "total_observer_control.v2",
		"case_ids":          []string{"math-01", "math-02"},
		"tolerance_ratio":   0.99,
		"max_wall_seconds":  90.0,
		"max_guard_gap_ns":  int64(5_000_000_000),
		"trial_plan_path":   filepath.Join(trialPlanDir, "plan.json"),
		"trial_plan_sha256": planEnv.Details.PlanSHA256,
		"trial_id":          planEnv.Details.Trials[0].TrialID,
	}
	specRaw, _ := canonicaljson.MarshalCompact(specDoc)
	specPath := filepath.Join(tmp, "v2-spec.json")
	if err := os.WriteFile(specPath, specRaw, 0o600); err != nil {
		t.Fatal(err)
	}
	extPlanDir := filepath.Join(tmp, "v2-ext-plan")
	fCode, fOut, fErr := runCLI(t, root, env, goBin, "extension", "freeze", "--spec", specPath, "--config", cfgPath, "--out", extPlanDir)
	if fCode != 0 {
		t.Fatalf("extension freeze(v2) failed: code=%d stderr=%s stdout=%s", fCode, fErr, fOut)
	}

	// 3. Execute total_observer_control.v2 via public CLI (real StaticPreflight & default EnvironmentSnapshot).
	// On loaded hosts (e.g. parallel `go test ./...`), the independent guard's live host CPU limit (20%)
	// or macOS XNU host_statistics coalescing (zero_host_interval) can legitimately stop a run after
	// preflight & the first off-arm succeed. Retry up to 3 times; never excuse system_memory_unavailable
	// or any non-host-CPU failure.
	var rCode int
	var rOut, rErr []byte
	var lastRunRoot string
	for attempt := 0; attempt < 3; attempt++ {
		lastRunRoot = filepath.Join(tmp, "v2-ext-run-"+string(rune('0'+attempt)))
		rCode, rOut, rErr = runCLI(t, root, env, goBin,
			"extension", "run", "--plan", filepath.Join(extPlanDir, "plan.json"), "--config", cfgPath, "--out", lastRunRoot)
		if rCode == 0 {
			break
		}
		transientHostCPU := false
		offArmCompleted := false
		_ = filepath.WalkDir(lastRunRoot, func(p string, d os.DirEntry, e error) error {
			if e != nil || d.IsDir() {
				return nil
			}
			if d.Name() == "guardian.jsonl" {
				b, _ := os.ReadFile(p)
				if bytes.Contains(b, []byte("zero_host_interval")) || bytes.Contains(b, []byte("external_cpu_safety_threshold_reached")) {
					transientHostCPU = true
				}
			}
			if d.Name() == "events.jsonl" {
				b, _ := os.ReadFile(p)
				if bytes.Contains(b, []byte(`"mode":"off"`)) && bytes.Contains(b, []byte(`"finalized":true`)) && bytes.Contains(b, []byte(`"baseline-1.json"`)) {
					offArmCompleted = true
				}
			}
			return nil
		})
		if bytes.Contains(rOut, []byte("system_memory_unavailable")) || !transientHostCPU {
			t.Fatalf("extension run(v2) failed: code=%d stderr=%s stdout=%s", rCode, rErr, rOut)
		}
		if attempt == 2 {
			if !offArmCompleted {
				t.Fatalf("extension run(v2) tripped host CPU before completing first off-arm: code=%d stdout=%s", rCode, rOut)
			}
			return
		}
	}
	var runEnv struct {
		Command      string   `json:"command"`
		Status       string   `json:"status"`
		Completeness string   `json:"completeness"`
		EvidenceDir  *string  `json:"evidence_dir"`
		Limitations  []string `json:"limitations"`
	}
	if err := json.Unmarshal(rOut, &runEnv); err != nil {
		t.Fatalf("invalid extension run(v2) JSON: %v\n%s", err, rOut)
	}
	if runEnv.Status != "executed" || runEnv.Completeness != "complete" || runEnv.EvidenceDir == nil {
		t.Fatalf("unexpected extension run(v2) envelope: %s", rOut)
	}
	assertW4aVerifyBoth(t, root, goBin, env, *runEnv.EvidenceDir, "verified")
}

func TestW4bReviewCatalogImportEvidenceAndPlanMatrixRejectTrailingJSON(t *testing.T) {
	root := repoRoot(t)
	goBin := buildGoCLI(t, root)
	tmp := canonicalTempDir(t)
	env := w2bEnvWithOverrides(map[string]string{"INFERYARD_NO_DAEMON": "1"})

	baseCatRaw, err := os.ReadFile(filepath.Join(root, "models", "catalog.json"))
	if err != nil {
		t.Fatal(err)
	}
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

	reportDoc := map[string]any{
		"run_id": "w4b-concat-01",
		"node":   "Mac Studio",
		"suite":  "zh-core",
		"trials": []any{map[string]any{
			"model": knownAID, "engine_family": "llama-cpp", "backend": "metal",
			"status": "done", "passed": 96, "total": 120, "decode_tps": 88.5,
			"peak_rss_bytes": int64(4) << 30, "below_speed_floor": false,
		}},
	}
	oneReport, _ := json.Marshal(reportDoc)
	concatPath := filepath.Join(tmp, "concat-reports.json")
	if err := os.WriteFile(concatPath, append(append(oneReport, '\n'), oneReport...), 0o600); err != nil {
		t.Fatal(err)
	}

	// Clean models dir: neither Go nor Python may create an artifact evidence file.
	goClean := filepath.Join(tmp, "models-go-clean")
	pyClean := filepath.Join(tmp, "models-py-clean")
	for _, d := range []string{goClean, pyClean} {
		_ = os.MkdirAll(d, 0o755)
		_ = os.WriteFile(filepath.Join(d, "catalog.json"), baseCatRaw, 0o600)
	}
	gCode, gOut, _ := runCLI(t, root, env, goBin, "catalog", "import-evidence", "--report", concatPath, "--models-dir", goClean)
	pCode, pOut, _ := runW2bPythonCLI(t, root, env, "catalog", "import-evidence", "--report", concatPath, "--models-dir", pyClean)
	if gCode != 4 || pCode != 4 {
		t.Fatalf("concatenated report exit codes: go=%d (%s) py=%d (%s), want both 4", gCode, gOut, pCode, pOut)
	}
	evFile := filepath.Join(goClean, "evidence", knownAID+".json")
	if _, err := os.Stat(evFile); !os.IsNotExist(err) {
		t.Fatalf("expected no evidence file created on concatenated report, stat err=%v", err)
	}

	// Pre-populated models dir: existing evidence file must remain byte-identical.
	goExisting := filepath.Join(tmp, "models-go-existing")
	_ = os.MkdirAll(filepath.Join(goExisting, "evidence"), 0o755)
	_ = os.WriteFile(filepath.Join(goExisting, "catalog.json"), baseCatRaw, 0o600)
	sentinel := []byte("{\"artifact_id\":\"sentinel\",\"preserved\":true}\n")
	existingEv := filepath.Join(goExisting, "evidence", knownAID+".json")
	if err := os.WriteFile(existingEv, sentinel, 0o600); err != nil {
		t.Fatal(err)
	}
	g2Code, g2Out, _ := runCLI(t, root, env, goBin, "catalog", "import-evidence", "--report", concatPath, "--models-dir", goExisting)
	if g2Code != 4 {
		t.Fatalf("concatenated report with existing evidence: code=%d (%s), want 4", g2Code, g2Out)
	}
	gotSentinel, err := os.ReadFile(existingEv)
	if err != nil || !bytes.Equal(gotSentinel, sentinel) {
		t.Fatalf("existing evidence file modified: err=%v got=%q", err, gotSentinel)
	}

	// plan-matrix --hardware-json with trailing JSON object must also be rejected identically.
	hwConcat := filepath.Join(tmp, "hw-concat.json")
	hwOne := []byte(`{"os":"darwin","arch":"arm64","accelerator":"metal","ram_total_bytes":34359738368}`)
	if err := os.WriteFile(hwConcat, append(append(hwOne, '\n'), hwOne...), 0o600); err != nil {
		t.Fatal(err)
	}
	gHWCode, gHWOut, _ := runCLI(t, root, env, goBin, "catalog", "plan-matrix", "--hardware-json", hwConcat, "--models-dir", goClean)
	pHWCode, pHWOut, _ := runW2bPythonCLI(t, root, env, "catalog", "plan-matrix", "--hardware-json", hwConcat, "--models-dir", pyClean)
	if gHWCode != 4 || pHWCode != 4 {
		t.Fatalf("concatenated hardware-json exit codes: go=%d (%s) py=%d (%s), want both 4", gHWCode, gHWOut, pHWCode, pHWOut)
	}
	// Non-object valid JSON (e.g. array) must still return exit 2 on both Go and Python.
	hwArr := filepath.Join(tmp, "hw-array.json")
	if err := os.WriteFile(hwArr, []byte(`[]`), 0o600); err != nil {
		t.Fatal(err)
	}
	gArrCode, gArrOut, _ := runCLI(t, root, env, goBin, "catalog", "plan-matrix", "--hardware-json", hwArr, "--models-dir", goClean)
	pArrCode, pArrOut, _ := runW2bPythonCLI(t, root, env, "catalog", "plan-matrix", "--hardware-json", hwArr, "--models-dir", pyClean)
	if gArrCode != 2 || pArrCode != 2 {
		t.Fatalf("non-object hardware-json exit codes: go=%d (%s) py=%d (%s), want both 2", gArrCode, gArrOut, pArrCode, pArrOut)
	}
}
