package core

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"inferyard/studio/internal/inferyard"
)

func TestSweepContinuePreflightPresetSafetyAndLegacyQualityBackfill(t *testing.T) {
	// 1. ContinueSweep preflight failure (missing model) leaves running services untouched.
	env := newSweepStoreEnv(t, "", 1, 0)
	env.s.sweepTarget = &localSweepTarget{s: env.s}
	intRec := sweepRunnerRecord("preflight-miss", 4096)
	intRec.State = SweepStateInterrupted
	intRec.Items[0].Status = SweepItemPending
	if err := env.s.saveSweep(&intRec); err != nil {
		t.Fatalf("save interrupted sweep: %v", err)
	}
	env.s.mu.Lock()
	env.s.services["live-svc"] = &engineEntry{state: EngineState{ServiceID: "live-svc", State: "running"}, done: make(chan struct{})}
	env.s.mu.Unlock()
	t.Cleanup(func() {
		env.s.mu.Lock()
		delete(env.s.services, "live-svc")
		env.s.mu.Unlock()
	})
	if _, apiErr := env.s.ContinueSweep(context.Background(), "preflight-miss", true, "live-svc"); apiErr == nil {
		t.Fatal("ContinueSweep succeeded when model/engine was missing")
	}
	env.s.mu.Lock()
	stillRunning := env.s.services["live-svc"] != nil && env.s.services["live-svc"].state.State == "running"
	env.s.mu.Unlock()
	if !stillRunning {
		t.Fatal("ContinueSweep stopped live-svc despite preflight failure")
	}

	// 2. Corrupt service-presets.json fails closed without overwriting; duplicate returns preset_exists conflict.
	presetPath := filepath.Join(env.ws, "service-presets.json")
	corruptBody := "{corrupt-json"
	if err := os.WriteFile(presetPath, []byte(corruptBody), 0o600); err != nil {
		t.Fatal(err)
	}
	preset := ServicePreset{NodeID: LocalNodeID, PresetName: "best-1", Model: "m", Engine: "llama.cpp", ContextSize: 4096}
	if err := env.s.SaveNodeServicePresetChecked(LocalNodeID, preset, false); err == nil {
		t.Fatal("corrupt presets file was overwritten instead of failing")
	}
	if raw, err := os.ReadFile(presetPath); err != nil || string(raw) != corruptBody {
		t.Fatalf("corrupt presets file modified: err=%v body=%q", err, string(raw))
	}
	if err := os.Remove(presetPath); err != nil {
		t.Fatal(err)
	}
	if err := env.s.SaveNodeServicePresetChecked(LocalNodeID, preset, false); err != nil {
		t.Fatalf("initial SaveNodeServicePresetChecked failed: %v", err)
	}
	var dupErr *ApiError
	if err := env.s.SaveNodeServicePresetChecked(LocalNodeID, preset, false); !errors.As(err, &dupErr) || dupErr.Code != "conflict" || dupErr.Details["reason"] != "preset_exists" {
		t.Fatalf("duplicate without overwrite expected preset_exists conflict, got %v", err)
	}
	if err := env.s.SaveNodeServicePresetChecked(LocalNodeID, preset, true); err != nil {
		t.Fatalf("explicit overwrite failed: %v", err)
	}

	// 3. LoadSweep backfills QualityComplete from studio.json for legacy records missing quality_complete.
	repCompleteDir := filepath.Join(env.ws, "reports", "rep-complete")
	repPartialDir := filepath.Join(env.ws, "reports", "rep-partial")
	writeSweepQualityReport(t, repCompleteDir, "r1", true)
	writeSweepQualityReport(t, repPartialDir, "r2", false)
	p9, v10, r90 := int64(9), int64(10), 0.9
	p4, v6, r66 := int64(4), int64(6), 0.66
	legacy := sweepRunnerRecord("legacy-quality", 4096)
	legacy.State = SweepStateCompleted
	legacy.Items = []SweepItem{
		{
			SweepPlanItem: legacy.Items[0].SweepPlanItem,
			RunID:         "r1",
			ReportPath:    repCompleteDir,
			Metrics:       &ReportCompareMetrics{Passed: &p9, Valid: &v10, Rate: &r90},
		},
		{
			SweepPlanItem: SweepPlanItem{Index: 1, Values: map[RunParamField]string{RunParamFlashAttn: "off"}, Request: legacy.Items[0].Request, Status: SweepItemDone},
			RunID:         "r2",
			ReportPath:    repPartialDir,
			Metrics:       &ReportCompareMetrics{Passed: &p4, Valid: &v6, Rate: &r66},
		},
	}
	legacy.Items[0].Status = SweepItemDone
	if err := env.s.saveSweep(&legacy); err != nil {
		t.Fatal(err)
	}
	loaded, apiErr := env.s.LoadSweep("legacy-quality")
	if apiErr != nil {
		t.Fatalf("LoadSweep legacy-quality failed: %v", apiErr)
	}
	if loaded.Items[0].Metrics.QualityComplete == nil || !*loaded.Items[0].Metrics.QualityComplete || loaded.Items[0].Metrics.Rate == nil {
		t.Fatalf("complete legacy item not backfilled: %+v", loaded.Items[0].Metrics)
	}
	if loaded.Items[1].Metrics.QualityComplete == nil || *loaded.Items[1].Metrics.QualityComplete || loaded.Items[1].Metrics.Rate != nil {
		t.Fatalf("partial legacy item not downgraded: %+v", loaded.Items[1].Metrics)
	}
}

func TestSweepRound3Regressions(t *testing.T) {
	env := newSweepStoreEnv(t, "", 1, 0)
	env.s.sweepTarget = &localSweepTarget{s: env.s}

	// 1. Registered model/engine whose file was removed on disk fails PreflightItem before stopping services.
	modelFile := filepath.Join(env.ws, "models", "tiny.gguf")
	engineFile := filepath.Join(env.ws, "engines", "llama", "llama-server")
	mustWriteFile(t, modelFile, []byte("gguf"), 0o600)
	env.s.mu.Lock()
	env.s.assets.Parsed = &inferyard.AssetScan{
		Definition: inferyard.AssetScanDefinition,
		Models:     []inferyard.ScannedModel{{Path: modelFile, Format: "gguf", Available: true}},
		Engines:    []inferyard.ScannedEngine{{Path: engineFile, ModifiedNs: 1, Family: "llama-cpp", Version: "b9999"}},
	}
	env.s.services["live-svc"] = &engineEntry{state: EngineState{ServiceID: "live-svc", State: "running"}, done: make(chan struct{})}
	env.s.mu.Unlock()
	regNow := env.s.Registry()
	if len(regNow.Engines) != 1 || len(regNow.Models) != 1 {
		t.Fatalf("expected 1 engine and 1 model in registry, got engines=%+v models=%+v", regNow.Engines, regNow.Models)
	}
	engName, modelName := regNow.Engines[0].Name, regNow.Models[0].Name
	t.Cleanup(func() {
		env.s.mu.Lock()
		delete(env.s.services, "live-svc")
		env.s.mu.Unlock()
	})
	if err := os.Remove(modelFile); err != nil {
		t.Fatal(err)
	}
	intRec := sweepRunnerRecord("removed-model", 4096)
	intRec.State = SweepStateInterrupted
	intRec.Base = StandaloneStartRequest{Model: modelName, Engine: engName, ContextSize: 4096}
	intRec.Items[0].Request = intRec.Base
	intRec.Items[0].Status = SweepItemPending
	if err := env.s.saveSweep(&intRec); err != nil {
		t.Fatal(err)
	}
	if _, apiErr := env.s.ContinueSweep(context.Background(), "removed-model", true, "live-svc"); apiErr == nil {
		t.Fatal("ContinueSweep proceeded after registered model file was removed")
	}
	env.s.mu.Lock()
	kept := env.s.services["live-svc"] != nil && env.s.services["live-svc"].state.State == "running"
	env.s.mu.Unlock()
	if !kept {
		t.Fatal("ContinueSweep stopped live-svc after model file removal")
	}
	// Restore model and remove engine binary instead.
	mustWriteFile(t, modelFile, []byte("gguf"), 0o600)
	if err := os.Remove(engineFile); err != nil {
		t.Fatal(err)
	}
	if _, apiErr := env.s.ContinueSweep(context.Background(), "removed-model", true, "live-svc"); apiErr == nil {
		t.Fatal("ContinueSweep proceeded after registered engine binary was removed")
	}

	// 2. Malformed preset entry (missing engine) fails closed without overwriting; in-workspace symlink stays readable & writable.
	presetPath := filepath.Join(env.ws, "service-presets.json")
	malformed := `{"version":1,"presets":[{"preset_name":"broken","model":"m"}]}`
	if err := os.WriteFile(presetPath, []byte(malformed), 0o600); err != nil {
		t.Fatal(err)
	}
	validPreset := ServicePreset{NodeID: LocalNodeID, PresetName: "ok-1", Model: "m", Engine: "llama.cpp", ContextSize: 4096}
	if err := env.s.SaveNodeServicePresetChecked(LocalNodeID, validPreset, false); err == nil {
		t.Fatal("malformed preset entry was silently dropped and overwritten")
	}
	if raw, err := os.ReadFile(presetPath); err != nil || string(raw) != malformed {
		t.Fatalf("malformed presets file modified: err=%v body=%q", err, string(raw))
	}
	if err := os.Remove(presetPath); err != nil {
		t.Fatal(err)
	}
	realTarget := filepath.Join(env.ws, "presets-target.json")
	seed := `{"version":1,"presets":[{"preset_name":"seed","model":"m","engine":"llama.cpp","context_size":4096}]}`
	if err := os.WriteFile(realTarget, []byte(seed), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(realTarget, presetPath); err != nil {
		t.Skipf("symlink unsupported: %v", err)
	}
	listed := env.s.RecentNodeServices(LocalNodeID)
	if len(listed) != 1 || listed[0].PresetName != "seed" {
		t.Fatalf("in-workspace symlink presets unreadable: %+v", listed)
	}
	if err := env.s.SaveNodeServicePresetChecked(LocalNodeID, validPreset, false); err != nil {
		t.Fatalf("in-workspace symlink save failed: %v", err)
	}
	if after := env.s.RecentNodeServices(LocalNodeID); len(after) != 2 {
		t.Fatalf("expected 2 presets through symlink, got %d", len(after))
	}

	// 3. Mismatched RunID never borrows another run's QualityComplete; ListSweeps does not backfill reports.
	repBDir := filepath.Join(env.ws, "reports", "rep-b")
	writeSweepQualityReport(t, repBDir, "run-B", true)
	p4, v6 := int64(4), int64(6)
	mismatch := sweepRunnerRecord("legacy-mismatch", 4096)
	mismatch.State = SweepStateCompleted
	mismatch.Items[0].Status = SweepItemDone
	mismatch.Items[0].RunID = "run-A"
	mismatch.Items[0].ReportPath = repBDir
	mismatch.Items[0].Metrics = &ReportCompareMetrics{Passed: &p4, Valid: &v6}
	if err := env.s.saveSweep(&mismatch); err != nil {
		t.Fatal(err)
	}
	loadedMismatch, apiErr := env.s.LoadSweep("legacy-mismatch")
	if apiErr != nil {
		t.Fatalf("LoadSweep mismatch: %v", apiErr)
	}
	if loadedMismatch.Items[0].Metrics.QualityComplete != nil {
		t.Fatalf("run-A borrowed run-B QualityComplete: %+v", loadedMismatch.Items[0].Metrics)
	}
	// Exact-match legacy batch stays un-backfilled in ListSweeps and backfills only in LoadSweep.
	exact := sweepRunnerRecord("legacy-list", 4096)
	exact.State = SweepStateCompleted
	exact.Items[0].Status = SweepItemDone
	exact.Items[0].RunID = "run-B"
	exact.Items[0].ReportPath = repBDir
	exact.Items[0].Metrics = &ReportCompareMetrics{Passed: &p4, Valid: &v6}
	if err := env.s.saveSweep(&exact); err != nil {
		t.Fatal(err)
	}
	listRecs, listErr := env.s.ListSweeps()
	if listErr != nil {
		t.Fatalf("ListSweeps: %v", listErr)
	}
	foundExact := false
	for _, r := range listRecs {
		if r.ID == "legacy-list" {
			foundExact = true
			if r.Items[0].Metrics.QualityComplete != nil {
				t.Fatal("ListSweeps unexpectedly read reports to backfill QualityComplete")
			}
		}
	}
	if !foundExact {
		t.Fatal("legacy-list missing from ListSweeps")
	}
	loadedExact, errExact := env.s.LoadSweep("legacy-list")
	if errExact != nil || loadedExact.Items[0].Metrics.QualityComplete == nil || !*loadedExact.Items[0].Metrics.QualityComplete {
		t.Fatalf("LoadSweep did not backfill exact match: err=%v metrics=%+v", errExact, loadedExact.Items[0].Metrics)
	}

	// 4. Local installation.json with missing executable fails PreflightItem before stopping services.
	instDir := filepath.Join(env.ws, "engines", "local-llama")
	missingExe := filepath.Join(instDir, "llama-server")
	instFile := filepath.Join(instDir, "installation.json")
	instRaw, _ := json.Marshal(map[string]any{"family": "llama-cpp", "executable": missingExe})
	mustWriteFile(t, instFile, instRaw, 0o600)
	env.s.mu.Lock()
	env.s.settings.EngineInstallations = []string{instFile}
	env.s.mu.Unlock()
	regInst := env.s.Registry()
	var instEngName string
	for _, e := range regInst.Engines {
		if e.Kind == "local_installation" {
			instEngName = e.Name
			break
		}
	}
	if instEngName == "" {
		t.Fatalf("local_installation engine missing from registry: %+v", regInst.Engines)
	}
	instRec := sweepRunnerRecord("missing-inst-exe", 4096)
	instRec.State = SweepStateInterrupted
	instRec.Base = StandaloneStartRequest{Model: modelName, Engine: instEngName, ContextSize: 4096}
	instRec.Items[0].Request = instRec.Base
	instRec.Items[0].Status = SweepItemPending
	if err := env.s.saveSweep(&instRec); err != nil {
		t.Fatal(err)
	}
	if _, apiErr := env.s.ContinueSweep(context.Background(), "missing-inst-exe", true, "live-svc"); apiErr == nil {
		t.Fatal("ContinueSweep proceeded with missing installation.json executable")
	}

	// 5. Unknown key ("preset" instead of "presets") fails closed without overwriting.
	typoPath := filepath.Join(env.ws, "typo-presets.json")
	typoBody := `{"version":1,"preset":[{"preset_name":"keep","model":"m","engine":"llama.cpp","context_size":4096}]}`
	if err := os.WriteFile(typoPath, []byte(typoBody), 0o600); err != nil {
		t.Fatal(err)
	}
	_ = os.Remove(presetPath)
	if err := os.Symlink(typoPath, presetPath); err != nil {
		t.Skipf("symlink unsupported: %v", err)
	}
	if err := env.s.SaveNodeServicePresetChecked(LocalNodeID, validPreset, false); err == nil {
		t.Fatal("unknown-key presets file was overwritten")
	}
	if raw, err := os.ReadFile(typoPath); err != nil || string(raw) != typoBody {
		t.Fatalf("unknown-key presets file modified: err=%v body=%q", err, string(raw))
	}

	// 6. Cancelled ctx during preflight returns cancelled instead of sweep_services_running;
	// user cancel during stop wait persists cancelled + skipped items.
	cancelledCtx, cancelNow := context.WithCancel(context.Background())
	cancelNow()
	if _, apiErr := env.s.ContinueSweep(cancelledCtx, "removed-model", false); apiErr == nil || apiErr.Code != "cancelled" {
		t.Fatalf("expected cancelled on pre-cancelled ctx, got %v", apiErr)
	}
	waitEnv := newSweepStoreEnv(t, "", 1, 0)
	waitEnv.s.sweepTarget = &fakeSweepTarget{}
	waitRec := sweepRunnerRecord("cancel-stop-wait", 4096)
	waitRec.State = SweepStateInterrupted
	waitRec.Items[0].Status = SweepItemPending
	if err := waitEnv.s.saveSweep(&waitRec); err != nil {
		t.Fatal(err)
	}
	stopCh := make(chan struct{})
	doneCh := make(chan struct{})
	waitEnv.s.mu.Lock()
	waitEnv.s.services["slow-svc"] = &engineEntry{state: EngineState{ServiceID: "slow-svc", State: "running"}, stop: stopCh, done: doneCh}
	waitEnv.s.mu.Unlock()
	t.Cleanup(func() {
		close(doneCh)
		waitEnv.s.mu.Lock()
		delete(waitEnv.s.services, "slow-svc")
		waitEnv.s.mu.Unlock()
	})
	stopCtx, cancelStop := context.WithCancel(context.Background())
	go func() {
		<-stopCh
		_ = waitEnv.s.CancelSweep("cancel-stop-wait")
		cancelStop()
	}()
	if _, apiErr := waitEnv.s.ContinueSweep(stopCtx, "cancel-stop-wait", true, "slow-svc"); apiErr == nil || apiErr.Code != "cancelled" {
		t.Fatalf("expected cancelled during stop wait, got %v", apiErr)
	}
	afterCancel, errAfter := waitEnv.s.LoadSweep("cancel-stop-wait")
	if errAfter != nil || afterCancel.State != SweepStateCancelled || afterCancel.Items[0].Status != SweepItemSkipped {
		t.Fatalf("cancel during stop wait did not persist cancelled+skipped: err=%v rec=%+v", errAfter, afterCancel)
	}
}

func writeSweepQualityReport(t *testing.T, dir, runID string, complete bool) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile("../inferyard/testdata/studio-report.json")
	if err != nil {
		t.Fatal(err)
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var doc map[string]any
	if err := dec.Decode(&doc); err != nil {
		t.Fatal(err)
	}
	run := doc["runs"].([]any)[0].(map[string]any)
	run["source"].(map[string]any)["run_id"] = runID
	quality := run["dashboard"].(map[string]any)["quality"].(map[string]any)
	quality["complete"] = complete
	if complete {
		quality["reason"] = nil
	}
	data, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "studio.json"), data, 0o600); err != nil {
		t.Fatal(err)
	}
}
