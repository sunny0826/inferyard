package core

import (
	"context"
	"encoding/json"
	"inferyard/studio/internal/remote"
	"slices"
	"strings"
	"testing"
	"time"
)

func gpuDeviceJSON(memTotal, memAvail int64, name string, vramTotal, vramFree int64) json.RawMessage {
	dev := map[string]any{"name": name, "memory_total_bytes": vramTotal}
	if vramFree >= 0 {
		dev["memory_free_bytes"] = vramFree
	}
	hw := map[string]any{"memory_total_bytes": memTotal, "gpu": map[string]any{"devices": []any{dev}}}
	if memAvail >= 0 {
		hw["memory_available_bytes"] = memAvail
	}
	raw, _ := json.Marshal(map[string]any{"hardware": hw})
	return raw
}

func TestSweepHardwareStaleDetectsKeyChanges(t *testing.T) {
	gpu := func(name string, vram, mem int64) json.RawMessage {
		raw, _ := json.Marshal(map[string]any{"memory_total_bytes": mem, "gpu": map[string]any{"devices": []any{map[string]any{"name": name, "memory_total_bytes": vram}}}})
		return raw
	}
	rec := SweepRecord{Base: StandaloneStartRequest{Engine: "llama"}, Hardware: SweepHardware{Hardware: gpu("RTX 4090", 24, 64), EngineVersion: "b1"}}
	same := map[string]string{"llama": "b1"}
	for _, tc := range []struct {
		name     string
		device   json.RawMessage
		versions map[string]string
		want     bool
	}{
		{"unchanged", gpuDeviceJSON(64, -1, "RTX 4090", 24, -1), same, false},
		{"gpu swapped", gpuDeviceJSON(64, -1, "RTX 3090", 24, -1), same, true},
		{"memory changed", gpuDeviceJSON(128, -1, "RTX 4090", 24, -1), same, true},
		{"engine upgraded", gpuDeviceJSON(64, -1, "RTX 4090", 24, -1), map[string]string{"llama": "b2"}, true},
		{"engine removed", gpuDeviceJSON(64, -1, "RTX 4090", 24, -1), map[string]string{}, true},
		{"no current snapshot", nil, same, false},
	} {
		if got := SweepHardwareStale(rec, tc.device, tc.versions); got != tc.want {
			t.Errorf("%s: stale=%v want %v", tc.name, got, tc.want)
		}
	}
}

func TestRemoteSweepLockOnlyBlocksItsNode(t *testing.T) {
	s := newSweepStoreEnv(t, "", 1, 0).s
	s.mu.Lock()
	s.activeSweep, s.activeSweepNode = "b", "gpu"
	blocked := s.sweepBlocksLocked("")
	s.mu.Unlock()
	if blocked != nil {
		t.Fatal("a remote batch must not block this machine's services")
	}
	if e := s.nodeSweepGuard(context.Background(), "gpu"); e == nil || e.Details["reason"] != "sweep_active" {
		t.Fatalf("other callers on sweep node: %v", e)
	}
	if e := s.nodeSweepGuard(withSweepCaller(context.Background(), "b"), "gpu"); e != nil {
		t.Fatalf("the sweep itself was blocked: %v", e)
	}
	if e := s.nodeSweepGuard(context.Background(), "other"); e != nil {
		t.Fatalf("an unrelated node was blocked: %v", e)
	}
}

func TestSweepPausesWhenNodeDropsMidItem(t *testing.T) {
	env, f := newSweepStoreEnv(t, "", 1, 0), newFakeSweepTarget()
	f.offline, f.startErr[2000] = true, Err("remote_rpc_failed")
	waitSweepDone(t, startFakeSweep(t, env.s, f, sweepRunnerRecord("drop", 1000, 2000, 3000)))
	got, _ := env.s.LoadSweep("drop")
	if got.State != SweepStateInterrupted || got.Items[0].Status != SweepItemDone ||
		got.Items[1].Status != SweepItemFailed || got.Items[1].Error == nil || got.Items[1].Error.Code != "node_offline" ||
		got.Items[2].Status != SweepItemPending {
		t.Fatalf("unexpected drop state: %+v", got)
	}
}

func remoteSweepPeer(t *testing.T) (*mockNodePeer, *mockRemoteHub) {
	t.Helper()
	peer := newMockNodePeer("gpu", "linux/amd64")
	peer.responses[remote.MethodNodeModelRootsGet] = map[string]any{"primary_root": "/srv/models", "extra_roots": []string{}}
	peer.responses[remote.MethodNodeAssetsScan] = nodeScanPayload(
		[]map[string]any{{"path": "/srv/models/Qwen3-8B.gguf", "name": "Qwen3-8B", "format": "gguf", "size_bytes": 4096, "context_length": 131072, "available": true, "reason": nil}},
		[]map[string]any{{"path": "/srv/engines/llama/llama-server", "receipt": "/srv/engines/llama/engine-prepare.json", "family": "llama-cpp", "version": "b8500", "install_mode": "binary", "managed": true, "deletable": true, "modified_ns": 100}},
		map[string]any{"path": "/srv/models", "kind": "models", "disk_usage_bytes": 4096, "disk_free_bytes": 999999},
	)
	peer.responses[remote.MethodNodeDeviceCheck] = map[string]any{"snapshot": map[string]any{"hardware": map[string]any{"memory_total_bytes": int64(64 << 30), "memory_available_bytes": int64(60 << 30)}}}
	peer.responses[remote.MethodServiceStart] = map[string]any{"service_id": "svc-remote", "state": "running", "endpoint": "http://10.0.0.2:8080", "command": []string{"/srv/engines/llama/llama-server", "-m", "/srv/models/Qwen3-8B.gguf", "-t", "8"}}
	peer.responses[remote.MethodServiceStop] = map[string]any{"service_id": "svc-remote", "state": "stopped"}
	peer.responses[remote.MethodJobStart] = map[string]any{"job_id": "job-1", "task_id": "job-1", "kind": "run", "state": "starting", "created_at": "2026-12-01T00:00:00Z"}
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
				emitPeerJSON(hub, "gpu", remote.EventJobUpdated, map[string]any{
					"job_id": "job-1", "task_id": "job-1", "kind": "run", "state": "done",
					"run_id": "run-remote-1", "run_path": "/srv/runs/run-remote-1", "remote_report_id": "rep-1",
					"code": 0, "result": map[string]any{"status": "complete", "completeness": "complete"}, "exclusivity": "external",
					"created_at": "2026-12-01T00:00:00Z", "finished_at": "2026-12-01T00:01:00Z",
				})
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
	req := SweepStartRequest{NodeID: "gpu", Base: StandaloneStartRequest{Model: "Qwen3-8B", Engine: engine, ContextSize: 4096}, Axes: []SweepAxis{{Field: RunParamThreads, Values: []string{"8"}}}}
	rec, apiErr := s.StartSweep(context.Background(), req)
	mustAPI(t, apiErr)
	if e := s.nodeSweepGuard(context.Background(), "gpu"); e == nil {
		t.Error("node was not reserved while its batch ran")
	}
	s.waitSweepDone()
	got, apiErr := s.LoadSweep(rec.ID)
	mustAPI(t, apiErr)
	it := got.Items[0]
	if got.NodeID != "gpu" || got.State != SweepStateCompleted || it.Status != SweepItemDone || it.Metrics == nil ||
		!slices.Equal(it.Command, []string{"/srv/engines/llama/llama-server", "-m", "/srv/models/Qwen3-8B.gguf", "-t", "8"}) || it.Exclusivity != ExclusivityExternal ||
		it.ReportPath != RemoteReportReference("gpu", "rep-1") || got.Hardware.OS != "linux" || got.Hardware.EngineVersion != "b8500" {
		t.Fatalf("unexpected remote sweep result: %+v", got)
	}
	if len(peer.methodCalls(remote.MethodServiceStop)) == 0 || len(s.NodeServicePresetsFor("gpu", "Qwen3-8B", engine)) != 0 || s.SweepHardwareStale(got) {
		t.Fatal("remote sweep stop/preset/stale invariant failed")
	}
	peer.setConnected(false)
	hub.events <- remote.HubEvent{Type: remote.HubEventPeerDisconnected, NodeID: "gpu"}
	waitForRemoteNodeState(t, s, "gpu", func(snap NodeSnapshot) bool { return !snap.Online })
	if _, err := s.StartSweep(context.Background(), req); err == nil || err.Code != "node_offline" {
		t.Fatalf("offline node accepted a batch: %v", err)
	}
}

func TestSweepEngineRunnableMatchesCLIPlatformRule(t *testing.T) {
	for _, tc := range []struct {
		family, platform string
		want             bool
	}{
		{"llama-cpp", "linux/amd64", true}, {"polystrata", "windows/amd64", true}, {"", "darwin/arm64", true},
		{"vllm", "linux/amd64", false}, {"mlx-lm", "darwin/arm64", true}, {"vllm", "darwin/arm64", true}, {"llama-cpp", "linux/arm64", false},
	} {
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
	device := appleHWJSON(32, 6)
	src := sweepPlanSource{models: []ModelAsset{{Name: "m", SizeBytes: ptr(int64(8 << 30))}}, engines: []EngineAsset{{Name: "e", Family: "llama-cpp"}}}
	req := StandaloneStartRequest{Model: "m", Engine: "e", ContextSize: 4096}
	if b := nodeSweepBudget(device, nil, src, req); !b.Known || b.Enough {
		t.Fatalf("busy node should not fit: %+v", b)
	}
	if b := nodeSweepBudget(device, []EngineState{{State: "running", EstimatedMemoryGB: 16}}, src, req); !b.Enough {
		t.Fatalf("memory freed by stopping services was ignored: %+v", b)
	}
	gpu := gpuDeviceJSON(64<<30, 48<<30, "RTX", 12<<30, 4<<30)
	req.GPULayers = ptr(-1)
	if b := nodeSweepBudget(gpu, []EngineState{{State: "running", EstimatedMemoryGB: 8, GPULayers: ptr(0)}}, src, req); !b.Known || b.Enough {
		t.Fatalf("CPU service memory counted toward VRAM: %+v", b)
	}
	if b := nodeSweepBudget(gpu, []EngineState{{State: "running", EstimatedMemoryGB: 8}}, src, req); !b.Known || b.Enough {
		t.Fatalf("mixed RSS+VRAM counted as free VRAM: %+v", b)
	}
}

func TestNodeSweepBudgetUsesHostMemoryForCPUAndSpilledGPUEngines(t *testing.T) {
	gpu := gpuDeviceJSON(40<<30, 30<<30, "MX550", 2<<30, 1700<<20)
	tight := gpuDeviceJSON(40<<30, 3<<30, "MX550", 2<<30, 1700<<20)
	src := sweepPlanSource{
		models: []ModelAsset{{Name: "moe", SizeBytes: ptr(int64(18 << 30))}, {Name: "mid", SizeBytes: ptr(int64(3584 << 20))}},
		engines: []EngineAsset{
			{Name: "cpu", Family: "llama-cpp", Backend: "cpu"},
			{Name: "cuda", Family: "llama-cpp", Backend: "cuda"},
			{Name: "vllm", Family: "vllm", Backend: "cuda"},
		},
	}
	for _, tc := range []struct {
		hw   json.RawMessage
		req  StandaloneStartRequest
		want bool
	}{
		{gpu, StandaloneStartRequest{Model: "moe", Engine: "cpu", ContextSize: 4096}, true},
		{gpu, StandaloneStartRequest{Model: "moe", Engine: "cuda", ContextSize: 4096}, true},
		{tight, StandaloneStartRequest{Model: "mid", Engine: "cpu", ContextSize: 4096}, false},
		{tight, StandaloneStartRequest{Model: "mid", Engine: "cuda", ContextSize: 4096}, true},
		{gpu, StandaloneStartRequest{Model: "moe", Engine: "cuda", ContextSize: 4096, GPULayers: ptr(-1)}, false},
		{gpu, StandaloneStartRequest{Model: "moe", Engine: "vllm", ContextSize: 4096}, false},
	} {
		if b := nodeSweepBudget(tc.hw, nil, src, tc.req); !b.Known || b.Enough != tc.want {
			t.Fatalf("%+v: budget=%+v want enough=%v", tc.req, b, tc.want)
		}
	}
}

func TestContinueCancelsOwnLeftoverRemoteRuns(t *testing.T) {
	env, f := newSweepStoreEnv(t, "", 1, 0), newFakeSweepTarget()
	f.tasks["mine"] = &RunTask{TaskId: "mine", State: "running"}
	f.tasks["other"] = &RunTask{TaskId: "other", State: "running"}
	rec := sweepRunnerRecord("left", 1000)
	rec.NodeID, rec.Items[0].TaskID = "gpu", "mine"
	env.s.cancelOwnLeftoverRuns(f, rec)
	if f.tasks["mine"].State != "cancelled" || f.tasks["other"].State != "running" {
		t.Fatalf("own %s other %s", f.tasks["mine"].State, f.tasks["other"].State)
	}
}

func TestRemoteJobKeepsRecordedCompleteness(t *testing.T) {
	rt := &RemoteNodeRuntime{}
	upsertRemoteJob(rt, RemoteNodeJob{Task: RunTask{TaskId: "j", State: "running"}})
	upsertRemoteJob(rt, RemoteNodeJob{Task: RunTask{TaskId: "j", State: "done"}, Completeness: "partial", RemoteReportID: "r"})
	if job := cloneRemoteJob(rt.Jobs[0]); job.Completeness != "partial" || remoteJobComplete(job) {
		t.Fatalf("partial run treated as complete: %+v", job)
	}
}

func TestNodeSweepBudgetKeepsPinnedLayersOnVRAM(t *testing.T) {
	gpu := gpuDeviceJSON(40<<30, 30<<30, "MX550", 2<<30, 1700<<20)
	src := sweepPlanSource{models: []ModelAsset{{Name: "m", SizeBytes: ptr(int64(4 << 30))}}, engines: []EngineAsset{{Name: "cuda", Family: "llama-cpp", Backend: "cuda"}}}
	for extra, want := range map[string]bool{
		"-ngl all": false, "--gpu-layers=all": false, "-ngl auto": true, "": true,
		"-ngl all -ngl auto": true, "-ngl auto -ngl all": false,
	} {
		r := StandaloneStartRequest{Model: "m", Engine: "cuda", ContextSize: 4096, ExtraArgs: strings.Fields(extra)}
		if b := nodeSweepBudget(gpu, nil, src, r); b.Enough != want {
			t.Errorf("%q: enough=%v want %v", extra, b.Enough, want)
		}
	}
}
