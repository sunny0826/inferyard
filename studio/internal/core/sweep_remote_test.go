package core

import (
	"context"
	"encoding/json"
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
	peer.responses[remote.MethodServiceStart] = map[string]any{"service_id": "svc-remote", "state": "running", "endpoint": "http://10.0.0.2:8080"}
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
					"code": 0, "result": map[string]any{"status": "complete", "completeness": "complete"}, "exclusivity": "exclusive",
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
