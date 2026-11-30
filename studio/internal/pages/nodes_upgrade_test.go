package pages

import (
	"context"
	"strings"
	"testing"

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
