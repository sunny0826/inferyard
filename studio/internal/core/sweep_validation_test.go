package core

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestSweepStartRejectsUnconfirmedRunningServices(t *testing.T) {
	env := newSweepStoreEnv(t, "", 1, 0)
	env.s.mu.Lock()
	env.s.services["svc-a"] = &engineEntry{state: EngineState{ServiceID: "svc-a", State: "running"}, done: make(chan struct{})}
	env.s.services["svc-b"] = &engineEntry{state: EngineState{ServiceID: "svc-b", State: "running"}, done: make(chan struct{})}
	t.Cleanup(func() {
		env.s.mu.Lock()
		delete(env.s.services, "svc-a")
		delete(env.s.services, "svc-b")
		env.s.mu.Unlock()
	})
	env.s.mu.Unlock()
	for _, confirmed := range [][]string{{"svc-a"}, {}, nil} {
		_, apiErr := env.s.StartSweep(context.Background(), SweepStartRequest{
			Base:                  StandaloneStartRequest{Model: "m", Engine: "e", ContextSize: 4096},
			Axes:                  []SweepAxis{{Field: RunParamFlashAttn, Values: []string{"on"}}},
			StopRunningServices:   true,
			ConfirmedStopServices: confirmed,
		})
		if apiErr == nil || apiErr.Code != "conflict" || apiErr.Details["reason"] != "sweep_services_running" {
			t.Fatalf("confirmed=%v: expected sweep_services_running conflict, got %v", confirmed, apiErr)
		}
		got, _ := apiErr.Details["services"].([]string)
		if !slices.Equal(got, []string{"svc-a", "svc-b"}) {
			t.Fatalf("confirmed=%v: expected [svc-a svc-b], got %v", confirmed, got)
		}
	}
	env.s.mu.Lock()
	stillA := env.s.services["svc-a"] != nil && env.s.services["svc-a"].state.State == "running"
	stillB := env.s.services["svc-b"] != nil && env.s.services["svc-b"].state.State == "running"
	env.s.mu.Unlock()
	if !stillA || !stillB || env.s.ActiveSweepID() != "" {
		t.Fatalf("services stopped or lock leaked: a=%v b=%v active=%q", stillA, stillB, env.s.ActiveSweepID())
	}
}

func TestSweepFlagAliasesAndLegacyLoad(t *testing.T) {
	items, apiErr := BuildSweepItems("vllm", StandaloneStartRequest{
		Model: "qwen", Engine: "vllm", ContextSize: 4096, ExtraArgs: []string{"--gpu_memory_utilization", "0.85"},
	}, []SweepAxis{{Field: RunParamGPUMemoryUtil, Values: []string{"0.75", "0.90"}}}, nil)
	if apiErr != nil || len(items) != 2 {
		t.Fatalf("vllm underscore plan: %v items=%+v", apiErr, items)
	}
	for i, want := range []string{"--gpu-memory-utilization 0.75", "--gpu-memory-utilization 0.90"} {
		if got := strings.Join(items[i].Request.ExtraArgs, " "); got != want {
			t.Fatalf("item %d extra args = %q, want %q", i, got, want)
		}
	}
	if _, err := BuildSweepItems("vllm", StandaloneStartRequest{
		Model: "qwen", Engine: "vllm", ContextSize: 4096, ExtraArgs: []string{"--max_model_len", "32768"},
	}, []SweepAxis{{Field: RunParamGPUMemoryUtil, Values: []string{"0.85"}}}, nil); err == nil {
		t.Fatal("--max_model_len was not rejected")
	}
	if _, err := BuildSweepItems("llama-cpp", StandaloneStartRequest{
		Model: "tiny.gguf", Engine: "llama.cpp", ContextSize: 4096, ExtraArgs: []string{"-C", "0xff"},
	}, []SweepAxis{{Field: RunParamThreads, Values: []string{"4"}}}, nil); err != nil {
		t.Fatalf("-C 0xff was rejected: %v", err)
	}
	if ValidSweepValue(RunParamGPUMemoryUtil, "0x1p-1") {
		t.Fatal("hex float 0x1p-1 accepted")
	}
	env := newSweepStoreEnv(t, "", 1, 0)
	rec := sweepRunnerRecord("legacy-m", 4096)
	rec.State = SweepStateCompleted
	rec.Base.ExtraArgs = []string{"-m", "/models/A.gguf"}
	rec.Items[0].Status = SweepItemDone
	rec.Items[0].Request.ExtraArgs = []string{"-m", "/models/A.gguf"}
	if err := env.s.saveSweep(&rec); err != nil {
		t.Fatalf("save legacy -m sweep: %v", err)
	}
	loaded, err := env.s.LoadSweep("legacy-m")
	if err != nil || loaded.ID != "legacy-m" {
		t.Fatalf("load legacy -m sweep failed: %+v err=%v", loaded, err)
	}
	// Legacy completed sweep.json containing --max_model_len still loads cleanly.
	rec2 := sweepRunnerRecord("legacy-mml", 4096)
	rec2.State = SweepStateCompleted
	rec2.Base.ExtraArgs = []string{"--max_model_len", "4096"}
	rec2.Items[0].Status = SweepItemDone
	rec2.Items[0].Request.ExtraArgs = []string{"--max_model_len", "4096"}
	if err := env.s.saveSweep(&rec2); err != nil {
		t.Fatalf("save legacy --max_model_len sweep: %v", err)
	}
	if loaded2, err := env.s.LoadSweep("legacy-mml"); err != nil || loaded2.ID != "legacy-mml" {
		t.Fatalf("load legacy --max_model_len sweep failed: %+v err=%v", loaded2, err)
	}
	// ContinueSweep rejects interrupted legacy batch with -m BEFORE stopping running services.
	legacyInt := sweepRunnerRecord("legacy-int", 4096)
	legacyInt.State = SweepStateInterrupted
	legacyInt.Items[0].Status = SweepItemPending
	legacyInt.Items[0].Request.ExtraArgs = []string{"-m", "/models/A.gguf"}
	if err := env.s.saveSweep(&legacyInt); err != nil {
		t.Fatalf("save legacy interrupted sweep: %v", err)
	}
	env.s.mu.Lock()
	env.s.services["keep-svc"] = &engineEntry{state: EngineState{ServiceID: "keep-svc", State: "running"}, done: make(chan struct{})}
	env.s.mu.Unlock()
	t.Cleanup(func() {
		env.s.mu.Lock()
		delete(env.s.services, "keep-svc")
		env.s.mu.Unlock()
	})
	if _, err := env.s.ContinueSweep(context.Background(), "legacy-int", true, "keep-svc"); err == nil || err.Code != "invalid_input" {
		t.Fatalf("ContinueSweep should fail before stopping services: %v", err)
	}
	env.s.mu.Lock()
	kept := env.s.services["keep-svc"] != nil && env.s.services["keep-svc"].state.State == "running"
	env.s.mu.Unlock()
	if !kept {
		t.Fatal("ContinueSweep stopped running service for an invalid pending legacy item")
	}

	// vLLM --device-memory-utilization alias and mixed underscore/hyphen order agree between MergeExtraFlags, ParseRunParams and drawer.
	devItems, err := BuildSweepItems("vllm", StandaloneStartRequest{
		Model: "qwen", Engine: "vllm", ContextSize: 4096, ExtraArgs: []string{"--device-memory-utilization", "0.85"},
	}, []SweepAxis{{Field: RunParamGPUMemoryUtil, Values: []string{"0.75", "0.90"}}}, nil)
	if err != nil || strings.Join(devItems[0].Request.ExtraArgs, " ") != "--gpu-memory-utilization 0.75" || strings.Join(devItems[1].Request.ExtraArgs, " ") != "--gpu-memory-utilization 0.90" {
		t.Fatalf("device-memory-utilization not replaced by grid: err=%v items=%+v", err, devItems)
	}
	mixed := []string{"--gpu_memory_utilization", "0.75", "--gpu-memory-utilization", "0.90"}
	merged := MergeExtraFlags("vllm", []string{"--gpu-memory-utilization", "0.20"}, mixed)
	if got := strings.Join(merged, " "); got != "--gpu-memory-utilization 0.90" {
		t.Fatalf("MergeExtraFlags mixed order = %q, want 0.90", got)
	}
	drawerParsed := ParseDrawerRunParams("vllm", StandaloneStartRequest{ExtraArgs: []string{"--gpu-memory-utilization", "0.75", "--gpu_memory_utilization", "0.85"}})
	drawerMerged := MergeExtraFlags("vllm", []string{"--gpu-memory-utilization", "0.20"}, drawerParsed.ComposeExtraArgs("vllm"))
	if got := strings.Join(drawerMerged, " "); got != "--gpu-memory-utilization 0.85" {
		t.Fatalf("drawer mixed round-trip = %q, want 0.85", got)
	}
	if !HasForbiddenRemoteExtraArgs([]string{"-C", "0xff"}) || HasForbiddenStandaloneExtraArgs([]string{"-C", "0xff"}) {
		t.Fatal("-C policy mismatch between local and remote")
	}
}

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
