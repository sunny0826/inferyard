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
	node := &s.nodes.snapshots[0]
	node.DeviceSnapshot.Snapshot = json.RawMessage(`{"hardware":{"memory_total_bytes":68719476736,"gpu":{"devices":[{"memory_total_bytes":25769803776}]}},"starter_recommendation":{"definition":"starter-recommendation.v1","status":"recommended","engine":"llama-cpp","model_id":"model-qwen3-4b-q4km","model_title":"Remote recommendation","model_format":"gguf"}}`)
	node.AssetsSnapshot.Snapshot = json.RawMessage(`{"definition":"asset-scan.v1","models":[{"path":"/srv/models/custom.gguf","name":"Remote installed model","format":"gguf","available":true}],"engines":[{"path":"/srv/engines/llama-server","modified_ns":0}],"roots":[{"path":"/srv/models","kind":"models","disk_usage_bytes":4000,"disk_free_bytes":999999999}],"model_requests_sent":0}`)
	node.Downloads = []core.RemoteDownloadTask{{TaskID: "remote-1", Title: "Remote transfer", State: "downloading", DownloadedBytes: 1000, TotalBytes: 2000}}
	updates := make(chan func(), 2)
	s.updateWindow = func(update func()) { updates <- update }
	var requested core.NodeDownloadStartRequest
	var target string
	s.nodes.startDownloadFn = func(_ context.Context, id string, req core.NodeDownloadStartRequest) (core.RemoteDownloadTask, *core.ApiError) {
		target, requested = id, req
		return core.RemoteDownloadTask{TaskID: "new-transfer", State: "queued"}, nil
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
	if s.nodes.remoteTab != libraryTabModels || !tt.HasText("Remote installed model") || !tt.HasText("/srv/models") || !tt.HasText(l10n.TR("nodes.lib.fit.vram")) {
		t.Fatal("model tab did not render remote storage, models and hardware fit")
	}
	click(t, tt, l10n.TR("library.tab.engines"))
	tt.Frame()
	if s.nodes.remoteTab != libraryTabEngines || !tt.HasText("/srv/engines/llama-server") || !tt.HasText(core.PlatformLabel("linux/amd64")) {
		t.Fatal("engine tab did not render installed engines and the target platform")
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
