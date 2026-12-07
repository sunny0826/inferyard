package pages

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/remote"
)

func TestRemoveInstallationWithUndoDispatchesToastOnUIThread(t *testing.T) {
	svc, _ := newTestService(t, core.UserSettings{}, nil)
	s := readyState("engines")
	s.ctx = context.Background()
	s.service = svc
	updates := make(chan func(), 4)
	s.updateWindow = func(fn func()) { updates <- fn }

	s.removeInstallationWithUndo("/nonexistent/llama-server")
	var queued []func()
	for len(queued) < 2 {
		select {
		case fn := <-updates:
			queued = append(queued, fn)
		case <-time.After(3 * time.Second):
			t.Fatalf("timed out waiting for undo toast and work finish, got %d updates", len(queued))
		}
	}
	if len(s.pendingToasts) != 0 {
		t.Fatalf("pendingToasts mutated off UI thread before draining window updates: %+v", s.pendingToasts)
	}
	for _, fn := range queued {
		fn()
	}
	if len(s.pendingToasts) != 1 || s.pendingToasts[0].ID != "undo-remove-installation" {
		t.Fatalf("expected undo toast after draining UI updates, got %+v", s.pendingToasts)
	}
}

func TestUpdateViewIfActiveRespectsCancelledContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	s := readyState("overview")
	s.ctx = ctx
	var queued []func()
	s.updateWindow = func(fn func()) { queued = append(queued, fn) }

	ran := false
	s.updateViewIfActive(func() { ran = true })
	if len(queued) != 1 {
		t.Fatalf("expected 1 queued callback while active, got %d", len(queued))
	}
	cancel()
	queued[0]()
	if ran {
		t.Fatal("queued callback ran after context cancellation")
	}

	s.updateViewIfActive(func() { ran = true })
	if len(queued) != 1 || ran {
		t.Fatal("updateViewIfActive queued callback after context cancellation")
	}
}

func TestZeroWidthRedrawLoopsStopAfterOneShotProbe(t *testing.T) {
	var tableState pageTableState
	selectableTable(&tableState, func(i int) any { return i }, func(i int) string { return "row" })
	cols := []ui.TableColumn{{ID: "a", Title: "A", Width: 120}, {ID: "b", Title: "B", Width: 120}}

	tt := renderThemed(func(c *ui.Context) {
		ui.Box(c).Width(0).Height(0).Children(func() {
			pageTable(c, &tableState, "zero-table", cols, 1, func(int, int) { ui.Text(c, "cell") })
			panel := ui.Box(c.Key("zero-preview")).Width(0).Height(0)
			previewEntrance(c, panel)
		})
	}, 800, 600)

	tt.Frame()
	if !tableState.zeroWidthProbed || tableState.lastWinW != 800 || tableState.lastWinH != 600 {
		t.Fatalf("expected initial one-shot probe at 800x600, got probed=%v size=%.0fx%.0f", tableState.zeroWidthProbed, tableState.lastWinW, tableState.lastWinH)
	}
	for range 5 {
		tt.Frame()
	}
	if !tableState.zeroWidthProbed || tableState.lastViewportW != 0 {
		t.Fatalf("zero-width probe state corrupted: probed=%v viewportW=%v", tableState.zeroWidthProbed, tableState.lastViewportW)
	}
	tt.SetSize(960, 600)
	tt.Frame()
	if !tableState.zeroWidthProbed || tableState.lastWinW != 960 {
		t.Fatalf("window resize did not refresh zero-width probe size: size=%.0fx%.0f", tableState.lastWinW, tableState.lastWinH)
	}
}

func TestLogTailCacheThrottlesAndLoadsAsyncWithWindow(t *testing.T) {
	dir := t.TempDir()
	logPath := filepath.Join(dir, "install.log")
	if err := os.WriteFile(logPath, []byte("line1\nline2\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	s := readyState("models")
	s.ctx = context.Background()
	drain := withWindowUpdates(s, 4)

	var reads atomic.Int32
	readFn := func() (string, error) {
		reads.Add(1)
		return readLogTail(logPath, 4096), nil
	}

	for range 5 {
		text, err, loaded := s.cachedLogTail("download:t1", readFn)
		if err != nil || loaded || text != "" {
			t.Fatalf("expected pending async state before drain, got text=%q err=%v loaded=%v", text, err, loaded)
		}
	}
	drain(t, 1)
	if got := reads.Load(); got != 1 {
		t.Fatalf("expected exactly 1 async read across 5 render frames, got %d", got)
	}
	for range 5 {
		text, err, loaded := s.cachedLogTail("download:t1", readFn)
		if err != nil || !loaded || text != "line1\nline2" {
			t.Fatalf("unexpected cached tail: text=%q err=%v loaded=%v", text, err, loaded)
		}
	}
	if got := reads.Load(); got != 1 {
		t.Fatalf("expected cache hits within throttle window, got %d reads", got)
	}
}

func TestRemoteReportExclusivityAndModelEvidenceCacheAsync(t *testing.T) {
	svc, _ := newTestService(t, core.UserSettings{}, nil)
	s := readyState("reports")
	s.ctx = context.Background()
	s.service = svc
	drain := withWindowUpdates(s, 4)

	ref := "remote://node-a/missing-rep"
	for range 4 {
		if got := s.reportExclusivity(ref); got != core.ExclusivityUnknown {
			t.Fatalf("got %q, want %q", got, core.ExclusivityUnknown)
		}
	}
	drain(t, 1)
	if cached, ok := s.nodes.remoteReportExclusivities[ref]; !ok || cached != core.ExclusivityUnknown {
		t.Fatalf("negative remote exclusivity not cached: ok=%v val=%q", ok, cached)
	}
	if got := s.reportExclusivity(ref); got != core.ExclusivityUnknown {
		t.Fatalf("cached lookup = %q, want %q", got, core.ExclusivityUnknown)
	}

	engineSvc := runningStandaloneSvc("svc-1", "Qwen3-8B", "llama-cpp", "llama-cpp", 8192, 8080)
	for range 4 {
		if rec, ok := s.bestSpeedForService(engineSvc); ok || rec != nil {
			t.Fatalf("expected nil speed before async evidence finishes, got %+v", rec)
		}
	}
	drain(t, 1)
	if s.modelEvidence == nil || s.modelEvidenceLoading {
		t.Fatalf("modelEvidence did not settle after async fetch: nil=%v loading=%v", s.modelEvidence == nil, s.modelEvidenceLoading)
	}
}

func TestParseDeviceSnapshotMemoizesConcurrently(t *testing.T) {
	raw := json.RawMessage(`{"hardware":{"cpu_model":"Test Memo CPU 9999","memory_total_bytes":17179869184}}`)
	before := deviceSnapshotParseCount.Load()

	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 10 {
				snap, err := parseDeviceSnapshot(raw)
				if err != nil || snap.object("hardware").value("cpu_model") != "Test Memo CPU 9999" {
					t.Errorf("unexpected parsed snapshot: snap=%v err=%v", snap, err)
					return
				}
			}
		}()
	}
	wg.Wait()

	afterFirst := deviceSnapshotParseCount.Load()
	if afterFirst-before > 8 {
		t.Fatalf("expected bounded initial parses under contention, got %d", afterFirst-before)
	}
	for range 20 {
		if _, err := parseDeviceSnapshot(raw); err != nil {
			t.Fatal(err)
		}
	}
	if delta := deviceSnapshotParseCount.Load() - afterFirst; delta != 0 {
		t.Fatalf("expected 0 parses on warm cache hits, got %d", delta)
	}
}

func TestNodePairingAndTunnelsDispatchOffUIThread(t *testing.T) {
	s := remoteFormTestState("services", true)
	s.ctx = context.Background()
	drain := withWindowUpdates(s, 8)

	pairGate := make(chan struct{})
	s.nodes.startPairingFn = func(context.Context, remote.PairingSessionOptions) (remote.PairingSession, *core.ApiError) {
		<-pairGate
		return remote.PairingSession{FormattedCode: "123 456"}, nil
	}
	s.refreshNodePairing()
	if !s.nodes.pairingLoading || s.nodes.pairing != nil {
		t.Fatalf("refreshNodePairing should dispatch asynchronously: loading=%v pairing=%+v", s.nodes.pairingLoading, s.nodes.pairing)
	}
	close(pairGate)
	drain(t, 1)
	if s.nodes.pairingLoading || s.nodes.pairing == nil || s.nodes.pairing.FormattedCode != "123 456" {
		t.Fatalf("pairing session did not settle: loading=%v pairing=%+v", s.nodes.pairingLoading, s.nodes.pairing)
	}

	decideGate := make(chan struct{})
	s.nodes.addOpen = true
	s.nodes.setActiveNodeFn = func(string) *core.ApiError { return nil }
	s.nodes.decidePairingFn = func(d remote.PairingDecision) (core.NodeRecord, *core.ApiError) {
		<-decideGate
		return core.NodeRecord{NodeID: "node-new", DisplayName: d.DisplayName}, nil
	}
	s.submitPairingDecision(remote.PairingRequest{RequestID: "req-1", Hostname: "GPU-Box"}, remote.PairingApprove)
	if !s.busy || !s.nodes.addOpen {
		t.Fatalf("submitPairingDecision should run in background: busy=%v addOpen=%v", s.busy, s.nodes.addOpen)
	}
	close(decideGate)
	drain(t, 2)
	if s.busy || s.nodes.addOpen || s.nodes.activeID != "node-new" {
		t.Fatalf("pairing decision did not settle: busy=%v addOpen=%v active=%q", s.busy, s.nodes.addOpen, s.nodes.activeID)
	}

	openGate := make(chan struct{})
	s.nodes.openTunnelFn = func(context.Context, remote.OpenTunnelRequest) (remote.TunnelInfo, *core.ApiError) {
		<-openGate
		return remote.TunnelInfo{TunnelID: "tun-1"}, nil
	}
	s.openServiceTunnel(s.nodes.snapshots[0], runningStandaloneSvc("svc-1", "Qwen3-8B", "llama-cpp", "llama-cpp", 8192, 18080))
	if !s.busy {
		t.Fatal("openServiceTunnel should run asynchronously")
	}
	close(openGate)
	drain(t, 2)
	if s.busy || s.failure != nil {
		t.Fatalf("openServiceTunnel did not settle: busy=%v failure=%v", s.busy, s.failure)
	}

	closeGate := make(chan struct{})
	s.nodes.closeTunnelFn = func(string) *core.ApiError {
		<-closeGate
		return nil
	}
	s.closeTunnel("tun-1")
	if !s.busy {
		t.Fatal("closeTunnel should run asynchronously")
	}
	close(closeGate)
	drain(t, 2)
	if s.busy || s.failure != nil {
		t.Fatalf("closeTunnel did not settle: busy=%v failure=%v", s.busy, s.failure)
	}
}

func TestReconcileOpenedSweepsUsesPrefetchedRecord(t *testing.T) {
	svc, _ := newTestService(t, core.UserSettings{}, nil)
	s := readyState("benchmarks")
	s.ctx = context.Background()
	s.service = svc
	_ = withWindowUpdates(s, 4)

	prefetched := core.SweepRecord{
		ID: "sweep-prefetch-1", State: core.SweepStateCompleted,
		Items: []core.SweepItem{{SweepPlanItem: core.SweepPlanItem{Index: 0, Family: "llama-cpp", Status: core.SweepItemDone}}},
	}
	s.sweepResultUI().openedID = prefetched.ID
	s.setRequestedSweepID(prefetched.ID)

	ok := s.applyRefreshBatch(refreshBatch{
		epoch: s.settingsSequence(), cliGen: s.appliedCLIGen,
		sweeps: []core.SweepRecord{}, openedSweepID: prefetched.ID,
		openedSweep: prefetched, openedSweepFetched: true,
	})
	if !ok {
		t.Fatal("applyRefreshBatch unexpectedly rejected batch")
	}
	got, found := s.findSweepRecord(prefetched.ID)
	if !found || len(got.Items) != 1 || got.Items[0].Family != "llama-cpp" {
		t.Fatalf("prefetched sweep not applied: found=%v rec=%+v", found, got)
	}
}
