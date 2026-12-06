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
	"inferyard/studio/internal/remote"
)

func (s *viewState) nodesDialogs(c *ui.Context) {
	s.addNodeDialog(c)
	s.renderNodeConfigDrawer(c)
	s.renderRemoveNodeDialog(c)
	s.renderAddRemoteDirDialog(c)
	s.renderNodeConfigCleanupDialog(c)
	s.remoteLogDialog(c)
	s.nodeCleanupDialogs(c)
}

func pairingSessionActive(session *remote.PairingSession) bool {
	if session == nil {
		return false
	}
	return session.ExpiresAt.IsZero() || time.Now().Before(session.ExpiresAt)
}

func pairingNetworkLabel(c *ui.Context, kind string) string {
	switch kind {
	case "LAN":
		return tr(c, "nodes.pairing.net.lan")
	case "Tailscale":
		return tr(c, "nodes.pairing.net.tailscale")
	case "mDNS":
		return tr(c, "nodes.pairing.net.mdns")
	case "Public":
		return tr(c, "nodes.pairing.net.public")
	case "DNS":
		return tr(c, "nodes.pairing.net.dns")
	default:
		return kind
	}
}

func pairingCandidateLabel(c *ui.Context, cand remote.PairingCandidate) string {
	if label := pairingNetworkLabel(c, cand.Network); label != "" {
		return label + " · " + cand.Host
	}
	return cand.Host
}

func cliCommandNeedsHubPicker(session *remote.PairingSession) bool {
	return session != nil && len(session.Candidates) > 1 && strings.Contains(session.Candidates[0].CLICommand, "--hub ")
}

func resolvedCLICommand(session *remote.PairingSession, candidateIdx int) string {
	if session == nil {
		return ""
	}
	if len(session.Candidates) > 0 {
		idx := max(0, min(candidateIdx, len(session.Candidates)-1))
		if cmd := strings.TrimSpace(session.Candidates[idx].CLICommand); cmd != "" {
			return cmd
		}
	}
	if cmd := strings.TrimSpace(session.CLICommand); cmd != "" {
		return cmd
	}
	if session.FormattedCode != "" {
		return "inferyard join " + session.FormattedCode
	}
	if session.Code != "" {
		return "inferyard join " + session.Code
	}
	return ""
}

func resolvedInstallCommand(session *remote.PairingSession, pairOS int, candidateIdx int) string {
	if session == nil {
		return ""
	}
	if len(session.Candidates) > 0 {
		idx := max(0, min(candidateIdx, len(session.Candidates)-1))
		if pairOS == 1 {
			return session.Candidates[idx].WindowsCommand
		}
		return session.Candidates[idx].UnixCommand
	}
	if pairOS == 1 {
		return session.WindowsCommand
	}
	return session.UnixCommand
}

func formatPairingCountdown(expiresAt time.Time) string {
	if expiresAt.IsZero() {
		return ""
	}
	rem := max(0, int(time.Until(expiresAt).Round(time.Second).Seconds()))
	return fmt.Sprintf("%02d:%02d", rem/60, rem%60)
}

func (s *viewState) addNodeDialog(c *ui.Context) {
	t := tokens(c)
	studioDialog(c.Key("add-node-dialog"), &s.nodes.addOpen, components.DialogOptions{Label: tr(c, "nodes.dialog.title")}, func(panel ui.Element) {
		panel.Width(c.Theme().Space(146)).MaxWidthPercent(92).Children(func() {
			ui.Column(c).FillWidth().MinHeight(260).Gap(t.Density.CardGap).Transition(sizeHeightTransition(c)).Children(func() {
				ui.Row(c).FillWidth().MinHeight(badgeRowMinHeight(c)).AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
					heading(c, tr(c, "nodes.dialog.title"), 2).Grow(1).MinWidth(0).SingleLine()
					if len(s.nodes.pairingRequests) == 0 && pairingSessionActive(s.nodes.pairing) && s.nodes.pairing.FormattedCode != "" {
						inlineBadge(c, s.nodes.pairing.FormattedCode, stateActive, badgeOptions{Size: sizeSM})
					}
				})
				if len(s.nodes.pairingRequests) > 0 {
					s.pairingConfirmationCard(c, s.nodes.pairingRequests[0])
					return
				}
				s.pairingNodeForm(c)
			})
		})
	})
}

func (s *viewState) pairingNodeForm(c *ui.Context) {
	t := tokens(c)
	session := s.nodes.pairing
	active := pairingSessionActive(session)

	segmentedField(c, tr(c, "nodes.pairing.mode_label"), "", &s.nodes.pairMode, []components.NativeSelectOption[int]{
		{Value: 0, Label: tr(c, "nodes.pairing.mode_cli")},
		{Value: 1, Label: tr(c, "nodes.pairing.mode_install")},
	})

	command := ""
	instrText := tr(c, "nodes.pairing.cli_instructions")
	if s.nodes.pairMode != 0 {
		instrText = tr(c, "nodes.pairing.install_instructions")
	}
	ui.Row(c).FillWidth().MinHeight(t.Control.MD).Wrap().AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
		prettyText(c, instrText).FontSize(t.Type.Caption).TextColor(t.Color.FgSecondary).Grow(1).MinWidth(180)
		if s.nodes.pairMode == 0 && cliCommandNeedsHubPicker(session) {
			s.pairingNetworkPicker(c, session.Candidates)
		}
	})
	collapseReveal(c, "pairing-os-controls", s.nodes.pairMode != 0, 0, func() {
		ui.Row(c).FillWidth().Wrap().AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
			ui.Text(c, tr(c, "nodes.pairing.os_label")).FontSize(t.Type.Caption).TextColor(t.Color.FgSecondary).SingleLine().Role(ui.RoleNone)
			segmentedControl(c, tr(c, "nodes.pairing.os_label"), &s.nodes.pairOS, []components.NativeSelectOption[int]{
				{Value: 0, Label: "macOS / Linux"},
				{Value: 1, Label: "Windows"},
			})
			if session != nil && len(session.Candidates) > 1 {
				ui.Box(c).Grow(1)
				s.pairingNetworkPicker(c, session.Candidates)
			}
		})
	})
	if active {
		if s.nodes.pairMode == 0 {
			command = resolvedCLICommand(session, s.nodes.pairCandidateIdx)
		} else {
			command = resolvedInstallCommand(session, s.nodes.pairOS, s.nodes.pairCandidateIdx)
		}
	}

	s.pairingCommandBar(c, command)
	errorView(c, s.nodes.pairingErr)
	s.pairingStatusStrip(c, session, active)

	ui.Box(c).Grow(1)
	ui.Box(c).FillWidth().Height(1).Background(t.Color.BorderSubtle)
	ui.Row(c).FillWidth().Justify(ui.End).Gap(t.Density.Row).Children(func() {
		if button(c, tr(c, "common.close")).Clicked() {
			s.nodes.addOpen = false
		}
	})
}

func (s *viewState) pairingNetworkPicker(c *ui.Context, candidates []remote.PairingCandidate) {
	t := tokens(c)
	idx := max(0, min(s.nodes.pairCandidateIdx, len(candidates)-1))
	pickerLabel := tr(c, "nodes.pairing.network_label")
	ui.Row(c).AlignItems(ui.Center).Gap(t.Density.Tight + 2).Shrink(0).Children(func() {
		ui.Text(c, pickerLabel).FontSize(t.Type.Caption).TextColor(t.Color.FgSecondary).SingleLine().Role(ui.RoleNone)
		sel := studioSelect(c.Key("pairing-network-select"), &idx)
		current := pairingCandidateLabel(c, candidates[idx])
		var curTxt ui.Element
		sel.Trigger.MinWidth(180).Label(pickerLabel).Value(current).Children(func() {
			ui.Row(c).FillWidth().MinWidth(0).AlignItems(ui.Center).Gap(t.Density.Tight).Children(func() {
				components.Icon(c, remixicon.Globe).Size(13, 13).Shrink(0).TextColor(t.Color.FgSecondary).Role(ui.RoleNone)
				curTxt = ui.Text(c, current).FontSize(t.Type.Caption).FontFeatures("tnum").TextColor(t.Color.FgPrimary).Grow(1).MinWidth(0).SingleLine()
			})
		})
		tooltipOnParentIfTruncated(c, sel.Trigger, curTxt, current, current, t.Type.Caption, 400)
		sel.Popup(func(ui.Element) {
			components.ScrollView(c, components.ScrollViewOptions{}).Label(pickerLabel).MaxHeight(220).Children(func() {
				for i, cand := range candidates {
					label := pairingCandidateLabel(c, cand)
					active := i == idx
					item := sel.Item(i).Label(label)
					var optTxt ui.Element
					item.Children(func() {
						optTxt = studioSelectItemRowEl(c, label, active, false)
					})
					tooltipOnParentIfTruncated(c, item, optTxt, label, label, t.Type.Body, 400)
				}
			})
		})
		if sel.Trigger.Changed() {
			s.nodes.pairCandidateIdx = idx
		}
	})
}

func (s *viewState) pairingCommandBar(c *ui.Context, command string) {
	t := tokens(c)
	remCopy := time.Until(s.nodes.copiedUntil)
	copied := command != "" && s.nodes.copiedCommand == command && remCopy > 0
	if copied {
		c.After(remCopy + 10*time.Millisecond)
	}
	copyIcon := remixicon.Copy
	if copied {
		copyIcon = remixicon.Check
	}
	applyMaterial(c, ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(t.Density.Row).
		Padding(t.Density.Row, t.Density.Stack).Radius(t.Radius.Control).Border(1, t.Color.BorderSubtle), materialSunken).Children(func() {
		cmdDisplay := command
		cmdColor := t.Color.FgPrimary
		if cmdDisplay == "" {
			cmdDisplay = "—"
			cmdColor = t.Color.FgTertiary
		}
		val := ui.Text(c, cmdDisplay).FontSize(t.Type.Body).FontFeatures("tnum").
			TextColor(cmdColor).Grow(1).MinWidth(0).SingleLine().TruncateMiddle().Selectable()
		if command != "" {
			studioTooltipIfTruncated(c, val, cmdDisplay, command, t.Type.Body, false)
		}
		if outlineIconButton(c, copyIcon, tr(c, "nodes.pairing.copy")).Disabled(command == "").Clicked() {
			s.copyNodeText(c, command)
		}
	})
}

func (s *viewState) pairingStatusStrip(c *ui.Context, session *remote.PairingSession, active bool) {
	t := tokens(c)
	if active && session != nil {
		if !session.ExpiresAt.IsZero() {
			if rem := time.Until(session.ExpiresAt); rem > 0 {
				wait := rem % time.Second
				if wait <= 0 {
					wait = time.Second
				}
				c.After(min(rem+10*time.Millisecond, wait))
			}
		}
		applyMaterial(c, ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(t.Density.Row).
			Padding(t.Density.Tight, t.Density.Stack).Radius(t.Radius.Control), materialSunken).Children(func() {
			dotLoader(c, dots.PatternRadar, 16, stateColor(c, stateActive), "")
			waitText := trf(c, "nodes.pairing.waiting", "code", session.FormattedCode)
			waitEl := ui.Text(c, waitText).
				FontSize(t.Type.Caption).FontFeatures("tnum").Grow(1).MinWidth(0).SingleLine()
			studioTooltipIfTruncated(c, waitEl, waitText, waitText, t.Type.Caption, false)
			if countdown := formatPairingCountdown(session.ExpiresAt); countdown != "" {
				ui.Text(c, countdown).FontSize(t.Type.Caption).FontFeatures("tnum").TextColor(t.Color.FgSecondary).Shrink(0).SingleLine()
			}
			if outlineIconButton(c, remixicon.RefreshCw, tr(c, "nodes.pairing.refresh")).Clicked() {
				s.refreshNodePairing()
			}
		})
		return
	}
	applyMaterial(c, ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(t.Density.Row).
		Padding(t.Density.Tight, t.Density.Stack).Radius(t.Radius.Control), materialSunken).Children(func() {
		components.Icon(c, remixicon.Clock).Size(15, 15).Shrink(0).TextColor(stateColor(c, stateWarning))
		prettyText(c, tr(c, "nodes.pairing.expired")).FontSize(t.Type.Caption).TextColor(t.Color.FgSecondary).Grow(1).MinWidth(0)
		if outlineIconButton(c, remixicon.RefreshCw, tr(c, "nodes.pairing.refresh")).Clicked() {
			s.refreshNodePairing()
		}
	})
}

func (s *viewState) pairingConfirmationCard(c *ui.Context, request remote.PairingRequest) {
	t := tokens(c)
	if s.nodes.approveRequestID != request.RequestID {
		s.nodes.approveRequestID = request.RequestID
		s.nodes.approveDisplayName = request.Hostname
	}
	hardware := core.FormatNodeHardwareSummary(request.HardwareSummary, request.DeviceSnapshot)
	meta := strings.TrimSpace(request.OS + " " + request.Arch)
	if hardware != "" {
		if meta != "" {
			meta += " · " + hardware
		} else {
			meta = hardware
		}
	}
	sourceText := trf(c, "nodes.pairing.source_ip_only", "ip", request.SourceIP)
	if strings.TrimSpace(request.SourceHint) != "" {
		sourceText = trf(c, "nodes.pairing.source", "ip", request.SourceIP, "network", request.SourceHint)
	}

	applyMaterial(c, ui.Column(c).FillWidth().Gap(t.Density.Row).Padding(t.Density.Stack).
		Radius(t.Radius.Control).Border(1, stateColor(c, stateSuccess)), materialSunken).Children(func() {
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
			dotMatrix(c, dotMatrixOptions{
				Key:        "pairing-confirm-dots-" + request.RequestID,
				Pattern:    dots.PatternCheck,
				Lattice:    dots.LatticeCircle,
				Size:       18,
				Grid:       dotStatusGrid(18),
				Color:      stateColor(c, stateSuccess),
				Enter:      true,
				Morph:      dots.MorphFly,
				Decorative: true,
			})
			renderBrandOSIcon(c, request.OS, 16, t.Color.FgPrimary)
			hostEl := ui.Text(c, request.Hostname).Bold().FontSize(t.Type.CardTitle).Grow(1).MinWidth(0).SingleLine()
			studioTooltipIfTruncated(c, hostEl, request.Hostname, request.Hostname, t.Type.CardTitle, true)
			inlineBadge(c, request.FormattedCode, stateInfo, badgeOptions{Size: sizeSM})
		})
		if meta != "" {
			if svg, _ := resolveBrandHardwareIcon(hardware); svg != nil {
				ui.Row(c).FillWidth().MinWidth(0).AlignItems(ui.Center).Gap(t.Density.Tight).Children(func() {
					renderBrandHardwareIcon(c, hardware, 13, remixicon.Cpu, t.Color.FgSecondary)
					ui.Text(c, meta).FontSize(t.Type.Caption).FontFeatures("tnum").Grow(1).MinWidth(0)
				})
			} else {
				ui.Text(c, meta).FontSize(t.Type.Caption).FontFeatures("tnum")
			}
		}
		ui.Text(c, sourceText).FontSize(t.Type.Caption).FontFeatures("tnum").TextColor(t.Color.FgSecondary)
	})
	monoFieldWithSubmit(c, tr(c, "nodes.pairing.display_name"), "", tr(c, "nodes.pairing.display_name_placeholder"), "", &s.nodes.approveDisplayName, func() {
		if !s.busy {
			s.submitPairingDecision(request, remote.PairingApprove)
		}
	})
	errorView(c, s.nodes.pairingErr)
	ui.Box(c).Grow(1)
	ui.Box(c).FillWidth().Height(1).Background(t.Color.BorderSubtle)
	ui.Row(c).FillWidth().Justify(ui.End).Gap(t.Density.Row).Children(func() {
		if dangerButton(c, tr(c, "nodes.pairing.reject")).Clicked() {
			s.submitPairingDecision(request, remote.PairingReject)
		}
		if primaryButton(c, tr(c, "nodes.pairing.approve")).Clicked() {
			s.submitPairingDecision(request, remote.PairingApprove)
		}
	})
}

func (s *viewState) remoteLogDialog(c *ui.Context) {
	t := tokens(c)
	studioDialog(c.Key("remote-log-dialog"), &s.nodes.logOpen, components.DialogOptions{Label: s.nodes.logTitle}, func(panel ui.Element) {
		panel.Width(c.Theme().Space(150)).MaxWidthPercent(92).Children(func() {
			ui.Column(c).FillWidth().Gap(t.Density.CardGap).Children(func() {
				heading(c, s.nodes.logTitle, 2)
				applyMaterial(c, ui.Scroll(c).FillWidth().Height(360), materialSunken).Children(func() {
					ui.Column(c).FillWidth().Padding(t.Density.Stack).Children(func() {
						ui.Text(c, s.nodes.logText).FontSize(t.Type.Caption).TextColor(t.Color.FgPrimary).Selectable()
					})
				})
				ui.Box(c).FillWidth().Height(1).Background(t.Color.BorderSubtle)
				ui.Row(c).FillWidth().Justify(ui.End).Gap(t.Density.Row).Children(func() {
					if outlineButton(c, tr(c, "services.usage.copy")).Disabled(s.nodes.logText == "").Clicked() {
						s.copyNodeText(c, s.nodes.logText)
					}
					if button(c, tr(c, "common.close")).Clicked() {
						s.nodes.logOpen = false
					}
				})
			})
		})
	})
}

func (s *viewState) copyNodeText(c *ui.Context, value string) {
	if value == "" {
		return
	}
	s.nodes.copiedCommand = value
	s.nodes.copiedUntil = s.nodeCopyTime(value).Add(1500 * time.Millisecond)
	if s.preview != nil {
		s.enqueueStatusToast(tr(c, "nodes.copy_preview"))
		return
	}
	c.WriteClipboardThen(value, func(err error) {
		if err != nil {
			s.enqueueErrorToast(l10n.TR("nodes.copy_failed"))
			return
		}
		s.enqueueStatusToast(l10n.TR("nodes.copied"))
	})
}
