package pages

import (
	"strings"

	"github.com/egoist/mygo/ui"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/l10n"
)

var nodeUpgradeErrorKeys = map[string]string{
	"method_not_found":              "nodes.upgrade.err.manual",
	"run_active":                    "nodes.upgrade.err.busy",
	"upgrade_in_progress":           "nodes.upgrade.err.in_progress",
	"cli_upgrade_failed":            "nodes.upgrade.err.failed",
	"cli_upgrade_unsupported":       "nodes.upgrade.err.unsupported",
	"node_upgrade_timeout":          "nodes.upgrade.err.timeout",
	"node_upgrade_version_mismatch": "nodes.upgrade.err.mismatch",
}

func nodeUpgradeAction(nodeID string) string { return "upgrade-node-" + nodeID }

func (s *viewState) nodeUpgrading(node core.NodeSnapshot) bool {
	return s.actionBusy(nodeUpgradeAction(node.Record.NodeID))
}

func (s *viewState) nodeUpgradeButton(c *ui.Context, node core.NodeSnapshot) {
	running := s.nodeUpgrading(node)
	if node.Record.NodeID == core.LocalNodeID || !running && (!node.Online || !s.nodeCLIOutdated(node)) {
		return
	}
	label := tr(c, "nodes.upgrade.action")
	if running {
		label = tr(c, "nodes.upgrade.running")
	}
	outlineButton(c, label).Label(label+" · "+nodeDisplayName(node)).Disabled(s.busy).OnClick(func() { s.upgradeRemoteNode(node) })
}

func (s *viewState) upgradeRemoteNode(node core.NodeSnapshot) {
	if node.Record.NodeID == core.LocalNodeID || !node.Online || s.busy || !s.nodeCLIOutdated(node) {
		return
	}
	upgrade := s.nodes.upgradeNodeFn
	if upgrade == nil && s.service != nil {
		upgrade = s.service.UpgradeNode
	}
	if upgrade == nil {
		return
	}
	nodeID := node.Record.NodeID
	s.performRemoteAction(nodeUpgradeAction(nodeID), func() (string, *core.ApiError) {
		record, err := upgrade(s.nodeContext(), nodeID)
		if err != nil {
			return "", nodeUpgradeError(err)
		}
		s.updateView(s.syncNodeState)
		return l10n.TRf("nodes.upgrade.done", "node", nodeDisplayName(node), "version", strings.TrimPrefix(record.CLIVersion, "v")), nil
	})
}

func nodeUpgradeError(e *core.ApiError) *core.ApiError {
	key, ok := nodeUpgradeErrorKeys[e.Code]
	if !ok {
		return e
	}
	out := *e
	out.Message = l10n.TRf(key, "version", strings.TrimPrefix(core.Version, "v"))
	if e.Code == "cli_upgrade_failed" && e.Message != "" {
		out.Message = l10n.TRf("nodes.lib.dl_error_detail", "reason", out.Message, "detail", e.Message)
	}
	return &out
}
