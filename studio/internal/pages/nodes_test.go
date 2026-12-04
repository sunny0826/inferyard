package pages

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/inferyard"
	"inferyard/studio/internal/l10n"
	"inferyard/studio/internal/remote"
)

func remoteFormTestState(page string, online bool) *viewState {
	s := readyState(page)
	s.nodes.activeID = "node-a"
	s.nodes.snapshots = []core.NodeSnapshot{{
		Record: core.NodeRecord{NodeID: "node-a", DisplayName: "Linux GPU", Platform: "linux/amd64"}, Online: online,
	}}
	s.nodes.reportsLoaded = true
	return s
}

func TestNodeManagementUsesSharedProductionOverlays(t *testing.T) {
	s := remoteFormTestState("library", true)
	remoteNode := s.nodes.snapshots[0]
	s.nodes.snapshots = append([]core.NodeSnapshot{{
		Record: core.NodeRecord{NodeID: core.LocalNodeID, DisplayName: "Desk Mac"}, Online: true,
	}}, remoteNode)
	s.nodes.tunnels = []remote.TunnelInfo{{NodeID: "node-a", TunnelID: "mapped-service"}}
	s.nodes.unifiedReports = []core.UnifiedReportSummary{{NodeID: "node-a", IsRemote: true, NodeName: "Linux GPU"}}
	updates := make(chan func(), 2)
	s.updateWindow = func(update func()) { updates <- update }
	s.nodes.setActiveNodeFn = func(string) *core.ApiError { return nil }
	s.nodes.renameNodeFn = func(id, name string) (core.NodeRecord, *core.ApiError) {
		return core.NodeRecord{NodeID: id, DisplayName: name}, nil
	}
	var removal core.NodeRemoveOptions
	var removedID string
	s.nodes.removeNodeFn = func(id string, opts core.NodeRemoveOptions) *core.ApiError {
		removal, removedID = opts, id
		return nil
	}

	tt := ui.NewTester(s.view, 1280, 1100)
	tt.Frame()
	click(t, tt, l10n.TR("nodes.switcher.list_aria"))
	tt.Frame()
	if !s.nodes.switcherOpen || !tt.HasText(l10n.TRf("nodes.popover.summary", "online", 2, "total", 2)) {
		t.Fatal("switcher didn't reflect the current node snapshots")
	}
	if _, ok := tt.AccessByRole(ui.RoleButton, l10n.TR("nodes.action.remove")+" · Desk Mac"); ok {
		t.Fatal("local node offered a remove action")
	}

	for _, target := range []struct{ id, oldName, newName string }{
		{core.LocalNodeID, "Desk Mac", "Office Mac"},
		{"node-a", "Linux GPU", "Bench GPU"},
	} {
		if !s.nodes.switcherOpen {
			click(t, tt, l10n.TR("nodes.switcher.list_aria"))
			tt.Frame()
		}
		click(t, tt, l10n.TR("nodes.action.config")+" · "+target.oldName)
		tt.Frame()
		if !s.nodes.configOpen || s.nodes.configNodeID != target.id {
			t.Fatalf("opened the wrong node config: %q", s.nodes.configNodeID)
		}
		s.nodes.configNameDraft = target.newName
		tt.Frame()
		settleMotion(tt)
		click(t, tt, l10n.TR("nodes.config.rename_save"))
		waitNodeViewUpdates(t, updates)
		node, _ := s.findNode(target.id)
		if node.Record.DisplayName != target.newName {
			t.Fatalf("rename did not update node %s: %q", target.id, node.Record.DisplayName)
		}
		s.nodes.configOpen = false
		tt.Frame()
	}
	if s.nodes.tunnels[0].NodeName != "Bench GPU" || s.nodes.unifiedReports[0].NodeName != "Bench GPU" {
		t.Fatal("rename didn't reach both tunnel and unified report labels")
	}

	click(t, tt, l10n.TR("nodes.switcher.list_aria"))
	tt.Frame()
	click(t, tt, l10n.TR("nodes.action.remove")+" · Bench GPU")
	tt.Frame()
	if !s.nodes.removeOpen || !tt.HasText(l10n.TR("nodes.remove.impact_active")) ||
		!tt.HasText(l10n.TRf("nodes.remove.impact_tunnels", "count", 1)) {
		t.Fatal("remove confirmation omitted active view or tunnel impact")
	}
	cacheLabel := l10n.TRf("nodes.remove.clean_reports", "count", 1)
	if s.nodes.removeCleanCache || !tt.HasText(cacheLabel) {
		t.Fatal("remove confirmation must offer an unchecked cache option")
	}
	click(t, tt, cacheLabel)
	click(t, tt, l10n.TR("nodes.remove.confirm"))
	waitNodeViewUpdates(t, updates)
	if removedID != "node-a" || !removal.CleanCachedReports || s.nodes.removeOpen || s.nodes.activeID != core.LocalNodeID {
		t.Fatalf("remove target=%q, options=%+v, active=%q", removedID, removal, s.nodes.activeID)
	}
}

func waitNodeViewUpdates(t *testing.T, updates <-chan func()) {
	t.Helper()
	for i := 0; i < 2; i++ {
		select {
		case update := <-updates:
			update()
		case <-time.After(time.Second):
			t.Fatal("node action did not finish")
		}
	}
}

func TestRemoteLibraryReadsSnapshotsAcrossThreeTabs(t *testing.T) {
	s := remoteFormTestState("library", true)
	s.libraryTab = libraryTabRecommended
	node := &s.nodes.snapshots[0]
	node.DeviceSnapshot.Snapshot = json.RawMessage(`{"hardware":{"memory_total_bytes":68719476736,"gpu":{"devices":[{"memory_total_bytes":25769803776}]}},"starter_recommendation":{"definition":"starter-recommendation.v1","status":"recommended","engine":"llama-cpp","model_id":"model-qwen3-4b-q4km","model_title":"Remote recommendation","model_format":"gguf"}}`)
	node.AssetsSnapshot.Snapshot = json.RawMessage(`{"definition":"asset-scan.v1","models":[{"path":"/srv/models/custom.gguf","name":"Remote installed model","format":"gguf","available":true}],"engines":[{"path":"/srv/engines/llama-server","family":"llama-cpp","version":"b8000","distribution":"b8000-cuda","install_mode":"binary","managed":true,"deletable":true,"modified_ns":0}],"roots":[{"path":"/srv/models","kind":"models","disk_usage_bytes":4000,"disk_free_bytes":999999999}],"model_requests_sent":0}`)
	node.Downloads = []core.RemoteDownloadTask{{TaskID: "remote-1", Title: "Remote transfer", State: "downloading", DownloadedBytes: 1000, TotalBytes: 2000}}
	updates := make(chan func(), 2)
	s.updateWindow = func(update func()) { updates <- update }
	var requested core.NodeDownloadStartRequest
	var target string
	s.nodes.startDownloadFn = func(_ context.Context, id string, req core.NodeDownloadStartRequest) (core.RemoteDownloadTask, *core.ApiError) {
		target, requested = id, req
		return core.RemoteDownloadTask{TaskID: "new-transfer", State: "queued"}, nil
	}
	s.nodes.engineUpdates = map[string]core.EngineUpdatesStatus{
		node.Record.NodeID: {
			State:          core.EngineUpdateCheckReady,
			UpdatableCount: 1,
			Updates: map[string]core.EngineUpdateInfo{
				"llama-cpp · b8000": {
					Engine: "llama-cpp · b8000", Family: "llama-cpp", InstalledVersion: "b8000",
					LatestVersion: "b9999", DownloadURL: "https://example.invalid/llama.tar.gz",
					Action: core.EngineUpdateActionDownload, HasUpdate: true,
				},
			},
		},
	}
	tt := ui.NewTester(s.view, 1280, 1800)
	tt.Frame()
	if !tt.HasText("Remote recommendation") || !tt.HasText("Remote transfer") {
		t.Fatal("recommended tab did not render the active machine's snapshot and download")
	}
	click(t, tt, l10n.TRf("nodes.lib.rec_cta", "node", node.Record.DisplayName))
	waitNodeViewUpdates(t, updates)
	if target != node.Record.NodeID || requested.Kind != "model" || requested.SourceURL == "" || requested.Title != "Remote recommendation" {
		t.Fatalf("recommended download routed incorrectly: node=%q request=%+v", target, requested)
	}
	click(t, tt, l10n.TR("library.tab.models"))
	tt.Frame()
	if s.libraryTab != libraryTabModels || !tt.HasText("Remote installed model") || !tt.HasText("/srv/models") || !tt.HasText(l10n.TR("nodes.lib.fit.vram")) {
		t.Fatal("model tab did not render remote storage, models and hardware fit")
	}
	click(t, tt, l10n.TR("library.tab.engines"))
	tt.Frame()
	if s.libraryTab != libraryTabEngines || !tt.HasText("/srv/engines/llama-server") || !tt.HasText("b8000") || !tt.HasText(core.PlatformLabel("linux/amd64")) {
		t.Fatal("engine tab did not render installed engines, version, and target platform")
	}
	if _, hasCheck := tt.AccessByRole(ui.RoleButton, l10n.TR("models.engine.action.check_updates")); !hasCheck {
		t.Fatal("unified engine tab missing check updates button on remote node")
	}
}

func TestUnifiedReportSourceBadgeReflectsRenamedLocalMachine(t *testing.T) {
	renamed := core.UnifiedReportSummary{NodeID: core.LocalNodeID, NodeName: "Office Mac", IsRemote: false}
	if got := unifiedReportNodeName(nil, renamed); got != "Office Mac" {
		t.Fatalf("renamed local report source label = %q, want Office Mac", got)
	}
	defaultLocal := core.UnifiedReportSummary{NodeID: core.LocalNodeID, NodeName: core.LocalNodeID, IsRemote: false}
	if got := unifiedReportNodeName(nil, defaultLocal); got != l10n.TR("nodes.reports.local") {
		t.Fatalf("default local report source label = %q, want %q", got, l10n.TR("nodes.reports.local"))
	}
	if got := remoteEngineName(inferyard.ScannedEngine{Path: "/srv/engines/mlx-lm-0.25.0/installation.json"}); got != "mlx-lm-0.25.0" {
		t.Fatalf("managed venv installation engine name = %q, want mlx-lm-0.25.0", got)
	}
}

func TestRemoteBenchmarksWizardDetailContextSpeedAndOfflineReports(t *testing.T) {
	s := remoteFormTestState("benchmarks", true)
	node := &s.nodes.snapshots[0]
	node.AssetsSnapshot.Snapshot = json.RawMessage(`{"definition":"asset-scan.v1","models":[{"path":"/srv/models/Qwen3-8B.gguf","name":"Qwen3-8B","format":"gguf","size_bytes":5368709120,"context_length":131072,"available":true},{"path":"/srv/models/Qwen3-8B-HF","name":"Qwen3-8B-HF","format":"directory","context_length":131072,"available":true}],"engines":[{"path":"/srv/engines/llama-cpp-b8500/llama-server","family":"llama-cpp","version":"b8500","install_mode":"binary","managed":true,"deletable":true,"modified_ns":2},{"path":"/srv/engines/vllm-env/installation.json","family":"vllm","version":"0.8.0","install_mode":"managed_venv","managed":true,"deletable":true,"modified_ns":1}],"roots":[{"path":"/srv/models","kind":"models","disk_usage_bytes":5368709120,"disk_free_bytes":999999999}],"model_requests_sent":0}`)
	updates := make(chan func(), 4)
	s.updateWindow = func(update func()) { updates <- update }

	var gotCandNode string
	var gotCandReq core.RemoteCandidateBenchmarkRequest
	bundleName := inferyard.DefaultBundleCore
	total := int64(4)
	rss := 4294967296.0
	s.nodes.startCandidateBenchmarkFn = func(_ context.Context, nodeID string, req core.RemoteCandidateBenchmarkRequest) (core.RunTask, *core.ApiError) {
		gotCandNode, gotCandReq = nodeID, req
		task := core.RunTask{TaskId: "job-rem-1", Kind: "run", State: "running", Bundle: &bundleName}
		s.nodes.snapshots[0].Jobs = []core.RemoteNodeJob{{
			Task:     task,
			Progress: &core.RunProgress{Done: 2, Total: &total},
			Resources: []core.ResourceSample{{
				Source: core.ResourceSource{Metric: "service_rss", Unit: "bytes"},
				Seq:    1, ReadStartedNs: 10, ReadFinishedNs: 11, Value: &rss,
			}},
		}}
		return task, nil
	}
	var gotSpeedReq core.StartContextSpeedRequest
	s.nodes.startContextSpeedFn = func(_ context.Context, _ string, req core.StartContextSpeedRequest) (core.RunTask, *core.ApiError) {
		gotSpeedReq = req
		return core.RunTask{
			TaskId: "job-spd-1", Kind: "context_speed", State: "running",
			ContextSpeed: &core.ContextSpeedTask{
				DisplayModel: req.Model, DisplayEngine: req.Engine,
				Model: req.Model, Engine: req.Engine, Context: req.Context,
				Stage: "measuring", Completed: 3,
			},
		}, nil
	}

	tt := ui.NewTester(s.view, 1280, 1500)
	tt.Frame()

	// 1. Open unified New Benchmark wizard on remote node and launch candidate_run -> enters unified detailView.
	click(t, tt, l10n.TR("benchmarks.action.new"))
	tt.Frame()
	if !s.benchFlowOpen || !tt.HasText(inferyard.DefaultBundleCore) {
		t.Fatalf("unified remote benchmark wizard did not open: %v", tt.Texts())
	}
	click(t, tt, l10n.TR("dashboard.candidate.start"))
	waitNodeViewUpdates(t, updates)
	tt.Frame()
	if gotCandNode != "node-a" || gotCandReq.ModelName != "Qwen3-8B" || s.detailID != "job-rem-1" || !tt.HasText("job-rem-1") {
		t.Fatalf("remote candidate_run did not enter unified detailView: node=%q req=%+v detailID=%q", gotCandNode, gotCandReq, s.detailID)
	}

	// 2. Context Speed: managed_venv (vllm) is blocked; binary llama-cpp launches and renders 5-step progress.
	s.nodes.snapshots[0].Jobs = nil
	s.openRemoteNewBenchmark()
	s.speed.selected = true
	s.speed.typeTab, s.speed.typeTabSeen = 1, 1
	s.model = "Qwen3-8B-HF"
	s.engine = "vllm · 0.8.0"
	tt.Frame()
	if !tt.HasText(l10n.TR("speed.block.local_engine")) {
		t.Fatalf("expected managed_venv engine to be blocked for Context Speed: %v", tt.Texts())
	}
	s.model = "Qwen3-8B"
	s.engine = "llama-cpp · b8500"
	tt.Frame()
	click(t, tt, l10n.TR("speed.action.start"))
	waitNodeViewUpdates(t, updates)
	tt.Frame()
	if gotSpeedReq.Context != inferyard.ContextSpeed64K || s.speed.current == nil || s.speed.current.completed != 3 {
		t.Fatalf("remote Context Speed did not enter speedTaskView with completed=3: req=%+v cur=%+v", gotSpeedReq, s.speed.current)
	}

	// 3. Offline remote report hides Resume/Rerun buttons, and manual sync button is gone.
	s.selected = "reports"
	s.nodes.unifiedReports = []core.UnifiedReportSummary{{
		ReportSummary: core.ReportSummary{ReportId: "rep-off"},
		ReportRef:     "remote://node-a/rep-off",
		NodeID:        "node-a", NodeName: "Linux GPU",
		IsRemote: true, SourceOnline: false, CanResume: true, CanRerun: true,
	}}
	tt.Frame()
	if _, hasSync := tt.AccessByRole(ui.RoleButton, l10n.TR("nodes.reports.sync")); hasSync {
		t.Fatal("manual report sync button must be removed")
	}
	if _, hasRerun := tt.AccessByRole(ui.RoleButton, l10n.TR("nodes.reports.rerun")); hasRerun {
		t.Fatal("offline remote report must hide rerun button")
	}
}

func TestNodeSwitcherPopoverAlignsColumnsAndAvoidsDuplicateLocalLabel(t *testing.T) {
	previous := core.Version
	core.Version = "0.0.27"
	t.Cleanup(func() { core.Version = previous })

	latency := 6
	s := readyState("library")
	s.nodes.activeID = core.LocalNodeID
	s.nodes.snapshots = []core.NodeSnapshot{
		{
			Record: core.NodeRecord{
				NodeID:          core.LocalNodeID,
				OS:              "darwin",
				Platform:        "darwin/arm64",
				HardwareSummary: "Apple M4 · 16GB RAM",
				CLIVersion:      "0.0.27",
			},
			Online: true,
		},
		{
			Record: core.NodeRecord{
				NodeID:          "node-omarchy",
				DisplayName:     "omarchy",
				OS:              "linux",
				Platform:        "linux/amd64",
				HardwareSummary: "NVIDIA GeForce MX550 2GB · 39GB RAM",
				CLIVersion:      "0.0.27",
			},
			Online:    true,
			LatencyMS: &latency,
		},
	}
	s.nodes.reportsLoaded = true

	tt := ui.NewTester(s.view, 1280, 1100)
	tt.Frame()
	click(t, tt, l10n.TR("nodes.switcher.list_aria"))
	tt.Frame()
	settleMotion(tt)

	localName := l10n.TR("nodes.role.local")
	localLabelCount := 0
	for _, txt := range tt.Texts() {
		if txt == localName {
			localLabelCount++
		}
	}
	// Once on the sidebar trigger card and once as the local row title; must not repeat in the status column.
	if localLabelCount != 2 {
		t.Fatalf("expected %q to appear 2 times (trigger + row title), got %d in %v", localName, localLabelCount, tt.Texts())
	}

	assertRectAligned := func(label string, a, b ui.Rect) {
		t.Helper()
		if a.X != b.X || a.W != b.W {
			t.Fatalf("%s misaligned between rows: local=%+v remote=%+v", label, a, b)
		}
	}
	findRequired := func(label string) ui.Rect {
		t.Helper()
		rect, ok := tt.Find(label)
		if !ok {
			t.Fatalf("missing element %q", label)
		}
		return rect
	}

	assertRectAligned("selectBtn",
		findRequired(l10n.TR("nodes.action.switch")+" · "+localName),
		findRequired(l10n.TR("nodes.action.switch")+" · omarchy"),
	)
	assertRectAligned("checkBtn",
		findRequired(l10n.TR("nodes.action.check")+" · "+localName),
		findRequired(l10n.TR("nodes.action.check")+" · omarchy"),
	)
	assertRectAligned("configBtn",
		findRequired(l10n.TR("nodes.action.config")+" · "+localName),
		findRequired(l10n.TR("nodes.action.config")+" · omarchy"),
	)
	remoteName := findRequired("omarchy")
	remoteHW := findRequired("NVIDIA GeForce MX550 2GB · 39GB RAM")
	if remoteHW.X != remoteName.X {
		t.Fatalf("remote row text left edges misaligned: remoteName=%+v remoteHW=%+v", remoteName, remoteHW)
	}

	// Switch active node to remote so local hardware text appears exclusively inside the popover,
	// confirming local subtitle aligns with the machine-name column even without a duplicate Apple GPU icon.
	s.nodes.activeID = "node-omarchy"
	tt.Frame()
	localHW := findRequired("Apple M4 · 16GB RAM")
	localTitle := findRequired(localName)
	if localHW.X != localTitle.X || localHW.X != remoteName.X {
		t.Fatalf("local popover text left edges misaligned: localTitle=%+v localHW=%+v remoteName=%+v", localTitle, localHW, remoteName)
	}
	s.nodes.activeID = core.LocalNodeID
	tt.Frame()

	// Renamed local node keeps its role tag, and an outdated remote node's upgrade button keeps all rows aligned.
	s.nodes.snapshots[0].Record.DisplayName = "Desk Mac"
	s.nodes.snapshots[1].Record.CLIVersion = "0.0.26"
	tt.Frame()
	if !tt.HasText(localName) {
		t.Fatalf("renamed local node should still display %q role label in popover", localName)
	}
	assertRectAligned("selectBtn(with upgrade)",
		findRequired(l10n.TR("nodes.action.switch")+" · Desk Mac"),
		findRequired(l10n.TR("nodes.action.switch")+" · omarchy"),
	)
	assertRectAligned("checkBtn(with upgrade)",
		findRequired(l10n.TR("nodes.action.check")+" · Desk Mac"),
		findRequired(l10n.TR("nodes.action.check")+" · omarchy"),
	)
	assertRectAligned("configBtn(with upgrade)",
		findRequired(l10n.TR("nodes.action.config")+" · Desk Mac"),
		findRequired(l10n.TR("nodes.action.config")+" · omarchy"),
	)
}


