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
	s.nodes.snapshots = []core.NodeSnapshot{
		{Record: core.NodeRecord{NodeID: core.LocalNodeID}, Online: true},
		{Record: core.NodeRecord{NodeID: "node-remote-1"}, Online: true},
	}
	s.nodes.activeID = core.LocalNodeID
	s.speed = &speedWorkspace{
		current: &speedTask{
			id:     "remote-speed-1",
			nodeID: "node-remote-1",
			stage:  speedMeasuring,
		},
	}

	if s.localSpeedCurrent() != nil {
		t.Fatal("localSpeedCurrent returned a remote speed task")
	}
	if s.activeSpeedCurrent() != nil {
		t.Fatal("activeSpeedCurrent returned remote speed task while viewing local node")
	}
	if q := s.queueActivity(); q.active() {
		t.Fatalf("remote speed task leaked into local queueActivity: %+v", q)
	}
	if s.roundWorkActive() {
		t.Fatal("remote speed task blocked local roundWorkActive")
	}
	if _, ok := s.unlistedCurrentSpeedTask(); ok {
		t.Fatal("remote speed task leaked into local unlistedCurrentSpeedTask")
	}
	if s.hasActiveBenchmarkFlow() {
		t.Fatal("remote speed task leaked into local hasActiveBenchmarkFlow")
	}

	// Switching to the owning remote node still surfaces the active remote speed task.
	s.nodes.activeID = "node-remote-1"
	if s.activeSpeedCurrent() == nil || s.activeSpeedCurrent().id != "remote-speed-1" {
		t.Fatal("activeSpeedCurrent lost remote speed task when viewing owning node")
	}
	if !s.hasActiveBenchmarkFlow() {
		t.Fatal("hasActiveBenchmarkFlow should be true on owning remote node")
	}
}

func TestResetTargetTransientSelectionsClosesDrawersAndConfirmations(t *testing.T) {
	s := &viewState{}
	s.serviceParams.open = true
	s.serviceUsage.open = true
	s.extCheckDialog.open = true
	s.standalone.drawerOpen = true
	s.pendingDeletePreset = &core.ServicePreset{Model: "m", Engine: "e", PresetName: "fast"}
	s.pendingDestructive = destructiveRequest{kind: string(destructiveDeletePreset), id: "x"}
	s.resumeSource = &core.RunSummary{RunId: "r1"}
	s.cleanArtifactsConfirm = true
	s.nodes.cleanNodeConfirm = true
	s.nodes.logOpen = true
	s.probingReuse = true
	s.sweep = &sweepLauncher{confirmServices: []string{"svc-1"}}

	s.resetTargetTransientSelections()

	if s.serviceParams.open || s.serviceUsage.open || s.extCheckDialog.open || s.standalone.drawerOpen ||
		s.pendingDeletePreset != nil || s.pendingDestructive.kind != "" || s.resumeSource != nil ||
		s.cleanArtifactsConfirm || s.nodes.cleanNodeConfirm || s.nodes.logOpen ||
		s.probingReuse || len(s.sweep.confirmServices) != 0 {
		t.Fatalf("resetTargetTransientSelections left transient UI open: params=%v usage=%v ext=%v standalone=%v del=%v destr=%v resume=%v clean=%v cleanNode=%v log=%v probe=%v sweep=%v",
			s.serviceParams.open, s.serviceUsage.open, s.extCheckDialog.open, s.standalone.drawerOpen,
			s.pendingDeletePreset != nil, s.pendingDestructive.kind, s.resumeSource != nil,
			s.cleanArtifactsConfirm, s.nodes.cleanNodeConfirm, s.nodes.logOpen, s.probingReuse, s.sweep.confirmServices)
	}
}

func TestOpenRemoteServiceLogIgnoresStaleAsyncResponse(t *testing.T) {
	s := &viewState{}
	s.nodes.snapshots = []core.NodeSnapshot{
		{Record: core.NodeRecord{NodeID: "node-1"}, Online: true},
	}
	s.nodes.activeID = "node-1"
	var uiMu sync.Mutex
	updates := make(chan struct{}, 4)
	s.updateWindow = func(fn func()) {
		uiMu.Lock()
		fn()
		uiMu.Unlock()
		updates <- struct{}{}
	}
	releaseFirst := make(chan struct{})
	firstStarted := make(chan struct{})

	s.nodes.fetchRemoteServiceLogs = func(nodeID, serviceID string) (string, *core.ApiError) {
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
	rec := core.SweepRecord{ID: "sw-1", NodeID: "node-remote-1"}
	item := core.SweepItem{
		SweepPlanItem: core.SweepPlanItem{
			Status: core.SweepItemDone,
			Request: core.StandaloneStartRequest{
				Model:     "Qwen3",
				Engine:    "llama-cpp",
				ExtraArgs: []string{"-C", "0xff"},
			},
		},
	}
	saved, needConfirm, errMsg := s.saveSweepItemAsPreset(rec, item, "fast", false)
	if saved || needConfirm || errMsg == "" {
		t.Fatalf("expected remote sweep preset with -C rejected, got saved=%v confirm=%v err=%q", saved, needConfirm, errMsg)
	}
}

func TestBuildSweepShareCardUsesStrictWeakOrdering(t *testing.T) {
	rate90, rate80 := 0.90, 0.80
	spd10, spd50, spd30 := 10.0, 50.0, 30.0
	rec := core.SweepRecord{
		ID:     "sw-order",
		Bundle: "zh-core",
		Base:   core.StandaloneStartRequest{Model: "Qwen3-8B", Engine: "llama-cpp"},
		Items: []core.SweepItem{
			{
				SweepPlanItem: core.SweepPlanItem{Index: 0, Status: core.SweepItemDone, Request: core.StandaloneStartRequest{Model: "Qwen3-8B", Engine: "llama-cpp", ContextSize: 4096}},
				Metrics:       &core.ReportCompareMetrics{Rate: nil, DecodeTokensPerSecond: &spd30},
			},
			{
				SweepPlanItem: core.SweepPlanItem{Index: 1, Status: core.SweepItemDone, Request: core.StandaloneStartRequest{Model: "Qwen3-8B", Engine: "llama-cpp", ContextSize: 8192}},
				Metrics:       &core.ReportCompareMetrics{Rate: &rate80, DecodeTokensPerSecond: &spd50},
			},
			{
				SweepPlanItem: core.SweepPlanItem{Index: 2, Status: core.SweepItemDone, Request: core.StandaloneStartRequest{Model: "Qwen3-8B", Engine: "llama-cpp", ContextSize: 16384}},
				Metrics:       &core.ReportCompareMetrics{Rate: &rate90, DecodeTokensPerSecond: &spd10},
			},
		},
	}

	// Verify ordering is independent of input permutation (strict weak ordering: 90% > 80% > nil).
	perms := [][]int{{0, 1, 2}, {2, 1, 0}, {1, 0, 2}, {0, 2, 1}}
	var want []string
	for _, perm := range perms {
		r := rec
		r.Items = []core.SweepItem{rec.Items[perm[0]], rec.Items[perm[1]], rec.Items[perm[2]]}
		spec := buildSweepShareCard("en", r)
		var order []string
		for _, e := range spec.Entries {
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
			t.Fatalf("non-transitive sweep share card ordering: perm=%v got=%v want=%v", perm, order, want)
		}
	}
	if !slices.Equal(want, []string{"90", "80", "nil"}) {
		t.Fatalf("unexpected sweep share card score ordering: %v", want)
	}
}

func TestWorkAsForNodeSuppressesErrorAndToastAfterNodeSwitch(t *testing.T) {
	s := &viewState{selected: "benchmarks"}
	s.nodes.snapshots = []core.NodeSnapshot{
		{Record: core.NodeRecord{NodeID: "node-a"}, Online: true},
		{Record: core.NodeRecord{NodeID: "node-b"}, Online: true},
	}
	s.nodes.activeID = "node-a"

	var uiMu sync.Mutex
	done := make(chan struct{}, 2)
	s.updateWindow = func(fn func()) {
		uiMu.Lock()
		fn()
		uiMu.Unlock()
		done <- struct{}{}
	}
	release := make(chan struct{})
	started := make(chan struct{})

	// 1. Failing action started on node-a, user switches to node-b before it returns.
	s.workAsForNode("start-remote-candidate", "node-a", func() (string, *core.ApiError) {
		close(started)
		<-release
		return "", core.Err("remote_failed")
	})
	<-started
	uiMu.Lock()
	s.nodes.activeID = "node-b"
	uiMu.Unlock()
	close(release)
	<-done

	uiMu.Lock()
	if s.busy || s.failure != nil || s.failurePage != "" {
		t.Fatalf("node-a failure leaked onto node-b: busy=%v failure=%v page=%q", s.busy, s.failure, s.failurePage)
	}
	uiMu.Unlock()

	// 2. Succeeding action started on node-a, user switches to node-b before toast fires.
	release2 := make(chan struct{})
	started2 := make(chan struct{})
	uiMu.Lock()
	s.nodes.activeID = "node-a"
	s.pendingToasts = nil
	uiMu.Unlock()
	s.workAsForNode("start-remote-candidate", "node-a", func() (string, *core.ApiError) {
		close(started2)
		<-release2
		return "Run started on A", nil
	})
	<-started2
	uiMu.Lock()
	s.nodes.activeID = "node-b"
	uiMu.Unlock()
	close(release2)
	<-done

	uiMu.Lock()
	if s.busy || len(s.pendingToasts) != 0 {
		t.Fatalf("node-a toast leaked onto node-b: busy=%v toasts=%+v", s.busy, s.pendingToasts)
	}
	uiMu.Unlock()
}
