package pages

import (
	"context"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/l10n"
	"inferyard/studio/internal/remote"
)

func TestNodeManagementUsesSharedProductionOverlays(t *testing.T) {
	s := remoteFormTestState("overview", true)
	s.nodes.snapshots = append([]core.NodeSnapshot{{
		Record: core.NodeRecord{NodeID: core.LocalNodeID, DisplayName: "Desk Mac"}, Online: true,
	}}, s.nodes.snapshots[0])
	s.nodes.tunnels = []remote.TunnelInfo{{NodeID: "node-a", TunnelID: "mapped-service"}}
	s.nodes.unifiedReports = []core.UnifiedReportSummary{{NodeID: "node-a", IsRemote: true, NodeName: "Linux GPU"}}
	drain := withWindowUpdates(s, 2)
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

	tt := testUI(s.view, 1280, 1100)
	tt.Frame()
	click(t, tt, l10n.TR("nodes.switcher.list_aria"))
	tt.Frame()
	if !s.nodes.switcherOpen || !tt.HasText(l10n.TRf("nodes.popover.summary", "online", 2, "total", 2)) {
		t.Fatal("switcher didn't reflect the current node snapshots")
	}
	requireNoRole(t, tt, ui.RoleButton, l10n.TR("nodes.action.remove")+" · Desk Mac")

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
		drain(t, 2)
		if node, _ := s.findNode(target.id); node.Record.DisplayName != target.newName {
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
	if !s.nodes.removeOpen {
		t.Fatal("remove confirmation did not open")
	}
	requireTexts(t, tt, l10n.TR("nodes.remove.impact_active"), l10n.TRf("nodes.remove.impact_tunnels", "count", 1))
	cacheLabel := l10n.TRf("nodes.remove.clean_reports", "count", 1)
	if s.nodes.removeCleanCache || !tt.HasText(cacheLabel) {
		t.Fatal("remove confirmation must offer an unchecked cache option")
	}
	click(t, tt, cacheLabel)
	click(t, tt, l10n.TR("nodes.remove.confirm"))
	drain(t, 2)
	if removedID != "node-a" || !removal.CleanCachedReports || s.nodes.removeOpen || s.nodes.activeID != core.LocalNodeID {
		t.Fatalf("remove target=%q, options=%+v, active=%q", removedID, removal, s.nodes.activeID)
	}
}

func TestUnifiedReportSourceBadgeReflectsRenamedLocalMachine(t *testing.T) {
	if got := unifiedReportNodeName(nil, core.UnifiedReportSummary{NodeID: core.LocalNodeID, NodeName: "Office Mac"}); got != "Office Mac" {
		t.Fatalf("renamed local report source label = %q, want Office Mac", got)
	}
	if got := unifiedReportNodeName(nil, core.UnifiedReportSummary{NodeID: core.LocalNodeID, NodeName: core.LocalNodeID}); got != l10n.TR("nodes.role.local") {
		t.Fatalf("default local report source label = %q, want %q", got, l10n.TR("nodes.role.local"))
	}
}

func TestNodeSwitcherPopoverAlignsColumnsAndAvoidsDuplicateLocalLabel(t *testing.T) {
	setTestCoreVersion(t, "0.0.27")
	latency := 6
	s := readyState("overview")
	s.nodes.activeID = core.LocalNodeID
	s.nodes.reportsLoaded = true
	s.nodes.snapshots = []core.NodeSnapshot{
		{
			Record: core.NodeRecord{NodeID: core.LocalNodeID, OS: "darwin", Platform: "darwin/arm64", HardwareSummary: "Apple M4 · 16GB RAM", CLIVersion: "0.0.27"},
			Online: true,
		},
		{
			Record:    core.NodeRecord{NodeID: "node-linux", DisplayName: "linux-node", OS: "linux", Platform: "linux/amd64", HardwareSummary: "NVIDIA GeForce MX550 2GB · 39GB RAM", CLIVersion: "0.0.27"},
			Online:    true,
			LatencyMS: &latency,
		},
	}

	tt := testUI(s.view, 1280, 1100)
	tt.Frame()
	click(t, tt, l10n.TR("nodes.switcher.list_aria"))
	tt.Frame()
	settleMotion(tt)

	localName := l10n.TR("nodes.role.local")
	if got := countText(tt, localName); got != 2 {
		t.Fatalf("expected %q to appear 2 times (trigger + row title), got %d in %v", localName, got, tt.Texts())
	}
	checkColumns := func(suffix, localLabel string) {
		t.Helper()
		for _, act := range []struct{ name, key string }{
			{"selectBtn", "nodes.action.switch"},
			{"checkBtn", "nodes.action.check"},
			{"configBtn", "nodes.action.config"},
		} {
			assertRectAlignedX(t, act.name+suffix,
				requireFind(t, tt, l10n.TR(act.key)+" · "+localLabel),
				requireFind(t, tt, l10n.TR(act.key)+" · linux-node"),
			)
		}
	}
	checkColumns("", localName)

	remoteName := requireFind(t, tt, "linux-node")
	if remoteHW := requireFind(t, tt, "NVIDIA GeForce MX550 2GB · 39GB RAM"); remoteHW.X <= remoteName.X {
		t.Fatalf("expected remote GPU icon before hardware text: remoteName=%+v remoteHW=%+v", remoteName, remoteHW)
	}
	latencyRect := requireFind(t, tt, l10n.TRf("nodes.status.latency_short", "ms", latency))
	if latencyRect.X <= remoteName.X+remoteName.W || latencyRect.X >= remoteName.X+remoteName.W+24 {
		t.Fatalf("expected latency adjacent to remote name: remoteName=%+v latency=%+v", remoteName, latencyRect)
	}
	addLabel := l10n.TR("nodes.switcher.add")
	addBtn := requireRole(t, tt, ui.RoleButton, addLabel).Bounds
	selectBtn := requireRole(t, tt, ui.RoleButton, l10n.TR("nodes.action.switch")+" · "+localName).Bounds

	s.nodes.activeID = "node-linux"
	tt.Frame()
	localHW := requireFind(t, tt, "Apple M4 · 16GB RAM")
	localTitle := requireFind(t, tt, localName)
	if localTitle.X != localHW.X || localTitle.X != remoteName.X || addBtn.X != selectBtn.X {
		t.Fatalf("popover columns misaligned: localTitle=%+v localHW=%+v remoteName=%+v addBtn=%+v selectBtn=%+v",
			localTitle, localHW, remoteName, addBtn, selectBtn)
	}

	s.nodes.activeID = core.LocalNodeID
	s.nodes.snapshots[0].Record.DisplayName = "Desk Mac"
	s.nodes.snapshots[1].Record.CLIVersion = "0.0.26"
	tt.Frame()
	requireTexts(t, tt, localName)
	checkColumns("(with upgrade)", "Desk Mac")

	s.nodes.snapshots = s.nodes.snapshots[:1]
	s.nodes.snapshots[0].Record.DisplayName = ""
	tt.Frame()
	if got := countText(tt, localName); got != 2 {
		t.Fatalf("single-node popover expected %q 2 times, got %d in %v", localName, got, tt.Texts())
	}
	singleTT := testUI(func(c *ui.Context) {
		popoverBody(c, ui.Box(c).Width(c.Theme().Space(112)), func() {
			s.renderNodeSwitcherPopoverBody(c, s.nodes.snapshots, core.LocalNodeID)
		})
	}, 600, 500)
	singleTT.Frame()
	if got := countText(singleTT, localName); got != 1 {
		t.Fatalf("single-node popover body expected %q once, got %d in %v", localName, got, singleTT.Texts())
	}
	singleTitle := requireFind(t, singleTT, localName)
	singleHW := requireFind(t, singleTT, "Apple M4 · 16GB RAM")
	singleAdd := requireRole(t, singleTT, ui.RoleButton, addLabel).Bounds
	singleSelect := requireRole(t, singleTT, ui.RoleButton, l10n.TR("nodes.action.switch")+" · "+localName).Bounds
	if singleTitle.X != singleHW.X || singleAdd.X != singleSelect.X {
		t.Fatalf("single-node popover misaligned: title=%+v hw=%+v add=%+v select=%+v", singleTitle, singleHW, singleAdd, singleSelect)
	}
}

func TestNodeConfigSavesRemoteDownloadDirectory(t *testing.T) {
	s := remoteFormTestState("overview", true)
	s.nodes.snapshots[0].Record.Platform = "windows/amd64"
	s.nodes.snapshots[0].Record.WorkspaceRoot = `C:\Users\me\.inferyard\node\workspace`
	drain := withWindowUpdates(s, 2)
	var gotNode, gotDir string
	s.nodes.setWorkspaceFn = func(_ context.Context, id, dir string) (core.NodeModelRoots, *core.ApiError) {
		gotNode, gotDir = id, dir
		return core.NodeModelRoots{PrimaryRoot: dir + `\models`, WorkspaceRoot: dir}, nil
	}
	s.openNodeConfig("node-a")
	if s.nodes.configWorkspaceDraft != s.nodes.snapshots[0].Record.WorkspaceRoot {
		t.Fatalf("draft not seeded from node record: %q", s.nodes.configWorkspaceDraft)
	}
	tt := testUI(s.view, 1280, 1100)
	tt.Frame()
	save := l10n.TR("nodes.config.workspace_save")
	if el := requireRole(t, tt, ui.RoleButton, save); !el.Disabled {
		t.Fatal("save enabled without a directory change")
	}
	s.nodes.configWorkspaceDraft = "relative"
	tt.Frame()
	if el := requireRole(t, tt, ui.RoleButton, save); !el.Disabled {
		t.Fatal("save enabled for a relative Windows path")
	}
	s.nodes.configWorkspaceDraft = `D:\InferYard`
	tt.Frame()
	settleMotion(tt)
	click(t, tt, save)
	drain(t, 2)
	rec := s.nodes.snapshots[0].Record
	if gotNode != "node-a" || gotDir != `D:\InferYard` || rec.WorkspaceRoot != `D:\InferYard` || rec.ModelsRoot != `D:\InferYard\models` {
		t.Fatalf("workspace save routed incorrectly: node=%q dir=%q record=%+v", gotNode, gotDir, rec)
	}
}

func TestNodeUpgradeRunsOnlyForOutdatedOnlineNodes(t *testing.T) {
	setTestCoreVersion(t, "0.0.27")
	s := &viewState{}
	var called []string
	s.nodes.upgradeNodeFn = func(_ context.Context, nodeID string) (core.NodeRecord, *core.ApiError) {
		called = append(called, nodeID)
		return core.NodeRecord{NodeID: nodeID, CLIVersion: "0.0.27"}, nil
	}
	node := func(id, ver string, online bool) core.NodeSnapshot {
		return core.NodeSnapshot{Record: core.NodeRecord{NodeID: id, CLIVersion: ver}, Online: online}
	}
	if !s.nodeCLIOutdated(node("a", "0.0.26", true)) || s.nodeCLIOutdated(node("b", "0.0.28", true)) {
		t.Fatal("outdated check must compare versions, not inequality")
	}
	for _, n := range []core.NodeSnapshot{
		node(core.LocalNodeID, "0.0.26", true),
		node("offline", "0.0.26", false),
		node("newer", "0.0.28", true),
	} {
		s.upgradeRemoteNode(n)
	}
	if len(called) != 0 {
		t.Fatalf("upgrade must skip offline or newer nodes: %v", called)
	}
}

func TestNodeUpgradeErrorsAreLocalizedWithNodeDetail(t *testing.T) {
	setTestCoreVersion(t, "0.0.27")
	failed := nodeUpgradeError(&core.ApiError{Code: "cli_upgrade_failed", Message: "No solution found"})
	if want := l10n.TRf("nodes.lib.dl_error_detail", "reason", l10n.TR("nodes.upgrade.err.failed"), "detail", "No solution found"); failed.Message != want {
		t.Fatalf("failed message = %q, want %q", failed.Message, want)
	}
	if busy := nodeUpgradeError(&core.ApiError{Code: "run_active", Message: "model service is running"}); busy.Message != l10n.TR("nodes.upgrade.err.busy") || busy.Code != "run_active" {
		t.Fatalf("busy error = %+v", busy)
	}
	other := &core.ApiError{Code: "node_offline"}
	if nodeUpgradeError(other) != other {
		t.Fatal("unrelated errors pass through")
	}
	manual := nodeUpgradeError(&core.ApiError{Code: "method_not_found", Message: "node.cli_upgrade"})
	if want := l10n.TRf("nodes.upgrade.err.manual", "version", "0.0.27"); manual.Message != want || !strings.Contains(manual.Message, "inferyardd v0.0.27") || strings.Contains(manual.Message, "uv tool install") {
		t.Fatalf("manual upgrade message = %q", manual.Message)
	}
}

func TestNodeUpgradeIconButtonsMatchSurroundingStyles(t *testing.T) {
	setTestCoreVersion(t, "0.0.27")
	s := readyState("overview")
	s.nodes.activeID = core.LocalNodeID
	s.nodes.reportsLoaded = true
	s.nodes.snapshots = []core.NodeSnapshot{
		{Record: core.NodeRecord{NodeID: core.LocalNodeID, DisplayName: "Desk Mac", CLIVersion: "0.0.27"}, Online: true},
		{Record: core.NodeRecord{NodeID: "node-a", DisplayName: "Linux GPU", Platform: "linux/amd64", CLIVersion: "0.0.26"}, Online: true},
	}
	drain := withWindowUpdates(s, 4)
	upgraded := make(chan string, 2)
	s.nodes.upgradeNodeFn = func(_ context.Context, nodeID string) (core.NodeRecord, *core.ApiError) {
		upgraded <- nodeID
		return core.NodeRecord{NodeID: nodeID, CLIVersion: "0.0.26"}, nil
	}

	tt := testUI(s.view, 1280, 1100)
	tt.Frame()
	click(t, tt, l10n.TR("nodes.switcher.list_aria"))
	tt.Frame()
	settleMotion(tt)

	upgradeA11y := l10n.TR("nodes.upgrade.action") + " · Linux GPU"
	requireRole(t, tt, ui.RoleButton, upgradeA11y)
	upgRect := requireFind(t, tt, upgradeA11y)
	chkRect := requireFind(t, tt, l10n.TR("nodes.action.check")+" · Linux GPU")
	selRect := requireFind(t, tt, l10n.TR("nodes.action.switch")+" · Linux GPU")
	if upgRect.W != upgRect.H || upgRect.W != chkRect.W || upgRect.H != chkRect.H {
		t.Fatalf("switcher upgrade button rect %+v must match square sibling %+v", upgRect, chkRect)
	}
	if upgRect.X < selRect.X+selRect.W {
		t.Fatalf("switcher upgrade button %+v must sit outside select row %+v", upgRect, selRect)
	}

	click(t, tt, upgradeA11y)
	drain(t, 2)
	if got := <-upgraded; got != "node-a" || s.nodes.activeID != core.LocalNodeID {
		t.Fatalf("switcher upgrade got node=%q active=%q", got, s.nodes.activeID)
	}

	s.nodes.switcherOpen = false
	s.openNodeConfig("node-a")
	tt.Frame()
	settleMotion(tt)

	requireRole(t, tt, ui.RoleButton, upgradeA11y)
	cfgUpg := requireFind(t, tt, upgradeA11y)
	cfgRefresh := requireFind(t, tt, l10n.TR("nodes.config.refresh"))
	if cfgUpg.W != cfgUpg.H || cfgUpg.W != cfgRefresh.W || cfgUpg.H != cfgRefresh.H || cfgUpg.X >= cfgRefresh.X {
		t.Fatalf("config upgrade button %+v must match and precede refresh button %+v", cfgUpg, cfgRefresh)
	}

	click(t, tt, upgradeA11y)
	drain(t, 2)
	if got := <-upgraded; got != "node-a" {
		t.Fatalf("config drawer upgrade triggered node %q, want node-a", got)
	}
}
