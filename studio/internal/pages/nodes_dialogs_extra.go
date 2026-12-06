package pages

import (
	"path"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/components"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/icons/remixicon"
	"inferyard/studio/internal/l10n"
)

func (s *viewState) requestRemoveNode(nodeID string) {
	if nodeID == "" || nodeID == core.LocalNodeID {
		return
	}
	if _, ok := s.findNode(nodeID); !ok {
		return
	}
	s.nodes.removeTargetID = nodeID
	s.nodes.removeCleanCache = false
	s.nodes.removeOpen = true
}

func (s *viewState) openAddRemoteModelDir(nodeID string) {
	node, ok := s.findNode(nodeID)
	if !ok || !node.Online || nodeID == core.LocalNodeID {
		return
	}
	s.nodes.addDirNodeID = nodeID
	s.nodes.addDirDraft = ""
	s.nodes.addDirOpen = true
}

func nodeUsesWindowsPaths(node core.NodeSnapshot) bool {
	return strings.EqualFold(node.Record.OS, "windows") || strings.HasPrefix(nodeTargetPlatform(node), "windows/")
}

func nodeModelDirPlaceholder(node core.NodeSnapshot) string {
	if nodeUsesWindowsPaths(node) {
		return `E:\LLM-Models`
	}
	return "/data/llm-models"
}

func nodeModelDirAbsolute(node core.NodeSnapshot, dir string) bool {
	if strings.ContainsRune(dir, 0) {
		return false
	}
	if !nodeUsesWindowsPaths(node) {
		return path.IsAbs(dir)
	}
	dir = strings.ReplaceAll(dir, `\`, "/")
	if rest, unc := strings.CutPrefix(dir, "//"); unc {
		server, share, _ := strings.Cut(rest, "/")
		return server != "" && share != "" && share[0] != '/'
	}
	return len(dir) >= 3 && strings.ContainsRune("ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz", rune(dir[0])) && dir[1:3] == ":/"
}

func (s *viewState) nodeTunnelCount(nodeID string) int {
	count := 0
	for _, tunnel := range s.nodes.tunnels {
		if tunnel.NodeID == nodeID {
			count++
		}
	}
	return count
}

func (s *viewState) nodeCachedReportCount(nodeID string) int {
	count := 0
	for _, rep := range s.reportSummaries() {
		if rep.IsRemote && rep.NodeID == nodeID {
			count++
		}
	}
	return count
}

func (s *viewState) renderRemoveNodeDialog(c *ui.Context) {
	node, ok := s.findNode(s.nodes.removeTargetID)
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
			name := s.nodeName(c, node)
			statusText, statusKind := s.nodeStatusBadge(c, node)
			tunnelCount := s.nodeTunnelCount(nodeID)
			cachedCount := s.nodeCachedReportCount(nodeID)
			isActiveView := s.activeNode().Record.NodeID == nodeID

			ui.Column(c).FillWidth().Gap(t.Density.CardGap).Children(func() {
				heading(c, tr(c, "nodes.remove.title"), 2)

				applyMaterial(c, ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(t.Density.Row).
					Padding(t.Density.Stack).Radius(t.Radius.Control).Border(1, t.Color.BorderSubtle), materialSunken).Children(func() {
					renderBrandOSIcon(c, nodeOSHint(node), 18, t.Color.FgSecondary)
					ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
						nameEl := ui.Text(c, name).Bold().FontSize(t.Type.CardTitle).MinWidth(0).SingleLine()
						studioTooltipIfTruncated(c, nameEl, name, name, t.Type.CardTitle, true)
						if hw := s.nodeHardwareLabel(c, node); hw != "" {
							hwPlatform := hw + " · " + nodeTargetPlatform(node)
							gpuHint := nodeGPUHint(node, hw)
							if svg, _ := resolveBrandHardwareIcon(gpuHint); svg != nil {
								ui.Row(c).FillWidth().MinWidth(0).AlignItems(ui.Center).Gap(t.Density.Tight).Children(func() {
									renderBrandHardwareIcon(c, gpuHint, 12, remixicon.Cpu, t.Color.FgSecondary)
									hwEl := ui.Text(c, hwPlatform).FontSize(t.Type.Caption).FontFeatures("tnum").TextColor(t.Color.FgSecondary).Grow(1).MinWidth(0).SingleLine()
									studioTooltipIfTruncated(c, hwEl, hwPlatform, hwPlatform, t.Type.Caption, false)
								})
							} else {
								hwEl := ui.Text(c, hwPlatform).FontSize(t.Type.Caption).FontFeatures("tnum").TextColor(t.Color.FgSecondary).MinWidth(0).SingleLine()
								studioTooltipIfTruncated(c, hwEl, hwPlatform, hwPlatform, t.Type.Caption, false)
							}
						}
					})
					inlineBadge(c, statusText, statusKind, badgeOptions{Size: sizeSM, Style: badgeDot})
				})

				prettyText(c, tr(c, "nodes.remove.desc")).FontSize(t.Type.Body).TextColor(t.Color.FgSecondary)

				if tunnelCount > 0 || isActiveView {
					scale := stateScale(c, stateWarning)
					applyNeutralNoticeStrip(c, ui.Column(c).FillWidth().Gap(t.Density.Tight), scale, false).Children(func() {
						if tunnelCount > 0 {
							ui.Row(c).AlignItems(ui.Center).Gap(t.Density.Tight).Children(func() {
								components.Icon(c, remixicon.Link).Size(14, 14).Shrink(0).TextColor(semanticAccentColor(c, scale)).Role(ui.RoleNone)
								prettyText(c, trf(c, "nodes.remove.impact_tunnels", "count", tunnelCount)).
									FontSize(t.Type.Caption).TextColor(t.Color.FgPrimary).Grow(1).MinWidth(0)
							})
						}
						if isActiveView {
							ui.Row(c).AlignItems(ui.Center).Gap(t.Density.Tight).Children(func() {
								components.Icon(c, remixicon.Info).Size(14, 14).Shrink(0).TextColor(semanticAccentColor(c, scale)).Role(ui.RoleNone)
								prettyText(c, tr(c, "nodes.remove.impact_active")).
									FontSize(t.Type.Caption).TextColor(t.Color.FgPrimary).Grow(1).MinWidth(0)
							})
						}
					})
				}

				if cachedCount > 0 {
					components.Checkbox(c, &s.nodes.removeCleanCache, trf(c, "nodes.remove.clean_reports", "count", cachedCount)).Disabled(s.busy)
				}

				ui.Box(c).FillWidth().Height(1).Background(t.Color.BorderSubtle)
				ui.Row(c).FillWidth().Justify(ui.End).Gap(t.Density.Row).Children(func() {
					if button(c, tr(c, "common.cancel")).Disabled(s.busy).Clicked() {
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

func (s *viewState) renderAddRemoteDirDialog(c *ui.Context) {
	node, ok := s.findNode(s.nodes.addDirNodeID)
	if !ok && s.nodes.addDirOpen {
		s.nodes.addDirOpen = false
	}
	t := tokens(c)
	title := tr(c, "nodes.lib.add_model_dir")
	if ok {
		title = trf(c, "nodes.lib.add_dir_title", "node", s.nodeName(c, node))
	}
	studioDialog(c.Key("add-remote-dir-dialog"), &s.nodes.addDirOpen, components.DialogOptions{Label: title}, func(panel ui.Element) {
		panel.Width(c.Theme().Space(128)).MaxWidthPercent(92).Children(func() {
			if !ok {
				return
			}
			trimmed := strings.TrimSpace(s.nodes.addDirDraft)
			ui.Column(c).FillWidth().Gap(t.Density.CardGap).Children(func() {
				heading(c, title, 2)
				prettyText(c, tr(c, "nodes.lib.add_dir_desc")).FontSize(t.Type.Caption).TextColor(t.Color.FgSecondary)
				label := tr(c, "nodes.lib.add_dir_label")
				validPath := nodeModelDirAbsolute(node, trimmed)
				validation := ""
				if trimmed != "" && !validPath {
					validation = tr(c, "nodes.lib.path_absolute")
				}
				monoFieldWithSubmit(c, label, "", nodeModelDirPlaceholder(node), validation, &s.nodes.addDirDraft, func() {
					if !s.busy && node.Online && validPath {
						s.changeNodeModelRoot(node, trimmed, false)
					}
				})
				ui.Box(c).FillWidth().Height(1).Background(t.Color.BorderSubtle)
				ui.Row(c).FillWidth().Justify(ui.End).Gap(t.Density.Row).Children(func() {
					if button(c, tr(c, "common.cancel")).Disabled(s.busy).Clicked() {
						s.nodes.addDirOpen = false
					}
					if primaryButton(c, tr(c, "nodes.lib.add_dir_confirm")).Disabled(s.busy || !node.Online || !validPath).Clicked() {
						s.changeNodeModelRoot(node, trimmed, false)
					}
				})
			})
		})
	})
}

func (s *viewState) renderNodeConfigCleanupDialog(c *ui.Context) {
	c.Key("node-config-cleanup-dialog")
	node, ok := s.findNode(s.nodes.configNodeID)
	if !ok || node.Record.NodeID == core.LocalNodeID {
		s.nodes.configCleanConfirm = false
	}
	if studioDestructiveAlertDialog(c, &s.nodes.configCleanConfirm, components.AlertDialogOptions{
		DialogOptions: components.DialogOptions{Label: tr(c, "nodes.settings.cleanup_title")},
		Title:         trf(c, "nodes.settings.clean_node_title", "node", s.nodeName(c, node)),
		Message:       tr(c, "nodes.settings.clean_node_message"),
		ConfirmLabel:  tr(c, "nodes.settings.clean_current"),
		CancelLabel:   tr(c, "common.cancel"),
	}) != components.DialogConfirmed || !node.Online {
		return
	}
	clean := s.nodes.cleanNodeFn
	if clean == nil && s.service != nil {
		clean = s.service.CleanNodeWorkspace
	}
	if clean == nil {
		return
	}
	s.performRemoteAction("clean-remote-node", func() (string, *core.ApiError) {
		if _, err := clean(s.nodeContext(), node.Record.NodeID); err != nil {
			return "", err
		}
		s.updateView(s.syncNodeState)
		return l10n.TR("nodes.settings.clean_done"), nil
	})
}
