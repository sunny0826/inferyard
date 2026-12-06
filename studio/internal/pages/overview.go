package pages

import (
	"fmt"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/components"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/icons/remixicon"
)

func (s *viewState) overviewView(c *ui.Context) {
	t := tokens(c)
	isRemote := s.remoteView()
	node := s.activeNode()
	nodeID := s.activeNodeID()
	needsSetup := !isRemote && s.environmentMissing()

	host := ui.Column(c.Key("overview-page-host-" + nodeID)).FillWidth().Gap(t.Density.Section)
	host.Children(func() {
		collapseReveal(c, "overview-remote-offline-"+nodeID, isRemote && !node.Online, 0, func() {
			s.libraryRemoteOfflineStrip(c, node)
		})

		if needsSetup {
			s.setupGuide(c)
			return
		}

		active := s.activeManagedServices()
		ui.Column(c.Key("overview-top-strip-"+nodeID)).FillWidth().MinHeight(64).Transition(sizeHeightTransition(c)).Children(func() {
			if len(active) > 0 {
				s.overviewLiveServicesBanner(c, active)
			} else {
				s.overviewHardwareStrip(c, isRemote, node)
			}
		})

		s.renderExitedServiceCard(c)
		s.renderActiveDownloadsCard(c)

		if isRemote {
			assets := nodeAssetScan(node)
			rec := s.activeStarterRecommendation()
			s.renderRemoteRecommendedTab(c, node, assets, starterOptions(rec))
		} else {
			s.renderStarterRecommendationPanel(c, "overview")
		}

		collapseReveal(c, "overview-recent-section", s.hasVisibleRecentServices(), t.Density.CardGap, func() {
			s.renderRecentServicesBlock(c)
		})
	})

	s.renderActiveLibraryDrawers(c)
}

func (s *viewState) overviewLiveServicesBanner(c *ui.Context, active []core.EngineState) {
	t := tokens(c)
	primary := active[0]
	modelName := s.serviceModelTitle(c, primary)
	engineTitle := serviceEngineTitle(primary)
	ctxStr := formatContextTokens(primary.ContextSize)
	uiURL, canOpenWebUI, _ := serviceWebUIInfo(primary)
	usageURL, hasUsageURL := serviceLocalURL(primary)
	displayURL, hasEndpoint := serviceEndpointDisplay(primary)
	if s.remoteView() {
		if tunnel := s.tunnelForService(s.activeNodeID(), primary.ServiceID); tunnel != nil {
			usageURL, hasUsageURL = tunnel.LocalURL, true
			displayURL, hasEndpoint = tunnel.LocalURL, true
		} else {
			hasUsageURL = false
		}
	}

	var metaParts []string
	if engineTitle != "" {
		metaParts = append(metaParts, engineTitle)
	}
	if backend := strings.TrimSpace(core.ComputeBackendLabel(s.serviceComputeBackend(primary))); backend != "" {
		metaParts = append(metaParts, backend)
	}
	if ctxStr != "" {
		metaParts = append(metaParts, ctxStr)
	}
	if bestSpeed, _ := s.bestSpeedForService(primary); bestSpeed != nil {
		metaParts = append(metaParts, trf(c, "services.card.metric.speed_value", "tps", fmt.Sprintf("%.1f", bestSpeed.TokensPerSecond)))
	}
	if hasEndpoint {
		metaParts = append(metaParts, strings.TrimPrefix(strings.TrimPrefix(displayURL, "http://"), "https://"))
	}

	okScale := stateScale(c, stateSuccess)
	borderW := t.Card.Edge
	borderColor := okScale.Border
	if c.Preferences().HighContrast {
		borderW = 1.5
		borderColor = okScale.Solid
	}
	banner := ui.Row(c.Key("overview-live-banner")).FillWidth().Wrap().AlignItems(ui.Center).
		Gap(t.Density.Stack).Padding(12, t.Card.PaddingX).
		Radius(t.Radius.Surface).Background(t.Color.Surface).Border(borderW, borderColor)
	applyShadow(banner, t.Elevation.XS)

	banner.Children(func() {
		ui.Row(c).Grow(1).MinWidth(220).AlignItems(ui.Center).Gap(t.Density.Stack).Children(func() {
			modelIconBox(c, s.modelIconHint(modelName)+" "+primary.Model, 34, t.Radius.Control)
			ui.Column(c).Grow(1).MinWidth(0).Gap(3).Children(func() {
				ui.Row(c).FillWidth().MinWidth(0).Wrap().AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
					nameEl := ui.Text(c, modelName).Bold().FontSize(t.Type.Body).TextColor(t.Color.FgPrimary).MinWidth(0).SingleLine().TruncateMiddle()
					studioTooltipIfTruncated(c, nameEl, modelName, modelName, t.Type.Body, true)
					transitioning := primary.State == "starting" || primary.State == "stopping"
					inlineBadge(c, stateLabelFor(contextLocale(c), primary.State), engineStateKind(primary.State), badgeOptions{Size: sizeSM, Style: badgeDot, Live: transitioning}).
						MinWidth(serviceStateBadgeMinWidth(c))
					if len(active) > 1 {
						inlineBadge(c, trf(c, "overview.live.more_count", "count", len(active)-1), stateNeutral, badgeOptions{Size: sizeSM, Style: badgeSoft})
					}
				})
				ui.Box(c).FillWidth().MinHeight(captionLineHeight(c)).Children(func() {
					if len(metaParts) > 0 {
						metaLine := strings.Join(metaParts, " · ")
						metaEl := ui.Text(c, metaLine).FontSize(t.Type.Caption).FontFeatures("tnum").TextColor(t.Color.FgSecondary).MinWidth(0).SingleLine()
						studioTooltipIfTruncated(c, metaEl, metaLine, metaLine, t.Type.Caption, false)
					}
				})
			})
		})
		studioTooltipGroup(c, ui.Row(c).Shrink(0).Wrap().AlignItems(ui.Center).Gap(t.Density.Tight), func() {
			if !s.remoteView() && canOpenWebUI {
				if tactileLabeledButton(c, labeledActionSecondary, remixicon.ExternalLink, tr(c, "services.card.action.open_web_short")).Clicked() {
					s.openEngineWebUI(c, uiURL)
				}
			}
			if !s.remoteView() || hasUsageURL {
				if tactileLabeledButton(c, labeledActionSecondary, remixicon.Code, tr(c, "services.card.action.usage")).Disabled(!hasUsageURL).Clicked() && hasUsageURL {
					s.openServiceUsageDrawer(usageURL, modelName, engineTitle)
				}
			}
			if tactileLabeledButton(c, labeledActionSecondary, remixicon.ArrowRight, tr(c, "overview.live.manage_services")).Clicked() {
				s.navigateTo("services", "")
			}
		})
	})
}

func (s *viewState) openOverviewHardwareDetails() {
	if len(s.activeManagedServices()) == 0 {
		s.overviewHwExpanded = true
		return
	}
	s.closeSidebarPopoversExcept(&s.libraryHwExpanded)
	s.libraryHwExpanded = true
}

func (s *viewState) overviewHardwareStrip(c *ui.Context, isRemote bool, node core.NodeSnapshot) {
	t := tokens(c)
	rec := s.activeStarterRecommendation()
	reg := s.activeRegistry()
	dev := s.activeDevice()
	snapshot, parseErr := parseDeviceSnapshot(dev.Snapshot)
	nodeID := s.activeNodeID()

	title := s.starterHardwareSummary(rec)
	if isRemote {
		if label := s.nodeHardwareLabel(c, node); label != "" {
			title = label
		}
		if reg.DiskFreeBytes != nil {
			diskPart := trf(c, "nodes.lib.hw_disk_free", "disk", formatDownloadBytes(*reg.DiskFreeBytes))
			if title != "" {
				title += " · " + diskPart
			} else {
				title = diskPart
			}
		}
	}
	if title == "" {
		title = s.hardwareCompactSummary(c, snapshot, parseErr)
	}

	hwHint := hardwarePrimaryBrandHint(snapshot.object("hardware"))
	if hwHint == "" {
		hwHint = title
	}

	assets := registryTaskAssets(reg)
	refreshing := !isRemote && s.device.Refreshing
	statusText := tr(c, "overview.hw.ready_to_pick")
	statusKind := stateInfo
	switch {
	case isRemote && !node.Online:
		statusText = tr(c, "nodes.lib.hw_cached")
		statusKind = stateNeutral
	case assets.engine && assets.model:
		statusText = tr(c, "library.hw.ready")
		statusKind = stateSuccess
	case refreshing:
		statusText = tr(c, "downloads.starter.badge.detecting")
		statusKind = stateActive
	}

	subParts := []string{}
	if len(reg.Models) > 0 {
		subParts = append(subParts, trf(c, "overview.hw.models_count", "count", len(reg.Models)))
	}
	if len(reg.Engines) > 0 {
		subParts = append(subParts, trf(c, "overview.hw.engines_count", "count", len(reg.Engines)))
	}
	if len(subParts) == 0 {
		subParts = append(subParts, tr(c, "overview.hw.empty_hint"))
	}

	remoteHW := nodeHardware(snapshot)
	canExpandDetails := !isRemote || (len(remoteHW) > 0 && parseErr == nil)
	expanded := canExpandDetails && s.overviewHwExpanded

	statusStyle := badgeSoft
	if refreshing {
		statusStyle = badgeDot
	}

	applyMaterial(c, ui.Column(c.Key("overview-hw-strip")).FillWidth().Gap(0).
		Padding(12, t.Card.PaddingX), materialCard).Children(func() {
		ui.Row(c).FillWidth().Wrap().AlignItems(ui.Center).Gap(t.Density.Stack).Children(func() {
			ui.Box(c).Size(36, 36).Shrink(0).Radius(t.Radius.Control).
				Background(t.Color.Sunken).Border(1, t.Color.BorderSubtle).
				AlignItems(ui.Center).Justify(ui.Center).Children(func() {
				renderBrandHardwareIcon(c, hwHint, 18, remixicon.Cpu, t.Color.Accent)
			})
			ui.Column(c).Grow(1).MinWidth(200).Gap(3).Children(func() {
				ui.Row(c).FillWidth().MinWidth(0).AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
					titleEl := ui.Text(c, title).Bold().FontSize(t.Type.Body).FontFeatures("tnum").TextColor(t.Color.FgPrimary).MinWidth(0).SingleLine().TruncateMiddle()
					studioTooltipIfTruncated(c, titleEl, title, title, t.Type.Body, true)
					inlineBadge(c, statusText, statusKind, badgeOptions{Size: sizeSM, Style: statusStyle, Live: refreshing})
				})
				subLine := strings.Join(subParts, " · ")
				subEl := ui.Text(c, subLine).FontSize(t.Type.Caption).FontFeatures("tnum").TextColor(t.Color.FgSecondary).MinWidth(0).SingleLine()
				studioTooltipIfTruncated(c, subEl, subLine, subLine, t.Type.Caption, false)
			})
			studioTooltipGroup(c, ui.Row(c).Shrink(0).AlignItems(ui.Center).Gap(t.Density.Tight), func() {
				if isRemote {
					if outlineButton(c, tr(c, "nodes.action.config")).Clicked() {
						s.openNodeConfig(node.Record.NodeID)
					}
				}
				if canExpandDetails {
					chev := remixicon.ChevronDown
					if expanded {
						chev = remixicon.ChevronUp
					}
					if trailingIconButton(c, components.ButtonOutline, tr(c, "library.hw.expand"), chev).Expanded(expanded).Clicked() {
						s.overviewHwExpanded = !s.overviewHwExpanded
					}
				}
			})
		})

		collapseReveal(c, "overview-hw-details-"+nodeID, expanded, 0, func() {
			ui.Column(c).FillWidth().Gap(t.Density.Row).Padding(t.Density.Stack, 0, 0, 0).Children(func() {
				s.renderOverviewHardwareDetails(c, isRemote, snapshot, remoteHW, parseErr)
			})
		})
	})
}

func (s *viewState) renderOverviewHardwareDetails(
	c *ui.Context,
	isRemote bool,
	snapshot deviceObject,
	remoteHW deviceObject,
	parseErr error,
) {
	t := tokens(c)
	if isRemote {
		if len(remoteHW) > 0 && parseErr == nil {
			cardInsetWell(c, ui.Column(c).FillWidth().Padding(t.Density.Stack, t.Density.Section)).Children(func() {
				deviceHardwareSpecGrid(c, remoteHW)
			})
		}
		return
	}
	if snapshot != nil && parseErr == nil {
		cardInsetWell(c, ui.Column(c).FillWidth().Padding(t.Density.Stack, t.Density.Section)).Children(func() {
			deviceHardwareSpecGrid(c, snapshot.object("hardware"))
		})
	}
	deviceErr := s.device.LastError
	if s.suppressOutdatedCLIError(deviceErr) {
		deviceErr = nil
	}
	errorRecoveryBanner(c, deviceErr, func() {
		s.libraryDeviceRefreshButton(c, tr(c, "device.action.retry"))
		if button(c, tr(c, "device.action.open_settings")).Clicked() {
			s.openGeneralSettings()
		}
	})
	if parseErr != nil {
		noticeBanner(c, noticeBannerOptions{
			Kind:    stateDanger,
			Message: tr(c, "device.error.unreadable_snapshot"),
			Actions: func() {
				s.libraryDeviceRefreshButton(c, tr(c, "device.action.recollect"))
				button(c, tr(c, "device.action.check_settings")).OnClick(func() { s.openGeneralSettings() })
			},
		})
		return
	}
	if snapshot == nil && s.device.LastError == nil && !s.device.Refreshing {
		ui.Text(c, tr(c, "library.hw.summary_uncollected")).FontSize(t.Type.Caption).TextColor(t.Color.FgSecondary)
	}
}

func (s *viewState) overviewPageHeader(c *ui.Context) pageHeaderSpec {
	isRemote := s.remoteView()
	node := s.activeNode()
	needsSetup := !isRemote && s.environmentMissing()
	spec := pageHeaderSpec{title: tr(c, "overview.page.title")}
	if isRemote {
		spec.badges = s.remoteNodeHeaderBadges(c, node)
	}
	if needsSetup {
		return spec
	}
	spec.actions = func() {
		if isRemote {
			checking := s.nodeChecking(node.Record.NodeID)
			headerRefreshIconButton(c, tr(c, "nodes.lib.rescan"), checking).
				Disabled(checking || s.busy).
				OnClick(func() { s.probeNodes(node.Record.NodeID, true) })
		} else {
			headerRefreshIconButton(c, tr(c, "downloads.starter.redetect"), s.device.Refreshing || s.actionBusy("refresh-device")).
				Disabled(s.deviceCollectionBlocked()).
				OnClick(func() { s.refreshDevice() })
		}
		headerActionDivider(c)
		canOpenLauncher, blockedTipKey := s.activeLauncherStatus()
		blockedTip := ""
		if blockedTipKey != "" {
			blockedTip = tr(c, blockedTipKey)
		}
		startModelBtn := withDisabledTooltip(c, blockedTip, func() ui.Element {
			return headerPrimaryCTAButton(c, remixicon.Plus, tr(c, "services.page.action.start_model"), "").
				Disabled(!canOpenLauncher || (!isRemote && s.serveProbing) || s.busy)
		})
		if startModelBtn.Clicked() {
			s.openServiceParamsDrawerForNew()
		}
	}
	return spec
}
