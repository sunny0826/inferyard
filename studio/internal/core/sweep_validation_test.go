package core

import (
	"context"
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

	// resetSweepItemRun preserves prior RunID/RunPath/TaskID so restarted attempts keep Sweep attribution in Run History.
	item := SweepItem{TaskID: "task-1", RunID: "run-1", RunPath: "/ws/results/run-1"}
	resetSweepItemRun(&item)
	if item.TaskID != "" || item.RunID != "" || item.RunPath != "" {
		t.Fatalf("active run fields not cleared: %+v", item)
	}
	if !slices.Equal(item.PriorTaskIDs, []string{"task-1"}) || !slices.Equal(item.PriorRunIDs, []string{"run-1"}) || !slices.Equal(item.PriorRunPaths, []string{"/ws/results/run-1"}) {
		t.Fatalf("prior run fields not preserved: %+v", item)
	}

	// ListSweepsStatus reports skipped unreadable/corrupt batch directories alongside readable batches.
	env2 := newSweepStoreEnv(t, "", 1, 0)
	good := sweepRunnerRecord("goodbatch1", 4096)
	good.State = SweepStateCompleted
	good.Items[0].Status = SweepItemDone
	if err := env2.s.saveSweep(&good); err != nil {
		t.Fatal(err)
	}
	mustWriteFile(t, env2.ws+"/sweeps/corruptbatch/sweep.json", []byte("{broken"), 0o600)
	recs, skipped, apiErr := env2.s.ListSweepsStatus()
	if apiErr != nil || len(recs) != 1 || recs[0].ID != "goodbatch1" || skipped != 1 {
		t.Fatalf("ListSweepsStatus = (%d recs, skipped=%d, err=%v), want (1, 1, nil)", len(recs), skipped, apiErr)
	}
}
