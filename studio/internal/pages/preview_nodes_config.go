//go:build ui_debug && !release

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

func (p *previewSession) openPreviewNodeConfig(nodeID string) {
	node, ok := p.findPreviewNode(nodeID)
	if !ok {
		return
	}
	p.nodeUX.configNodeID = nodeID
	name := strings.TrimSpace(node.Record.DisplayName)
	if nodeID == core.LocalNodeID && (name == "" || name == core.LocalNodeID) {
		name = l10n.TR("preview.nodes.role.local")
	}
	p.nodeUX.configNameDraft = name
	p.nodeUX.configOpen = true
}

func (p *previewSession) renderNodesOverlays(c *ui.Context) {
	p.renderPreviewNodeConfigDrawer(c)
	p.renderPreviewRemoveNodeDialog(c)
	p.renderPreviewAddRemoteDirDialog(c)
}

func (p *previewSession) savePreviewNodeName(nodeID string) {
	next := strings.TrimSpace(p.nodeUX.configNameDraft)
	if next == "" {
		return
	}
	s := p.state
	if nodeID == core.LocalNodeID {
		p.nodeUX.localCustomName = next
	}
	if len(s.nodes.snapshots) == 0 {
		s.nodes.snapshots = p.allPreviewNodes()
	}
	for i := range s.nodes.snapshots {
		if s.nodes.snapshots[i].Record.NodeID == nodeID {
			s.nodes.snapshots[i].Record.DisplayName = next
		}
	}
	for i := range s.nodes.tunnels {
		if s.nodes.tunnels[i].NodeID == nodeID {
			s.nodes.tunnels[i].NodeName = next
		}
	}
	for i := range s.nodes.unifiedReports {
		if s.nodes.unifiedReports[i].NodeID == nodeID {
			s.nodes.unifiedReports[i].NodeName = next
		}
	}
	p.nodeUX.configNameDraft = next
	s.enqueueStatusToast(l10n.TRf("preview.nodes.toast.renamed", "name", next))
}

func (p *previewSession) renderPreviewNodeConfigDrawer(c *ui.Context) {
	s := p.state
	node, ok := p.findPreviewNode(p.nodeUX.configNodeID)
	if !ok && p.nodeUX.configOpen {
		p.nodeUX.configOpen = false
	}
	title := tr(c, "preview.nodes.action.config")
	if ok {
		title = trf(c, "preview.nodes.config.title", "node", p.previewNodeName(c, node))
	}
	drawer(c.Key("preview-node-config-drawer"), &p.nodeUX.configOpen, drawerOptions{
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
		checking := p.previewNodeChecking(nodeID)
		statusText, statusKind := p.previewNodeStatusBadge(c, node)
		snapshot, parseErr := parseDeviceSnapshot(node.DeviceSnapshot.Snapshot)
		hw := extractPreviewHardware(snapshot)

		ui.Scroll(c).Grow(1).MinHeight(0).FillWidth().Children(func() {
			ui.Column(c).FillWidth().Gap(t.Density.Section).Padding(0, 2, t.Density.Row, 0).Children(func() {
				studioTooltipGroup(c, ui.Row(c).FillWidth().Wrap().AlignItems(ui.Center).Gap(t.Density.Tight), func() {
					inlineBadge(c, p.previewNodeTransportBadge(c, node), stateNeutral, badgeOptions{Size: sizeSM})
					inlineBadge(c, statusText, statusKind, badgeOptions{Size: sizeSM, Style: badgeDot})
					if ver := strings.TrimPrefix(strings.TrimSpace(node.Record.CLIVersion), "v"); ver != "" {
						cliKind := stateNeutral
						cliLabel := trf(c, "preview.nodes.cli_version", "version", ver)
						if p.previewNodeCLIOutdated(node) {
							cliKind = stateWarning
							cliLabel = trf(c, "preview.nodes.cli_outdated", "version", ver)
						}
						inlineBadge(c, cliLabel, cliKind, badgeOptions{Size: sizeSM})
					}
					ui.Box(c).Grow(1)
					refreshIconButton(c, tr(c, "preview.nodes.config.refresh"), checking).
						Disabled(checking).OnClick(func() { p.checkPreviewNode(nodeID) })
				})

				currentName := p.previewNodeName(c, node)
				trimmed := strings.TrimSpace(p.nodeUX.configNameDraft)
				changed := trimmed != "" && trimmed != currentName
				ui.Column(c).FillWidth().Gap(t.Density.Tight).Children(func() {
					ui.Text(c, tr(c, "preview.nodes.config.rename_label")).FontSize(t.Type.Caption).TextColor(t.Color.FgSecondary)
					ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
						studioTextBox(c, &p.nodeUX.configNameDraft).
							Placeholder(tr(c, "nodes.pairing.display_name_placeholder")).
							Grow(1).MinWidth(0).Label(tr(c, "preview.nodes.config.rename_label"))
						if outlineButton(c, tr(c, "preview.nodes.config.rename_save")).Disabled(!changed).Clicked() {
							p.savePreviewNodeName(nodeID)
						}
					})
				})

				if !node.Online {
					p.renderOfflineReconnectNotice(c)
				}

				if len(hw) > 0 && parseErr == nil {
					p.renderConfigMetricTiles(c, hw)
					card(c, tr(c, "device.hardware.title"), func() {
						deviceHardwareRows(c, hw)
					})
				}

				p.renderConnectionMetadataCard(c, node)
			})
		})

		ui.Box(c).FillWidth().Height(1).Shrink(0).Background(t.Color.BorderSubtle)
		ui.Row(c).FillWidth().Wrap().Shrink(0).AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
			if isLocal {
				s.cleanWorkspaceArtifactsButton(c)
			} else {
				if quietDangerButton(c, tr(c, "nodes.settings.clean_current")).Disabled(!node.Online).Clicked() {
					s.enqueueStatusToast(l10n.TR("nodes.settings.clean_done"))
				}
				if quietDangerButton(c, tr(c, "preview.nodes.action.remove")).Clicked() {
					p.requestPreviewRemoveNode(nodeID)
				}
			}
			ui.Box(c).Grow(1)
			if button(c, tr(c, "common.close")).Clicked() {
				p.nodeUX.configOpen = false
			}
			if !isActiveView {
				if primaryButton(c, tr(c, "preview.nodes.action.switch")).Clicked() {
					s.selectViewNode(nodeID)
					p.nodeUX.configOpen = false
					s.enqueueStatusToast(trf(c, "preview.nodes.toast.switched", "node", p.previewNodeName(c, node)))
				}
			}
		})
	})
}

func (p *previewSession) renderOfflineReconnectNotice(c *ui.Context) {
	t := tokens(c)
	s := p.state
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
			ui.Text(c, tr(c, "preview.nodes.config.offline_banner")).FontSize(t.Type.Caption).TextColor(t.Color.FgPrimary).Grow(1).MinWidth(0)
		})
		applyMaterial(c, ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(t.Density.Row).
			Padding(t.Density.Tight, t.Density.Stack).Radius(t.Radius.Control).Border(1, t.Color.BorderSubtle), materialSunken).Children(func() {
			ui.Text(c, reconnectCmd).FontSize(t.Type.Body).FontFeatures("tnum").Grow(1).MinWidth(0).SingleLine().Selectable()
			if outlineIconButton(c, copyIcon, tr(c, "preview.nodes.config.reconnect_copy")).Clicked() {
				s.copyNodeText(c, reconnectCmd)
			}
		})
	})
}

func (p *previewSession) renderConfigMetricTiles(c *ui.Context, hw deviceObject) {
	t := tokens(c)
	cols := 2
	if compactLayout(c) {
		cols = 1
	}
	missing := tr(c, "device.missing")
	cpuModel := deviceMeasurementFor(c, hw, "cpu_model", false)
	cpuSub := ""
	if cores := hw.valueWithMissing("logical_cpus", ""); cores != "" {
		cpuSub = trf(c, "preview.nodes.config.tile.cores", "cores", cores)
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
			gpuSub = tr(c, "preview.nodes.config.tile.unified_metal")
		}
	}
	memTotal := deviceMeasurementFor(c, hw, "memory_total_bytes", true)
	memSub := ""
	if avail := deviceBytesFor(c, hw["memory_available_bytes"]); avail != missing {
		memSub = avail
	}
	diskFree := deviceMeasurementFor(c, hw, "disk_free_bytes", true)

	ui.Grid(c).Columns(cols).Gap(t.Density.Row).Children(func() {
		serviceMetricTile(c, t.Radius.Inset, tr(c, "preview.nodes.config.tile.cpu"), cpuModel, cpuSub, false)
		serviceMetricTile(c, t.Radius.Inset, tr(c, "preview.nodes.config.tile.gpu"), gpuTitle, gpuSub, true)
		serviceMetricTile(c, t.Radius.Inset, tr(c, "preview.nodes.config.tile.memory"), memTotal, memSub, true)
		serviceMetricTile(c, t.Radius.Inset, tr(c, "preview.nodes.config.tile.disk"), diskFree, "", true)
	})
}

func (p *previewSession) renderConnectionMetadataCard(c *ui.Context, node core.NodeSnapshot) {
	missing := tr(c, "device.missing")
	valOrMissing := func(v string) string {
		if strings.TrimSpace(v) == "" {
			return missing
		}
		return v
	}
	meta := p.nodeUX.probeMeta[node.Record.NodeID]
	card(c, tr(c, "preview.nodes.config.section.conn"), func() {
		deviceRow(c, tr(c, "preview.nodes.config.field.hostname"), valOrMissing(node.Record.Hostname))
		deviceRow(c, tr(c, "preview.nodes.config.field.node_id"), valOrMissing(node.Record.NodeID))
		deviceRow(c, tr(c, "preview.nodes.config.field.platform"), valOrMissing(nodeTargetPlatform(node)))
		deviceRow(c, tr(c, "preview.nodes.config.field.transport"), p.previewNodeTransportBadge(c, node))
		addr := meta.SourceAddr
		if addr == "" && node.Record.SSHCommandSafe != "" {
			addr = node.Record.SSHCommandSafe
		}
		if addr != "" {
			deviceRow(c, tr(c, "preview.nodes.config.field.endpoint"), addr)
		}
		cliVer := strings.TrimPrefix(strings.TrimSpace(node.Record.CLIVersion), "v")
		if cliVer != "" {
			cliVer = "v" + cliVer
		}
		deviceRow(c, tr(c, "preview.nodes.config.field.cli"), valOrMissing(cliVer))
		if node.Record.NodeID != core.LocalNodeID && meta.Autostart != nil {
			autoLabel := tr(c, "preview.nodes.config.autostart_off")
			if *meta.Autostart {
				autoLabel = tr(c, "preview.nodes.config.autostart_on")
			}
			deviceRow(c, tr(c, "preview.nodes.config.field.autostart"), autoLabel)
		}
		if node.Record.NodeID != core.LocalNodeID && !node.Record.PairedAt.IsZero() {
			deviceRow(c, tr(c, "preview.nodes.config.field.paired_at"), node.Record.PairedAt.UTC().Format("2006-01-02 15:04 UTC"))
		}
		if node.Record.NodeID != core.LocalNodeID {
			seen := missing
			if node.Online {
				seen = tr(c, "nodes.remote.online")
				if meta.LatencyMS != nil && *meta.LatencyMS > 0 {
					seen = trf(c, "preview.nodes.status.online_ms", "ms", *meta.LatencyMS)
				}
			} else if node.Record.LastSeenAt != nil && !node.Record.LastSeenAt.IsZero() {
				seen = p.formatPreviewAgo(c, *node.Record.LastSeenAt) + " (" + node.Record.LastSeenAt.UTC().Format("2006-01-02 15:04 UTC") + ")"
			}
			deviceRow(c, tr(c, "preview.nodes.config.field.last_seen"), seen)
		}
		if node.DeviceSnapshot.CapturedAt != nil && strings.TrimSpace(*node.DeviceSnapshot.CapturedAt) != "" {
			deviceRow(c, tr(c, "preview.nodes.config.field.captured_at"), *node.DeviceSnapshot.CapturedAt)
		}
	})
}
