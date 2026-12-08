package pages

import (
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/l10n"
	"inferyard/studio/internal/remote"
)

func (s *viewState) switchRuntimeNode(nodeID string) uint64 {
	target := core.CanonicalNodeID(nodeID)
	s.nodes.activeID = target
	s.resetTargetTransientSelections()
	return s.runtimeRead.guard.Switch(target)
}

func (s *viewState) refreshRuntimeSlice(nodeID string) error {
	api := s.nodeReadAPI()
	if api == nil {
		return nil
	}
	target := core.CanonicalNodeID(nodeID)
	gen := s.runtimeRead.guard.Switch(target)
	s.nodes.activeID = target
	snap, cursor, err := api.ReadNodeRuntime(target)
	if err != nil {
		return err
	}
	s.runtimeRead.guard.CommitSnapshot(target, gen, snap, cursor)
	return nil
}

func (s *viewState) pollRuntimeSlice() (core.RuntimeDelta, bool, error) {
	api := s.nodeReadAPI()
	if api == nil {
		return core.RuntimeDelta{}, false, nil
	}
	return s.runtimeRead.guard.Poll(api, s.requestedNodeID())
}

func (s *viewState) commitRuntimeSnapshot(nodeID string, gen uint64, snap core.NodeRuntimeSlice, cursor uint64) bool {
	return s.runtimeRead.guard.CommitSnapshot(nodeID, gen, snap, cursor)
}

func (s *viewState) commitRuntimeDelta(nodeID string, gen uint64, delta core.RuntimeDelta) bool {
	return s.runtimeRead.guard.CommitDelta(nodeID, gen, delta)
}

func TestStageANodeReadProductionWiringRealService(t *testing.T) {
	ctx, svc, hub := newStageARealService(t, "node-prod", "prod-gpu")
	s := &viewState{ctx: ctx, service: svc, navigationViewState: navigationViewState{selected: "services"}, benchmarksViewState: benchmarksViewState{denied: map[string]bool{}}}
	s.bootstrap()
	if s.nodeReadAPI() != svc || s.nodes.setActiveNodeFn == nil {
		t.Fatal("bootstrap did not wire NodeReadAPI")
	}

	s.selectViewNode("node-prod")
	hub.emit("node-prod", remote.EventServiceUpdated, map[string]any{"service": testSvc("svc-1", "Qwen3-32B-Live", 18400)})
	hub.emit("node-prod", remote.EventJobUpdated, map[string]any{"job": testTask("job-1", "starting", "zh-core")})
	waitRealNode(t, svc, "node-prod", func(n core.NodeSnapshot) bool { return len(n.Services) == 1 && len(n.Jobs) == 1 })

	s.refreshMask(refreshCore)
	tt := newNodeReadTester(s)
	tt.Frame()
	requireTexts(t, tt, "Qwen3-32B-Live")
	requireNoTexts(t, tt, l10n.TR("services.section.discovered"), l10n.TR("nodes.lib.offline_strip"))
	requireRole(t, tt, ui.RoleButton, queueLabel(1, 0))

	hub.emit("node-prod", remote.EventJobProgress, map[string]any{
		"job_id": "job-1", "run_id": "run-prod-77", "progress": core.RunProgress{Done: 1, Total: ptr(int64(4)), CurrentCaseId: ptr("c1")},
	})
	hub.emit("node-prod", remote.EventServiceUpdated, map[string]any{"service": testSvc("svc-2", "Llama-70B-Live", 18401)})
	hub.emit("node-prod", remote.EventJobUpdated, map[string]any{"job": testTask("job-2", "queued", "zh-svg-pelican")})
	waitRealNode(t, svc, "node-prod", func(n core.NodeSnapshot) bool {
		return len(n.Services) == 2 && len(n.Jobs) == 2 && n.Jobs[1].Task.State == "running" && n.Jobs[1].Task.RunId != nil
	})

	s.pollRuntimeSliceSerialized()
	tt.Frame()
	requireTexts(t, tt, "Qwen3-32B-Live", "Llama-70B-Live")
	requireQueuePopover(t, tt, 1, 1, "zh-core")
}

func TestStageANodeReadDeterministicRefreshCommitDoesNotSnapBackAfterSwitch(t *testing.T) {
	ctx, svc, hub := newStageARealService(t, "node-remote", "remote-gpu")
	hub.emit("node-remote", remote.EventServiceUpdated, map[string]any{"service": testSvc("svc-rem", "Qwen3-32B-Remote-Only", 18500)})
	waitRealNode(t, svc, "node-remote", func(n core.NodeSnapshot) bool { return len(n.Services) == 1 })

	s := newStageARealViewState(ctx, svc)
	uiQ := make(chan func(), 64)
	s.updateWindow = func(fn func()) {
		select {
		case uiQ <- fn:
		case <-ctx.Done():
		}
	}

	s.bootstrap()
	drainQueuedUI(uiQ)
	s.selectViewNode("node-remote")
	for end := time.Now().Add(2 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		drainQueuedUI(uiQ)
		if cur, ok := s.runtimeRead.guard.CurrentFor("node-remote"); ok && len(cur.Services) == 1 {
			break
		}
	}
	tt := newNodeReadTester(s)
	tt.Frame()
	requireTexts(t, tt, "Qwen3-32B-Remote-Only")

	// Start a background refresh capturing remote node; let it enqueue its commit onto uiQ
	// WITHOUT executing it yet. Also capture stale selection & nodeStateSnapshot before switching.
	staleNode, staleGen := s.selectionForRead()
	staleSnap := s.captureNodeStateSnapshot(false)
	refreshDone := make(chan struct{})
	go func() {
		defer close(refreshDone)
		s.refreshMask(refreshCore)
	}()
	<-refreshDone

	// User explicitly switches to local via production entry BEFORE stale commits run on UI thread.
	s.selectViewNode(core.LocalNodeID)
	if staleCommit := s.captureRuntimeReadLocked(staleNode, staleGen); staleCommit.valid {
		t.Fatalf("stale BeginRead/captureRuntimeReadLocked should be rejected after switch: %+v", staleCommit)
	}
	if s.runtimeRead.guard.ActiveNode() != core.LocalNodeID {
		t.Fatalf("stale BeginRead hijacked guard: got %q, want %q", s.runtimeRead.guard.ActiveNode(), core.LocalNodeID)
	}
	s.applyNodeStateSnapshot(staleSnap)

	// Drain all queued UI commits (including stale remote refreshMask commit + fresh local refresh).
	for end := time.Now().Add(2 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		drainQueuedUI(uiQ)
		if s.activeNodeID() != core.LocalNodeID || s.runtimeRead.guard.ActiveNode() != core.LocalNodeID {
			t.Fatalf("snapped back during commit drain: active=%q guard=%q", s.activeNodeID(), s.runtimeRead.guard.ActiveNode())
		}
		if cur, ok := s.runtimeRead.guard.CurrentFor(core.LocalNodeID); ok && len(cur.Services) == 0 {
			break
		}
	}
	drainQueuedUI(uiQ)

	if s.activeNodeID() != core.LocalNodeID || s.runtimeRead.guard.ActiveNode() != core.LocalNodeID {
		t.Fatalf("expected local after stale commit drain: active=%q guard=%q", s.activeNodeID(), s.runtimeRead.guard.ActiveNode())
	}
	if slice := s.activeRuntimeSlice(); slice.NodeID != core.LocalNodeID || len(slice.Services) != 0 {
		t.Fatalf("expected clean local slice with 0 remote services, got %+v", slice)
	}
	tt.Frame()
	requireTexts(t, tt, l10n.TR("services.section.discovered"))
	requireNoTexts(t, tt, "Qwen3-32B-Remote-Only")
}

func TestStageANodeReadAsyncEventBusRapidSwitchZeroSnapBack(t *testing.T) {
	ctx, svc, hub := newStageARealService(t, "node-stress", "stress-gpu")
	hub.emit("node-stress", remote.EventServiceUpdated, map[string]any{"service": testSvc("svc-0", "Remote-Stress-0", 18600)})
	waitRealNode(t, svc, "node-stress", func(n core.NodeSnapshot) bool { return len(n.Services) == 1 })

	s := newStageARealViewState(ctx, svc)
	type uiTask struct {
		fn   func()
		done chan struct{}
	}
	uiCh := make(chan uiTask, 512)
	uiStop := make(chan struct{})
	s.updateWindow = func(fn func()) {
		select {
		case uiCh <- uiTask{fn: fn}:
		case <-uiStop:
		case <-ctx.Done():
		}
	}
	runOnUI := func(fn func()) {
		done := make(chan struct{})
		uiCh <- uiTask{fn: fn, done: done}
		<-done
	}

	var expectedMu sync.Mutex
	expectedActive := core.LocalNodeID
	var snapBacks, guardHijacks atomic.Int64
	uiDone := make(chan struct{})
	go func() {
		defer close(uiDone)
		for {
			select {
			case <-uiStop:
				return
			case task := <-uiCh:
				task.fn()
				if task.done != nil {
					close(task.done)
					continue
				}
				expectedMu.Lock()
				want := expectedActive
				expectedMu.Unlock()
				if s.activeNodeID() != want {
					snapBacks.Add(1)
				}
				if s.runtimeRead.guard.ActiveNode() != want {
					guardHijacks.Add(1)
				}
			}
		}
	}()

	wake, off, cursor := svc.Bus.Subscribe()
	busStop := make(chan struct{})
	busDone := make(chan struct{})
	go func() {
		defer close(busDone)
		defer off()
		s.bootstrap()
		s.refreshMask(refreshCore)
		for {
			select {
			case <-busStop:
				return
			case <-wake:
				var ok bool
				cursor, ok = s.handleEventBusWake(ctx, cursor)
				if !ok {
					return
				}
			}
		}
	}()
	for end := time.Now().Add(3 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		var loaded bool
		runOnUI(func() { loaded = s.loaded && len(s.nodes.snapshots) >= 2 })
		if loaded {
			break
		}
	}

	prodStop := make(chan struct{})
	prodDone := make(chan struct{})
	go func() {
		defer close(prodDone)
		for i := 1; ; i++ {
			select {
			case <-prodStop:
				return
			default:
				hub.emit("node-stress", remote.EventServiceUpdated, map[string]any{
					"service": testSvc("svc-0", fmt.Sprintf("Remote-Stress-%d", i), 18600),
				})
				time.Sleep(2 * time.Millisecond)
			}
		}
	}()

	lastTarget := core.LocalNodeID
	for i := range 30 {
		target := "node-stress"
		if i%2 == 1 {
			target = core.LocalNodeID
		}
		lastTarget = target
		runOnUI(func() {
			expectedMu.Lock()
			expectedActive = target
			expectedMu.Unlock()
			s.selectViewNode(target)
		})
		time.Sleep(3 * time.Millisecond)
	}

	close(prodStop)
	<-prodDone
	close(busStop)
	<-busDone
	for end := time.Now().Add(3 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		var settled bool
		runOnUI(func() {
			_, ok := s.runtimeRead.guard.CurrentFor(lastTarget)
			settled = ok && s.activeNodeID() == lastTarget && s.runtimeRead.guard.ActiveNode() == lastTarget
		})
		if settled {
			break
		}
	}
	var finalActive, finalGuard string
	var finalSlice core.NodeRuntimeSlice
	runOnUI(func() {
		finalActive = s.activeNodeID()
		finalGuard = s.runtimeRead.guard.ActiveNode()
		finalSlice = s.activeRuntimeSlice()
		tt := newNodeReadTester(s)
		tt.Frame()
		if lastTarget == core.LocalNodeID {
			requireTexts(t, tt, l10n.TR("services.section.discovered"))
		}
	})
	close(uiStop)
	<-uiDone

	if snapBacks.Load() != 0 || guardHijacks.Load() != 0 {
		t.Fatalf("detected snap-backs during 30 rapid switches: ui=%d guard=%d", snapBacks.Load(), guardHijacks.Load())
	}
	if finalActive != lastTarget || finalGuard != lastTarget {
		t.Fatalf("final state mismatch: active=%q guard=%q want=%q", finalActive, finalGuard, lastTarget)
	}
	if lastTarget == core.LocalNodeID && len(finalSlice.Services) != 0 {
		t.Fatalf("expected 0 local services at end, got %+v", finalSlice.Services)
	}
}
