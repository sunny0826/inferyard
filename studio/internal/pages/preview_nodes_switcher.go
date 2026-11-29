//go:build ui_debug && !release

package pages

import (
	"encoding/json"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/components"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/icons/reicon"
	"inferyard/studio/internal/l10n"
)

func extractPreviewHardware(snapshot deviceObject) deviceObject {
	if snapshot == nil {
		return nil
	}
	if hw := snapshot.object("hardware"); len(hw) > 0 {
		return hw
	}
	return snapshot
}

func (p *previewSession) allPreviewNodes() []core.NodeSnapshot {
	s := p.state
	raw := s.nodes.snapshots
	if len(raw) == 0 {
		raw = []core.NodeSnapshot{s.activeNode()}
	}
	out := make([]core.NodeSnapshot, len(raw))
	for i, node := range raw {
		if node.Record.NodeID == core.LocalNodeID {
			if p.nodeUX != nil && p.nodeUX.localCustomName != "" {
				node.Record.DisplayName = p.nodeUX.localCustomName
			}
			if len(node.DeviceSnapshot.Snapshot) == 0 && len(s.device.Snapshot) > 0 {
				node.DeviceSnapshot = s.device
			}
			if len(node.Services) == 0 && len(s.managedServices) > 0 {
				node.Services = s.managedServices
			}
			if node.Record.Platform == "" {
				node.Record.OS, node.Record.Arch, node.Record.Platform = "darwin", "arm64", "darwin/arm64"
			}
			if node.Record.CLIVersion == "" {
				node.Record.CLIVersion = core.Version
			}
			node.Online = true
		}
		out[i] = node
	}
	return out
}

func (p *previewSession) findPreviewNode(nodeID string) (core.NodeSnapshot, bool) {
	for _, node := range p.allPreviewNodes() {
		if node.Record.NodeID == nodeID {
			return node, true
		}
	}
	return core.NodeSnapshot{}, false
}

func (p *previewSession) previewNodeName(c *ui.Context, node core.NodeSnapshot) string {
	name := strings.TrimSpace(node.Record.DisplayName)
	if node.Record.NodeID == core.LocalNodeID && (name == "" || name == core.LocalNodeID) {
		return tr(c, "preview.nodes.role.local")
	}
	return nodeDisplayName(node)
}

func (p *previewSession) previewNodeHardwareLabel(c *ui.Context, node core.NodeSnapshot) string {
	if label := nodePlatformLabel(node); label != "" {
		return label
	}
	if snapshot, err := parseDeviceSnapshot(node.DeviceSnapshot.Snapshot); snapshot != nil && err == nil {
		hw := extractPreviewHardware(snapshot)
		if hwRaw, mErr := json.Marshal(hw); mErr == nil {
			if summary := core.FormatNodeHardwareSummary("", hwRaw); summary != "" {
				return summary
			}
		}
		return p.state.hardwareCompactSummary(c, snapshot, nil)
	}
	return ""
}

func (p *previewSession) previewNodeChecking(nodeID string) bool {
	if nodeID == core.LocalNodeID {
		return p.state.device.Refreshing || p.state.actionBusy("refresh-device")
	}
	return p.nodeUX != nil && (p.nodeUX.checkAllBusy || p.nodeUX.checking[nodeID])
}

func (p *previewSession) previewNodeTransportBadge(c *ui.Context, node core.NodeSnapshot) string {
	if node.Record.NodeID == core.LocalNodeID || node.Record.Transport == core.NodeTransportLocal {
		return tr(c, "preview.nodes.role.local")
	}
	if node.Record.Transport == core.NodeTransportSSH {
		return tr(c, "preview.nodes.transport.ssh")
	}
	if meta, ok := p.nodeUX.probeMeta[node.Record.NodeID]; ok {
		switch meta.NetworkHint {
		case "LAN":
			return tr(c, "preview.nodes.transport.lan")
		case "Tailscale":
			return tr(c, "preview.nodes.transport.tailscale")
		}
	}
	return tr(c, "preview.nodes.transport.mtls")
}

func (p *previewSession) previewNodeStatusBadge(c *ui.Context, node core.NodeSnapshot) (string, stateKind) {
	if p.previewNodeChecking(node.Record.NodeID) {
		return tr(c, "preview.nodes.status.checking"), stateActive
	}
	if !node.Online {
		return tr(c, "nodes.remote.offline"), stateNeutral
	}
	if meta, ok := p.nodeUX.probeMeta[node.Record.NodeID]; ok && meta.LatencyMS != nil && *meta.LatencyMS > 0 {
		return trf(c, "preview.nodes.status.online_ms", "ms", *meta.LatencyMS), stateSuccess
	}
	return tr(c, "nodes.remote.online"), stateSuccess
}

func (p *previewSession) previewNodeCLIOutdated(node core.NodeSnapshot) bool {
	if node.Record.NodeID == core.LocalNodeID {
		return p.state.ready.CLI.Status == "outdated"
	}
	ver := strings.TrimPrefix(strings.TrimSpace(node.Record.CLIVersion), "v")
	hubVer := strings.TrimPrefix(strings.TrimSpace(core.Version), "v")
	return ver != "" && hubVer != "" && hubVer != "dev" && ver != hubVer
}

func (p *previewSession) formatPreviewAgo(c *ui.Context, ts time.Time) string {
	if ts.IsZero() {
		return tr(c, "preview.nodes.last_seen_unknown")
	}
	diff := p.now().Sub(ts)
	switch {
	case diff < time.Minute:
		return tr(c, "preview.nodes.time.just_now")
	case diff < time.Hour:
		return trf(c, "preview.nodes.time.minutes_ago", "count", max(1, int(diff.Minutes())))
	case diff < 24*time.Hour:
		return trf(c, "preview.nodes.time.hours_ago", "count", max(1, int(diff.Hours())))
	default:
		return trf(c, "preview.nodes.time.days_ago", "count", max(1, int(diff.Hours()/24)))
	}
}

func (p *previewSession) renderNodeSwitcher(c *ui.Context) {
	s := p.state
	t := tokens(c)
	nodes := p.allPreviewNodes()
	active, ok := p.findPreviewNode(s.activeNode().Record.NodeID)
	if !ok && len(nodes) > 0 {
		active = nodes[0]
	}
	dotKind := stateSuccess
	if p.previewNodeChecking(active.Record.NodeID) {
		dotKind = stateActive
	} else if !active.Online {
		dotKind = stateNeutral
	}

	ui.Column(c).FillWidth().MinWidth(0).Gap(t.Density.Hairline).Children(func() {
		studioTooltipGroup(c, ui.Row(c).FillWidth().AlignItems(ui.Center).Padding(0, t.Density.Tight).Gap(t.Density.Tight), func() {
			ui.Text(c, tr(c, "nodes.switcher.label")).FontSize(t.Type.ShellLabel).TextColor(t.Color.FgTertiary).Grow(1).MinWidth(0).SingleLine()
			cfgBtn := iconButton(c, reicon.Eye, tr(c, "preview.nodes.action.config_current"), components.IconButtonCompact).Size(22, 22).Padding(0)
			studioTooltip(c, cfgBtn, tr(c, "preview.nodes.action.config_current"))
			if cfgBtn.Clicked() {
				p.openPreviewNodeConfig(active.Record.NodeID)
			}
			addBtn := iconButton(c, reicon.Plus, tr(c, "nodes.dialog.title"), components.IconButtonCompact).Size(22, 22).Padding(0)
			studioTooltip(c, addBtn, tr(c, "nodes.dialog.title"))
			if addBtn.Clicked() {
				s.openAddNodeDialog()
			}
		})

		trigger := ui.Row(c.Key("preview-node-switcher-trigger")).FillWidth().MinWidth(0).AlignItems(ui.Center).Gap(t.Density.Tight).
			Padding(t.Density.Row, t.Density.Stack).Radius(t.Radius.Control).
			Background(t.Color.Surface).Border(1, t.Color.BorderDefault).
			Role(ui.RoleButton).Focusable().Label(tr(c, "nodes.switcher.list_aria"))
		if trigger.Hovered() || p.nodeUX.switcherOpen {
			trigger.Border(1, t.Color.BorderStrong)
		}
		if trigger.Clicked() {
			next := !p.nodeUX.switcherOpen
			s.closeSidebarPopoversExcept(nil)
			p.nodeUX.switcherOpen = next
		}
		trigger.Children(func() {
			ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
				ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(t.Density.Tight).Children(func() {
					ui.Box(c).Size(7, 7).Shrink(0).Radius(t.Radius.Full).Background(stateColor(c, dotKind))
					ui.Text(c, p.previewNodeName(c, active)).Bold().FontSize(t.Type.Body).Grow(1).MinWidth(0).SingleLine()
				})
				if hw := p.previewNodeHardwareLabel(c, active); hw != "" {
					ui.Text(c, hw).FontSize(t.Type.Caption).TextColor(t.Color.FgSecondary).MinWidth(0).SingleLine()
				}
			})
			chev := reicon.ChevronDown
			if p.nodeUX.switcherOpen {
				chev = reicon.ChevronUp
			}
			components.Icon(c, chev).Size(14, 14).Shrink(0).TextColor(t.Color.FgSecondary).Role(ui.RoleNone)
		})

		studioPopover(c, trigger, &p.nodeUX.switcherOpen, func(panel ui.Element) {
			panel.AttachTo(trigger, ui.AnchorBottomLeft, ui.AnchorTopLeft).
				Margin(t.Density.Tight, 0, 0, 0).
				Width(c.Theme().Space(104)).MaxWidthPercent(96).
				Label(tr(c, "nodes.switcher.list_aria"))
			panel.Children(func() {
				p.renderNodeSwitcherPopoverBody(c, nodes, active.Record.NodeID)
			})
		})
	})
}

func (p *previewSession) renderNodeSwitcherPopoverBody(c *ui.Context, nodes []core.NodeSnapshot, activeID string) {
	t := tokens(c)
	online := 0
	for _, n := range nodes {
		if n.Online {
			online++
		}
	}
	ui.Column(c).FillWidth().Gap(t.Density.Row).Children(func() {
		studioTooltipGroup(c, ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(t.Density.Tight), func() {
			ui.Text(c, tr(c, "preview.nodes.popover.title")).Bold().FontSize(t.Type.Caption).TextColor(t.Color.FgPrimary)
			ui.Text(c, trf(c, "preview.nodes.popover.summary", "online", online, "total", len(nodes))).
				FontSize(t.Type.Caption).FontFeatures("tnum").TextColor(t.Color.FgSecondary).Grow(1).MinWidth(0).SingleLine()
			refreshIconButton(c, tr(c, "preview.nodes.popover.check_all"), p.nodeUX.checkAllBusy).
				Size(28, 28).Disabled(p.nodeUX.checkAllBusy).OnClick(p.checkAllPreviewNodes)
		})

		components.ScrollView(c, components.ScrollViewOptions{}).MaxHeight(310).Children(func() {
			ui.Column(c).FillWidth().Gap(t.Density.Hairline).Children(func() {
				for _, node := range nodes {
					p.renderNodeSwitcherRow(c, node, node.Record.NodeID == activeID)
				}
			})
		})

		ui.Box(c).FillWidth().Height(1).Background(t.Color.BorderSubtle)
		addRow := ui.Row(c.Key("popover-add-node")).FillWidth().AlignItems(ui.Center).Gap(t.Density.Row).
			Padding(t.Density.Inset, t.Density.Row).Radius(t.Radius.Control).
			Role(ui.RoleButton).Focusable().Label(tr(c, "nodes.switcher.add"))
		if addRow.Hovered() {
			addRow.Background(t.Color.SurfaceHover)
		}
		if addRow.Clicked() {
			p.nodeUX.switcherOpen = false
			p.state.openAddNodeDialog()
		}
		addRow.Children(func() {
			components.Icon(c, reicon.Plus).Size(14, 14).TextColor(t.Color.Accent).Role(ui.RoleNone)
			ui.Text(c, tr(c, "nodes.switcher.add")).FontSize(t.Type.Body).TextColor(t.Color.FgPrimary).Grow(1).SingleLine()
		})
	})
}

func (p *previewSession) renderNodeSwitcherRow(c *ui.Context, node core.NodeSnapshot, selected bool) {
	t := tokens(c)
	nodeID := node.Record.NodeID
	name := p.previewNodeName(c, node)
	isLocal := nodeID == core.LocalNodeID
	checking := p.previewNodeChecking(nodeID)
	dotKind := stateSuccess
	if checking {
		dotKind = stateActive
	} else if !node.Online {
		dotKind = stateNeutral
	}

	subParts := []string{}
	if hw := p.previewNodeHardwareLabel(c, node); hw != "" {
		subParts = append(subParts, hw)
	}
	if !node.Online && node.Record.LastSeenAt != nil {
		subParts = append(subParts, trf(c, "preview.nodes.last_seen", "time", p.formatPreviewAgo(c, *node.Record.LastSeenAt)))
	} else if node.Online && len(node.Services) > 0 {
		subParts = append(subParts, trf(c, "preview.nodes.activity.services", "count", len(node.Services)))
	}
	if assets := p.nodeUX.assets[nodeID]; assets != nil && len(assets.Downloads) > 0 {
		subParts = append(subParts, trf(c, "preview.nodes.activity.downloads", "count", len(assets.Downloads)))
	}

	row := ui.Row(c.Key("switcher-row-"+nodeID)).FillWidth().AlignItems(ui.Center).Gap(t.Density.Tight).
		Padding(t.Density.Inset, t.Density.Row).Radius(t.Radius.Control)
	if selected {
		row.Background(t.Color.AccentSelection)
	} else if row.Hovered() {
		row.Background(t.Color.SurfaceHover)
	}
	row.Children(func() {
		selectBtn := ui.Column(c.Key("switcher-sel-"+nodeID)).Grow(1).MinWidth(0).Gap(2).
			Role(ui.RoleButton).Focusable().Label(tr(c, "preview.nodes.action.switch") + " · " + name)
		if selectBtn.Clicked() {
			p.nodeUX.switcherOpen = false
			p.state.selectViewNode(nodeID)
		}
		selectBtn.Children(func() {
			ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(t.Density.Tight).Children(func() {
				ui.Box(c).Size(7, 7).Shrink(0).Radius(t.Radius.Full).Background(stateColor(c, dotKind))
				txt := ui.Text(c, name).FontSize(t.Type.Body).MinWidth(0).SingleLine()
				if selected {
					txt.Bold()
				}
				if isLocal {
					ui.Text(c, tr(c, "preview.nodes.role.local")).FontSize(t.Type.ShellLabel).TextColor(t.Color.FgTertiary).Shrink(0).SingleLine()
				} else if checking {
					ui.Text(c, tr(c, "preview.nodes.status.checking")).FontSize(t.Type.ShellLabel).TextColor(stateColor(c, stateActive)).Shrink(0).SingleLine()
				} else if !node.Online {
					ui.Text(c, tr(c, "nodes.remote.offline")).FontSize(t.Type.ShellLabel).TextColor(t.Color.FgTertiary).Shrink(0).SingleLine()
				} else if meta, ok := p.nodeUX.probeMeta[nodeID]; ok && meta.LatencyMS != nil {
					ui.Text(c, trf(c, "preview.nodes.status.latency_short", "ms", *meta.LatencyMS)).FontSize(t.Type.ShellLabel).FontFeatures("tnum").TextColor(t.Color.FgTertiary).Shrink(0).SingleLine()
				}
				if p.previewNodeCLIOutdated(node) && node.Record.CLIVersion != "" {
					inlineBadge(c, "v"+strings.TrimPrefix(node.Record.CLIVersion, "v"), stateWarning, badgeOptions{Size: sizeSM})
				}
				if selected {
					components.Icon(c, reicon.Check).Size(13, 13).Shrink(0).TextColor(t.Color.Accent).Role(ui.RoleNone)
				}
			})
			if len(subParts) > 0 {
				ui.Text(c, strings.Join(subParts, " · ")).FontSize(t.Type.Caption).FontFeatures("tnum").TextColor(t.Color.FgSecondary).MinWidth(0).SingleLine()
			}
		})

		studioTooltipGroup(c, ui.Row(c).Shrink(0).AlignItems(ui.Center).Gap(2), func() {
			checkLabel := tr(c, "preview.nodes.action.check")
			checkBtn := components.Button(c, "", components.ButtonGhost).Size(28, 28).Padding(0).Radius(t.Radius.Control).
				Label(checkLabel + " · " + name).Disabled(checking)
			checkBtn.Children(func() {
				ic := components.Icon(c, reicon.RefreshCw).Size(14, 14).TextColor(t.Color.FgSecondary).Role(ui.RoleNone)
				if checking && !c.Preferences().ReduceMotion {
					phase := checkBtn.Loop("chk-"+nodeID, 800*time.Millisecond, ui.Linear)
					ic.Rotate(float32(phase) * 360)
				}
			})
			studioTooltip(c, checkBtn, checkLabel)
			if checkBtn.Clicked() {
				p.checkPreviewNode(nodeID)
			}

			cfgLabel := tr(c, "preview.nodes.action.config")
			cfgBtn := components.Button(c, "", components.ButtonGhost).Size(28, 28).Padding(0).Radius(t.Radius.Control).
				Label(cfgLabel + " · " + name)
			cfgBtn.Children(func() {
				components.Icon(c, reicon.Eye).Size(14, 14).TextColor(t.Color.FgSecondary).Role(ui.RoleNone)
			})
			studioTooltip(c, cfgBtn, cfgLabel)
			if cfgBtn.Clicked() {
				p.nodeUX.switcherOpen = false
				p.openPreviewNodeConfig(nodeID)
			}

			if !isLocal {
				rmLabel := tr(c, "preview.nodes.action.remove")
				rmBtn := components.Button(c, "", components.ButtonGhost).Size(28, 28).Padding(0).Radius(t.Radius.Control).
					Label(rmLabel + " · " + name)
				rmBtn.Children(func() {
					components.Icon(c, reicon.Trash).Size(14, 14).TextColor(stateColor(c, stateDanger)).Role(ui.RoleNone)
				})
				studioTooltip(c, rmBtn, rmLabel)
				if rmBtn.Clicked() {
					p.nodeUX.switcherOpen = false
					p.requestPreviewRemoveNode(nodeID)
				}
			}
		})
	})
}

func (p *previewSession) checkPreviewNode(nodeID string) {
	if nodeID == "" || p.previewNodeChecking(nodeID) {
		return
	}
	if nodeID == core.LocalNodeID {
		p.state.refreshDevice()
		return
	}
	p.nodeUX.checking[nodeID] = true
	fail := p.takeFailure()
	p.after("node-probe-"+nodeID, 360*time.Millisecond, func() {
		delete(p.nodeUX.checking, nodeID)
		wasBatch := p.nodeUX.checkAllBusy && len(p.nodeUX.checking) == 0
		if len(p.nodeUX.checking) == 0 {
			p.nodeUX.checkAllBusy = false
		}
		ts := p.now()
		captured := ts.UTC().Format("2006-01-02 15:04 UTC")
		for i := range p.state.nodes.snapshots {
			snap := &p.state.nodes.snapshots[i]
			if snap.Record.NodeID != nodeID {
				continue
			}
			prev := p.nodeUX.probeMeta[nodeID]
			if fail {
				snap.Online = false
				prev.CheckedAt = ts
				prev.LastError = core.Err("node_offline")
				p.nodeUX.probeMeta[nodeID] = prev
				p.state.syncCachedRemoteReportStates()
				if !wasBatch {
					p.state.enqueueStatusToast(l10n.TRf("preview.nodes.toast.offline", "node", nodeDisplayName(*snap)))
				}
			} else {
				snap.Online = true
				snap.Record.LastSeenAt = &ts
				snap.DeviceSnapshot.CapturedAt = &captured
				lat := 18
				if nodeID == previewWinNodeID {
					lat = 6
				} else if nodeID == previewROCmNodeID {
					lat = 24
				}
				prev.LatencyMS = &lat
				prev.CheckedAt = ts
				prev.LastError = nil
				p.nodeUX.probeMeta[nodeID] = prev
				p.state.syncCachedRemoteReportStates()
				if !wasBatch {
					p.state.enqueueStatusToast(l10n.TRf("preview.nodes.toast.online_ms", "node", nodeDisplayName(*snap), "ms", lat))
				}
			}
		}
		if wasBatch {
			nodes := p.allPreviewNodes()
			online := 0
			for _, n := range nodes {
				if n.Online {
					online++
				}
			}
			p.state.enqueueStatusToast(l10n.TRf("preview.nodes.popover.checked_all", "online", online, "total", len(nodes)))
		}
	})
}

func (p *previewSession) checkAllPreviewNodes() {
	if p.nodeUX.checkAllBusy {
		return
	}
	p.nodeUX.checkAllBusy = true
	started := 0
	for _, n := range p.allPreviewNodes() {
		if n.Record.NodeID != core.LocalNodeID {
			started++
			p.checkPreviewNode(n.Record.NodeID)
		}
	}
	if started == 0 {
		p.nodeUX.checkAllBusy = false
		p.state.enqueueStatusToast(l10n.TRf("preview.nodes.popover.checked_all", "online", 1, "total", 1))
	}
}
