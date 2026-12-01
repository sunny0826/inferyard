package pages

import (
	"context"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/l10n"
)

func TestNodeUpgradeRunsOnlyForOutdatedOnlineNodes(t *testing.T) {
	previous := core.Version
	core.Version = "0.0.27"
	t.Cleanup(func() { core.Version = previous })
	s := &viewState{}
	var called []string
	s.nodes.upgradeNodeFn = func(_ context.Context, nodeID string) (core.NodeRecord, *core.ApiError) {
		called = append(called, nodeID)
		return core.NodeRecord{NodeID: nodeID, CLIVersion: "0.0.27"}, nil
	}
	node := func(id, version string, online bool) core.NodeSnapshot {
		return core.NodeSnapshot{Record: core.NodeRecord{NodeID: id, CLIVersion: version}, Online: online}
	}
	if !s.nodeCLIOutdated(node("a", "0.0.26", true)) || s.nodeCLIOutdated(node("b", "0.0.28", true)) {
		t.Fatal("outdated check must compare versions, not inequality")
	}
	s.upgradeRemoteNode(node(core.LocalNodeID, "0.0.26", true))
	s.upgradeRemoteNode(node("offline", "0.0.26", false))
	s.upgradeRemoteNode(node("newer", "0.0.28", true))
	if len(called) != 0 {
		t.Fatalf("upgrade must skip offline or newer nodes: %v", called)
	}
}

func TestNodeUpgradeErrorsAreLocalizedWithNodeDetail(t *testing.T) {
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
}

func TestNodeUpgradeExplainsManualStepForNodesWithoutTheRPC(t *testing.T) {
	previous := core.Version
	core.Version = "0.0.27"
	t.Cleanup(func() { core.Version = previous })
	got := nodeUpgradeError(&core.ApiError{Code: "method_not_found", Message: "node.cli_upgrade"})
	if want := l10n.TRf("nodes.upgrade.err.manual", "version", "0.0.27"); got.Message != want || !strings.Contains(got.Message, "inferyard==0.0.27") {
		t.Fatalf("manual upgrade message = %q", got.Message)
	}
}

func TestNodeUpgradeIconButtonsMatchSurroundingStyles(t *testing.T) {
	previous := core.Version
	core.Version = "0.0.27"
	t.Cleanup(func() { core.Version = previous })

	s := readyState("library")
	s.nodes.activeID = core.LocalNodeID
	s.nodes.snapshots = []core.NodeSnapshot{
		{Record: core.NodeRecord{NodeID: core.LocalNodeID, DisplayName: "Desk Mac", CLIVersion: "0.0.27"}, Online: true},
		{Record: core.NodeRecord{NodeID: "node-a", DisplayName: "Linux GPU", Platform: "linux/amd64", CLIVersion: "0.0.26"}, Online: true},
	}
	s.nodes.reportsLoaded = true
	updates := make(chan func(), 4)
	s.updateWindow = func(update func()) { updates <- update }
	upgraded := make(chan string, 2)
	s.nodes.upgradeNodeFn = func(_ context.Context, nodeID string) (core.NodeRecord, *core.ApiError) {
		upgraded <- nodeID
		return core.NodeRecord{NodeID: nodeID, CLIVersion: "0.0.26"}, nil
	}

	tt := ui.NewTester(s.view, 1280, 1100)
	tt.Frame()
	click(t, tt, l10n.TR("nodes.switcher.list_aria"))
	tt.Frame()
	settleMotion(tt)

	upgradeA11y := l10n.TR("nodes.upgrade.action") + " · Linux GPU"
	checkA11y := l10n.TR("nodes.action.check") + " · Linux GPU"
	switchA11y := l10n.TR("nodes.action.switch") + " · Linux GPU"

	if _, ok := tt.AccessByRole(ui.RoleButton, upgradeA11y); !ok {
		t.Fatalf("missing switcher upgrade icon button %q", upgradeA11y)
	}
	upgRect, ok := tt.Find(upgradeA11y)
	if !ok {
		t.Fatalf("missing switcher upgrade icon rect %q", upgradeA11y)
	}
	chkRect, ok := tt.Find(checkA11y)
	if !ok {
		t.Fatalf("missing switcher check icon rect %q", checkA11y)
	}
	selRect, ok := tt.Find(switchA11y)
	if !ok {
		t.Fatalf("missing switcher select row rect %q", switchA11y)
	}
	if upgRect.W != upgRect.H || upgRect.W != chkRect.W || upgRect.H != chkRect.H {
		t.Fatalf("switcher upgrade button rect %+v must match square sibling icon button %+v", upgRect, chkRect)
	}
	if upgRect.X < selRect.X+selRect.W {
		t.Fatalf("switcher upgrade button %+v must sit in action group outside select row %+v", upgRect, selRect)
	}

	click(t, tt, upgradeA11y)
	waitNodeViewUpdates(t, updates)
	if got := <-upgraded; got != "node-a" {
		t.Fatalf("switcher upgrade triggered node %q, want node-a", got)
	}
	if s.nodes.activeID != core.LocalNodeID {
		t.Fatalf("clicking switcher upgrade icon must not switch active node, got %q", s.nodes.activeID)
	}

	s.nodes.switcherOpen = false
	s.openNodeConfig("node-a")
	tt.Frame()
	settleMotion(tt)

	if _, ok := tt.AccessByRole(ui.RoleButton, upgradeA11y); !ok {
		t.Fatalf("missing config drawer upgrade icon button %q", upgradeA11y)
	}
	cfgUpg, ok := tt.Find(upgradeA11y)
	if !ok {
		t.Fatalf("missing config drawer upgrade icon rect %q", upgradeA11y)
	}
	cfgRefresh, ok := tt.Find(l10n.TR("nodes.config.refresh"))
	if !ok {
		t.Fatalf("missing config drawer refresh icon rect")
	}
	if cfgUpg.W != cfgUpg.H || cfgUpg.W != cfgRefresh.W || cfgUpg.H != cfgRefresh.H {
		t.Fatalf("config upgrade icon button %+v must match square refresh icon button %+v", cfgUpg, cfgRefresh)
	}
	if cfgUpg.X >= cfgRefresh.X {
		t.Fatalf("config upgrade icon button %+v must sit beside refresh icon button %+v", cfgUpg, cfgRefresh)
	}

	click(t, tt, upgradeA11y)
	waitNodeViewUpdates(t, updates)
	if got := <-upgraded; got != "node-a" {
		t.Fatalf("config drawer upgrade triggered node %q, want node-a", got)
	}
}
