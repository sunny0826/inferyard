//go:build ui_debug && !release

package pages

import (
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/components"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/icons/reicon"
	"inferyard/studio/internal/l10n"
	"inferyard/studio/internal/remote"
)

func (p *previewSession) requestPreviewRemoveNode(nodeID string) {
	if nodeID == "" || nodeID == core.LocalNodeID {
		return
	}
	if _, ok := p.findPreviewNode(nodeID); !ok {
		return
	}
	p.nodeUX.removeTargetID = nodeID
	p.nodeUX.removeCleanCache = false
	p.nodeUX.removeOpen = true
}

func (p *previewSession) openAddRemoteModelDir(nodeID string) {
	node, ok := p.findPreviewNode(nodeID)
	if !ok {
		return
	}
	p.nodeUX.addDirNodeID = nodeID
	if strings.EqualFold(node.Record.OS, "windows") {
		p.nodeUX.addDirDraft = `E:\LLM-Models`
	} else {
		p.nodeUX.addDirDraft = "/data/llm-models"
	}
	p.nodeUX.addDirOpen = true
}

func (p *previewSession) previewTunnelsForNode(nodeID string) []remote.TunnelInfo {
	var out []remote.TunnelInfo
	for _, tunnel := range p.state.nodes.tunnels {
		if tunnel.NodeID == nodeID {
			out = append(out, tunnel)
		}
	}
	return out
}

func (p *previewSession) previewCachedReportCount(nodeID string) int {
	count := 0
	for _, rep := range p.state.reportSummaries() {
		if rep.IsRemote && (nodeID == "" || rep.NodeID == nodeID) {
			count++
		}
	}
	return count
}

func (p *previewSession) renderPreviewRemoveNodeDialog(c *ui.Context) {
	node, ok := p.findPreviewNode(p.nodeUX.removeTargetID)
	if !ok && p.nodeUX.removeOpen {
		p.nodeUX.removeOpen = false
	}
	t := tokens(c)
	studioDialog(c.Key("preview-remove-node-dialog"), &p.nodeUX.removeOpen, components.DialogOptions{
		Label: tr(c, "preview.nodes.remove.title"),
	}, func(panel ui.Element) {
		panel.Width(c.Theme().Space(136)).MaxWidthPercent(92).Children(func() {
			if !ok {
				return
			}
			nodeID := node.Record.NodeID
			name := p.previewNodeName(c, node)
			statusText, statusKind := p.previewNodeStatusBadge(c, node)
			tunnels := p.previewTunnelsForNode(nodeID)
			cachedCount := p.previewCachedReportCount(nodeID)
			isActiveView := p.state.activeNode().Record.NodeID == nodeID

			ui.Column(c).FillWidth().Gap(t.Density.CardGap).Children(func() {
				heading(c, tr(c, "preview.nodes.remove.title"), 2)

				applyMaterial(c, ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(t.Density.Row).
					Padding(t.Density.Stack).Radius(t.Radius.Control).Border(1, t.Color.BorderSubtle), materialSunken).Children(func() {
					icon := reicon.Monitor
					if strings.EqualFold(node.Record.OS, "linux") || node.Record.Transport == core.NodeTransportSSH {
						icon = reicon.Server
					}
					components.Icon(c, icon).Size(18, 18).Shrink(0).TextColor(t.Color.FgSecondary).Role(ui.RoleNone)
					ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
						ui.Text(c, name).Bold().FontSize(t.Type.CardTitle).MinWidth(0).SingleLine()
						if hw := p.previewNodeHardwareLabel(c, node); hw != "" {
							ui.Text(c, hw+" · "+nodeTargetPlatform(node)).FontSize(t.Type.Caption).FontFeatures("tnum").TextColor(t.Color.FgSecondary).MinWidth(0).SingleLine()
						}
					})
					inlineBadge(c, statusText, statusKind, badgeOptions{Size: sizeSM, Style: badgeDot})
				})

				ui.Text(c, tr(c, "preview.nodes.remove.desc")).FontSize(t.Type.Body).TextColor(t.Color.FgSecondary)

				if len(tunnels) > 0 || isActiveView {
					scale := stateScale(c, stateWarning)
					applyNeutralNoticeStrip(c, ui.Column(c).FillWidth().Gap(t.Density.Tight), scale, false).Children(func() {
						if len(tunnels) > 0 {
							ui.Row(c).AlignItems(ui.Center).Gap(t.Density.Tight).Children(func() {
								components.Icon(c, reicon.Link).Size(14, 14).Shrink(0).TextColor(semanticAccentColor(c, scale)).Role(ui.RoleNone)
								ui.Text(c, trf(c, "preview.nodes.remove.impact_tunnels", "count", len(tunnels))).
									FontSize(t.Type.Caption).FontFeatures("tnum").TextColor(t.Color.FgPrimary).Grow(1).MinWidth(0)
							})
						}
						if isActiveView {
							ui.Row(c).AlignItems(ui.Center).Gap(t.Density.Tight).Children(func() {
								components.Icon(c, reicon.Info).Size(14, 14).Shrink(0).TextColor(semanticAccentColor(c, scale)).Role(ui.RoleNone)
								ui.Text(c, tr(c, "preview.nodes.remove.impact_active")).
									FontSize(t.Type.Caption).TextColor(t.Color.FgPrimary).Grow(1).MinWidth(0)
							})
						}
					})
				}

				if cachedCount > 0 {
					components.Checkbox(c, &p.nodeUX.removeCleanCache, trf(c, "preview.nodes.remove.clean_reports", "count", cachedCount))
				}

				ui.Box(c).FillWidth().Height(1).Background(t.Color.BorderSubtle)
				ui.Row(c).FillWidth().Justify(ui.End).Gap(t.Density.Row).Children(func() {
					if button(c, tr(c, "common.cancel")).Clicked() {
						p.nodeUX.removeOpen = false
						p.nodeUX.removeTargetID = ""
					}
					if dangerButton(c, tr(c, "preview.nodes.remove.confirm")).Clicked() {
						p.confirmPreviewRemoveNode(nodeID, p.nodeUX.removeCleanCache)
					}
				})
			})
		})
	})
}

func (p *previewSession) confirmPreviewRemoveNode(nodeID string, cleanCache bool) {
	s := p.state
	node, ok := p.findPreviewNode(nodeID)
	name := nodeID
	if ok {
		name = nodeDisplayName(node)
	}
	p.nodeUX.removeOpen = false
	p.nodeUX.removeTargetID = ""
	if p.takeFailure() {
		s.failure = core.Err("remote_rpc_failed")
		s.failurePage = s.selected
		return
	}
	if p.nodeUX.configNodeID == nodeID {
		p.nodeUX.configOpen = false
		p.nodeUX.configNodeID = ""
	}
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
	delete(p.nodeUX.checking, nodeID)
	delete(p.nodeUX.probeMeta, nodeID)
	delete(p.nodeUX.assets, nodeID)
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
	s.enqueueStatusToast(l10n.TRf("preview.nodes.toast.removed", "node", name))
}

func (p *previewSession) renderPreviewAddRemoteDirDialog(c *ui.Context) {
	node, ok := p.findPreviewNode(p.nodeUX.addDirNodeID)
	if !ok && p.nodeUX.addDirOpen {
		p.nodeUX.addDirOpen = false
	}
	t := tokens(c)
	title := tr(c, "preview.nodes.lib.add_model_dir")
	if ok {
		title = trf(c, "preview.nodes.lib.add_dir_title", "node", p.previewNodeName(c, node))
	}
	studioDialog(c.Key("preview-add-remote-dir-dialog"), &p.nodeUX.addDirOpen, components.DialogOptions{Label: title}, func(panel ui.Element) {
		panel.Width(c.Theme().Space(128)).MaxWidthPercent(92).Children(func() {
			if !ok {
				return
			}
			trimmed := strings.TrimSpace(p.nodeUX.addDirDraft)
			ui.Column(c).FillWidth().Gap(t.Density.CardGap).Children(func() {
				heading(c, title, 2)
				ui.Text(c, tr(c, "preview.nodes.lib.add_dir_desc")).FontSize(t.Type.Caption).TextColor(t.Color.FgSecondary)
				field(c, tr(c, "preview.nodes.lib.add_dir_label"), &p.nodeUX.addDirDraft)
				ui.Box(c).FillWidth().Height(1).Background(t.Color.BorderSubtle)
				ui.Row(c).FillWidth().Justify(ui.End).Gap(t.Density.Row).Children(func() {
					if button(c, tr(c, "common.cancel")).Clicked() {
						p.nodeUX.addDirOpen = false
					}
					if primaryButton(c, tr(c, "preview.nodes.lib.add_dir_confirm")).Disabled(trimmed == "").Clicked() {
						assets := p.ensureRemoteAssets(node)
						assets.ExtraRoots = append(assets.ExtraRoots, trimmed)
						p.nodeUX.addDirOpen = false
						p.state.enqueueStatusToast(l10n.TRf("preview.nodes.lib.toast.dir_added", "node", nodeDisplayName(node), "path", trimmed))
					}
				})
			})
		})
	})
}
