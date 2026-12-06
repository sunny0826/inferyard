package pages

import (
	"maps"
	"path"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/components"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/dots"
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
					impactRow := func(icon func() *ui.SVG, text string) {
						ui.Row(c).AlignItems(ui.Center).Gap(t.Density.Tight).Children(func() {
							components.Icon(c, icon).Size(14, 14).Shrink(0).TextColor(semanticAccentColor(c, scale)).Role(ui.RoleNone)
							prettyText(c, text).FontSize(t.Type.Caption).TextColor(t.Color.FgPrimary).Grow(1).MinWidth(0)
						})
					}
					applyNeutralNoticeStrip(c, ui.Column(c).FillWidth().Gap(t.Density.Tight), scale, false).Children(func() {
						if tunnelCount > 0 {
							impactRow(remixicon.Link, trf(c, "nodes.remove.impact_tunnels", "count", tunnelCount))
						}
						if isActiveView {
							impactRow(remixicon.Info, tr(c, "nodes.remove.impact_active"))
						}
					})
				}

				if cachedCount > 0 {
					components.Checkbox(c, &s.nodes.removeCleanCache, trf(c, "nodes.remove.clean_reports", "count", cachedCount)).Disabled(s.busy)
				}

				cardDivider(c)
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
				cardDivider(c)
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
	if confirmAlertDialog(c, &s.nodes.configCleanConfirm, tr(c, "nodes.settings.cleanup_title"), trf(c, "nodes.settings.clean_node_title", "node", s.nodeName(c, node)), tr(c, "nodes.settings.clean_node_message"), tr(c, "nodes.settings.clean_current"), "", true) != components.DialogConfirmed || !node.Online {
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
		t := tokens(c)
		b := ui.ButtonBase(c).Size(t.Control.MD, t.Control.MD).Shrink(0).AlignSelf(ui.Start).
			AlignItems(ui.Center).Justify(ui.Center).Label(a11y).Disabled(true)
		applyTactileButtonMaterial(c, b, neutralTactileIconFace(c), studioSquareIconMetrics(t))
		b.Children(func() { dotLoader(c, dots.PatternOrbit, 14, t.Color.Accent, "") })
		studioTooltip(c, b, label)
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
	btn := components.Button(c, "", components.ButtonGhost).Size(28, 28).Padding(0).Radius(t.Radius.Control).
		Label(label + " · " + nodeDisplayName(node)).Disabled(running || s.busy)
	btn.Children(func() {
		if running {
			dotLoader(c, dots.PatternOrbit, 14, t.Color.Accent, "")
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

func cloneErrorDetails(src map[string]any) map[string]any {
	if len(src) == 0 {
		return map[string]any{}
	}
	return maps.Clone(src)
}

func nodeUpgradeError(e *core.ApiError) *core.ApiError {
	if e == nil {
		return nil
	}
	if e.Code == "conflict" {
		if reason := strings.TrimSpace(stringDetail(e.Details, "reason")); reason != "" {
			if key, ok := nodeUpgradeErrorKeys[reason]; ok {
				out := *e
				out.Code = reason
				out.Message = l10n.TRf(key, "version", strings.TrimPrefix(core.Version, "v"))
				out.Details = cloneErrorDetails(e.Details)
				out.Details[internalErrorScopeKey] = "node_upgrade"
				return &out
			}
			if label := conflictReasonLabel(reason); label != "" {
				out := *e
				out.Message = label
				return &out
			}
		}
	}
	key, ok := nodeUpgradeErrorKeys[e.Code]
	if !ok {
		if msg, known := humanKnown(e.Code); known && e.Message != "" && e.Message != msg {
			out := *e
			if strings.TrimSpace(stringDetail(e.Details, "detail")) == "" && !isBoilerplateErrorMessage(e.Code, e.Message, e.Details) {
				out.Details = cloneErrorDetails(e.Details)
				out.Details["detail"] = strings.TrimSpace(e.Message)
			}
			out.Message = msg
			return &out
		}
		return e
	}
	out := *e
	reason := l10n.TRf(key, "version", strings.TrimPrefix(core.Version, "v"))
	out.Message = reason
	detail := strings.TrimSpace(e.Message)
	hasDistinct := e.Code == "cli_upgrade_failed" && detail != "" && !isBoilerplateErrorMessage(e.Code, detail, e.Details)
	if hasDistinct {
		out.Message = l10n.TRf("nodes.lib.dl_error_detail", "reason", reason, "detail", detail)
	}
	out.Details = cloneErrorDetails(e.Details)
	out.Details[internalErrorScopeKey] = "node_upgrade"
	if hasDistinct && strings.TrimSpace(stringDetail(out.Details, "detail")) == "" {
		out.Details["detail"] = detail
	}
	return &out
}
