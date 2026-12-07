package core

import (
	"context"
	"errors"
	"inferyard/studio/internal/inferyard"
	"os"
	"path/filepath"
	"testing"
)

func writeSweepQualityReport(t *testing.T, dir, runID string, complete bool) {
	t.Helper()
	writeMutatedStudioReport(t, dir, func(_, run map[string]any) {
		run["source"].(map[string]any)["run_id"] = runID
		q := run["dashboard"].(map[string]any)["quality"].(map[string]any)
		q["complete"] = complete
		if complete {
			q["reason"] = nil
		}
	})
}

func assertServiceStillRunning(t *testing.T, s *Service, id, msg string) {
	t.Helper()
	s.mu.Lock()
	ok := s.services[id] != nil && s.services[id].state.State == "running"
	s.mu.Unlock()
	if !ok {
		t.Fatal(msg)
	}
}

func TestSweepContinuePreflightPresetSafetyAndLegacyQualityBackfill(t *testing.T) {
	env := newSweepStoreEnv(t, "", 1, 0)
	env.s.sweepTarget = &localSweepTarget{s: env.s}
	intRec := sweepRunnerRecord("preflight-miss", 4096)
	intRec.State, intRec.Items[0].Status = SweepStateInterrupted, SweepItemPending
	mustAPI(t, env.s.saveSweep(&intRec))
	addTestRunningService(t, env.s, "live-svc", nil)
	if _, err := env.s.ContinueSweep(context.Background(), "preflight-miss", true, "live-svc"); err == nil {
		t.Fatal("ContinueSweep succeeded when model/engine was missing")
	}
	assertServiceStillRunning(t, env.s, "live-svc", "ContinueSweep stopped live-svc despite preflight failure")

	presetPath := filepath.Join(env.ws, "service-presets.json")
	const corruptBody = "{corrupt-json"
	mustWriteFile(t, presetPath, []byte(corruptBody), 0o600)
	preset := ServicePreset{NodeID: LocalNodeID, PresetName: "best-1", Model: "m", Engine: "llama.cpp", ContextSize: 4096}
	if env.s.SaveNodeServicePresetChecked(LocalNodeID, preset, false) == nil {
		t.Fatal("corrupt presets file was overwritten instead of failing")
	}
	if raw, err := os.ReadFile(presetPath); err != nil || string(raw) != corruptBody {
		t.Fatalf("corrupt presets file modified: err=%v body=%q", err, string(raw))
	}
	must(t, os.Remove(presetPath))
	must(t, env.s.SaveNodeServicePresetChecked(LocalNodeID, preset, false))
	var dupErr *ApiError
	if err := env.s.SaveNodeServicePresetChecked(LocalNodeID, preset, false); !errors.As(err, &dupErr) || dupErr.Code != "conflict" || dupErr.Details["reason"] != "preset_exists" {
		t.Fatalf("duplicate without overwrite expected preset_exists conflict, got %v", err)
	}
	must(t, env.s.SaveNodeServicePresetChecked(LocalNodeID, preset, true))

	repCompleteDir, repPartialDir := filepath.Join(env.ws, "reports", "rep-complete"), filepath.Join(env.ws, "reports", "rep-partial")
	writeSweepQualityReport(t, repCompleteDir, "r1", true)
	writeSweepQualityReport(t, repPartialDir, "r2", false)
	legacy := sweepRunnerRecord("legacy-quality", 4096)
	legacy.State = SweepStateCompleted
	legacy.Items = []SweepItem{
		{SweepPlanItem: SweepPlanItem{Index: 0, Request: legacy.Items[0].Request, Status: SweepItemDone}, RunID: "r1", ReportPath: repCompleteDir, Metrics: &ReportCompareMetrics{Passed: ptr(int64(9)), Valid: ptr(int64(10)), Rate: ptr(0.9)}},
		{SweepPlanItem: SweepPlanItem{Index: 1, Values: map[RunParamField]string{RunParamFlashAttn: "off"}, Request: legacy.Items[0].Request, Status: SweepItemDone}, RunID: "r2", ReportPath: repPartialDir, Metrics: &ReportCompareMetrics{Passed: ptr(int64(4)), Valid: ptr(int64(6)), Rate: ptr(0.66)}},
	}
	mustAPI(t, env.s.saveSweep(&legacy))
	loaded, apiErr := env.s.LoadSweep("legacy-quality")
	mustAPI(t, apiErr)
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

	modelFile, engineFile := filepath.Join(env.ws, "models", "tiny.gguf"), filepath.Join(env.ws, "engines", "llama", "llama-server")
	mustWriteFile(t, modelFile, []byte("gguf"), 0o600)
	env.s.mu.Lock()
	env.s.assets.Parsed = &inferyard.AssetScan{
		Definition: inferyard.AssetScanDefinition,
		Models:     []inferyard.ScannedModel{{Path: modelFile, Format: "gguf", Available: true}},
		Engines:    []inferyard.ScannedEngine{{Path: engineFile, ModifiedNs: 1, Family: "llama-cpp", Version: "b9999"}},
	}
	env.s.mu.Unlock()
	addTestRunningService(t, env.s, "live-svc", nil)
	regNow := env.s.Registry()
	if len(regNow.Engines) != 1 || len(regNow.Models) != 1 {
		t.Fatalf("expected 1 engine and 1 model in registry, got %+v", regNow)
	}
	engName, modelName := regNow.Engines[0].Name, regNow.Models[0].Name

	must(t, os.Remove(modelFile))
	intRec := sweepRunnerRecord("removed-model", 4096)
	intRec.State, intRec.Base = SweepStateInterrupted, StandaloneStartRequest{Model: modelName, Engine: engName, ContextSize: 4096}
	intRec.Items[0].Request, intRec.Items[0].Status = intRec.Base, SweepItemPending
	mustAPI(t, env.s.saveSweep(&intRec))
	if _, err := env.s.ContinueSweep(context.Background(), "removed-model", true, "live-svc"); err == nil {
		t.Fatal("ContinueSweep proceeded after registered model file was removed")
	}
	assertServiceStillRunning(t, env.s, "live-svc", "ContinueSweep stopped live-svc after model file removal")
	mustWriteFile(t, modelFile, []byte("gguf"), 0o600)
	must(t, os.Remove(engineFile))
	if _, err := env.s.ContinueSweep(context.Background(), "removed-model", true, "live-svc"); err == nil {
		t.Fatal("ContinueSweep proceeded after registered engine binary was removed")
	}

	presetPath := filepath.Join(env.ws, "service-presets.json")
	const malformed = `{"version":1,"presets":[{"preset_name":"broken","model":"m"}]}`
	mustWriteFile(t, presetPath, []byte(malformed), 0o600)
	validPreset := ServicePreset{NodeID: LocalNodeID, PresetName: "ok-1", Model: "m", Engine: "llama.cpp", ContextSize: 4096}
	if env.s.SaveNodeServicePresetChecked(LocalNodeID, validPreset, false) == nil {
		t.Fatal("malformed preset entry was silently dropped and overwritten")
	}
	if raw, err := os.ReadFile(presetPath); err != nil || string(raw) != malformed {
		t.Fatalf("malformed presets file modified: err=%v body=%q", err, string(raw))
	}
	must(t, os.Remove(presetPath))
	realTarget := filepath.Join(env.ws, "presets-target.json")
	mustWriteFile(t, realTarget, []byte(`{"version":1,"presets":[{"preset_name":"seed","model":"m","engine":"llama.cpp","context_size":4096}]}`), 0o600)
	requireSymlink(t, realTarget, presetPath)
	if listed := env.s.RecentNodeServices(LocalNodeID); len(listed) != 1 || listed[0].PresetName != "seed" {
		t.Fatalf("in-workspace symlink presets unreadable: %+v", listed)
	}
	must(t, env.s.SaveNodeServicePresetChecked(LocalNodeID, validPreset, false))
	if after := env.s.RecentNodeServices(LocalNodeID); len(after) != 2 {
		t.Fatalf("expected 2 presets through symlink, got %d", len(after))
	}

	repBDir := filepath.Join(env.ws, "reports", "rep-b")
	writeSweepQualityReport(t, repBDir, "run-B", true)
	saveLegacy := func(id, runID string) {
		r := sweepRunnerRecord(id, 4096)
		r.State, r.Items[0].Status, r.Items[0].RunID, r.Items[0].ReportPath = SweepStateCompleted, SweepItemDone, runID, repBDir
		r.Items[0].Metrics = &ReportCompareMetrics{Passed: ptr(int64(4)), Valid: ptr(int64(6))}
		mustAPI(t, env.s.saveSweep(&r))
	}
	saveLegacy("legacy-mismatch", "run-A")
	if loaded, err := env.s.LoadSweep("legacy-mismatch"); err != nil || loaded.Items[0].Metrics.QualityComplete != nil {
		t.Fatalf("run-A borrowed run-B QualityComplete: err=%v metrics=%+v", err, loaded.Items[0].Metrics)
	}
	saveLegacy("legacy-list", "run-B")
	listRecs, _, apiErr := env.s.ListSweepsStatus()
	mustAPI(t, apiErr)
	foundExact := false
	for _, r := range listRecs {
		if r.ID == "legacy-list" {
			foundExact = true
			if r.Items[0].Metrics.QualityComplete != nil {
				t.Fatal("ListSweepsStatus unexpectedly read reports to backfill QualityComplete")
			}
		}
	}
	if !foundExact {
		t.Fatal("legacy-list missing from ListSweepsStatus")
	}
	if loaded, err := env.s.LoadSweep("legacy-list"); err != nil || loaded.Items[0].Metrics.QualityComplete == nil || !*loaded.Items[0].Metrics.QualityComplete {
		t.Fatalf("LoadSweep did not backfill exact match: err=%v metrics=%+v", err, loaded.Items[0].Metrics)
	}

	instDir := filepath.Join(env.ws, "engines", "local-llama")
	instFile := filepath.Join(instDir, "installation.json")
	mustWriteJSON(t, instFile, map[string]any{"family": "llama-cpp", "executable": filepath.Join(instDir, "llama-server")}, 0o600)
	configureTestService(env.s, "", "", instFile)
	var instEngName string
	for _, e := range env.s.Registry().Engines {
		if e.Kind == "local_installation" {
			instEngName = e.Name
			break
		}
	}
	if instEngName == "" {
		t.Fatalf("local_installation engine missing from registry")
	}
	instRec := sweepRunnerRecord("missing-inst-exe", 4096)
	instRec.State, instRec.Base = SweepStateInterrupted, StandaloneStartRequest{Model: modelName, Engine: instEngName, ContextSize: 4096}
	instRec.Items[0].Request, instRec.Items[0].Status = instRec.Base, SweepItemPending
	mustAPI(t, env.s.saveSweep(&instRec))
	if _, err := env.s.ContinueSweep(context.Background(), "missing-inst-exe", true, "live-svc"); err == nil {
		t.Fatal("ContinueSweep proceeded with missing installation.json executable")
	}

	typoPath := filepath.Join(env.ws, "typo-presets.json")
	const typoBody = `{"version":1,"preset":[{"preset_name":"keep","model":"m","engine":"llama.cpp","context_size":4096}]}`
	mustWriteFile(t, typoPath, []byte(typoBody), 0o600)
	_ = os.Remove(presetPath)
	requireSymlink(t, typoPath, presetPath)
	if env.s.SaveNodeServicePresetChecked(LocalNodeID, validPreset, false) == nil {
		t.Fatal("unknown-key presets file was overwritten")
	}
	if raw, err := os.ReadFile(typoPath); err != nil || string(raw) != typoBody {
		t.Fatalf("unknown-key presets file modified: err=%v body=%q", err, string(raw))
	}

	cancelledCtx, cancelNow := context.WithCancel(context.Background())
	cancelNow()
	if _, err := env.s.ContinueSweep(cancelledCtx, "removed-model", false); err == nil || err.Code != "cancelled" {
		t.Fatalf("expected cancelled on pre-cancelled ctx, got %v", err)
	}
	waitEnv := newSweepStoreEnv(t, "", 1, 0)
	waitEnv.s.sweepTarget = &fakeSweepTarget{}
	waitRec := sweepRunnerRecord("cancel-stop-wait", 4096)
	waitRec.State, waitRec.Items[0].Status = SweepStateInterrupted, SweepItemPending
	mustAPI(t, waitEnv.s.saveSweep(&waitRec))
	stopCh, doneCh := make(chan struct{}), make(chan struct{})
	addTestRunningService(t, waitEnv.s, "slow-svc", &engineEntry{state: EngineState{ServiceID: "slow-svc", State: "running"}, stop: stopCh, done: doneCh})
	t.Cleanup(func() { close(doneCh) })
	stopCtx, cancelStop := context.WithCancel(context.Background())
	go func() {
		<-stopCh
		_ = waitEnv.s.CancelSweep("cancel-stop-wait")
		cancelStop()
	}()
	if _, err := waitEnv.s.ContinueSweep(stopCtx, "cancel-stop-wait", true, "slow-svc"); err == nil || err.Code != "cancelled" {
		t.Fatalf("expected cancelled during stop wait, got %v", err)
	}
	if after, err := waitEnv.s.LoadSweep("cancel-stop-wait"); err != nil || after.State != SweepStateCancelled || after.Items[0].Status != SweepItemSkipped {
		t.Fatalf("cancel during stop wait did not persist cancelled+skipped: err=%v rec=%+v", err, after)
	}
}
