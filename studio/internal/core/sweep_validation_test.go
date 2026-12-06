package core

import (
	"context"
	"slices"
	"strings"
	"testing"
)

func TestSweepStartRejectsUnconfirmedRunningServices(t *testing.T) {
	env := newSweepStoreEnv(t, "", 1, 0)
	addTestRunningService(t, env.s, "svc-a", nil)
	addTestRunningService(t, env.s, "svc-b", nil)
	for _, confirmed := range [][]string{{"svc-a"}, {}, nil} {
		_, err := env.s.StartSweep(context.Background(), SweepStartRequest{
			Base:                StandaloneStartRequest{Model: "m", Engine: "e", ContextSize: 4096},
			Axes:                []SweepAxis{{Field: RunParamFlashAttn, Values: []string{"on"}}},
			StopRunningServices: true, ConfirmedStopServices: confirmed,
		})
		if err == nil || err.Code != "conflict" || err.Details["reason"] != "sweep_services_running" || !slices.Equal(err.Details["services"].([]string), []string{"svc-a", "svc-b"}) {
			t.Fatalf("confirmed=%v: expected sweep_services_running [svc-a svc-b], got %v", confirmed, err)
		}
	}
	assertServiceStillRunning(t, env.s, "svc-a", "svc-a stopped")
	assertServiceStillRunning(t, env.s, "svc-b", "svc-b stopped")
	if env.s.ActiveSweepID() != "" {
		t.Fatalf("lock leaked: active=%q", env.s.ActiveSweepID())
	}
}

func TestSweepFlagAliasesAndLegacyLoad(t *testing.T) {
	for _, flag := range []string{"--gpu_memory_utilization", "--device-memory-utilization"} {
		items, apiErr := BuildSweepItems("vllm", StandaloneStartRequest{Model: "qwen", Engine: "vllm", ContextSize: 4096, ExtraArgs: []string{flag, "0.85"}},
			[]SweepAxis{{Field: RunParamGPUMemoryUtil, Values: []string{"0.75", "0.90"}}}, nil)
		if apiErr != nil || len(items) != 2 || strings.Join(items[0].Request.ExtraArgs, " ") != "--gpu-memory-utilization 0.75" || strings.Join(items[1].Request.ExtraArgs, " ") != "--gpu-memory-utilization 0.90" {
			t.Fatalf("vllm alias %s: err=%v items=%+v", flag, apiErr, items)
		}
	}
	if _, err := BuildSweepItems("vllm", StandaloneStartRequest{Model: "qwen", Engine: "vllm", ContextSize: 4096, ExtraArgs: []string{"--max_model_len", "32768"}},
		[]SweepAxis{{Field: RunParamGPUMemoryUtil, Values: []string{"0.85"}}}, nil); err == nil {
		t.Fatal("--max_model_len was not rejected")
	}
	if _, err := BuildSweepItems("llama-cpp", StandaloneStartRequest{Model: "tiny.gguf", Engine: "llama.cpp", ContextSize: 4096, ExtraArgs: []string{"-C", "0xff"}},
		[]SweepAxis{{Field: RunParamThreads, Values: []string{"4"}}}, nil); err != nil {
		t.Fatalf("-C 0xff was rejected: %v", err)
	}
	if ValidSweepValue(RunParamGPUMemoryUtil, "0x1p-1") {
		t.Fatal("hex float 0x1p-1 accepted")
	}

	env := newSweepStoreEnv(t, "", 1, 0)
	for _, tc := range []struct {
		id   string
		args []string
	}{
		{"legacy-m", []string{"-m", "/models/A.gguf"}},
		{"legacy-mml", []string{"--max_model_len", "4096"}},
	} {
		rec := sweepRunnerRecord(tc.id, 4096)
		rec.State, rec.Base.ExtraArgs, rec.Items[0].Status, rec.Items[0].Request.ExtraArgs = SweepStateCompleted, tc.args, SweepItemDone, tc.args
		mustAPI(t, env.s.saveSweep(&rec))
		if loaded, err := env.s.LoadSweep(tc.id); err != nil || loaded.ID != tc.id {
			t.Fatalf("load %s failed: %+v err=%v", tc.id, loaded, err)
		}
	}
	legacyInt := sweepRunnerRecord("legacy-int", 4096)
	legacyInt.State, legacyInt.Items[0].Status, legacyInt.Items[0].Request.ExtraArgs = SweepStateInterrupted, SweepItemPending, []string{"-m", "/models/A.gguf"}
	mustAPI(t, env.s.saveSweep(&legacyInt))
	addTestRunningService(t, env.s, "keep-svc", nil)
	if _, err := env.s.ContinueSweep(context.Background(), "legacy-int", true, "keep-svc"); err == nil || err.Code != "invalid_input" {
		t.Fatalf("ContinueSweep should fail before stopping services: %v", err)
	}
	assertServiceStillRunning(t, env.s, "keep-svc", "ContinueSweep stopped running service for invalid pending legacy item")

	if got := strings.Join(MergeExtraFlags("vllm", []string{"--gpu-memory-utilization", "0.40"}, []string{"--gpu_memory_utilization", "0.75", "--gpu-memory-utilization", "0.90"}), " "); got != "--gpu-memory-utilization 0.90" {
		t.Fatalf("MergeExtraFlags mixed order = %q, want 0.90", got)
	}
	drawerParsed := ParseDrawerRunParams("vllm", StandaloneStartRequest{ExtraArgs: []string{"--gpu-memory-utilization", "0.75", "--gpu_memory_utilization", "0.85"}})
	if got := strings.Join(MergeExtraFlags("vllm", []string{"--gpu-memory-utilization", "0.40"}, drawerParsed.ComposeExtraArgs("vllm")), " "); got != "--gpu-memory-utilization 0.85" {
		t.Fatalf("drawer mixed round-trip = %q, want 0.85", got)
	}
	if !HasForbiddenRemoteExtraArgs([]string{"-C", "0xff"}) || HasForbiddenStandaloneExtraArgs([]string{"-C", "0xff"}) {
		t.Fatal("-C policy mismatch between local and remote")
	}

	item := SweepItem{TaskID: "task-1", RunID: "run-1", RunPath: "/ws/results/run-1"}
	resetSweepItemRun(&item)
	if item.TaskID != "" || item.RunID != "" || item.RunPath != "" ||
		!slices.Equal(item.PriorTaskIDs, []string{"task-1"}) || !slices.Equal(item.PriorRunIDs, []string{"run-1"}) || !slices.Equal(item.PriorRunPaths, []string{"/ws/results/run-1"}) {
		t.Fatalf("resetSweepItemRun mismatch: %+v", item)
	}

	env2 := newSweepStoreEnv(t, "", 1, 0)
	good := sweepRunnerRecord("goodbatch1", 4096)
	good.State, good.Items[0].Status = SweepStateCompleted, SweepItemDone
	mustAPI(t, env2.s.saveSweep(&good))
	mustWriteFile(t, env2.ws+"/sweeps/corruptbatch/sweep.json", []byte("{broken"), 0o600)
	if recs, skipped, err := env2.s.ListSweepsStatus(); err != nil || len(recs) != 1 || recs[0].ID != "goodbatch1" || skipped != 1 {
		t.Fatalf("ListSweepsStatus = (%d recs, skipped=%d, err=%v)", len(recs), skipped, err)
	}
}
