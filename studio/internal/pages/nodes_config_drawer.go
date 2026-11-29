package pages

import (
	"fmt"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/components"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/icons/reicon"
	"inferyard/studio/internal/l10n"
)

func (s *viewState) openNodeConfig(nodeID string) {
	node, ok := s.findManagedNode(nodeID)
	if !ok {
		return
	}
	s.nodes.configNodeID = nodeID
	s.nodes.configNameDraft = nodeDisplayName(node)
	s.nodes.configOpen = true
}

func (s *viewState) saveNodeDisplayName(nodeID string) {
	next := strings.TrimSpace(s.nodes.configNameDraft)
	if next == "" || nodeID == core.LocalNodeID {
		return
	}
	if s.nodes.renameNodeFn != nil {
		if err := s.nodes.renameNodeFn(nodeID, next); err != nil {
			s.failure, s.failurePage = err, s.selected
			return
		}
	} else if s.service != nil {
		if _, err := s.service.RenameNode(nodeID, next); err != nil {
			s.failure, s.failurePage = err, s.selected
			return
		}
		s.syncNodeState()
	} else {
		for i := range s.nodes.snapshots {
			if s.nodes.snapshots[i].Record.NodeID == nodeID {
				s.nodes.snapshots[i].Record.DisplayName = next
			}
		}
	}
	s.nodes.configNameDraft = next
	s.enqueueStatusToast(l10n.TRf("nodes.manage.toast.renamed", "name", next))
}

func (s *viewState) nodeConfigDrawer(c *ui.Context) {
	node, ok := s.findManagedNode(s.nodes.configNodeID)
	if !ok && s.nodes.configOpen {
		s.nodes.configOpen = false
	}
	title := tr(c, "nodes.manage.action.config")
	if ok {
		title = trf(c, "nodes.config.title", "node", s.localizedNodeName(c, node))
	}
	drawer(c.Key("node-config-drawer"), &s.nodes.configOpen, drawerOptions{
		Label: title,
		Title: title,
		Width: c.Theme().Space(144),
	}, func(_ ui.Element) {
		if !ok {
			return
		}
		t := tokens(c)
		nodeID := node.Record.NodeID
		isLocal := nodeID == core.LocalNodeID
		isActiveView := s.activeNode().Record.NodeID == nodeID
		checking := s.nodeIsChecking(nodeID)
		statusText, statusKind := s.nodeStatusBadge(c, node)
		snapshot, parseErr := parseDeviceSnapshot(node.DeviceSnapshot.Snapshot)
		hw := extractNodeHardware(snapshot)

		ui.Scroll(c).Grow(1).MinHeight(0).FillWidth().Children(func() {
			ui.Column(c).FillWidth().Gap(t.Density.Section).Padding(0, 2, t.Density.Row, 0).Children(func() {
				studioTooltipGroup(c, ui.Row(c).FillWidth().Wrap().AlignItems(ui.Center).Gap(t.Density.Tight), func() {
					inlineBadge(c, s.nodeTransportBadge(c, node), stateNeutral, badgeOptions{Size: sizeSM})
					inlineBadge(c, statusText, statusKind, badgeOptions{Size: sizeSM, Style: badgeDot})
					if ver := strings.TrimPrefix(strings.TrimSpace(node.Record.CLIVersion), "v"); ver != "" {
						cliKind := stateNeutral
						cliLabel := trf(c, "nodes.manage.cli_version", "version", ver)
						if s.nodeCLIOutdated(node) {
							cliKind = stateWarning
							cliLabel = trf(c, "nodes.manage.cli_outdated", "version", ver)
						}
						inlineBadge(c, cliLabel, cliKind, badgeOptions{Size: sizeSM})
					}
					ui.Box(c).Grow(1)
					refreshIconButton(c, tr(c, "nodes.config.refresh"), checking).
						Disabled(s.busy || checking).
						OnClick(func() { s.checkNodeStatus(nodeID) })
				})

				if !isLocal {
					s.nodeRenameFieldRow(c, node)
				}

				if !node.Online {
					s.nodeOfflineReconnectCard(c, len(hw) > 0 && parseErr == nil)
				}

				if len(hw) > 0 && parseErr == nil {
					s.nodeConfigMetricTiles(c, hw)
					card(c, tr(c, "device.hardware.title"), func() {
						deviceHardwareRows(c, hw)
					})
				}

				s.nodeConnectionMetadataCard(c, node)
			})
		})

		ui.Box(c).FillWidth().Height(1).Shrink(0).Background(t.Color.BorderSubtle)
		ui.Row(c).FillWidth().Wrap().Shrink(0).AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
			if isLocal {
				s.cleanWorkspaceArtifactsButton(c)
			} else {
				if quietDangerButton(c, tr(c, "nodes.settings.clean_current")).Disabled(s.busy || !node.Online).Clicked() {
					s.nodes.cleanTargetNodeID = nodeID
					s.nodes.cleanNodeConfirm = true
				}
				if quietDangerButton(c, tr(c, "nodes.manage.action.remove")).Disabled(s.busy).Clicked() {
					s.requestRemoveNode(nodeID)
				}
			}
			ui.Box(c).Grow(1)
			if button(c, tr(c, "common.close")).Clicked() {
				s.nodes.configOpen = false
			}
			if !isActiveView {
				if primaryButton(c, tr(c, "nodes.manage.action.switch")).Clicked() {
					s.selectViewNode(nodeID)
					s.nodes.configOpen = false
					s.enqueueStatusToast(trf(c, "nodes.manage.toast.switched", "node", s.localizedNodeName(c, node)))
				}
			}
		})
	})
}

func (s *viewState) nodeRenameFieldRow(c *ui.Context, node core.NodeSnapshot) {
	t := tokens(c)
	trimmed := strings.TrimSpace(s.nodes.configNameDraft)
	changed := trimmed != "" && trimmed != nodeDisplayName(node)
	ui.Column(c).FillWidth().Gap(t.Density.Tight).Children(func() {
		ui.Text(c, tr(c, "nodes.config.rename_label")).FontSize(t.Type.Caption).TextColor(t.Color.FgSecondary)
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
			studioTextBox(c, &s.nodes.configNameDraft).
				Placeholder(tr(c, "nodes.pairing.display_name_placeholder")).
				Grow(1).MinWidth(0).Label(tr(c, "nodes.config.rename_label"))
			if outlineButton(c, tr(c, "nodes.config.rename_save")).Disabled(!changed || s.busy).Clicked() {
				s.saveNodeDisplayName(node.Record.NodeID)
			}
		})
	})
}

func (s *viewState) nodeOfflineReconnectCard(c *ui.Context, hasSnapshot bool) {
	t := tokens(c)
	msg := tr(c, "nodes.config.offline_no_snapshot")
	if hasSnapshot {
		msg = tr(c, "nodes.config.offline_banner")
	}
	reconnectCmd := "inferyard agent run"
	remCopy := time.Until(s.nodes.copiedUntil)
	copied := s.nodes.copiedCommand == reconnectCmd && remCopy > 0
	if copied {
		c.After(remCopy + 10*time.Millisecond)
	}
	copyIcon := reicon.Copy
	if copied {
		copyIcon = reicon.Check
	}

	scale := stateScale(c, stateWarning)
	applyNeutralNoticeStrip(c, ui.Column(c).FillWidth().Gap(t.Density.Row), scale, false).Children(func() {
		ui.Row(c).AlignItems(ui.Start).Gap(t.Density.Row).Children(func() {
			ui.Box(c).Padding(2, 0, 0, 0).Shrink(0).Children(func() {
				components.Icon(c, reicon.Clock).Size(15, 15).TextColor(semanticAccentColor(c, scale)).Role(ui.RoleNone)
			})
			ui.Text(c, msg).FontSize(t.Type.Caption).TextColor(t.Color.FgPrimary).Grow(1).MinWidth(0)
		})
		applyMaterial(c, ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(t.Density.Row).
			Padding(t.Density.Tight, t.Density.Stack).Radius(t.Radius.Control).Border(1, t.Color.BorderSubtle), materialSunken).Children(func() {
			ui.Text(c, reconnectCmd).FontSize(t.Type.Body).FontFeatures("tnum").Grow(1).MinWidth(0).SingleLine().Selectable()
			if outlineIconButton(c, copyIcon, tr(c, "nodes.config.reconnect_copy")).Clicked() {
				s.copyNodeText(c, reconnectCmd)
			}
		})
	})
}

func (s *viewState) nodeConfigMetricTiles(c *ui.Context, hw deviceObject) {
	t := tokens(c)
	cols := 2
	if compactLayout(c) {
		cols = 1
	}
	missing := tr(c, "device.missing")
	cpuModel := deviceMeasurementFor(c, hw, "cpu_model", false)
	cpuSub := ""
	if cores := hw.valueWithMissing("logical_cpus", ""); cores != "" {
		cpuSub = trf(c, "nodes.config.tile.cpu_cores", "cores", cores)
	}
	gpuTitle, gpuSub := missing, ""
	devices := hw.object("gpu").list("devices")
	if len(devices) > 0 {
		first := deviceItem(devices[0])
		gpuTitle = first.valueFor(c, "name")
		if len(devices) > 1 {
			gpuTitle = fmt.Sprintf("%d× %s", len(devices), gpuTitle)
		}
		if vram := deviceBytesFor(c, first["memory_total_bytes"]); vram != missing {
			if len(devices) > 1 {
				gpuSub = fmt.Sprintf("%d × %s", len(devices), vram)
			} else {
				gpuSub = vram
			}
		} else if first.flag("metal_supported") || hw.flag("apple_silicon") {
			gpuSub = tr(c, "nodes.config.tile.unified_metal")
		}
	}
	memTotal := deviceMeasurementFor(c, hw, "memory_total_bytes", true)
	memSub := ""
	if avail := deviceBytesFor(c, hw["memory_available_bytes"]); avail != missing {
		memSub = avail
	}
	diskFree := deviceMeasurementFor(c, hw, "disk_free_bytes", true)

	ui.Grid(c).Columns(cols).Gap(t.Density.Row).Children(func() {
		serviceMetricTile(c, t.Radius.Inset, tr(c, "nodes.config.tile.cpu"), cpuModel, cpuSub, false)
		serviceMetricTile(c, t.Radius.Inset, tr(c, "nodes.config.tile.gpu"), gpuTitle, gpuSub, true)
		serviceMetricTile(c, t.Radius.Inset, tr(c, "nodes.config.tile.memory"), memTotal, memSub, true)
		serviceMetricTile(c, t.Radius.Inset, tr(c, "nodes.config.tile.disk"), diskFree, "", true)
	})
}

func (s *viewState) nodeConnectionMetadataCard(c *ui.Context, node core.NodeSnapshot) {
	missing := tr(c, "device.missing")
	valOrMissing := func(v string) string {
		if strings.TrimSpace(v) == "" {
			return missing
		}
		return v
	}
	meta := s.nodes.probeMeta[node.Record.NodeID]
	card(c, tr(c, "nodes.config.section.connection"), func() {
		deviceRow(c, tr(c, "nodes.config.field.hostname"), valOrMissing(node.Record.Hostname))
		deviceRow(c, tr(c, "nodes.config.field.node_id"), valOrMissing(node.Record.NodeID))
		deviceRow(c, tr(c, "nodes.config.field.platform"), valOrMissing(nodeTargetPlatform(node)))
		deviceRow(c, tr(c, "nodes.config.field.transport"), s.nodeTransportBadge(c, node))
		addr := meta.SourceAddr
		if addr == "" {
			addr = node.RemoteAddr
		}
		if addr == "" && node.Record.SSHCommandSafe != "" {
			addr = node.Record.SSHCommandSafe
		}
		if addr != "" {
			deviceRow(c, tr(c, "nodes.config.field.endpoint"), addr)
		}
		cliVer := strings.TrimPrefix(strings.TrimSpace(node.Record.CLIVersion), "v")
		if cliVer != "" {
			cliVer = "v" + cliVer
		}
		deviceRow(c, tr(c, "nodes.config.field.cli"), valOrMissing(cliVer))
		autostart := meta.Autostart
		if autostart == nil {
			autostart = node.AutostartInstalled
		}
		if node.Record.NodeID != core.LocalNodeID && autostart != nil {
			autoLabel := tr(c, "nodes.config.autostart.disabled")
			if *autostart {
				autoLabel = tr(c, "nodes.config.autostart.enabled")
			}
			deviceRow(c, tr(c, "nodes.config.field.autostart"), autoLabel)
		}
		if node.Record.NodeID != core.LocalNodeID && !node.Record.PairedAt.IsZero() {
			deviceRow(c, tr(c, "nodes.config.field.paired_at"), node.Record.PairedAt.UTC().Format("2006-01-02 15:04 UTC"))
		}
		if node.Record.NodeID != core.LocalNodeID {
			seen := missing
			if node.Online {
				seen = tr(c, "nodes.remote.online")
				if meta.LatencyMS != nil && *meta.LatencyMS > 0 {
					seen = trf(c, "nodes.manage.status.online_latency", "ms", *meta.LatencyMS)
				}
			} else if node.Record.LastSeenAt != nil && !node.Record.LastSeenAt.IsZero() {
				seen = s.formatRelativeNodeTime(c, *node.Record.LastSeenAt) + " (" + node.Record.LastSeenAt.UTC().Format("2006-01-02 15:04 UTC") + ")"
			}
			deviceRow(c, tr(c, "nodes.config.field.last_seen"), seen)
		}
		if node.DeviceSnapshot.CapturedAt != nil && strings.TrimSpace(*node.DeviceSnapshot.CapturedAt) != "" {
			deviceRow(c, tr(c, "nodes.config.field.captured_at"), *node.DeviceSnapshot.CapturedAt)
		}
	})
}
