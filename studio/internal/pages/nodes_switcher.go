package pages

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/components"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/dots"
	"inferyard/studio/internal/icons/remixicon"
)

func nodeDisplayName(node core.NodeSnapshot) string {
	if name := strings.TrimSpace(node.Record.DisplayName); name != "" {
		return name
	}
	if name := strings.TrimSpace(node.Record.Hostname); name != "" {
		return name
	}
	return node.Record.NodeID
}

func nodePlatformLabel(node core.NodeSnapshot) string {
	if hardware := core.FormatNodeHardwareSummary(node.Record.HardwareSummary, node.DeviceSnapshot.Snapshot); hardware != "" {
		return hardware
	}
	platform := strings.TrimSpace(node.Record.Platform)
	if platform == "" {
		platform = strings.TrimSpace(node.Record.OS + " " + node.Record.Arch)
	}
	return platform
}

func nodeHardware(snapshot deviceObject) deviceObject {
	if snapshot == nil {
		return nil
	}
	if hw := snapshot.object("hardware"); len(hw) > 0 {
		return hw
	}
	return snapshot
}

func (s *viewState) nodeName(c *ui.Context, node core.NodeSnapshot) string {
	name := strings.TrimSpace(node.Record.DisplayName)
	if node.Record.NodeID == core.LocalNodeID && (name == "" || name == core.LocalNodeID) {
		return tr(c, "nodes.role.local")
	}
	return nodeDisplayName(node)
}

func (s *viewState) nodeHardwareLabel(c *ui.Context, node core.NodeSnapshot) string {
	if summary := core.FormatNodeHardwareSummary(node.Record.HardwareSummary, node.DeviceSnapshot.Snapshot); summary != "" {
		return summary
	}
	if snapshot, err := parseDeviceSnapshot(node.DeviceSnapshot.Snapshot); snapshot != nil && err == nil {
		if raw, err := json.Marshal(nodeHardware(snapshot)); err == nil {
			if summary := core.FormatNodeHardwareSummary("", raw); summary != "" {
				return summary
			}
		}
		if summary := s.hardwareCompactSummary(c, snapshot, nil); summary != "" {
			return summary
		}
	}
	return nodeTargetPlatform(node)
}

func (s *viewState) nodeChecking(nodeID string) bool {
	return s.nodes.checkAllBusy || s.nodes.checking[nodeID] ||
		(nodeID == core.LocalNodeID && (s.device.Refreshing || s.actionBusy("refresh-device")))
}

func (s *viewState) nodeTransportBadge(c *ui.Context, node core.NodeSnapshot) string {
	if node.Record.NodeID == core.LocalNodeID || node.Record.Transport == core.NodeTransportLocal {
		return tr(c, "nodes.role.local")
	}
	if node.Record.Transport == core.NodeTransportSSH {
		return tr(c, "nodes.transport.ssh")
	}
	switch strings.ToLower(node.Record.NetworkHint) {
	case "lan":
		return tr(c, "nodes.transport.lan")
	case "tailscale":
		return tr(c, "nodes.transport.tailscale")
	}
	return tr(c, "nodes.transport.mtls")
}

func (s *viewState) nodeStatusBadge(c *ui.Context, node core.NodeSnapshot) (string, stateKind) {
	if s.nodeChecking(node.Record.NodeID) {
		return tr(c, "nodes.status.checking"), stateActive
	}
	if !node.Online {
		return tr(c, "nodes.remote.offline"), stateNeutral
	}
	if node.LatencyMS != nil {
		return trf(c, "nodes.status.online_ms", "ms", *node.LatencyMS), stateSuccess
	}
	return tr(c, "nodes.remote.online"), stateSuccess
}

func (s *viewState) nodeCLIOutdated(node core.NodeSnapshot) bool {
	if node.Record.NodeID == core.LocalNodeID {
		return s.ready.CLI.Status == "outdated"
	}
	return core.NodeCLIOutdated(strings.TrimPrefix(node.Record.CLIVersion, "v"), strings.TrimPrefix(core.Version, "v"))
}

func (s *viewState) formatNodeAgo(c *ui.Context, ts time.Time) string {
	if ts.IsZero() {
		return tr(c, "nodes.last_seen_unknown")
	}
	diff := s.currentTime().Sub(ts)
	switch {
	case diff < time.Minute:
		return tr(c, "nodes.time.just_now")
	case diff < time.Hour:
		return trf(c, "nodes.time.minutes_ago", "count", max(1, int(diff.Minutes())))
	case diff < 24*time.Hour:
		return trf(c, "nodes.time.hours_ago", "count", max(1, int(diff.Hours())))
	default:
		return trf(c, "nodes.time.days_ago", "count", max(1, int(diff.Hours()/24)))
	}
}

func (s *viewState) nodeSwitcher(c *ui.Context) {
	t := tokens(c)
	active := s.activeNode()
	nodes := s.nodes.snapshots
	if len(nodes) == 0 {
		nodes = []core.NodeSnapshot{active}
	}
	activeChecking := s.nodeChecking(active.Record.NodeID)
	dotKind := stateSuccess
	if activeChecking {
		dotKind = stateActive
	} else if !active.Online {
		dotKind = stateNeutral
	}

	ui.Column(c).FillWidth().MinWidth(0).Gap(t.Density.Hairline).Children(func() {
		studioTooltipGroup(c, ui.Row(c).FillWidth().AlignItems(ui.Center).Padding(0, t.Density.Tight).Gap(t.Density.Tight), func() {
			ui.Text(c, tr(c, "nodes.switcher.label")).FontSize(t.Type.ShellLabel).TextColor(t.Color.FgTertiary).Grow(1).MinWidth(0).SingleLine()
			cfgBtn := iconButton(c, remixicon.Eye, tr(c, "nodes.action.config_current"), components.IconButtonCompact).Size(24, 24).Padding(0)
			if cfgBtn.Clicked() {
				s.nodes.switcherOpen = false
				s.openNodeConfig(active.Record.NodeID)
			}
			addBtn := iconButton(c, remixicon.Plus, tr(c, "nodes.dialog.title"), components.IconButtonCompact).Size(24, 24).Padding(0)
			if addBtn.Clicked() {
				s.nodes.switcherOpen = false
				s.openAddNodeDialog()
			}
		})

		trigger := ui.Row(c.Key("node-switcher-trigger")).FillWidth().MinWidth(0).AlignItems(ui.Center).Gap(t.Density.Tight).
			Padding(t.Density.Row, t.Density.Stack).Radius(t.Radius.Control).
			Background(t.Color.Surface).Border(1, t.Color.BorderDefault).
			Role(ui.RoleButton).Focusable().Label(tr(c, "nodes.switcher.list_aria"))
		if trigger.Pressed() {
			trigger.Background(t.Color.SurfacePressed).Border(1, t.Color.BorderStrong)
		} else if trigger.Hovered() || s.nodes.switcherOpen {
			trigger.Border(1, t.Color.BorderStrong)
		}
		if trigger.Clicked() {
			next := !s.nodes.switcherOpen
			s.closeSidebarPopoversExcept(nil)
			s.nodes.switcherOpen = next
		}
		hwLineH := captionLineHeight(c)
		trigger.Children(func() {
			ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
				ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(t.Density.Tight).Children(func() {
					ui.Box(c).Size(12, 12).Shrink(0).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
						if activeChecking {
							dotLoader(c, dots.PatternRadar, 12, stateColor(c, stateActive), "")
						} else {
							ui.Box(c).Size(7, 7).Shrink(0).Radius(t.Radius.Full).Background(stateColor(c, dotKind))
						}
					})
					ui.Box(c).Size(14, 14).Shrink(0).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
						renderBrandOSIcon(c, nodeOSHint(active), 13, t.Color.FgSecondary)
					})
					ui.Text(c, s.nodeName(c, active)).Bold().FontSize(t.Type.Body).Grow(1).MinWidth(0).SingleLine()
				})
				ui.Box(c).FillWidth().MinHeight(hwLineH).Children(func() {
					if hw := s.nodeHardwareLabel(c, active); hw != "" {
						if gpuHint := distinctNodeGPUHint(active, hw); gpuHint != "" {
							ui.Row(c).FillWidth().MinWidth(0).AlignItems(ui.Center).Gap(t.Density.Tight).Children(func() {
								renderBrandHardwareIcon(c, gpuHint, 12, remixicon.Cpu, t.Color.FgSecondary)
								ui.Text(c, hw).FontSize(t.Type.Caption).TextColor(t.Color.FgSecondary).Grow(1).MinWidth(0).SingleLine()
							})
						} else {
							ui.Text(c, hw).FontSize(t.Type.Caption).TextColor(t.Color.FgSecondary).MinWidth(0).SingleLine()
						}
					}
				})
			})
			chev := remixicon.ChevronDown
			if s.nodes.switcherOpen {
				chev = remixicon.ChevronUp
			}
			components.Icon(c, chev).Size(14, 14).Shrink(0).TextColor(t.Color.FgSecondary).Role(ui.RoleNone)
		})

		popWidth := c.Theme().Space(112)
		studioPopover(c, trigger, &s.nodes.switcherOpen, popoverMotion{kind: motionMenu, width: popWidth}, func(panel ui.Element) {
			panel.AttachTo(trigger, ui.AnchorBottomLeft, ui.AnchorTopLeft).
				Margin(t.Density.Tight, 0, 0, 0).
				Width(popWidth).MaxWidthPercent(96).
				Label(tr(c, "nodes.switcher.list_aria"))
			popoverBody(c, panel, func() {
				s.renderNodeSwitcherPopoverBody(c, nodes, active.Record.NodeID)
			})
		})
	})
}

type switcherRowSlots struct {
	hasUpgrade bool
	hasRemove  bool
}

func (s *viewState) renderNodeSwitcherPopoverBody(c *ui.Context, nodes []core.NodeSnapshot, activeID string) {
	t := tokens(c)
	online := 0
	var slots switcherRowSlots
	for _, n := range nodes {
		if n.Online {
			online++
		}
		if n.Record.NodeID != core.LocalNodeID {
			slots.hasRemove = true
		}
		if visible, _ := s.nodeUpgradeVisible(n); visible {
			slots.hasUpgrade = true
		}
	}
	ui.Column(c).FillWidth().Gap(t.Density.Row).Children(func() {
		studioTooltipGroup(c, ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(t.Density.Tight), func() {
			ui.Text(c, tr(c, "nodes.popover.title")).Bold().FontSize(t.Type.Caption).TextColor(t.Color.FgPrimary)
			ui.Text(c, trf(c, "nodes.popover.summary", "online", online, "total", len(nodes))).
				FontSize(t.Type.Caption).FontFeatures("tnum").TextColor(t.Color.FgSecondary).Grow(1).MinWidth(0).SingleLine()
			refreshIconButton(c, tr(c, "nodes.popover.check_all"), s.nodes.checkAllBusy).
				Size(28, 28).Disabled(s.busy || s.nodes.checkAllBusy || len(s.nodes.checking) > 0).OnClick(s.checkAllNodes)
		})

		components.ScrollView(c, components.ScrollViewOptions{}).MaxHeight(310).Children(func() {
			ui.Column(c).FillWidth().Gap(t.Density.Hairline).Children(func() {
				for _, node := range nodes {
					s.renderNodeSwitcherRow(c, node, node.Record.NodeID == activeID, slots)
				}
			})
		})

		ui.Box(c).FillWidth().Height(1).Background(t.Color.BorderSubtle)
		addRow := ui.Row(c.Key("popover-add-node")).FillWidth().AlignItems(ui.Center).Gap(t.Density.Row).
			Padding(t.Density.Inset, t.Density.Row).Radius(t.Radius.Control).
			Role(ui.RoleButton).Focusable().Label(tr(c, "nodes.switcher.add"))
		if addRow.Pressed() {
			addRow.Background(t.Color.SurfacePressed)
		} else if addRow.Hovered() {
			addRow.Background(t.Color.SurfaceHover)
		}
		if addRow.Clicked() {
			s.nodes.switcherOpen = false
			s.openAddNodeDialog()
		}
		addRow.Children(func() {
			components.Icon(c, remixicon.Plus).Size(14, 14).TextColor(t.Color.Accent).Role(ui.RoleNone)
			ui.Text(c, tr(c, "nodes.switcher.add")).FontSize(t.Type.Body).TextColor(t.Color.FgPrimary).Grow(1).SingleLine()
		})
	})
}

func (s *viewState) renderNodeSwitcherRow(c *ui.Context, node core.NodeSnapshot, selected bool, slots switcherRowSlots) {
	t := tokens(c)
	nodeID := node.Record.NodeID
	name := s.nodeName(c, node)
	isLocal := nodeID == core.LocalNodeID
	checking := s.nodeChecking(nodeID)
	dotKind := stateSuccess
	if checking {
		dotKind = stateActive
	} else if !node.Online {
		dotKind = stateNeutral
	}

	subParts := []string{}
	if hw := s.nodeHardwareLabel(c, node); hw != "" {
		subParts = append(subParts, hw)
	}
	if !node.Online {
		lastSeen := tr(c, "nodes.last_seen_unknown")
		if seen := node.Record.LastSeenAt; seen != nil && !seen.IsZero() {
			lastSeen = trf(c, "nodes.last_seen", "time", s.formatNodeAgo(c, *seen))
		}
		subParts = append(subParts, lastSeen)
	} else if active := activeNodeServiceCount(node); active > 0 {
		subParts = append(subParts, trf(c, "nodes.activity.services", "count", active))
	}
	if count := activeNodeDownloadCount(node); count > 0 {
		subParts = append(subParts, trf(c, "nodes.activity.downloads", "count", count))
	}

	row := ui.Row(c.Key("switcher-row-"+nodeID)).FillWidth().AlignItems(ui.Center).Gap(t.Density.Tight).
		Padding(0, t.Density.Row, 0, 0).Radius(t.Radius.Control)
	row.Children(func() {
		selectBtn := ui.Column(c.Key("switcher-sel-"+nodeID)).Grow(1).MinWidth(0).Gap(2).
			Padding(t.Density.Inset, t.Density.Tight, t.Density.Inset, t.Density.Row).
			Radius(t.Radius.Control).FocusRingOffset(-2).
			Role(ui.RoleButton).Focusable().Label(tr(c, "nodes.action.switch") + " · " + name)
		if selected {
			row.Background(t.Color.AccentSelection)
		} else if selectBtn.Pressed() {
			row.Background(t.Color.SurfacePressed)
		} else if selectBtn.Hovered() {
			row.Background(t.Color.SurfaceHover)
		}
		if selectBtn.Clicked() {
			s.nodes.switcherOpen = false
			s.selectViewNode(nodeID)
		}
		selectBtn.Children(func() {
			ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(t.Density.Tight).Children(func() {
				ui.Box(c).Size(7, 7).Shrink(0).Radius(t.Radius.Full).Background(stateColor(c, dotKind))
				ui.Box(c).Size(14, 14).Shrink(0).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
					renderBrandOSIcon(c, nodeOSHint(node), 13, t.Color.FgSecondary)
				})
				txt := ui.Text(c, name).FontSize(t.Type.Body).Grow(1).MinWidth(0).SingleLine()
				if selected {
					txt.Bold()
				}
				if s.nodeCLIOutdated(node) && node.Record.CLIVersion != "" {
					inlineBadge(c, "v"+strings.TrimPrefix(node.Record.CLIVersion, "v"), stateWarning, badgeOptions{Size: sizeSM})
				}
				statusMinW := tabularSampleWidth(c, "999 ms", t.Type.ShellLabel, 400)
				ui.Box(c).MinWidth(statusMinW).Shrink(0).AlignItems(ui.End).Children(func() {
					switch {
					case checking:
						ui.Text(c, tr(c, "nodes.status.checking")).FontSize(t.Type.ShellLabel).TextColor(stateColor(c, stateActive)).SingleLine()
					case isLocal:
						if name != tr(c, "nodes.role.local") {
							ui.Text(c, tr(c, "nodes.role.local")).FontSize(t.Type.ShellLabel).TextColor(t.Color.FgTertiary).SingleLine()
						}
					case !node.Online:
						ui.Text(c, tr(c, "nodes.remote.offline")).FontSize(t.Type.ShellLabel).TextColor(t.Color.FgTertiary).SingleLine()
					case node.LatencyMS != nil:
						ui.Text(c, trf(c, "nodes.status.latency_short", "ms", *node.LatencyMS)).FontSize(t.Type.ShellLabel).FontFeatures("tnum").TextColor(t.Color.FgTertiary).SingleLine()
					}
				})
				ui.Box(c).Size(14, 14).Shrink(0).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
					if selected {
						components.Icon(c, remixicon.Check).Size(13, 13).TextColor(t.Color.Accent).Role(ui.RoleNone)
					}
				})
			})
			if len(subParts) > 0 {
				hwText := strings.Join(subParts, " · ")
				gpuHint := distinctNodeGPUHint(node, hwText)
				ui.Row(c).FillWidth().MinWidth(0).AlignItems(ui.Center).Gap(t.Density.Tight).Children(func() {
					ui.Box(c).Size(7, 1).Shrink(0)
					ui.Box(c).Size(14, 14).Shrink(0).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
						if gpuHint != "" {
							renderBrandHardwareIcon(c, gpuHint, 12, remixicon.Cpu, t.Color.FgSecondary)
						}
					})
					ui.Text(c, hwText).FontSize(t.Type.Caption).FontFeatures("tnum").TextColor(t.Color.FgSecondary).Grow(1).MinWidth(0).SingleLine()
				})
			}
		})

		studioTooltipGroup(c, ui.Row(c).Shrink(0).AlignItems(ui.Center).Gap(2), func() {
			if slots.hasUpgrade {
				if visible, _ := s.nodeUpgradeVisible(node); visible {
					s.nodeSwitcherUpgradeButton(c, node)
				} else {
					ui.Box(c).Size(28, 28).Shrink(0)
				}
			}

			checkLabel := tr(c, "nodes.action.check")
			checkBtn := components.Button(c, "", components.ButtonGhost).Size(28, 28).Padding(0).Radius(t.Radius.Control).
				Label(checkLabel + " · " + name).Disabled(checking || s.busy)
			checkBtn.Children(func() {
				if checking {
					dotLoader(c, dots.PatternRadar, 14, stateColor(c, stateActive), "")
					return
				}
				components.Icon(c, remixicon.RefreshCw).Size(14, 14).TextColor(t.Color.FgSecondary).Role(ui.RoleNone)
			})
			studioTooltip(c, checkBtn, checkLabel)
			if checkBtn.Clicked() {
				s.checkNode(nodeID)
			}

			cfgLabel := tr(c, "nodes.action.config")
			cfgBtn := components.Button(c, "", components.ButtonGhost).Size(28, 28).Padding(0).Radius(t.Radius.Control).
				Label(cfgLabel + " · " + name)
			cfgBtn.Children(func() {
				components.Icon(c, remixicon.Eye).Size(14, 14).TextColor(t.Color.FgSecondary).Role(ui.RoleNone)
			})
			studioTooltip(c, cfgBtn, cfgLabel)
			if cfgBtn.Clicked() {
				s.nodes.switcherOpen = false
				s.openNodeConfig(nodeID)
			}

			if slots.hasRemove {
				if !isLocal {
					rmLabel := tr(c, "nodes.action.remove")
					rmBtn := components.Button(c, "", components.ButtonGhost).Size(28, 28).Padding(0).Radius(t.Radius.Control).
						Label(rmLabel + " · " + name)
					rmBtn.Children(func() {
						components.Icon(c, remixicon.Trash).Size(14, 14).TextColor(stateColor(c, stateDanger)).Role(ui.RoleNone)
					})
					studioTooltip(c, rmBtn, rmLabel)
					if rmBtn.Clicked() {
						s.nodes.switcherOpen = false
						s.requestRemoveNode(nodeID)
					}
				} else {
					ui.Box(c).Size(28, 28).Shrink(0)
				}
			}
		})
	})
}

func (s *viewState) sidebarTunnelRow(c *ui.Context) {
	tunnels := s.nodes.tunnels
	if len(tunnels) == 0 {
		return
	}
	label := trf(c, "nodes.tunnels.status", "count", len(tunnels))
	s.sidebarStatusRow(c, sidebarStatusSpec{
		key: "sidebar-tunnel-status", label: label, ariaLabel: label,
		badgeText: fmt.Sprintf("%d", len(tunnels)), kind: stateActive, highlight: true, progress: -1,
		leading: func() {
			components.Icon(c, remixicon.Link).Size(15, 15).TextColor(stateColor(c, stateActive)).Role(ui.RoleNone)
		},
		open: &s.nodes.tunnelsOpen,
		pop: func(close func()) {
			ui.Column(c).FillWidth().Gap(tokens(c).Density.Row).Children(func() {
				heading(c, tr(c, "nodes.tunnels.title"), 3)
				for _, tunnel := range tunnels {
					s.tunnelRow(c, tunnel)
				}
			})
		},
	})
}
