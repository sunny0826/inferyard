package pages

import (
	"cmp"
	"fmt"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/components"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/icons/remixicon"
)

func (s *viewState) overviewView(c *ui.Context) {
	t := tokens(c)
	isRemote, node, nodeID := s.remoteView(), s.activeNode(), s.activeNodeID()
	needsSetup := !isRemote && s.environmentMissing()

	ui.Column(c.Key("overview-page-host-" + nodeID)).FillWidth().Gap(t.Density.Section).Children(func() {
		collapseReveal(c, "overview-remote-offline-"+nodeID, isRemote && !node.Online, 0, func() {
			s.libraryRemoteOfflineStrip(c, node)
		})
		if needsSetup {
			s.setupGuide(c)
			return
		}
		active := s.activeManagedServices()
		ui.Column(c.Key("overview-top-strip-" + nodeID)).FillWidth().MinHeight(64).Transition(sizeHeightTransition(c)).Children(func() {
			if len(active) > 0 {
				s.overviewLiveServicesBanner(c, active)
			} else {
				s.overviewHardwareStrip(c, isRemote, node)
			}
		})
		s.renderExitedServiceCard(c)
		s.renderActiveDownloadsCard(c)
		if isRemote {
			s.renderRemoteRecommendedTab(c, node, nodeAssetScan(node), starterOptions(s.activeStarterRecommendation()))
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
	t, primary := tokens(c), active[0]
	modelName, engineTitle := s.serviceModelTitle(c, primary), serviceEngineTitle(primary)
	uiURL, canOpenWebUI, _ := serviceWebUIInfo(primary)
	usageURL, hasUsageURL := serviceLocalURL(primary)
	displayURL, hasEndpoint := serviceEndpointDisplay(primary)
	if s.remoteView() {
		if tunnel := s.tunnelForService(s.activeNodeID(), primary.ServiceID); tunnel != nil {
			usageURL, hasUsageURL, displayURL, hasEndpoint = tunnel.LocalURL, true, tunnel.LocalURL, true
		} else {
			hasUsageURL = false
		}
	}

	metaParts := appendNonEmpty(nil, engineTitle, strings.TrimSpace(core.ComputeBackendLabel(s.serviceComputeBackend(primary))), formatContextTokens(primary.ContextSize))
	if bestSpeed, _ := s.bestSpeedForService(primary); bestSpeed != nil {
		metaParts = append(metaParts, trf(c, "services.card.metric.speed_value", "tps", fmt.Sprintf("%.1f", bestSpeed.TokensPerSecond)))
	}
	if hasEndpoint {
		metaParts = append(metaParts, strings.TrimPrefix(strings.TrimPrefix(displayURL, "http://"), "https://"))
	}

	okScale := stateScale(c, stateSuccess)
	hc := c.Preferences().HighContrast
	banner := ui.Row(c.Key("overview-live-banner")).FillWidth().Wrap().AlignItems(ui.Center).
		Gap(t.Density.Stack).Padding(12, t.Card.PaddingX).Radius(t.Radius.Surface).
		Background(t.Color.Surface).Border(pick(hc, float32(1.5), t.Card.Edge), pick(hc, okScale.Solid, okScale.Border))
	applyShadow(banner, t.Elevation.XS)

	banner.Children(func() {
		ui.Row(c).Grow(1).MinWidth(220).AlignItems(ui.Center).Gap(t.Density.Stack).Children(func() {
			modelIconBox(c, s.modelIconHint(modelName)+" "+primary.Model, 34, t.Radius.Control)
			vGrow(c, 3, func() {
				hWrap(c, t.Density.Row, func() {
					truncText(c, modelName, t.Type.Body, 700, t.Color.FgPrimary, false).TruncateMiddle()
					transitioning := primary.State == "starting" || primary.State == "stopping"
					inlineBadge(c, stateLabelFor(contextLocale(c), primary.State), engineStateKind(primary.State), badgeOptions{Size: sizeSM, Style: badgeDot, Live: transitioning}).
						MinWidth(serviceStateBadgeMinWidth(c))
					if len(active) > 1 {
						smBadge(c, trf(c, "overview.live.more_count", "count", len(active)-1), stateNeutral, badgeSoft)
					}
				}).MinWidth(0)
				ui.Box(c).FillWidth().MinHeight(captionLineHeight(c)).Children(func() {
					if len(metaParts) > 0 {
						truncText(c, strings.Join(metaParts, " · "), t.Type.Caption, 400, t.Color.FgSecondary, true)
					}
				})
			})
		})
		studioTooltipGroup(c, ui.Row(c).Shrink(0).Wrap().AlignItems(ui.Center).Gap(t.Density.Tight), func() {
			if !s.remoteView() && canOpenWebUI {
				tactileLabeledButton(c, labeledActionSecondary, remixicon.ExternalLink, tr(c, "common.web_ui")).OnClick(func() { s.openEngineWebUI(c, uiURL) })
			}
			if !s.remoteView() || hasUsageURL {
				if tactileLabeledButton(c, labeledActionSecondary, remixicon.Code, tr(c, "common.usage_examples")).Disabled(!hasUsageURL).Clicked() && hasUsageURL {
					s.openServiceUsageDrawer(usageURL, modelName, engineTitle)
				}
			}
			tactileLabeledButton(c, labeledActionSecondary, remixicon.ArrowRight, tr(c, "overview.live.manage_services")).
				OnClick(func() { s.navigateTo("services", "") })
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
	rec, reg, dev := s.activeStarterRecommendation(), s.activeRegistry(), s.activeDevice()
	snapshot, parseErr := parseDeviceSnapshot(dev.Snapshot)
	nodeID := s.activeNodeID()

	title := s.starterHardwareSummary(rec)
	if isRemote {
		title = cmp.Or(s.nodeHardwareLabel(c, node), title)
		if reg.DiskFreeBytes != nil {
			title = joinParts(appendNonEmpty(nil, title, trf(c, "nodes.lib.hw_disk_free", "disk", formatDownloadBytes(*reg.DiskFreeBytes))))
		}
	}
	title = cmp.Or(title, s.hardwareCompactSummary(c, snapshot, parseErr))
	hwHint := cmp.Or(hardwarePrimaryBrandHint(snapshot.object("hardware")), title)

	assets := registryTaskAssets(reg)
	refreshing := !isRemote && s.device.Refreshing
	statusText, statusKind := tr(c, "overview.hw.ready_to_pick"), stateInfo
	switch {
	case isRemote && !node.Online:
		statusText, statusKind = tr(c, "nodes.lib.hw_cached"), stateNeutral
	case assets.engine && assets.model:
		statusText, statusKind = tr(c, "library.hw.ready"), stateSuccess
	case refreshing:
		statusText, statusKind = tr(c, "downloads.starter.badge.detecting"), stateActive
	}

	var subParts []string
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
	statusStyle := pick(refreshing, badgeDot, badgeSoft)

	applyMaterial(c, ui.Column(c.Key("overview-hw-strip")).FillWidth().Gap(0).
		Padding(12, t.Card.PaddingX), materialCard).Children(func() {
		ui.Row(c).FillWidth().Wrap().AlignItems(ui.Center).Gap(t.Density.Stack).Children(func() {
			ui.Box(c).Size(36, 36).Shrink(0).Radius(t.Radius.Control).
				Background(t.Color.Sunken).Border(1, t.Color.BorderSubtle).
				AlignItems(ui.Center).Justify(ui.Center).Children(func() {
				renderBrandHardwareIcon(c, hwHint, 18, remixicon.Cpu, t.Color.Accent)
			})
			ui.Column(c).Grow(1).MinWidth(200).Gap(3).Children(func() {
				hRow(c, t.Density.Row, func() {
					truncText(c, title, t.Type.Body, 700, t.Color.FgPrimary, true).TruncateMiddle()
					inlineBadge(c, statusText, statusKind, badgeOptions{Size: sizeSM, Style: statusStyle, Live: refreshing})
				}).MinWidth(0)
				truncText(c, strings.Join(subParts, " · "), t.Type.Caption, 400, t.Color.FgSecondary, true)
			})
			studioTooltipGroup(c, ui.Row(c).Shrink(0).AlignItems(ui.Center).Gap(t.Density.Tight), func() {
				if isRemote {
					outlineButton(c, tr(c, "nodes.action.config")).OnClick(func() { s.openNodeConfig(node.Record.NodeID) })
				}
				if canExpandDetails {
					chev := pick(expanded, remixicon.ChevronUp, remixicon.ChevronDown)
					if trailingIconButton(c, components.ButtonOutline, tr(c, "downloads.starter.device_details"), chev).Expanded(expanded).Clicked() {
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
		s.libraryDeviceRefreshButton(c, tr(c, "common.retry"))
		if button(c, tr(c, "common.action.go_settings")).Clicked() {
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
	isRemote, node := s.remoteView(), s.activeNode()
	spec := pageHeaderSpec{title: tr(c, "nav.overview")}
	if isRemote {
		spec.badges = s.remoteNodeHeaderBadges(c, node)
	}
	if !isRemote && s.environmentMissing() {
		return spec
	}
	spec.actions = func() {
		if isRemote {
			checking := s.nodeChecking(node.Record.NodeID)
			headerRefreshIconButton(c, tr(c, "nodes.lib.rescan"), checking).Disabled(checking || s.busy).
				OnClick(func() { s.probeNodes(node.Record.NodeID, true) })
		} else {
			headerRefreshIconButton(c, tr(c, "downloads.starter.redetect"), s.device.Refreshing || s.actionBusy("refresh-device")).
				Disabled(s.deviceCollectionBlocked()).OnClick(s.refreshDevice)
		}
		headerActionDivider(c)
		canOpenLauncher, blockedTipKey := s.activeLauncherStatus()
		blockedTip := ""
		if blockedTipKey != "" {
			blockedTip = tr(c, blockedTipKey)
		}
		withDisabledTooltip(c, blockedTip, func() ui.Element {
			return headerPrimaryCTAButton(c, remixicon.Plus, tr(c, "common.action.start_model"), "").
				Disabled(!canOpenLauncher || (!isRemote && s.serveProbing) || s.busy)
		}).OnClick(s.openServiceParamsDrawerForNew)
	}
	return spec
}

func (s *viewState) modelsPageView(c *ui.Context) {
	t := tokens(c)
	isRemote, node, nodeID, reg := s.remoteView(), s.activeNode(), s.activeNodeID(), s.activeRegistry()
	if isRemote && s.nodes.remoteModelSource == "" {
		s.nodes.remoteModelSource = s.effectiveDownloadSource()
	}
	host := ui.Column(c.Key("models-page-host-" + nodeID)).FillWidth().Gap(t.Density.Section)
	pending := ui.Local(host, "pending-delete", func() pendingAssetDelete { return pendingAssetDelete{} })
	host.Children(func() {
		collapseReveal(c, "models-remote-offline-"+nodeID, isRemote && !node.Online, 0, func() { s.libraryRemoteOfflineStrip(c, node) })
		s.renderActiveDownloadsCard(c)
		s.libraryModelsTab(c, isRemote, node, reg, pending)
	})
	s.assetDeleteDialog(c, pending)
	s.renderActiveLibraryDrawers(c)
}

func (s *viewState) enginesPageView(c *ui.Context) {
	t := tokens(c)
	isRemote, node, nodeID, reg := s.remoteView(), s.activeNode(), s.activeNodeID(), s.activeRegistry()
	host := ui.Column(c.Key("engines-page-host-" + nodeID)).FillWidth().Gap(t.Density.Section)
	pending := ui.Local(host, "pending-delete", func() pendingAssetDelete { return pendingAssetDelete{} })
	wizardOpen := ui.Local(host, "local-engine-wizard-open", func() bool { return false })
	if !isRemote && s.wizardOpenRequested {
		*wizardOpen, s.wizardOpenRequested = true, false
	}
	host.Children(func() {
		collapseReveal(c, "engines-remote-offline-"+nodeID, isRemote && !node.Online, 0, func() { s.libraryRemoteOfflineStrip(c, node) })
		s.renderActiveDownloadsCard(c)
		s.libraryEnginesTab(c, isRemote, node, reg, pending, wizardOpen)
	})
	s.assetDeleteDialog(c, pending)
	s.renderActiveLibraryDrawers(c)
}

func (s *viewState) libraryRemoteOfflineStrip(c *ui.Context, node core.NodeSnapshot) {
	t, nodeID := tokens(c), node.Record.NodeID
	checking, scale := s.nodeChecking(nodeID), stateScale(c, stateWarning)
	applyNeutralNoticeStrip(c, ui.Row(c).FillWidth().Wrap().AlignItems(ui.Center).Gap(t.Density.Row), scale, false).Children(func() {
		components.Icon(c, remixicon.Clock).Size(15, 15).Shrink(0).TextColor(semanticAccentColor(c, scale)).Role(ui.RoleNone)
		ui.Text(c, tr(c, "nodes.lib.offline_strip")).FontSize(t.Type.Caption).TextColor(t.Color.FgPrimary).Grow(1).MinWidth(200)
		refreshIconButton(c, tr(c, "nodes.action.check"), checking).Disabled(checking || s.busy).OnClick(func() { s.checkNode(nodeID) })
	})
}

func (s *viewState) libraryModelsTab(c *ui.Context, isRemote bool, node core.NodeSnapshot, reg core.Registry, pending *pendingAssetDelete) {
	t := tokens(c)
	ui.Column(c.Key("library-installed-models")).MinWidth(0).FillWidth().Gap(t.Density.CardGap).Children(func() {
		studioTooltipGroup(c, ui.Row(c).FillWidth().Wrap().AlignItems(ui.Center).Gap(t.Density.Row), func() {
			heading(c, tr(c, "models.section.installed_models"), 2)
			ui.Box(c).Grow(1)
			if len(reg.Models) > 0 {
				modelCardSearchControl(c, "installed-models-search", &s.modelLibrary.installedQuery, tr(c, "models.search.installed_placeholder"))
			}
			if isRemote {
				outlineIconButton(c, remixicon.FolderPlus, tr(c, "nodes.lib.add_model_dir")).Disabled(!node.Online || s.busy).
					OnClick(func() { s.openAddRemoteModelDir(node.Record.NodeID) })
			} else {
				outlineIconButton(c, remixicon.FolderPlus, tr(c, "models.action.add_model_dir")).Disabled(s.busy || !s.canBrowse()).
					OnClick(func() { s.pickExtraModelsRoot(emptyText(s.settings.Effective.ModelsRoot)) })
			}
		})
		s.modelLibrary.syncInstalledQuery()
		modelErr := reg.ModelError
		if s.suppressOutdatedCLIError(modelErr) {
			modelErr = nil
		}
		errorView(c, modelErr)
		if isRemote {
			s.renderRemoteStorageSummary(c, node, nodeAssetScan(node))
		} else {
			s.modelStorageAndRootsView(c)
		}
		if len(reg.Models) == 0 {
			emptyGuideCard(c, emptyGuideOptions{
				Icon: remixicon.Layers, Title: tr(c, "models.empty.no_models"), Surface: emptySunken,
				Action: func() {
					button(c, tr(c, "overview.action.view_recommendations")).OnClick(func() { s.navigateTo("overview", "") })
				},
			})
			return
		}
		filtered := s.filterInstalledModels(reg.Models, s.modelLibrary.installedQuery)
		ui.Column(c.Key("library-installed-models-results-" + node.Record.NodeID)).FillWidth().MinHeight(220).Gap(t.Density.CardGap).Transition(sizeHeightTransition(c)).Children(func() {
			if len(filtered) == 0 {
				modelCardSearchNoMatch(c, func() { s.modelLibrary.installedQuery = "" })
				return
			}
			cols := modelCardGridColumns(c, len(filtered))
			pageItems, _, totalPages := paginateModelSlice(filtered, &s.modelLibrary.installedPage, modelCardPageSize(cols))
			ui.Grid(c.Key("library-installed-models-grid")).FillWidth().Columns(cols).Gap(t.Density.CardGap).Children(func() {
				if isRemote {
					assets := nodeAssetScan(node)
					for _, m := range pageItems {
						s.remoteInstalledModelCard(c, node, assets, m, pending)
					}
					return
				}
				for _, model := range pageItems {
					s.installedModelCard(c, model, pending)
				}
			})
			modelCardPaginationBar(c, "installed-models-pager", &s.modelLibrary.installedPage, totalPages, len(filtered))
		})
	})

	if isRemote {
		s.renderRemoteModelsCatalog(c, node, nodeAssetScan(node))
	} else {
		s.downloadsModelsTab(c)
	}
}

func (s *viewState) libraryEnginesTab(c *ui.Context, isRemote bool, node core.NodeSnapshot, reg core.Registry, pending *pendingAssetDelete, wizardOpen *bool) {
	t := tokens(c)
	ui.Column(c.Key("library-installed-engines")).MinWidth(0).FillWidth().Gap(t.Density.Row).Children(func() {
		studioTooltipGroup(c, ui.Row(c).FillWidth().Wrap().AlignItems(ui.Center).Gap(t.Density.Row).Padding(0, 2), func() {
			heading(c, tr(c, "models.section.installed_engines"), 2)
			if !isRemote && len(reg.Engines) > 0 {
				mutedNum(c, s.engineFit())
			}
			ui.Box(c).Grow(1)
			s.renderEngineUpdateCheckButton(c)
			if !isRemote {
				btnLabel := tr(c, pick(*wizardOpen, "models.action.collapse_local_engine", "common.action.register_local_engine"))
				btnIcon := pick(*wizardOpen, remixicon.ChevronUp, remixicon.Link)
				outlineIconButton(c, btnIcon, btnLabel).OnClick(func() { *wizardOpen = !*wizardOpen })
			}
		})
		collapseReveal(c, "library-local-engine-wizard", !isRemote && *wizardOpen, 0, func() {
			cardColumn(c, t.Density.CardGap, func() {
				studioTooltipGroup(c, ui.Row(c).FillWidth().Wrap().AlignItems(ui.Center).Gap(t.Density.Row), func() {
					ui.Row(c).Grow(1).MinWidth(0).Children(func() { heading(c, tr(c, "common.action.register_local_engine"), 3) })
					outlineIconButton(c, remixicon.ChevronUp, tr(c, "common.collapse")).OnClick(func() { *wizardOpen = false })
				})
				s.localEngineRegistrationView(c)
			}).Padding(t.Card.PaddingY, t.Card.PaddingX)
		})
		if len(reg.Engines) == 0 {
			var action func()
			if !isRemote {
				action = func() {
					hWrapCenter(c, t.Density.Row, func() {
						button(c, tr(c, "overview.action.view_recommendations")).OnClick(func() { s.navigateTo("overview", "") })
						button(c, tr(c, "models.action.configure_local_engine")).OnClick(func() { *wizardOpen = true })
					})
				}
			}
			emptyGuideCard(c, emptyGuideOptions{Icon: remixicon.Cpu, Title: tr(c, "models.empty.no_engines"), Surface: emptySunken, Action: action})
		} else {
			applyMaterial(c, ui.Column(c).MinWidth(0).FillWidth().Padding(4, t.Card.PaddingX).Gap(0), materialCard).Children(func() {
				for i, eng := range orderedEngineRows(reg.Engines) {
					if i > 0 {
						cardDivider(c)
					}
					c.Key(eng.Name)
					if isRemote {
						s.installedRemoteEngineRow(c, node, eng, pending)
					} else {
						s.installedEngineRow(c, eng, pending)
					}
				}
			})
		}
	})

	if isRemote {
		s.renderRemoteEnginesCatalog(c, node, nodeAssetScan(node))
	} else {
		s.downloadsEnginesTab(c)
	}
}

func (s *viewState) installedRemoteEngineRow(c *ui.Context, node core.NodeSnapshot, eng core.EngineAsset, pending *pendingAssetDelete) {
	t := tokens(c)
	ui.Row(c.Key("remote-inst-eng-"+eng.Path)).FillWidth().AlignItems(ui.Center).Gap(t.Density.Stack).
		Padding(t.Density.Stack, t.Density.Tight).Children(func() {
		engineIconBox(c, engineFamilyTitle(eng.Family, eng.Name)+" "+eng.Family, 36, t.Radius.Control)
		vGrow(c, t.Density.Tight, func() {
			hWrapCenter(c, t.Density.Row, func() {
				ui.Text(c, eng.Name).Bold().FontSize(t.Type.Body).TextColor(t.Color.FgPrimary).SingleLine()
				computeBackendBadge(c, s.engineComputeBackend(eng))
				smBadge(c, tr(c, pick(eng.Managed, "models.engine.badge.managed", "common.badge.linked")), pick(eng.Managed, stateSuccess, stateNeutral), badgeOutline)
				if eng.Version != "" {
					smBadge(c, eng.Version, stateNeutral, badgeSoft)
				}
				s.renderEngineUpdateBadge(c, eng)
			})
			truncText(c, eng.Path, t.Type.Caption, 400, t.Color.FgSecondary, true).TruncateMiddle()
		})
		studioTooltipGroup(c, ui.Row(c).Shrink(0).AlignItems(ui.Center).Gap(t.Density.Row), func() {
			ui.Box(c.Key("remote-eng-update-slot-" + eng.Path)).MinWidth(t.Control.MD).MinHeight(t.Control.MD).
				AlignItems(ui.Center).Justify(ui.Center).Children(func() { s.renderEngineUpdateAction(c, eng) })
			s.engineHomepageButton(c, eng)
			if eng.Deletable {
				dangerIconButton(c, remixicon.Trash, tr(c, "nodes.lib.delete_remote_asset")).
					Label(tr(c, "nodes.lib.delete_remote_asset") + " · " + eng.Name).
					Disabled(!node.Online || s.busy).
					OnClick(func() {
						s.openRemoteDeleteConfirm(pending, node.Record.NodeID, "engine", eng.Name, eng.Path, eng.DeletePath, nil)
					})
			}
		})
	})
}
