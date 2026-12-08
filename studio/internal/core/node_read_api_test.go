package core

import (
	"context"
	"inferyard/studio/internal/remote"
	"reflect"
	"sync"
	"testing"
	"time"
)

func fakeEngineEntry(state EngineState) *engineEntry {
	done := make(chan struct{})
	close(done)
	return &engineEntry{state: state, stop: make(chan struct{}), detach: make(chan struct{}), done: done}
}

func mustGuardPoll(t *testing.T, g *NodeRuntimeGuard, svc *Service, nodeID string) RuntimeDelta {
	t.Helper()
	delta, committed, err := g.Poll(svc, nodeID)
	must(t, err)
	if !committed {
		t.Fatalf("guard.Poll(%q) did not commit: %+v", nodeID, delta)
	}
	return delta
}

func assertGuardMatchesAuth(t *testing.T, g *NodeRuntimeGuard, svc *Service, nodeID string) NodeRuntimeSlice {
	t.Helper()
	guarded, ok := g.CurrentFor(nodeID)
	if !ok {
		t.Fatalf("guard missing active slice for %q", nodeID)
	}
	auth, _, err := svc.ReadNodeRuntime(nodeID)
	must(t, err)
	if !reflect.DeepEqual(guarded, auth) {
		t.Fatalf("guarded diverged from authoritative:\nguarded: %+v\nauth:    %+v", guarded, auth)
	}
	return guarded
}

func TestNodeReadAPIRegressionRemoteJobProgressMatchesAuthoritative(t *testing.T) {
	svc, hub, _, _ := newTestNodeEnv(t, "node-prog", "linux/amd64", nil)
	emitPeerJSON(hub, "node-prog", remote.EventJobUpdated, map[string]any{
		"job": RunTask{TaskId: "job-start-1", Kind: "run", State: "starting", Bundle: ptr("zh-core")},
	})
	waitForRemoteNodeState(t, svc, "node-prog", func(s NodeSnapshot) bool {
		return len(s.Jobs) == 1 && s.Jobs[0].Task.State == "starting"
	})

	var guard NodeRuntimeGuard
	d0 := mustGuardPoll(t, &guard, svc, "node-prog")
	if !d0.ResyncRequired || !d0.Changed {
		t.Fatalf("initial sync unexpected: %+v", d0)
	}
	cur := assertGuardMatchesAuth(t, &guard, svc, "node-prog")
	if len(cur.Tasks) != 1 || cur.Tasks[0].State != "starting" || cur.Tasks[0].RunId != nil {
		t.Fatalf("unexpected initial task: %+v", cur.Tasks)
	}

	// Real progress event (node_runtime.go#L406) omits Task/RunId on EventBus,
	// while server authoritative state promotes State -> "running" and sets RunId.
	emitPeerJSON(hub, "node-prog", remote.EventJobProgress, map[string]any{
		"job_id":   "job-start-1",
		"run_id":   "run-live-42",
		"progress": RunProgress{Done: 2, Total: ptr(int64(10)), CurrentCaseId: ptr("case-2")},
	})
	waitForRemoteNodeState(t, svc, "node-prog", func(s NodeSnapshot) bool {
		return len(s.Jobs) == 1 && s.Jobs[0].Task.State == "running" && s.Jobs[0].Task.RunId != nil
	})

	d1 := mustGuardPoll(t, &guard, svc, "node-prog")
	if !d1.Changed || d1.ResyncRequired || d1.Snapshot == nil {
		t.Fatalf("expected server re-projected delta: %+v", d1)
	}
	after := assertGuardMatchesAuth(t, &guard, svc, "node-prog")
	if len(after.Tasks) != 1 || after.Tasks[0].State != "running" || after.Tasks[0].RunId == nil || *after.Tasks[0].RunId != "run-live-42" {
		t.Fatalf("expected running task with RunId=run-live-42, got %+v", after.Tasks)
	}
}

func TestNodeReadAPIRegressionRemoteRestartClearsExitNotices(t *testing.T) {
	svc, hub, _, _ := newTestNodeEnv(t, "node-restart", "linux/amd64", func(p *mockNodePeer) {
		p.responses[remote.MethodNodeModelRootsGet] = map[string]any{"primary_root": "/srv/models", "extra_roots": []string{}}
		p.responses[remote.MethodNodeAssetsScan] = nodeScanPayload(
			[]map[string]any{{"path": "/srv/models/Qwen3-8B.gguf", "name": "Qwen3-8B", "format": "gguf", "size_bytes": 4096, "architecture": "qwen3", "context_length": 32768, "available": true, "reason": nil}},
			[]map[string]any{{"path": "/srv/engines/llama-cpp-b8000/llama-server", "receipt": "/srv/engines/llama-cpp-b8000/runtime-receipt.json", "family": "llama-cpp", "version": "b8000", "install_mode": "binary", "managed": true, "deletable": true, "modified_ns": 100}},
			map[string]any{"path": "/srv/models", "kind": "models", "disk_usage_bytes": 4096, "disk_free_bytes": 999999},
		)
		p.responses[remote.MethodServiceStart] = map[string]any{
			"service_id": "svc-qwen-new", "status": "starting", "port": 18090,
			"model": "/srv/models/Qwen3-8B.gguf", "model_name": "Qwen3-8B",
			"engine": "llama-cpp", "engine_name": "llama-cpp (b8000)", "family": "llama-cpp",
		}
	})
	waitForRemoteNodeState(t, svc, "node-restart", func(s NodeSnapshot) bool {
		return s.AssetsSnapshot.Parsed != nil && len(s.AssetsSnapshot.Parsed.Engines) == 1
	})
	reg, apiErr := svc.NodeRegistry("node-restart")
	mustAPI(t, apiErr)
	engineLabel := reg.Engines[0].Name

	emitPeerJSON(hub, "node-restart", remote.EventServiceExited, map[string]any{
		"service_id": "svc-qwen-old", "status": "exited", "crashed": true,
		"model": "/srv/models/Qwen3-8B.gguf", "model_name": "Qwen3-8B",
		"engine": "llama-cpp", "engine_name": engineLabel, "exit_code": 137, "finished_at": 1700000100.0,
	})
	waitForRemoteNodeState(t, svc, "node-restart", func(s NodeSnapshot) bool { return len(s.ExitNotices) == 1 })

	var guard NodeRuntimeGuard
	mustGuardPoll(t, &guard, svc, "node-restart")
	if before := assertGuardMatchesAuth(t, &guard, svc, "node-restart"); len(before.ExitNotices) != 1 {
		t.Fatalf("expected 1 exit notice before restart, got %+v", before.ExitNotices)
	}

	// StartTargetService clears matching ExitNotices in node_runtime.go#L307
	// while publishing only node.service.updated.
	_, apiErr = svc.StartTargetService(context.Background(), "node-restart", StandaloneStartRequest{
		Model: "Qwen3-8B", Engine: engineLabel, Port: 18090, ContextSize: 16384,
	})
	mustAPI(t, apiErr)

	delta := mustGuardPoll(t, &guard, svc, "node-restart")
	if !delta.Changed || delta.Snapshot == nil {
		t.Fatalf("expected re-projected delta after restart: %+v", delta)
	}
	after := assertGuardMatchesAuth(t, &guard, svc, "node-restart")
	if len(after.ExitNotices) != 0 || len(after.Services) != 1 || after.Services[0].ServiceID != "svc-qwen-new" {
		t.Fatalf("expected cleared exit notices and restarted service, got %+v", after)
	}
}

func TestNodeReadAPILocalSnapshotMatchesGettersAndPrimaryFallback(t *testing.T) {
	svc, _ := newNodeTestService(t, newMockRemoteHub())
	svc1 := EngineState{ServiceID: "svc-qwen-1", State: "running", Origin: EngineOriginStandalone, ModelName: "Qwen3-8B", Port: 18080}
	svc.mu.Lock()
	svc.services[svc1.ServiceID] = fakeEngineEntry(svc1)
	svc.runs = append(svc.runs,
		&runEntry{Task: RunTask{TaskId: "run-2", Kind: "run", State: "queued", Queued: true}},
		&runEntry{Task: RunTask{TaskId: "run-1", Kind: "run", State: "running", Bundle: ptr("zh-core")}},
	)
	svc.mu.Unlock()

	slice, cursor, err := svc.ReadNodeRuntime(LocalNodeID)
	must(t, err)
	if cursor == 0 || slice.NodeID != LocalNodeID || slice.IsRemote || !slice.Online {
		t.Fatalf("unexpected local metadata: %+v cursor=%d", slice, cursor)
	}
	if !reflect.DeepEqual(slice.Services, svc.ManagedServices()) || !reflect.DeepEqual(slice.Tasks, svc.RunTasks()) {
		t.Fatalf("local snapshot mismatch: %+v", slice)
	}

	// Primary benchmark-engine fallback when ManagedServices() is empty.
	svc.mu.Lock()
	svc.services = map[string]*engineEntry{}
	svc.engine = fakeEngineEntry(EngineState{State: "running", Origin: EngineOriginBenchmark, ModelName: "Primary-4B", Port: 18081})
	svc.mu.Unlock()

	fb, _, err := svc.ReadNodeRuntime("")
	must(t, err)
	if len(fb.Services) != 1 || fb.Services[0].ModelName != "Primary-4B" || fb.PrimaryState.State != "running" {
		t.Fatalf("local primary fallback lost: %+v", fb)
	}

	// Failed primary engine yields empty Services while preserving PrimaryState.
	svc.mu.Lock()
	svc.engine = fakeEngineEntry(EngineState{State: "failed", LogPath: "/tmp/engine.log", Error: Err("engine_start_failed")})
	svc.mu.Unlock()
	failed, _, err := svc.ReadNodeRuntime(LocalNodeID)
	must(t, err)
	if len(failed.Services) != 0 || failed.PrimaryState.State != "failed" || failed.PrimaryState.LogPath != "/tmp/engine.log" {
		t.Fatalf("local failed primary state lost: %+v", failed)
	}
}

func TestNodeReadAPIRemoteOnlineAndFastNoOpFiltering(t *testing.T) {
	svc, hub, _, _ := newTestNodeEnv(t, "node-a", "linux/amd64", nil)
	emitPeerJSON(hub, "node-a", remote.EventServiceUpdated, map[string]any{
		"service": EngineState{ServiceID: "rem-svc-1", State: "running", ModelName: "Qwen3-32B", Port: 8000},
	})
	emitPeerJSON(hub, "node-a", remote.EventServiceUpdated, map[string]any{
		"service": EngineState{ServiceID: "rem-svc-old", State: "exited", ModelName: "Old-Model"},
	})
	emitPeerJSON(hub, "node-a", remote.EventJobUpdated, map[string]any{
		"job": RunTask{TaskId: "rem-job-1", Kind: "run", State: "running", Bundle: ptr("zh-core")},
	})
	waitForRemoteNodeState(t, svc, "node-a", func(s NodeSnapshot) bool { return len(s.Services) >= 2 && len(s.Jobs) == 1 })

	slice, cursor, err := svc.ReadNodeRuntime("node-a")
	must(t, err)
	if cursor == 0 || !slice.IsRemote || !slice.Online || len(slice.Services) != 1 || slice.Services[0].Origin != EngineOriginStandalone || len(slice.Tasks) != 1 {
		t.Fatalf("unexpected remote slice: %+v cursor=%d", slice, cursor)
	}

	// Unrelated noise and events for another remote node must fast no-op.
	must(t, svc.Bus.Publish("noise.tick", map[string]int{"i": 1}))
	must(t, svc.Bus.Publish("node.service.updated", map[string]any{"node_id": "node-other", "service": EngineState{ServiceID: "other"}}))
	noop, err := svc.PollRuntimeDelta("node-a", cursor)
	must(t, err)
	if noop.Changed || noop.ResyncRequired || noop.Snapshot != nil || noop.NextCursor <= cursor {
		t.Fatalf("expected fast no-op: %+v (cursor=%d)", noop, cursor)
	}
}

func TestNodeReadAPIRemoteOfflinePreservesCachedSnapshotAndResyncs(t *testing.T) {
	svc, hub, peer, _ := newTestNodeEnv(t, "node-off", "linux/amd64", nil)
	emitPeerJSON(hub, "node-off", remote.EventServiceUpdated, map[string]any{
		"service": EngineState{ServiceID: "svc-cached", State: "running", ModelName: "Llama-70B", Port: 9000},
	})
	emitPeerJSON(hub, "node-off", remote.EventJobUpdated, map[string]any{
		"job": RunTask{TaskId: "job-cached", Kind: "run", State: "queued", Queued: true},
	})
	waitForRemoteNodeState(t, svc, "node-off", func(s NodeSnapshot) bool { return len(s.Services) == 1 && len(s.Jobs) == 1 })

	onlineSlice, cursor, err := svc.ReadNodeRuntime("node-off")
	must(t, err)
	if !onlineSlice.Online || len(onlineSlice.Services) != 1 || len(onlineSlice.Tasks) != 1 {
		t.Fatalf("expected online baseline: %+v", onlineSlice)
	}

	peer.setConnected(false)
	hub.events <- remote.HubEvent{Type: remote.HubEventPeerDisconnected, NodeID: "node-off"}
	waitForRemoteNodeState(t, svc, "node-off", func(s NodeSnapshot) bool { return !s.Online })

	dOff, err := svc.PollRuntimeDelta("node-off", cursor)
	must(t, err)
	if !dOff.Changed || !dOff.ResyncRequired || dOff.ResyncReason != "node_connectivity" || dOff.Snapshot == nil || dOff.Snapshot.Online || len(dOff.Snapshot.Services) != 1 {
		t.Fatalf("disconnect should resync offline cache: %+v", dOff)
	}

	peer.setConnected(true)
	info := peer.Info()
	hub.events <- remote.HubEvent{Type: remote.HubEventPeerConnected, NodeID: "node-off", Peer: &info}
	waitForRemoteNodeState(t, svc, "node-off", func(s NodeSnapshot) bool { return s.Online })

	dOn, err := svc.PollRuntimeDelta("node-off", dOff.NextCursor)
	must(t, err)
	if !dOn.Changed || !dOn.ResyncRequired || dOn.ResyncReason != "node_connectivity" || dOn.Snapshot == nil || !dOn.Snapshot.Online || dOn.NextCursor < dOff.NextCursor {
		t.Fatalf("reconnect should resync Online=true: %+v", dOn)
	}
}

func TestNodeReadAPICursorOverflowTriggersResync(t *testing.T) {
	svc, _ := newNodeTestService(t, newMockRemoteHub())
	_, cursor0, err := svc.ReadNodeRuntime(LocalNodeID)
	must(t, err)

	for i := range ReplayCapacity + 32 {
		must(t, svc.Bus.Publish("noise.tick", map[string]int{"i": i}))
	}
	svc.mu.Lock()
	svc.services["svc-wrap"] = fakeEngineEntry(EngineState{ServiceID: "svc-wrap", State: "running", Origin: EngineOriginStandalone})
	svc.runs = append(svc.runs, &runEntry{Task: RunTask{TaskId: "task-wrap", State: "running"}})
	svc.mu.Unlock()

	delta, err := svc.PollRuntimeDelta(LocalNodeID, cursor0)
	must(t, err)
	if !delta.Changed || !delta.ResyncRequired || delta.ResyncReason != "cursor_expired" || delta.Snapshot == nil || delta.NextCursor <= cursor0 {
		t.Fatalf("expected cursor_expired resync: %+v (cursor0=%d)", delta, cursor0)
	}
	if len(delta.Snapshot.Services) != 1 || len(delta.Snapshot.Tasks) != 1 {
		t.Fatalf("resync snapshot missing fresh state: %+v", delta.Snapshot)
	}

	svc.mu.Lock()
	svc.runs = append(svc.runs, &runEntry{Task: RunTask{TaskId: "task-next", State: "queued", Queued: true}})
	svc.mu.Unlock()
	must(t, svc.Bus.Publish("run.state", map[string]any{"task": RunTask{TaskId: "task-next", State: "queued", Queued: true}}))
	inc, err := svc.PollRuntimeDelta(LocalNodeID, delta.NextCursor)
	must(t, err)
	if !inc.Changed || inc.ResyncRequired || inc.Snapshot == nil || len(inc.Snapshot.Tasks) != 2 || inc.NextCursor <= delta.NextCursor {
		t.Fatalf("expected authoritative re-projection after resync: %+v", inc)
	}
}

func TestNodeReadAPIConcurrentUpdateDuringSnapshotReadHasZeroLostEvents(t *testing.T) {
	svc, _ := newNodeTestService(t, newMockRemoteHub())
	var wg sync.WaitGroup
	initial, cursor0, err := svc.readNodeRuntimeWithHook(LocalNodeID, func() {
		wg.Add(1)
		go func() {
			defer wg.Done()
			st := EngineState{ServiceID: "svc-race", State: "running", Origin: EngineOriginStandalone}
			svc.mu.Lock()
			svc.services[st.ServiceID] = fakeEngineEntry(st)
			svc.mu.Unlock()
			_ = svc.Bus.Publish("services.state", map[string]any{"services": []EngineState{st}})
		}()
		wg.Wait()
	})
	must(t, err)

	var guard NodeRuntimeGuard
	gen, _, _ := guard.BeginRead(LocalNodeID)
	if !guard.CommitSnapshot(LocalNodeID, gen, initial, cursor0) {
		t.Fatal("initial commit failed")
	}
	delta := mustGuardPoll(t, &guard, svc, LocalNodeID)
	if !delta.Changed || delta.Snapshot == nil || delta.NextCursor <= cursor0 {
		t.Fatalf("concurrent update lost: %+v cursor0=%d", delta, cursor0)
	}
	cur := assertGuardMatchesAuth(t, &guard, svc, LocalNodeID)
	if len(cur.Services) != 1 || cur.Services[0].ServiceID != "svc-race" {
		t.Fatalf("expected svc-race after poll, got %+v", cur.Services)
	}
}

func TestNodeReadAPIGuardRejectsStaleNodeAndGenerationLateArrivals(t *testing.T) {
	var guard NodeRuntimeGuard
	sliceFor := func(nodeID, svcID string) NodeRuntimeSlice {
		return NodeRuntimeSlice{NodeID: nodeID, IsRemote: true, Online: true, Services: []EngineState{{ServiceID: svcID, State: "running"}}}
	}
	genA := guard.Switch("node-a")
	if !guard.CommitSnapshot("node-a", genA, sliceFor("node-a", "svc-a"), 10) {
		t.Fatal("initial node-a commit failed")
	}
	genA1, _, _ := guard.BeginRead("node-a")
	genA2, _, _ := guard.BeginRead("node-a")
	if !guard.CommitSnapshot("node-a", genA2, sliceFor("node-a", "svc-a2"), 12) || guard.CommitSnapshot("node-a", genA1, sliceFor("node-a", "svc-a"), 11) {
		t.Fatal("same-node generation guard failed")
	}
	genB := guard.Switch("node-b")
	if !guard.CommitSnapshot("node-b", genB, sliceFor("node-b", "svc-b"), 20) {
		t.Fatal("node-b commit failed")
	}
	staleA := sliceFor("node-a", "svc-stale")
	if guard.CommitSnapshot("node-a", genA2, staleA, 99) ||
		guard.CommitDelta("node-a", genA2, RuntimeDelta{NodeID: "node-a", Changed: true, NextCursor: 100, Snapshot: &staleA}) ||
		guard.CommitDelta("node-b", genB, RuntimeDelta{NodeID: "node-a", Changed: true, NextCursor: 101, Snapshot: &staleA}) {
		t.Fatal("stale or mismatched node-a update was erroneously accepted")
	}
	if cur, ok := guard.CurrentFor("node-b"); !ok || len(cur.Services) != 1 || cur.Services[0].ServiceID != "svc-b" {
		t.Fatalf("node-b slice corrupted: ok=%v cur=%+v", ok, cur)
	}
}

func TestNodeReadAPISubscribeRuntimeWakesOnPublish(t *testing.T) {
	svc, _ := newNodeTestService(t, newMockRemoteHub())
	wake, off, c0 := svc.SubscribeRuntime()
	defer off()
	must(t, svc.Bus.Publish("run.state", map[string]any{"task": RunTask{TaskId: "wake-1", State: "running"}}))
	select {
	case <-wake:
	case <-time.After(2 * time.Second):
		t.Fatal("SubscribeRuntime did not wake on Bus.Publish")
	}
	delta, err := svc.PollRuntimeDelta(LocalNodeID, c0)
	must(t, err)
	if !delta.Changed || delta.Snapshot == nil || delta.NextCursor <= c0 {
		t.Fatalf("expected changed delta after wake: %+v (c0=%d)", delta, c0)
	}
}
