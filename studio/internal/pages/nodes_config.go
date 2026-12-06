package pages

import (
	"fmt"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/components"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/dots"
	"inferyard/studio/internal/icons/remixicon"
	"inferyard/studio/internal/l10n"
)

func (s *viewState) openNodeConfig(nodeID string) {
	node, ok := s.findNode(nodeID)
	if !ok {
		return
	}
	s.nodes.configNodeID = nodeID
	name := strings.TrimSpace(node.Record.DisplayName)
	if nodeID == core.LocalNodeID && (name == "" || name == core.LocalNodeID) {
		name = l10n.TR("nodes.role.local")
	}
	s.nodes.configNameDraft = name
	s.nodes.configWorkspaceDraft = node.Record.WorkspaceRoot
	s.nodes.configOpen = true
}

func (s *viewState) nodeConfigDrawerError(node core.NodeSnapshot) *core.ApiError {
	if node.LastProbeErr != nil {
		return node.LastProbeErr
	}
	if node.CLIUpgrade.State == core.CLIUpgradeFailed && node.CLIUpgrade.Error != nil {
		return node.CLIUpgrade.Error
	}
	if node.DeviceSnapshot.LastError != nil && (node.Record.NodeID != core.LocalNodeID || !s.suppressOutdatedCLIError(node.DeviceSnapshot.LastError)) {
		return node.DeviceSnapshot.LastError
	}
	return nil
}

func (s *viewState) renderNodeConfigDrawer(c *ui.Context) {
	node, ok := s.findNode(s.nodes.configNodeID)
	if !ok {
		s.nodes.configOpen = false
	}
	title := tr(c, "nodes.action.config")
	if ok {
		title = trf(c, "nodes.config.title", "node", s.nodeName(c, node))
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
		checking := s.nodeChecking(nodeID)
		statusText, statusKind := s.nodeStatusBadge(c, node)
		snapshot, parseErr := parseDeviceSnapshot(node.DeviceSnapshot.Snapshot)
		hw := nodeHardware(snapshot)

		ui.Scroll(c).Grow(1).MinHeight(0).FillWidth().Children(func() {
			ui.Column(c).FillWidth().Gap(t.Density.Section).Padding(0, 2, t.Density.Row, 0).Children(func() {
				studioTooltipGroup(c, ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(t.Density.Tight).Transition(sizeHeightTransition(c)), func() {
					ui.Row(c).Grow(1).MinWidth(0).Wrap().AlignItems(ui.Center).Gap(t.Density.Tight).Children(func() {
						inlineBadge(c, s.nodeTransportBadge(c, node), stateNeutral, badgeOptions{Size: sizeSM})
						inlineBadge(c, statusText, statusKind, badgeOptions{Size: sizeSM, Style: badgeDot, Live: checking, LivePattern: dots.PatternRadar}).
							MinWidth(nodeStatusBadgeMinWidth(c))
						if ver := s.nodeCLIVersion(node); ver != "" {
							cliKind := stateNeutral
							cliLabel := trf(c, "nodes.cli_version", "version", ver)
							if s.nodeCLIOutdated(node) {
								cliKind = stateWarning
								cliLabel = trf(c, "nodes.cli_outdated", "version", ver)
							}
							inlineBadge(c, cliLabel, cliKind, badgeOptions{Size: sizeSM})
						}
					})
					ui.Row(c).Shrink(0).AlignItems(ui.Center).Gap(t.Density.Tight).Children(func() {
						s.nodeUpgradeIconButton(c, node)
						refreshIconButton(c, tr(c, "nodes.config.refresh"), checking).
							Disabled(checking).OnClick(func() { s.checkNode(nodeID) })
					})
				})

				currentName := s.nodeName(c, node)
				trimmed := strings.TrimSpace(s.nodes.configNameDraft)
				changed := trimmed != "" && trimmed != currentName
				ui.Column(c).FillWidth().Gap(t.Density.Tight).Children(func() {
					ui.Text(c, tr(c, "nodes.config.rename_label")).FontSize(t.Type.Caption).TextColor(t.Color.FgSecondary)
					ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
						nameBox := studioTextBox(c, &s.nodes.configNameDraft).
							Placeholder(tr(c, "nodes.pairing.display_name_placeholder")).
							Grow(1).MinWidth(0).Label(tr(c, "nodes.config.rename_label"))
						if nameBox.Submitted() && changed && !s.busy {
							s.saveNodeName(nodeID)
						}
						if outlineButton(c, tr(c, "nodes.config.rename_save")).Disabled(!changed || s.busy).Clicked() {
							s.saveNodeName(nodeID)
						}
					})
				})

				if !isLocal {
					s.renderNodeWorkspaceField(c, node)
				}

				nodeErr := s.nodeConfigDrawerError(node)
				collapseReveal(c, "node-config-err-"+nodeID, nodeErr != nil, 0, func() {
					errorRecoveryBanner(c, nodeErr, nil)
				})

				collapseReveal(c, "node-config-offline-"+nodeID, !isLocal && !node.Online && !s.nodeUpgrading(node), 0, func() {
					s.renderOfflineReconnectNotice(c)
				})

				collapseReveal(c, "node-config-hw-"+nodeID, len(hw) > 0 && parseErr == nil, t.Density.Section, func() {
					s.renderConfigMetricTiles(c, hw)
					card(c, tr(c, "device.hardware.title"), func() {
						deviceHardwareRows(c, hw)
					})
				})

				s.renderConnectionMetadataCard(c, node)
			})
		})

		ui.Box(c).FillWidth().Height(1).Shrink(0).Background(t.Color.BorderSubtle)
		ui.Row(c).FillWidth().Wrap().Shrink(0).AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
			if isLocal {
				s.cleanWorkspaceArtifactsButton(c)
			} else {
				if quietDangerButton(c, tr(c, "nodes.settings.clean_current")).Disabled(!node.Online || s.busy).Clicked() {
					s.nodes.configCleanConfirm = true
				}
				if quietDangerButton(c, tr(c, "nodes.action.remove")).Disabled(s.busy).Clicked() {
					s.requestRemoveNode(nodeID)
				}
			}
			ui.Box(c).Grow(1)
			if button(c, tr(c, "common.close")).Clicked() {
				s.nodes.configOpen = false
			}
			if !isActiveView {
				if primaryButton(c, tr(c, "nodes.action.switch")).Clicked() {
					s.selectViewNode(nodeID)
					if s.nodes.activeID == nodeID {
						s.nodes.configOpen = false
						s.enqueueStatusToast(trf(c, "nodes.toast.switched", "node", s.nodeName(c, node)))
					}
				}
			}
		})
	})
}

func nodeStatusBadgeMinWidth(c *ui.Context) float32 {
	t := tokens(c)
	fontSize := c.Theme().Rem(.86)
	var maxW float32
	for _, sample := range []string{
		tr(c, "nodes.status.checking"),
		tr(c, "nodes.remote.offline"),
		tr(c, "nodes.remote.online"),
		trf(c, "nodes.status.online_ms", "ms", 999),
	} {
		if w := tabularSampleWidth(c, sample, fontSize, 400); w > maxW {
			maxW = w
		}
	}
	return maxW + 12 + t.Density.Tight
}

func (s *viewState) renderOfflineReconnectNotice(c *ui.Context) {
	t := tokens(c)
	reconnectCmd := nodeReconnectCommand
	remCopy := s.nodes.copiedUntil.Sub(s.currentTime())
	copied := s.nodes.copiedCommand == reconnectCmd && remCopy > 0
	if copied {
		c.After(remCopy + 10*time.Millisecond)
	}
	copyIcon := remixicon.Copy
	if copied {
		copyIcon = remixicon.Check
	}
	scale := stateScale(c, stateWarning)
	applyNeutralNoticeStrip(c, ui.Column(c).FillWidth().Gap(t.Density.Row), scale, false).Children(func() {
		ui.Row(c).AlignItems(ui.Start).Gap(t.Density.Row).Children(func() {
			ui.Box(c).Padding(2, 0, 0, 0).Shrink(0).Children(func() {
				components.Icon(c, remixicon.Clock).Size(15, 15).TextColor(semanticAccentColor(c, scale)).Role(ui.RoleNone)
			})
			prettyText(c, tr(c, "nodes.config.offline_banner")).FontSize(t.Type.Caption).TextColor(t.Color.FgPrimary).Grow(1).MinWidth(0)
		})
		applyMaterial(c, ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(t.Density.Row).
			Padding(t.Density.Tight, t.Density.Stack).Radius(t.Radius.Control).Border(1, t.Color.BorderSubtle), materialSunken).Children(func() {
			cmdEl := ui.Text(c, reconnectCmd).FontSize(t.Type.Body).FontFeatures("tnum").Grow(1).MinWidth(0).SingleLine().Selectable()
			studioTooltipIfTruncated(c, cmdEl, reconnectCmd, reconnectCmd, t.Type.Body, false)
			if outlineIconButton(c, copyIcon, tr(c, "nodes.config.reconnect_copy")).Clicked() {
				s.copyNodeText(c, reconnectCmd)
			}
		})
	})
}

func (s *viewState) renderConfigMetricTiles(c *ui.Context, hw deviceObject) {
	t := tokens(c)
	cols := 2
	if compactLayout(c) {
		cols = 1
	}
	missing := tr(c, "device.missing")
	cpuModel := deviceMeasurementFor(c, hw, "cpu_model", false)
	cpuSub := ""
	if cores := hw.valueWithMissing("logical_cpus", ""); cores != "" {
		cpuSub = trf(c, "nodes.config.tile.cores", "cores", cores)
	}
	gpuTitle, gpuSub := "—", ""
	gpuObj := hw.object("gpu")
	devices := gpuObj.list("devices")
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
	} else {
		gpuSub = emptyGPUReasonLabel(c, gpuObj)
	}
	memTotal := deviceMeasurementFor(c, hw, "memory_total_bytes", true)
	memSub := ""
	if avail := deviceBytesFor(c, hw["memory_available_bytes"]); avail != missing {
		memSub = avail
	}
	diskFree := deviceMeasurementFor(c, hw, "disk_free_bytes", true)

	cpuHint := cpuModel
	if hw.flag("apple_silicon") {
		cpuHint = "apple " + cpuHint
	}
	gpuHint := gpuTitle
	if len(devices) > 0 && (deviceItem(devices[0]).flag("metal_supported") || hw.flag("apple_silicon")) {
		gpuHint = "apple " + gpuHint
	}

	ui.Grid(c).Columns(cols).Gap(t.Density.Row).Children(func() {
		var cpuIcon, gpuIcon func()
		if svg, _ := resolveBrandHardwareIcon(cpuHint); svg != nil {
			cpuIcon = func() { renderBrandHardwareIcon(c, cpuHint, 15, remixicon.Cpu, t.Color.FgPrimary) }
		}
		if svg, _ := resolveBrandHardwareIcon(gpuHint); svg != nil {
			gpuIcon = func() { renderBrandHardwareIcon(c, gpuHint, 15, remixicon.Cpu, t.Color.FgPrimary) }
		}
		serviceMetricTileWithIcon(c, t.Radius.Inset, tr(c, "nodes.config.tile.cpu"), cpuModel, cpuSub, false, cpuIcon)
		serviceMetricTileWithIcon(c, t.Radius.Inset, tr(c, "nodes.config.tile.gpu"), gpuTitle, gpuSub, true, gpuIcon)
		serviceMetricTile(c, t.Radius.Inset, tr(c, "nodes.config.tile.memory"), memTotal, memSub, true)
		serviceMetricTile(c, t.Radius.Inset, tr(c, "nodes.config.tile.disk"), diskFree, "", true)
	})
}

func serviceMetricTileWithIcon(c *ui.Context, radius float32, label, value, sub string, tabular bool, icon func()) {
	if icon == nil {
		serviceMetricTile(c, radius, label, value, sub, tabular)
		return
	}
	t := tokens(c)
	cardInsetWell(c, ui.Column(c).FillWidth().MinWidth(0).Padding(10, 14).Gap(3)).Radius(radius).Children(func() {
		ui.Text(c, label).FontSize(t.Type.ShellLabel).TextColor(t.Color.FgTertiary).MinWidth(0).SingleLine()
		ui.Row(c).FillWidth().MinWidth(0).AlignItems(ui.Center).Gap(t.Density.Tight + 2).Children(func() {
			ui.Box(c).Size(16, 16).Shrink(0).AlignItems(ui.Center).Justify(ui.Center).Children(icon)
			v := ui.Text(c, value).FontWeight(600).FontSize(t.Type.Section).TextColor(t.Color.FgPrimary).Grow(1).MinWidth(0).SingleLine()
			if tabular {
				v.FontFeatures("tnum")
			}
			studioTooltipIfTruncated(c, v, value, value, t.Type.Section, true)
		})
		ui.Row(c).FillWidth().MinHeight(t.Control.SM).AlignItems(ui.Center).Children(func() {
			if sub != "" {
				subEl := ui.Text(c, sub).FontSize(t.Type.Caption).TextColor(t.Color.FgSecondary).MinWidth(0).SingleLine()
				if hasDigit(sub) {
					subEl.FontFeatures("tnum")
				}
				studioTooltipIfTruncated(c, subEl, sub, sub, t.Type.Caption, false)
			}
		})
	})
}

func (s *viewState) renderConnectionMetadataCard(c *ui.Context, node core.NodeSnapshot) {
	missing := tr(c, "device.missing")
	valOrMissing := func(v string) string {
		if strings.TrimSpace(v) == "" {
			return missing
		}
		return v
	}
	card(c, tr(c, "nodes.config.section.conn"), func() {
		deviceRow(c, tr(c, "nodes.config.field.hostname"), valOrMissing(node.Record.Hostname))
		deviceRow(c, tr(c, "nodes.config.field.node_id"), valOrMissing(node.Record.NodeID))
		platform := nodeTargetPlatform(node)
		var osIcon func()
		if osHint := nodeOSHint(node); osHint != "" {
			t := tokens(c)
			osIcon = func() { renderBrandOSIcon(c, osHint, 14, t.Color.FgPrimary) }
		}
		deviceRowWithIcon(c, tr(c, "nodes.config.field.platform"), valOrMissing(platform), osIcon)
		deviceRow(c, tr(c, "nodes.config.field.transport"), s.nodeTransportBadge(c, node))
		addr := node.Record.LastRemoteAddr
		if addr == "" && node.Record.SSHCommandSafe != "" {
			addr = node.Record.SSHCommandSafe
		}
		if addr != "" {
			deviceRow(c, tr(c, "nodes.config.field.endpoint"), addr)
		}
		cliVer := s.nodeCLIVersion(node)
		if cliVer != "" {
			cliVer = "v" + cliVer
		}
		deviceRow(c, tr(c, "nodes.config.field.cli"), valOrMissing(cliVer))
		if node.Record.NodeID != core.LocalNodeID && node.Record.AutostartInstalled != nil {
			autoLabel := tr(c, "nodes.config.autostart_off")
			if *node.Record.AutostartInstalled {
				autoLabel = tr(c, "nodes.config.autostart_on")
			}
			deviceRow(c, tr(c, "nodes.config.field.autostart"), autoLabel)
		}
		if node.Record.NodeID != core.LocalNodeID && !node.Record.PairedAt.IsZero() {
			deviceRow(c, tr(c, "nodes.config.field.paired_at"), node.Record.PairedAt.UTC().Format("2006-01-02 15:04 UTC"))
		}
		if node.Record.NodeID != core.LocalNodeID {
			seen := missing
			if node.Record.LastSeenAt != nil && !node.Record.LastSeenAt.IsZero() {
				lastSeen := *node.Record.LastSeenAt
				seen = s.formatNodeAgo(c, lastSeen) + " (" + lastSeen.UTC().Format("2006-01-02 15:04 UTC") + ")"
			}
			deviceRow(c, tr(c, "nodes.config.field.last_seen"), seen)
		}
		if node.DeviceSnapshot.CapturedAt != nil && strings.TrimSpace(*node.DeviceSnapshot.CapturedAt) != "" {
			deviceRow(c, tr(c, "nodes.config.field.captured_at"), *node.DeviceSnapshot.CapturedAt)
		}
	})
}
