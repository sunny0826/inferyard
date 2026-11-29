package pages

import (
	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/components"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/icons/reicon"
	"inferyard/studio/internal/l10n"
)

func (s *viewState) requestRemoveNode(nodeID string) {
	if nodeID == "" || nodeID == core.LocalNodeID {
		return
	}
	if _, ok := s.findManagedNode(nodeID); !ok {
		return
	}
	s.nodes.removeTargetID = nodeID
	s.nodes.removeCleanCache = false
	s.nodes.removeOpen = true
}

func (s *viewState) removeNodeDialog(c *ui.Context) {
	node, ok := s.findManagedNode(s.nodes.removeTargetID)
	if !ok && s.nodes.removeOpen {
		s.nodes.removeOpen = false
	}
	t := tokens(c)
	studioDialog(c.Key("remove-node-dialog"), &s.nodes.removeOpen, components.DialogOptions{
		Label: tr(c, "nodes.remove.title"),
	}, func(panel ui.Element) {
		panel.Width(c.Theme().Space(136)).MaxWidthPercent(92).Children(func() {
			if !ok {
				return
			}
			nodeID := node.Record.NodeID
			name := s.localizedNodeName(c, node)
			statusText, statusKind := s.nodeStatusBadge(c, node)
			tunnels := s.tunnelsForNode(nodeID)
			cachedCount := s.cachedReportCountForNode(nodeID)
			isActiveView := s.activeNode().Record.NodeID == nodeID

			ui.Column(c).FillWidth().Gap(t.Density.CardGap).Children(func() {
				heading(c, tr(c, "nodes.remove.title"), 2)

				applyMaterial(c, ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(t.Density.Row).
					Padding(t.Density.Stack).Radius(t.Radius.Control).Border(1, t.Color.BorderSubtle), materialSunken).Children(func() {
					components.Icon(c, nodePlatformIcon(node)).Size(18, 18).Shrink(0).TextColor(t.Color.FgSecondary).Role(ui.RoleNone)
					ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
						ui.Text(c, name).Bold().FontSize(t.Type.CardTitle).MinWidth(0).SingleLine()
						if spec := s.nodeSpecLine(c, node); spec != "" {
							ui.Text(c, spec).FontSize(t.Type.Caption).FontFeatures("tnum").TextColor(t.Color.FgSecondary).MinWidth(0).SingleLine()
						}
					})
					inlineBadge(c, statusText, statusKind, badgeOptions{Size: sizeSM, Style: badgeDot})
				})

				ui.Text(c, tr(c, "nodes.remove.desc")).FontSize(t.Type.Body).TextColor(t.Color.FgSecondary)

				if len(tunnels) > 0 || isActiveView {
					scale := stateScale(c, stateWarning)
					applyNeutralNoticeStrip(c, ui.Column(c).FillWidth().Gap(t.Density.Tight), scale, false).Children(func() {
						if len(tunnels) > 0 {
							ui.Row(c).AlignItems(ui.Center).Gap(t.Density.Tight).Children(func() {
								components.Icon(c, reicon.Link).Size(14, 14).Shrink(0).TextColor(semanticAccentColor(c, scale)).Role(ui.RoleNone)
								ui.Text(c, trf(c, "nodes.remove.impact_tunnels", "count", len(tunnels))).
									FontSize(t.Type.Caption).FontFeatures("tnum").TextColor(t.Color.FgPrimary).Grow(1).MinWidth(0)
							})
						}
						if isActiveView {
							ui.Row(c).AlignItems(ui.Center).Gap(t.Density.Tight).Children(func() {
								components.Icon(c, reicon.Info).Size(14, 14).Shrink(0).TextColor(semanticAccentColor(c, scale)).Role(ui.RoleNone)
								ui.Text(c, tr(c, "nodes.remove.impact_active_view")).
									FontSize(t.Type.Caption).TextColor(t.Color.FgPrimary).Grow(1).MinWidth(0)
							})
						}
					})
				}

				if cachedCount > 0 {
					components.Checkbox(c, &s.nodes.removeCleanCache, trf(c, "nodes.remove.clean_reports", "count", cachedCount))
				}

				ui.Box(c).FillWidth().Height(1).Background(t.Color.BorderSubtle)
				ui.Row(c).FillWidth().Justify(ui.End).Gap(t.Density.Row).Children(func() {
					if button(c, tr(c, "common.cancel")).Clicked() {
						s.nodes.removeOpen = false
						s.nodes.removeTargetID = ""
					}
					if dangerButton(c, tr(c, "nodes.remove.confirm")).Disabled(s.busy).Clicked() {
						s.confirmRemoveNode(nodeID, s.nodes.removeCleanCache)
					}
				})
			})
		})
	})
}

func (s *viewState) confirmRemoveNode(nodeID string, cleanCache bool) {
	if nodeID == "" || nodeID == core.LocalNodeID {
		return
	}
	node, ok := s.findManagedNode(nodeID)
	name := nodeID
	if ok {
		name = nodeDisplayName(node)
	}
	s.nodes.removeOpen = false
	s.nodes.removeTargetID = ""
	if s.nodes.configNodeID == nodeID {
		s.nodes.configOpen = false
		s.nodes.configNodeID = ""
	}

	if s.nodes.removeNodeFn != nil {
		if err := s.nodes.removeNodeFn(nodeID, cleanCache); err != nil {
			s.failure, s.failurePage = err, s.selected
			return
		}
		s.afterNodeRemovedInUI(nodeID, cleanCache, name)
		return
	}
	if s.service == nil {
		s.removeNodeInMemory(nodeID)
		s.afterNodeRemovedInUI(nodeID, cleanCache, name)
		return
	}

	s.workAs("remove-node", func() (string, *core.ApiError) {
		for _, tunnel := range s.tunnelsForNode(nodeID) {
			_ = s.service.CloseNodeTunnel(tunnel.TunnelID)
		}
		if err := s.service.RemoveNode(nodeID); err != nil {
			return "", err
		}
		if cleanCache {
			_, _ = s.service.CleanRemoteReportCache(nodeID)
		}
		s.updateView(func() {
			s.syncNodeState()
			if cleanCache {
				s.refreshUnifiedReports()
			}
		})
		return l10n.TRf("nodes.manage.toast.removed", "node", name), nil
	})
}

func (s *viewState) removeNodeInMemory(nodeID string) {
	kept := s.nodes.snapshots[:0]
	for _, snap := range s.nodes.snapshots {
		if snap.Record.NodeID != nodeID {
			kept = append(kept, snap)
		}
	}
	s.nodes.snapshots = kept

	keptTunnels := s.nodes.tunnels[:0]
	for _, tunnel := range s.nodes.tunnels {
		if tunnel.NodeID != nodeID {
			keptTunnels = append(keptTunnels, tunnel)
		}
	}
	s.nodes.tunnels = keptTunnels
	delete(s.nodes.checking, nodeID)
	delete(s.nodes.probeMeta, nodeID)
}

func (s *viewState) afterNodeRemovedInUI(nodeID string, cleanCache bool, name string) {
	if cleanCache {
		keptReports := s.nodes.unifiedReports[:0]
		for _, rep := range s.nodes.unifiedReports {
			if !(rep.IsRemote && rep.NodeID == nodeID) {
				keptReports = append(keptReports, rep)
			}
		}
		s.nodes.unifiedReports = keptReports
	}
	if s.nodes.activeID == nodeID {
		s.selectViewNode(core.LocalNodeID)
	}
	s.enqueueStatusToast(l10n.TRf("nodes.manage.toast.removed", "node", name))
}
