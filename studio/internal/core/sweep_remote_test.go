package core

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"inferyard/studio/internal/remote"
)

func TestSweepHardwareStaleDetectsKeyChanges(t *testing.T) {
	gpu := func(name string, vram, mem int64) json.RawMessage {
		raw, _ := json.Marshal(map[string]any{"memory_total_bytes": mem, "gpu": map[string]any{"devices": []any{map[string]any{"name": name, "memory_total_bytes": vram}}}})
		return raw
	}
	device := func(hw json.RawMessage) json.RawMessage {
		raw, _ := json.Marshal(map[string]any{"hardware": hw})
		return raw
	}
	rec := SweepRecord{Base: StandaloneStartRequest{Engine: "llama"}, Hardware: SweepHardware{Hardware: gpu("RTX 4090", 24, 64), EngineVersion: "b1"}}
	same := map[string]string{"llama": "b1"}
	cases := []struct {
		name     string
		device   json.RawMessage
		versions map[string]string
		want     bool
	}{
		{"unchanged", device(gpu("RTX 4090", 24, 64)), same, false},
		{"gpu swapped", device(gpu("RTX 3090", 24, 64)), same, true},
		{"memory changed", device(gpu("RTX 4090", 24, 128)), same, true},
		{"engine upgraded", device(gpu("RTX 4090", 24, 64)), map[string]string{"llama": "b2"}, true},
		{"engine removed", device(gpu("RTX 4090", 24, 64)), map[string]string{}, true},
		{"no current snapshot", nil, same, false},
	}
	for _, tc := range cases {
		if got := SweepHardwareStale(rec, tc.device, tc.versions); got != tc.want {
			t.Errorf("%s: stale=%v want %v", tc.name, got, tc.want)
		}
	}
}

func TestRemoteSweepLockOnlyBlocksItsNode(t *testing.T) {
	env := newSweepStoreEnv(t, "", 1, 0)
	s := env.s
	s.mu.Lock()
	s.activeSweep, s.activeSweepNode = "b", "gpu"
	blocked := s.sweepBlocksLocked("")
	s.mu.Unlock()
	if blocked != nil {
		t.Fatal("a remote batch must not block this machine's services")
	}
	if e := s.nodeSweepGuard(context.Background(), "gpu"); e == nil || e.Details["reason"] != "sweep_active" {
		t.Fatalf("other callers on the sweep node: %v", e)
	}
	if e := s.nodeSweepGuard(withSweepCaller(context.Background(), "b"), "gpu"); e != nil {
		t.Fatalf("the sweep itself was blocked: %v", e)
	}
	if e := s.nodeSweepGuard(context.Background(), "other"); e != nil {
		t.Fatalf("an unrelated node was blocked: %v", e)
	}
}

func TestSweepPausesWhenNodeDropsMidItem(t *testing.T) {
	env := newSweepStoreEnv(t, "", 1, 0)
	f := newFakeSweepTarget()
	f.offline = true
	f.startErr[2000] = Err("remote_rpc_failed")
	rec := sweepRunnerRecord("drop", 1000, 2000, 3000)
	waitSweepDone(t, startFakeSweep(t, env.s, f, rec))
	got, _ := env.s.LoadSweep("drop")
	if got.State != SweepStateInterrupted || got.Items[0].Status != SweepItemDone {
		t.Fatalf("state %s items %+v", got.State, got.Items)
	}
	if it := got.Items[1]; it.Status != SweepItemFailed || it.Error == nil || it.Error.Code != "node_offline" {
		t.Fatalf("dropped item %+v", it)
	}
	if got.Items[2].Status != SweepItemPending {
		t.Fatalf("later item should wait for Continue: %+v", got.Items[2])
	}
}

func TestSweepPausesOnDirtyHostLockInsteadOfFailingTheRest(t *testing.T) {
	env := newSweepStoreEnv(t, "", 1, 0)
	f := newFakeSweepTarget()
	f.runErr[2000] = Err("dirty_service_requires_bound_recovery")
	rec := sweepRunnerRecord("dirty", 1000, 2000, 3000)
	waitSweepDone(t, startFakeSweep(t, env.s, f, rec))
	got, _ := env.s.LoadSweep("dirty")
	if got.State != SweepStateInterrupted || got.Items[0].Status != SweepItemDone {
		t.Fatalf("state %s items %+v", got.State, got.Items)
	}
	for _, it := range got.Items[1:] {
		if it.Status != SweepItemPending || it.Error != nil {
			t.Fatalf("blocked and later items should wait for Continue: %+v", it)
		}
	}
}

func remoteSweepPeer(t *testing.T) (*mockNodePeer, *mockRemoteHub) {
	t.Helper()
	peer := newMockNodePeer("gpu", "linux/amd64")
	peer.responses[remote.MethodNodeModelRootsGet] = map[string]any{"primary_root": "/srv/models", "extra_roots": []string{}}
	peer.responses[remote.MethodNodeAssetsScan] = map[string]any{
		"definition": "asset-scan.v1",
		"models": []map[string]any{{"path": "/srv/models/Qwen3-8B.gguf", "name": "Qwen3-8B", "format": "gguf", "size_bytes": 4096,
			"context_length": 131072, "available": true, "reason": nil}},
		"engines": []map[string]any{{"path": "/srv/engines/llama/llama-server", "receipt": "/srv/engines/llama/engine-prepare.json",
			"family": "llama-cpp", "version": "b8500", "install_mode": "binary", "managed": true, "deletable": true, "modified_ns": 100}},
		"roots":               []map[string]any{{"path": "/srv/models", "kind": "models", "disk_usage_bytes": 4096, "disk_free_bytes": 999999}},
		"total_model_bytes":   4096,
		"model_requests_sent": 0,
	}
	peer.responses[remote.MethodNodeDeviceCheck] = map[string]any{"snapshot": map[string]any{
		"hardware": map[string]any{"memory_total_bytes": int64(64 << 30), "memory_available_bytes": int64(60 << 30)}}}
	peer.responses[remote.MethodServiceStart] = map[string]any{"service_id": "svc-remote", "state": "running", "endpoint": "http://10.0.0.2:8080",
		"command": []string{"/srv/engines/llama/llama-server", "-m", "/srv/models/Qwen3-8B.gguf", "-t", "8"}}
	peer.responses[remote.MethodServiceStop] = map[string]any{"service_id": "svc-remote", "state": "stopped"}
	peer.responses[remote.MethodJobStart] = map[string]any{"job_id": "job-1", "task_id": "job-1", "kind": "run", "state": "starting",
		"created_at": "2026-12-01T00:00:00Z"}
	setRemoteReportResponse(peer, makeRemoteReportRaw(t, "run-remote-1", "Qwen3-8B", 33.5))
	hub := newMockRemoteHub()
	hub.peers[peer.NodeID()] = peer
	return peer, hub
}

func TestRemoteSweepRunsOnPairedNodeWithoutTouchingPresets(t *testing.T) {
	peer, hub := remoteSweepPeer(t)
	peer.beforeCall = func(_ context.Context, method string) error {
		if method == remote.MethodJobStart {
			go func() {
				time.Sleep(50 * time.Millisecond)
				done, _ := json.Marshal(map[string]any{"job_id": "job-1", "task_id": "job-1", "kind": "run", "state": "done",
					"run_id": "run-remote-1", "run_path": "/srv/runs/run-remote-1", "remote_report_id": "rep-1",
					"code": 0, "result": map[string]any{"status": "complete", "completeness": "complete"}, "exclusivity": "external",
					"created_at": "2026-12-01T00:00:00Z", "finished_at": "2026-12-01T00:01:00Z"})
				hub.events <- remote.HubEvent{Type: remote.HubEventPeerEvent, NodeID: "gpu", EventName: remote.EventJobUpdated, Payload: done}
			}()
		}
		return nil
	}
	s, _ := newNodeTestService(t, hub)
	waitForRemoteNodeState(t, s, "gpu", func(snap NodeSnapshot) bool {
		return snap.AssetsSnapshot.Parsed != nil && len(snap.AssetsSnapshot.Parsed.Engines) == 1
	})
	reg, _ := s.NodeRegistry("gpu")
	engine := reg.Engines[0].Name
	rec, apiErr := s.StartSweep(context.Background(), SweepStartRequest{NodeID: "gpu",
		Base: StandaloneStartRequest{Model: "Qwen3-8B", Engine: engine, ContextSize: 4096},
		Axes: []SweepAxis{{Field: RunParamThreads, Values: []string{"8"}}}})
	if apiErr != nil {
		t.Fatal(apiErr)
	}
	if e := s.nodeSweepGuard(context.Background(), "gpu"); e == nil {
		t.Error("node was not reserved while its batch ran")
	}
	s.waitSweepDone()
	got, apiErr := s.LoadSweep(rec.ID)
	if apiErr != nil {
		t.Fatal(apiErr)
	}
	it := got.Items[0]
	if got.NodeID != "gpu" || got.State != SweepStateCompleted || it.Status != SweepItemDone || it.Metrics == nil {
		t.Fatalf("remote batch %+v item %+v err %+v", got.State, it, it.Error)
	}
	if !slices.Equal(it.Command, []string{"/srv/engines/llama/llama-server", "-m", "/srv/models/Qwen3-8B.gguf", "-t", "8"}) || it.Exclusivity != ExclusivityExternal {
		t.Fatalf("remote item command %q exclusivity %q", it.Command, it.Exclusivity)
	}
	if it.ReportPath != RemoteReportReference("gpu", "rep-1") || got.Hardware.OS != "linux" || got.Hardware.EngineVersion != "b8500" {
		t.Fatalf("report %q hardware %+v", it.ReportPath, got.Hardware)
	}
	if len(peer.methodCalls(remote.MethodServiceStop)) == 0 {
		t.Fatal("remote service was not stopped after the item")
	}
	if presets := s.NodeServicePresetsFor("gpu", "Qwen3-8B", engine); len(presets) != 0 {
		t.Fatalf("sweep wrote node presets: %+v", presets)
	}
	if s.SweepHardwareStale(got) {
		t.Fatal("unchanged node reported stale")
	}
	peer.setConnected(false)
	hub.events <- remote.HubEvent{Type: remote.HubEventPeerDisconnected, NodeID: "gpu"}
	waitForRemoteNodeState(t, s, "gpu", func(snap NodeSnapshot) bool { return !snap.Online })
	if _, apiErr := s.StartSweep(context.Background(), SweepStartRequest{NodeID: "gpu",
		Base: StandaloneStartRequest{Model: "Qwen3-8B", Engine: engine, ContextSize: 4096},
		Axes: []SweepAxis{{Field: RunParamThreads, Values: []string{"8"}}}}); apiErr == nil || apiErr.Code != "node_offline" {
		t.Fatalf("offline node accepted a batch: %v", apiErr)
	}
}

func TestSweepEngineRunnableMatchesCLIPlatformRule(t *testing.T) {
	cases := []struct {
		family, platform string
		want             bool
	}{
		{"llama-cpp", "linux/amd64", true}, {"polystrata", "windows/amd64", true}, {"", "darwin/arm64", true},
		{"vllm", "linux/amd64", false}, {"mlx-lm", "darwin/arm64", true}, {"vllm", "darwin/arm64", true}, {"llama-cpp", "linux/arm64", false},
	}
	for _, tc := range cases {
		if got := sweepEngineRunnable(tc.family, tc.platform); got != tc.want {
			t.Errorf("%s on %s: %v want %v", tc.family, tc.platform, got, tc.want)
		}
	}
	items := []SweepPlanItem{{Status: SweepItemPending, Family: "vllm"}, {Status: SweepItemPending, Family: "llama-cpp"}}
	excludeUnrunnable(items, "linux/amd64", func(it SweepPlanItem) string { return it.Family })
	if items[0].Reason != SweepExcludePlatform || items[1].Status != SweepItemPending {
		t.Fatalf("platform exclusion %+v", items)
	}
}

func TestNodeSweepBudgetAddsBackServicesTheBatchStops(t *testing.T) {
	device, _ := json.Marshal(map[string]any{"hardware": map[string]any{"apple_silicon": true, "memory_total_bytes": int64(32 << 30), "memory_available_bytes": int64(6 << 30)}})
	size := int64(8 << 30)
	src := sweepPlanSource{models: []ModelAsset{{Name: "m", SizeBytes: &size}}, engines: []EngineAsset{{Name: "e", Family: "llama-cpp"}}}
	req := StandaloneStartRequest{Model: "m", Engine: "e", ContextSize: 4096}
	if b := nodeSweepBudget(device, nil, src, req); !b.Known || b.Enough {
		t.Fatalf("busy node should not fit: %+v", b)
	}
	running := []EngineState{{State: "running", EstimatedMemoryGB: 16}}
	if b := nodeSweepBudget(device, running, src, req); !b.Enough {
		t.Fatalf("memory freed by stopping services was ignored: %+v", b)
	}
	// On a discrete GPU, a CPU-only service frees host memory, not VRAM.
	gpu, _ := json.Marshal(map[string]any{"hardware": map[string]any{"memory_total_bytes": int64(64 << 30), "memory_available_bytes": int64(48 << 30),
		"gpu": map[string]any{"devices": []any{map[string]any{"name": "RTX", "memory_total_bytes": int64(12 << 30), "memory_free_bytes": int64(4 << 30)}}}}})
	cpuOnly, allLayers := 0, -1
	req.GPULayers = &allLayers
	cpuSvc := []EngineState{{State: "running", EstimatedMemoryGB: 8, GPULayers: &cpuOnly}}
	if b := nodeSweepBudget(gpu, cpuSvc, src, req); !b.Known || b.Enough {
		t.Fatalf("CPU service memory counted toward VRAM: %+v", b)
	}
	// A GPU service's reported memory mixes RSS and VRAM, so it is not added back to discrete VRAM either.
	gpuSvc := []EngineState{{State: "running", EstimatedMemoryGB: 8}}
	if b := nodeSweepBudget(gpu, gpuSvc, src, req); !b.Known || b.Enough {
		t.Fatalf("mixed RSS+VRAM counted as free VRAM: %+v", b)
	}
}

func TestNodeSweepBudgetUsesHostMemoryForCPUAndSpilledGPUEngines(t *testing.T) {
	gpu, _ := json.Marshal(map[string]any{"hardware": map[string]any{"memory_total_bytes": int64(40 << 30), "memory_available_bytes": int64(30 << 30),
		"gpu": map[string]any{"devices": []any{map[string]any{"name": "MX550", "memory_total_bytes": int64(2 << 30), "memory_free_bytes": int64(1700 << 20)}}}}})
	size := int64(18 << 30)
	src := sweepPlanSource{models: []ModelAsset{{Name: "moe", SizeBytes: &size}}, engines: []EngineAsset{
		{Name: "cpu", Family: "llama-cpp", Backend: "cpu"}, {Name: "cuda", Family: "llama-cpp", Backend: "cuda"}, {Name: "vllm", Family: "vllm", Backend: "cuda"}}}
	for _, engine := range []string{"cpu", "cuda"} {
		if b := nodeSweepBudget(gpu, nil, src, StandaloneStartRequest{Model: "moe", Engine: engine, ContextSize: 4096}); !b.Known || !b.Enough {
			t.Fatalf("%s engine should fit in host RAM: %+v", engine, b)
		}
	}
	// Neither pool alone fits a 3.5 GiB model; spilled GPU layers use both.
	tight, _ := json.Marshal(map[string]any{"hardware": map[string]any{"memory_total_bytes": int64(40 << 30), "memory_available_bytes": int64(3 << 30),
		"gpu": map[string]any{"devices": []any{map[string]any{"name": "MX550", "memory_total_bytes": int64(2 << 30), "memory_free_bytes": int64(1700 << 20)}}}}})
	mid := int64(3584 << 20)
	src.models = append(src.models, ModelAsset{Name: "mid", SizeBytes: &mid})
	if b := nodeSweepBudget(tight, nil, src, StandaloneStartRequest{Model: "mid", Engine: "cpu", ContextSize: 4096}); b.Enough {
		t.Fatalf("host RAM alone should not fit: %+v", b)
	}
	if b := nodeSweepBudget(tight, nil, src, StandaloneStartRequest{Model: "mid", Engine: "cuda", ContextSize: 4096}); !b.Enough {
		t.Fatalf("VRAM plus host RAM should fit: %+v", b)
	}
	all := -1
	if b := nodeSweepBudget(gpu, nil, src, StandaloneStartRequest{Model: "moe", Engine: "cuda", ContextSize: 4096, GPULayers: &all}); b.Enough {
		t.Fatalf("full offload must stay within VRAM: %+v", b)
	}
	if b := nodeSweepBudget(gpu, nil, src, StandaloneStartRequest{Model: "moe", Engine: "vllm", ContextSize: 4096}); b.Enough {
		t.Fatalf("vLLM does not spill to host RAM: %+v", b)
	}
}

func TestContinueCancelsOwnLeftoverRemoteRuns(t *testing.T) {
	env := newSweepStoreEnv(t, "", 1, 0)
	f := newFakeSweepTarget()
	f.tasks["mine"] = &RunTask{TaskId: "mine", State: "running"}
	f.tasks["other"] = &RunTask{TaskId: "other", State: "running"}
	rec := sweepRunnerRecord("left", 1000)
	rec.NodeID = "gpu"
	rec.Items[0].TaskID = "mine"
	env.s.cancelOwnLeftoverRuns(f, rec)
	if f.tasks["mine"].State != "cancelled" || f.tasks["other"].State != "running" {
		t.Fatalf("own %s other %s", f.tasks["mine"].State, f.tasks["other"].State)
	}
}

func TestRemoteJobKeepsRecordedCompleteness(t *testing.T) {
	rt := &RemoteNodeRuntime{}
	upsertRemoteJob(rt, RemoteNodeJob{Task: RunTask{TaskId: "j", State: "running"}})
	upsertRemoteJob(rt, RemoteNodeJob{Task: RunTask{TaskId: "j", State: "done"}, Completeness: "partial", RemoteReportID: "r"})
	job := cloneRemoteJob(rt.Jobs[0])
	if job.Completeness != "partial" || remoteJobComplete(job) {
		t.Fatalf("partial run treated as complete: %+v", job)
	}
}

func TestNodeSweepBudgetKeepsPinnedLayersOnVRAM(t *testing.T) {
	gpu, _ := json.Marshal(map[string]any{"hardware": map[string]any{"memory_total_bytes": int64(40 << 30), "memory_available_bytes": int64(30 << 30),
		"gpu": map[string]any{"devices": []any{map[string]any{"name": "MX550", "memory_total_bytes": int64(2 << 30), "memory_free_bytes": int64(1700 << 20)}}}}})
	size := int64(4 << 30)
	src := sweepPlanSource{models: []ModelAsset{{Name: "m", SizeBytes: &size}}, engines: []EngineAsset{{Name: "cuda", Family: "llama-cpp", Backend: "cuda"}}}
	for extra, want := range map[string]bool{"-ngl all": false, "--gpu-layers=all": false, "-ngl auto": true, "": true,
		"-ngl all -ngl auto": true, "-ngl auto -ngl all": false} {
		r := StandaloneStartRequest{Model: "m", Engine: "cuda", ContextSize: 4096, ExtraArgs: strings.Fields(extra)}
		if b := nodeSweepBudget(gpu, nil, src, r); b.Enough != want {
			t.Errorf("%q: enough=%v want %v", extra, b.Enough, want)
		}
	}
}
