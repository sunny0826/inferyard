package pages

import (
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/components"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/icons/reicon"
)

func (s *viewState) nodesSettingsView(c *ui.Context) {
	t := tokens(c)
	nodes := s.allManagedNodes()
	onlineCount := 0
	for _, n := range nodes {
		if n.Online {
			onlineCount++
		}
	}
	offlineCount := len(nodes) - onlineCount
	summary := trf(c, "nodes.manage.summary", "total", len(nodes), "online", onlineCount, "offline", offlineCount)
	if len(s.nodes.tunnels) > 0 {
		summary = trf(c, "nodes.manage.summary_tunnels", "total", len(nodes), "online", onlineCount, "offline", offlineCount, "tunnels", len(s.nodes.tunnels))
	}

	ui.Column(c.Key("nodes-manage-view")).FillWidth().Gap(t.Density.Section).Children(func() {
		studioTooltipGroup(c, ui.Row(c).FillWidth().Wrap().AlignItems(ui.Center).Gap(t.Density.Row), func() {
			heading(c, tr(c, "nodes.manage.title"), 2)
			ui.Text(c, summary).FontSize(t.Type.Caption).FontFeatures("tnum").TextColor(t.Color.FgSecondary).MinWidth(0)
			ui.Box(c).Grow(1)
			refreshIconButton(c, tr(c, "nodes.manage.check_all"), s.nodes.checkAllBusy).
				Disabled(s.busy || s.nodes.checkAllBusy).OnClick(s.checkAllNodesStatus)
			outlineIconButton(c, reicon.Plus, tr(c, "nodes.dialog.title")).
				Disabled(s.busy).OnClick(s.openAddNodeDialog)
		})

		ui.Column(c).FillWidth().Gap(t.Density.CardGap).Children(func() {
			for _, node := range nodes {
				s.nodeManagementCard(c, node)
			}
		})

		s.nodesRemoteCacheCard(c)
	})
}

func nodePlatformIcon(node core.NodeSnapshot) func() *ui.SVG {
	if node.Record.Transport == core.NodeTransportSSH || strings.EqualFold(node.Record.OS, "linux") {
		return reicon.Server
	}
	return reicon.Monitor
}

func (s *viewState) nodeManagementCard(c *ui.Context, node core.NodeSnapshot) {
	t := tokens(c)
	nodeID := node.Record.NodeID
	name := s.localizedNodeName(c, node)
	isLocal := nodeID == core.LocalNodeID
	isActiveView := s.activeNode().Record.NodeID == nodeID
	statusText, statusKind := s.nodeStatusBadge(c, node)
	specLine := s.nodeSpecLine(c, node)
	activityText, activityKind := s.nodeActivityLine(c, node)
	checking := s.nodeIsChecking(nodeID)

	cardBox := applyMaterial(c, ui.Column(c.Key("manage-node-"+nodeID)).FillWidth().Padding(t.Card.Padding).Gap(t.Density.Row), materialCard).Radius(t.Radius.Surface)
	if isActiveView {
		cardBox.Border(1, t.Color.Accent.Alpha(.45))
	}
	cardBox.Children(func() {
		ui.Row(c).FillWidth().Wrap().AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
			iconFg := t.Color.FgSecondary
			if node.Online {
				iconFg = stateColor(c, stateActive)
			}
			applyMaterial(c, ui.Box(c).Size(34, 34).Shrink(0).Radius(t.Radius.Inset).AlignItems(ui.Center).Justify(ui.Center), materialSunken).Children(func() {
				components.Icon(c, nodePlatformIcon(node)).Size(16, 16).TextColor(iconFg).Role(ui.RoleNone)
			})

			ui.Column(c).Grow(1).MinWidth(200).Gap(3).Children(func() {
				ui.Row(c).FillWidth().Wrap().AlignItems(ui.Center).Gap(t.Density.Tight).Children(func() {
					ui.Text(c, name).Bold().FontSize(t.Type.CardTitle).MinWidth(0).SingleLine()
					inlineBadge(c, s.nodeTransportBadge(c, node), stateNeutral, badgeOptions{Size: sizeSM})
					inlineBadge(c, statusText, statusKind, badgeOptions{Size: sizeSM, Style: badgeDot})
					if isActiveView {
						inlineBadge(c, tr(c, "nodes.manage.active_view"), stateInfo, badgeOptions{Size: sizeSM})
					}
					if s.nodeCLIOutdated(node) && node.Record.CLIVersion != "" {
						ver := strings.TrimPrefix(node.Record.CLIVersion, "v")
						inlineBadge(c, trf(c, "nodes.manage.cli_outdated", "version", ver), stateWarning, badgeOptions{Size: sizeSM})
					}
				})
				if specLine != "" {
					ui.Text(c, specLine).FontSize(t.Type.Caption).FontFeatures("tnum").TextColor(t.Color.FgSecondary).MinWidth(0).SingleLine()
				}
				actColor := t.Color.FgTertiary
				if activityKind == stateWarning {
					actColor = stateColor(c, stateWarning)
				}
				ui.Text(c, activityText).FontSize(t.Type.Caption).FontFeatures("tnum").TextColor(actColor).MinWidth(0).SingleLine()
			})

			studioTooltipGroup(c, ui.Row(c).Shrink(0).AlignItems(ui.Center).Gap(t.Density.Tight), func() {
				switchTip := tr(c, "nodes.manage.action.switch")
				switchAria := switchTip + " · " + name
				if isActiveView {
					iconButtonWithTooltip(c, tr(c, "nodes.manage.action.current"), func() ui.Element {
						return outlineIconButton(c, reicon.Check, "").Label(switchAria).Disabled(true)
					})
				} else {
					if outlineIconButton(c, reicon.ArrowUpRight, switchTip).Label(switchAria).Clicked() {
						s.selectViewNode(nodeID)
						s.enqueueStatusToast(trf(c, "nodes.manage.toast.switched", "node", name))
					}
				}

				checkTip := tr(c, "nodes.manage.action.check")
				refreshIconButton(c, checkTip, checking).
					Label(checkTip + " · " + name).
					Disabled(s.busy || checking).
					OnClick(func() { s.checkNodeStatus(nodeID) })

				cfgTip := tr(c, "nodes.manage.action.config")
				if outlineIconButton(c, reicon.Eye, cfgTip).Label(cfgTip + " · " + name).Clicked() {
					s.openNodeConfig(nodeID)
				}

				if !isLocal {
					rmTip := tr(c, "nodes.manage.action.remove")
					if dangerIconButton(c, reicon.Trash, rmTip).Label(rmTip + " · " + name).Disabled(s.busy).Clicked() {
						s.requestRemoveNode(nodeID)
					}
				}
			})
		})
	})
}

func (s *viewState) nodesRemoteCacheCard(c *ui.Context) {
	cachedCount := s.cachedReportCountForNode("")
	hasRemoteNodes := len(s.allManagedNodes()) > 1
	if !hasRemoteNodes && cachedCount == 0 {
		return
	}
	t := tokens(c)
	card(c, tr(c, "nodes.manage.cache_card_title"), func() {
		ui.Row(c).FillWidth().Wrap().AlignItems(ui.Center).Gap(t.Density.Section).Children(func() {
			ui.Text(c, trf(c, "nodes.manage.cache_count_desc", "count", cachedCount)).
				FontSize(t.Type.Caption).FontFeatures("tnum").TextColor(t.Color.FgSecondary).Grow(1).MinWidth(200)
			if quietDangerButton(c, tr(c, "nodes.settings.clean_cache")).Disabled(s.busy || cachedCount == 0).Clicked() {
				s.nodes.cleanCacheConfirm = true
			}
		})
	})
}
