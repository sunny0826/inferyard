package pages

import (
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/components"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/icons/remixicon"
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

func (s *viewState) nodeUpgradeVisible(node core.NodeSnapshot) (visible bool, running bool) {
	running = s.nodeUpgrading(node)
	if node.Record.NodeID == core.LocalNodeID || !running && (!node.Online || !s.nodeCLIOutdated(node)) {
		return false, false
	}
	return true, running
}

func (s *viewState) nodeUpgradeLabel(c *ui.Context, running bool) string {
	if running {
		return tr(c, "nodes.upgrade.running")
	}
	return tr(c, "nodes.upgrade.action")
}

func (s *viewState) nodeUpgradeIconButton(c *ui.Context, node core.NodeSnapshot) {
	visible, running := s.nodeUpgradeVisible(node)
	if !visible {
		return
	}
	label := s.nodeUpgradeLabel(c, running)
	a11y := label + " · " + nodeDisplayName(node)
	if running {
		refreshIconButton(c, label, true).Label(a11y).Disabled(true)
		return
	}
	outlineIconButton(c, remixicon.CircleArrowUp, label).
		Label(a11y).Disabled(s.busy).
		OnClick(func() { s.upgradeRemoteNode(node) })
}

func (s *viewState) nodeSwitcherUpgradeButton(c *ui.Context, node core.NodeSnapshot) {
	visible, running := s.nodeUpgradeVisible(node)
	if !visible {
		return
	}
	t := tokens(c)
	label := s.nodeUpgradeLabel(c, running)
	nodeID := node.Record.NodeID
	btn := components.Button(c, "", components.ButtonGhost).Size(28, 28).Padding(0).Radius(t.Radius.Control).
		Label(label + " · " + nodeDisplayName(node)).Disabled(running || s.busy)
	btn.Children(func() {
		if running {
			ic := components.Icon(c, remixicon.RefreshCw).Size(14, 14).TextColor(t.Color.Accent).Role(ui.RoleNone)
			if !c.Preferences().ReduceMotion {
				phase := btn.Loop("upg-"+nodeID, 800*time.Millisecond, ui.Linear)
				ic.Rotate(float32(phase) * 360)
			}
			return
		}
		components.Icon(c, remixicon.CircleArrowUp).Size(14, 14).TextColor(t.Color.Accent).Role(ui.RoleNone)
	})
	studioTooltip(c, btn, label)
	if btn.Clicked() {
		s.upgradeRemoteNode(node)
	}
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
