package pages

import (
	"encoding/json"
	"slices"
	"sync"
	"testing"

	"inferyard/studio/internal/core"
)

func TestRemoteSpeedCurrentDoesNotLeakIntoLocalViewOrQueue(t *testing.T) {
	s := &viewState{}
	s.nodes.snapshots = twoNodeSnapshots("", "node-remote-1", "", true)
	s.nodes.activeID = core.LocalNodeID
	s.speed = &speedWorkspace{current: &speedTask{id: "remote-speed-1", nodeID: "node-remote-1", stage: speedMeasuring}}

	if s.localSpeedCurrent() != nil || s.activeSpeedCurrent() != nil || s.queueActivity().active() || s.roundWorkActive() || s.hasActiveBenchmarkFlow() {
		t.Fatal("remote speed task leaked into local view or queue")
	}
	if _, ok := s.unlistedCurrentSpeedTask(); ok {
		t.Fatal("remote speed task leaked into local unlistedCurrentSpeedTask")
	}
	s.nodes.activeID = "node-remote-1"
	if s.activeSpeedCurrent() == nil || s.activeSpeedCurrent().id != "remote-speed-1" || !s.hasActiveBenchmarkFlow() {
		t.Fatal("activeSpeedCurrent / hasActiveBenchmarkFlow failed on owning remote node")
	}
}

func TestResetTargetTransientSelectionsClosesDrawersAndConfirmations(t *testing.T) {
	s := &viewState{
		servicesViewState: servicesViewState{
			serviceParams:       serviceParamsDrawerState{open: true},
			serviceUsage:        serviceUsageDrawerState{open: true},
			extCheckDialog:      extConnCheckDialogState{open: true},
			standalone:          standaloneServeState{drawerOpen: true},
			pendingDeletePreset: &core.ServicePreset{Model: "m", Engine: "e", PresetName: "fast"},
			probingReuse:        true,
		},
		overlaysViewState: overlaysViewState{
			pendingDestructive: destructiveRequest{kind: string(destructiveDeletePreset), id: "x"},
			resumeSource:       &core.RunSummary{RunId: "r1"},
		},
		settingsViewState: settingsViewState{cleanArtifactsConfirm: true},
		sweepsViewState:   sweepsViewState{sweep: &sweepLauncher{confirmServices: []string{"svc-1"}}},
		nodes:             nodeViewState{cleanNodeConfirm: true, logOpen: true},
	}
	s.resetTargetTransientSelections()
	if s.serviceParams.open || s.serviceUsage.open || s.extCheckDialog.open || s.standalone.drawerOpen ||
		s.pendingDeletePreset != nil || s.pendingDestructive.kind != "" || s.resumeSource != nil ||
		s.cleanArtifactsConfirm || s.nodes.cleanNodeConfirm || s.nodes.logOpen ||
		s.probingReuse || len(s.sweep.confirmServices) != 0 {
		t.Fatal("resetTargetTransientSelections left transient UI open")
	}
}

func TestOpenRemoteServiceLogIgnoresStaleAsyncResponse(t *testing.T) {
	s := remoteFormTestState("services", true)
	s.nodes.activeID, s.nodes.snapshots[0].Record.NodeID = "node-1", "node-1"
	var uiMu sync.Mutex
	updates := make(chan struct{}, 4)
	s.updateWindow = func(fn func()) { uiMu.Lock(); fn(); uiMu.Unlock(); updates <- struct{}{} }
	releaseFirst, firstStarted := make(chan struct{}), make(chan struct{})
	s.nodes.fetchRemoteServiceLogs = func(_, serviceID string) (string, *core.ApiError) {
		if serviceID == "svc-1" {
			close(firstStarted)
			<-releaseFirst
			return "stale logs from svc-1", nil
		}
		return "fresh logs from svc-2", nil
	}

	uiMu.Lock()
	s.openRemoteServiceLog("node-1", core.EngineState{ServiceID: "svc-1", Model: "m1"})
	uiMu.Unlock()
	<-firstStarted
	uiMu.Lock()
	s.openRemoteServiceLog("node-1", core.EngineState{ServiceID: "svc-2", Model: "m2"})
	uiMu.Unlock()
	<-updates
	close(releaseFirst)
	<-updates

	uiMu.Lock()
	got := s.nodes.logText
	uiMu.Unlock()
	if got != "fresh logs from svc-2" {
		t.Fatalf("stale async log overwrote newer dialog: got %q", got)
	}
}

func TestSaveSweepItemAsPresetEnforcesRemoteForbiddenArgs(t *testing.T) {
	s := &viewState{}
	item := core.SweepItem{SweepPlanItem: core.SweepPlanItem{
		Status:  core.SweepItemDone,
		Request: core.StandaloneStartRequest{Model: "Qwen3", Engine: "llama-cpp", ExtraArgs: []string{"-C", "0xff"}},
	}}
	if saved, needConfirm, errMsg := s.saveSweepItemAsPreset(core.SweepRecord{ID: "sw-1", NodeID: "node-remote-1"}, item, "fast", false); saved || needConfirm || errMsg == "" {
		t.Fatalf("expected remote sweep preset with -C rejected, got saved=%v confirm=%v err=%q", saved, needConfirm, errMsg)
	}
}

func TestBuildSweepShareCardUsesStrictWeakOrdering(t *testing.T) {
	item := func(idx int, ctx int64, rate *float64, dec float64) core.SweepItem {
		return core.SweepItem{
			SweepPlanItem: core.SweepPlanItem{Index: idx, Status: core.SweepItemDone, Request: core.StandaloneStartRequest{Model: "Qwen3-8B", Engine: "llama-cpp", ContextSize: ctx}},
			Metrics:       &core.ReportCompareMetrics{Rate: rate, DecodeTokensPerSecond: &dec},
		}
	}
	rec := core.SweepRecord{
		ID: "sw-order", Bundle: "zh-core", Base: core.StandaloneStartRequest{Model: "Qwen3-8B", Engine: "llama-cpp"},
		Items: []core.SweepItem{item(0, 4096, nil, 30), item(1, 8192, ptr(0.80), 50), item(2, 16384, ptr(0.90), 10)},
	}
	var want []string
	for _, perm := range [][]int{{0, 1, 2}, {2, 1, 0}, {1, 0, 2}, {0, 2, 1}} {
		r := rec
		r.Items = []core.SweepItem{rec.Items[perm[0]], rec.Items[perm[1]], rec.Items[perm[2]]}
		var order []string
		for _, e := range buildSweepShareCard("en", r).Entries {
			if e.ScorePct != nil {
				b, _ := json.Marshal(*e.ScorePct)
				order = append(order, string(b))
			} else {
				order = append(order, "nil")
			}
		}
		if want == nil {
			want = order
		} else if !slices.Equal(order, want) {
			t.Fatalf("non-transitive ordering: perm=%v got=%v want=%v", perm, order, want)
		}
	}
	if !slices.Equal(want, []string{"90", "80", "nil"}) {
		t.Fatalf("unexpected sweep share card score ordering: %v", want)
	}
}

func TestWorkAsForNodeSuppressesErrorAndToastAfterNodeSwitch(t *testing.T) {
	s := &viewState{navigationViewState: navigationViewState{selected: "benchmarks"}}
	s.nodes.snapshots = []core.NodeSnapshot{
		{Record: core.NodeRecord{NodeID: "node-a"}, Online: true},
		{Record: core.NodeRecord{NodeID: "node-b"}, Online: true},
	}
	var uiMu sync.Mutex
	done := make(chan struct{}, 2)
	s.updateWindow = func(fn func()) { uiMu.Lock(); fn(); uiMu.Unlock(); done <- struct{}{} }

	for _, tc := range []struct {
		name  string
		toast string
		err   *core.ApiError
	}{
		{"error", "", core.Err("remote_failed")},
		{"toast", "Run started on A", nil},
	} {
		release, started := make(chan struct{}), make(chan struct{})
		uiMu.Lock()
		s.nodes.activeID, s.pendingToasts, s.failure, s.failurePage = "node-a", nil, nil, ""
		uiMu.Unlock()
		s.workAsForNode("start-remote-candidate", "node-a", func() (string, *core.ApiError) {
			close(started)
			<-release
			return tc.toast, tc.err
		})
		<-started
		uiMu.Lock()
		s.nodes.activeID = "node-b"
		uiMu.Unlock()
		close(release)
		<-done

		uiMu.Lock()
		if s.busy || s.failure != nil || s.failurePage != "" || len(s.pendingToasts) != 0 {
			t.Fatalf("node-a %s leaked onto node-b: busy=%v err=%v page=%q toasts=%+v", tc.name, s.busy, s.failure, s.failurePage, s.pendingToasts)
		}
		uiMu.Unlock()
	}
}
