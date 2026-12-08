package core

import (
	"context"
	"path/filepath"
	"reflect"
	"sync"
	"testing"
	"time"
)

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
	gen, _, _, ok := guard.BeginRead(LocalNodeID)
	if !ok || !guard.CommitSnapshot(LocalNodeID, gen, initial, cursor0) {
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
	if selNode, selGen := guard.CurrentSelection(); selNode != LocalNodeID || selGen != 0 {
		t.Fatalf("uninitialized CurrentSelection = (%q, %d), want (%q, 0)", selNode, selGen, LocalNodeID)
	}
	genA := guard.Switch("node-a")
	if initNode, initGen := guard.EnsureInit("node-ignored"); initNode != "node-a" || initGen != genA {
		t.Fatalf("EnsureInit mutated selected node: got (%q, %d), want (%q, %d)", initNode, initGen, "node-a", genA)
	}
	if !guard.CommitSnapshot("node-a", genA, sliceFor("node-a", "svc-a"), 10) {
		t.Fatal("initial node-a commit failed")
	}
	genA1, _, _, ok1 := guard.BeginRead("node-a")
	genA2, _, _, ok2 := guard.BeginRead("node-a")
	if !ok1 || !ok2 || genA1 != genA || genA2 != genA || guard.Generation() != genA {
		t.Fatalf("same-node BeginRead mutated generation: ok1=%v ok2=%v genA=%d genA1=%d genA2=%d cur=%d", ok1, ok2, genA, genA1, genA2, guard.Generation())
	}
	if !guard.CommitSnapshot("node-a", genA2, sliceFor("node-a", "svc-a2"), 12) || guard.CommitSnapshot("node-a", genA1, sliceFor("node-a", "svc-a"), 11) {
		t.Fatal("same-node cursor regression guard failed")
	}
	genB := guard.Switch("node-b")
	if staleGen, _, _, staleOK := guard.BeginRead("node-a"); staleOK || staleGen != 0 {
		t.Fatalf("stale BeginRead must be rejected: gen=%d ok=%v", staleGen, staleOK)
	}
	if selNode, selGen := guard.CurrentSelection(); selNode != "node-b" || selGen != genB {
		t.Fatalf("stale BeginRead hijacked selection: got (%q, %d), want (%q, %d)", selNode, selGen, "node-b", genB)
	}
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

func TestNodeReadAPICleanWorkspaceArtifactsPublishesRunCleanedDelta(t *testing.T) {
	root := t.TempDir()
	ws := filepath.Join(root, "workspace")
	initTestWorkspaceMarker(t, ws)
	mustWriteFile(t, filepath.Join(ws, "results", "run-1", "inputs.json"), []byte(`{}`), 0o644)

	svc := newCleanupSvc(t, root, ws)
	svc.mu.Lock()
	svc.runs = []*runEntry{{Task: RunTask{TaskId: "done-1", Kind: "run", State: "done", Bundle: ptr("zh-core")}}}
	svc.mu.Unlock()

	slice0, cursor0, err := svc.ReadNodeRuntime(LocalNodeID)
	must(t, err)
	if len(slice0.Tasks) != 1 || slice0.Tasks[0].TaskId != "done-1" {
		t.Fatalf("expected 1 terminal task before cleanup, got %+v", slice0.Tasks)
	}

	_, apiErr := svc.CleanWorkspaceArtifacts()
	mustAPI(t, apiErr)

	delta, err := svc.PollRuntimeDelta(LocalNodeID, cursor0)
	must(t, err)
	if !delta.Changed || delta.Snapshot == nil || len(delta.Snapshot.Tasks) != 0 || delta.NextCursor <= cursor0 {
		t.Fatalf("expected changed delta with 0 tasks after CleanWorkspaceArtifacts, got %+v (cursor0=%d)", delta, cursor0)
	}
	auth, _, err := svc.ReadNodeRuntime(LocalNodeID)
	must(t, err)
	if len(auth.Tasks) != 0 || !reflect.DeepEqual(*delta.Snapshot, auth) {
		t.Fatalf("delta snapshot diverged from fresh ReadNodeRuntime:\ndelta: %+v\nauth:  %+v", *delta.Snapshot, auth)
	}

	// Second cleanup with zero terminal runs must not emit a spurious run.cleaned change.
	_, apiErr = svc.CleanWorkspaceArtifacts()
	mustAPI(t, apiErr)
	noop, err := svc.PollRuntimeDelta(LocalNodeID, delta.NextCursor)
	must(t, err)
	if noop.Changed || noop.Snapshot != nil {
		t.Fatalf("expected no-op delta when no terminal runs were removed, got %+v", noop)
	}
}

func TestServeSupportedMissingCLIDoesNotBumpCLIGeneration(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	svc, _ := newNodeTestService(t, newMockRemoteHub())
	gen0 := svc.CLIGeneration()
	if svc.ServeSupported(context.Background()) {
		t.Fatal("expected ServeSupported=false when CLI is missing from PATH")
	}
	if gen1 := svc.CLIGeneration(); gen1 != gen0 {
		t.Fatalf("ServeSupported on already-clear cache bumped CLIGeneration: %d -> %d", gen0, gen1)
	}
}
