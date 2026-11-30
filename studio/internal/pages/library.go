package pages

import (
	"fmt"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/components"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/icons/reicon"
)

const (
	libraryTabModels      = 0
	libraryTabEngines     = 1
	libraryTabRecommended = 2
)

func (s *viewState) libraryView(c *ui.Context) {
	t := tokens(c)
	isRemote := s.remoteView()
	node := s.activeNode()
	nodeID := s.activeNodeID()
	reg := s.activeRegistry()
	if isRemote && s.nodes.remoteModelSource == "" {
		s.nodes.remoteModelSource = s.effectiveDownloadSource()
	}

	host := ui.Column(c.Key("library-page-host-" + nodeID)).FillWidth().Gap(t.Density.Section)
	pending := ui.Local(host, "pending-delete", func() pendingAssetDelete { return pendingAssetDelete{} })
	wizardOpen := ui.Local(host, "local-engine-wizard-open", func() bool { return false })
	if !isRemote && s.wizardOpenRequested {
		*wizardOpen = true
		s.libraryTab = libraryTabEngines
		s.wizardOpenRequested = false
	}

	host.Children(func() {
		s.libraryHeaderRow(c, isRemote, node, reg)
		if isRemote && !node.Online {
			s.libraryRemoteOfflineStrip(c, node)
		}
		if !isRemote {
			s.downloadTaskGuide(c)
		}
		s.libraryHardwareCard(c, isRemote, node, reg)
		s.renderActiveDownloadsCard(c)
		s.libraryTabBar(c, reg)

		switch s.libraryTab {
		case libraryTabRecommended:
			if isRemote {
				assets := nodeAssetScan(node)
				rec := s.activeStarterRecommendation()
				s.renderRemoteRecommendedTab(c, node, assets, starterOptions(rec))
			} else {
				s.renderStarterRecommendationPanel(c, "library")
			}
		case libraryTabEngines:
			s.libraryEnginesTab(c, isRemote, node, reg, pending, wizardOpen)
		default:
			s.libraryModelsTab(c, isRemote, node, reg, pending)
		}
	})

	s.assetDeleteDialog(c, pending)
	s.renderActiveLibraryDrawers(c)
}

func (s *viewState) libraryHeaderRow(c *ui.Context, isRemote bool, node core.NodeSnapshot, reg core.Registry) {
	t := tokens(c)
	studioTooltipGroup(c, ui.Row(c).FillWidth().Wrap().AlignItems(ui.Center).Gap(t.Density.Row), func() {
		s.header(c, tr(c, "library.page.title"))
		if isRemote {
			statusText, statusKind := s.nodeStatusBadge(c, node)
			inlineBadge(c, s.nodeName(c, node), stateNeutral, badgeOptions{Size: sizeSM})
			inlineBadge(c, statusText, statusKind, badgeOptions{Size: sizeSM, Style: badgeDot})
		}
		ui.Box(c).Grow(1)
		if isRemote {
			checking := s.nodeChecking(node.Record.NodeID)
			refreshIconButton(c, tr(c, "nodes.lib.rescan"), checking).
				Disabled(checking || s.busy).
				OnClick(func() { s.probeNodes(node.Record.NodeID, true) })
			outlineIconButton(c, reicon.Eye, tr(c, "nodes.action.config")).
				OnClick(func() { s.openNodeConfig(node.Record.NodeID) })
		} else {
			refreshIconButton(c, tr(c, "models.action.rescan"), reg.Refreshing || s.refreshing).
				Disabled(s.busy || reg.Refreshing || s.refreshing).OnClick(s.refreshAssetsAction)
			outlineIconButton(c, reicon.Settings, tr(c, "downloads.page.settings")).OnClick(func() { s.openGeneralSettings() })
		}
	})
}

func (s *viewState) libraryRemoteOfflineStrip(c *ui.Context, node core.NodeSnapshot) {
	t := tokens(c)
	nodeID := node.Record.NodeID
	checking := s.nodeChecking(nodeID)
	scale := stateScale(c, stateWarning)
	applyNeutralNoticeStrip(c, ui.Row(c).FillWidth().Wrap().AlignItems(ui.Center).Gap(t.Density.Row), scale, false).Children(func() {
		components.Icon(c, reicon.Clock).Size(15, 15).Shrink(0).TextColor(semanticAccentColor(c, scale)).Role(ui.RoleNone)
		ui.Text(c, tr(c, "nodes.lib.offline_strip")).FontSize(t.Type.Caption).TextColor(t.Color.FgPrimary).Grow(1).MinWidth(200)
		refreshIconButton(c, tr(c, "nodes.action.check"), checking).
			Disabled(checking || s.busy).OnClick(func() { s.checkNode(nodeID) })
	})
}

func (s *viewState) libraryHardwareCard(c *ui.Context, isRemote bool, node core.NodeSnapshot, reg core.Registry) {
	t := tokens(c)
	dev := s.activeDevice()
	snapshot, parseError := parseDeviceSnapshot(dev.Snapshot)
	summary := s.hardwareCompactSummary(c, snapshot, parseError)
	if isRemote {
		if label := s.nodeHardwareLabel(c, node); label != "" {
			summary = label
		}
		if reg.DiskFreeBytes != nil {
			summary += " · " + trf(c, "nodes.lib.hw_disk_free", "disk", formatDownloadBytes(*reg.DiskFreeBytes))
		}
	}

	badgeText := tr(c, "library.hw.ready")
	badgeKind := stateSuccess
	if isRemote && !node.Online {
		badgeText = tr(c, "nodes.lib.hw_cached")
		badgeKind = stateNeutral
	} else if !isRemote {
		assets := s.availableTaskAssets()
		if !assets.model || !assets.engine {
			badgeText = tr(c, "library.hw.missing")
			badgeKind = stateWarning
		}
	} else {
		hasModel := false
		for _, m := range reg.Models {
			if m.Available {
				hasModel = true
				break
			}
		}
		if !hasModel || len(reg.Engines) == 0 {
			badgeText = tr(c, "library.hw.missing")
			badgeKind = stateWarning
		}
	}

	applyMaterial(c, ui.Column(c.Key("library-hw-card")).FillWidth().Padding(t.Card.Padding).Gap(t.Density.Row), materialCard).Radius(t.Radius.Surface).Children(func() {
		studioTooltipGroup(c, ui.Row(c).FillWidth().Wrap().AlignItems(ui.Center).Gap(t.Density.Row), func() {
			components.Icon(c, reicon.Cpu).Size(16, 16).Shrink(0).TextColor(stateColor(c, stateActive))
			ui.Text(c, summary).Bold().FontSize(t.Type.Body).FontFeatures("tnum").MinWidth(0).SingleLine()
			inlineBadge(c, badgeText, badgeKind, badgeOptions{Size: sizeSM})
			ui.Box(c).Grow(1)
			if s.libraryHwExpanded && !isRemote {
				s.libraryDeviceRefreshButton(c, tr(c, "device.action.refresh"))
			}
			btnLabel, btnIcon := tr(c, "library.hw.expand"), reicon.ChevronDown
			if s.libraryHwExpanded {
				btnLabel, btnIcon = tr(c, "library.hw.collapse"), reicon.ChevronUp
			}
			if outlineIconButton(c, btnIcon, btnLabel).Clicked() {
				s.libraryHwExpanded = !s.libraryHwExpanded
			}
		})

		if s.libraryHwExpanded {
			if isRemote {
				if hw := nodeHardware(snapshot); len(hw) > 0 && parseError == nil {
					applyMaterial(c, ui.Column(c).FillWidth().Gap(t.Density.Tight).Padding(t.Density.Row, t.Density.Stack), materialSunken).Children(func() {
						deviceHardwareRows(c, hw)
					})
				}
			} else {
				s.libraryHardwareDetails(c, snapshot, parseError)
			}
		}
	})
}

func (s *viewState) hardwareCompactSummary(c *ui.Context, snapshot deviceObject, parseError error) string {
	if snapshot == nil || parseError != nil {
		return tr(c, "library.hw.title")
	}
	hw := snapshot.object("hardware")
	missing := tr(c, "device.missing")
	var parts []string
	if cpu := deviceMeasurementFor(c, hw, "cpu_model", false); cpu != "" && cpu != missing {
		parts = append(parts, cpu)
	}
	if mem := deviceBytesFor(c, hw["memory_total_bytes"]); mem != "" && mem != missing {
		parts = append(parts, mem)
	}
	if len(parts) == 0 {
		return tr(c, "library.hw.title")
	}
	return strings.Join(parts, " · ")
}

func (s *viewState) libraryHardwareDetails(c *ui.Context, snapshot deviceObject, parseError error) {
	if snapshot != nil && parseError == nil {
		t := tokens(c)
		applyMaterial(c, ui.Column(c).FillWidth().Gap(t.Density.Tight).Padding(t.Density.Row, t.Density.Stack), materialSunken).Children(func() {
			deviceHardwareRows(c, snapshot.object("hardware"))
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
	if parseError != nil {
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
		t := tokens(c)
		ui.Text(c, tr(c, "library.hw.summary_uncollected")).FontSize(t.Type.Caption).TextColor(t.Color.FgSecondary)
	}
}

func (s *viewState) libraryDeviceRefreshButton(c *ui.Context, label string) {
	refreshIconButton(c, label, s.device.Refreshing || s.actionBusy("refresh-device")).Disabled(s.deviceCollectionBlocked()).OnClick(s.refreshDevice)
}

func (s *viewState) libraryTabBar(c *ui.Context, reg core.Registry) {
	t := tokens(c)
	recCount := len(starterOptions(s.activeStarterRecommendation()))
	tabs := []struct {
		idx   int
		label string
		count int
		icon  func() *ui.SVG
	}{
		{libraryTabRecommended, tr(c, "library.tab.recommended"), recCount, reicon.Star},
		{libraryTabModels, tr(c, "library.tab.models"), len(reg.Models), reicon.Box},
		{libraryTabEngines, tr(c, "library.tab.engines"), len(reg.Engines), reicon.Cpu},
	}

	tabPos := 1
	for i, tab := range tabs {
		if tab.idx == s.libraryTab {
			tabPos = i
			break
		}
	}

	ui.Column(c.Key("library-tabbar")).FillWidth().Children(func() {
		bar := ui.TabsBase(c, &tabPos, len(tabs))
		bar.List.FillWidth().AlignItems(ui.End).Gap(t.Density.Section).
			BorderWidth(0, 0, 1, 0).BorderColor(t.Color.BorderDefault).Children(func() {
			for i, tab := range tabs {
				active := s.libraryTab == tab.idx
				item := bar.Tab(i).Column().AlignItems(ui.Center).Label(tab.label)
				if active && item.Clicked() {
					s.pageScroll().ScrollTo(0, 0, ui.Animation{})
				}
				fg := t.Color.FgSecondary
				if active {
					fg = t.Color.FgPrimary
				} else if item.Hovered() {
					fg = t.Color.FgPrimary.Alpha(.82)
				}
				item.Children(func() {
					row := ui.Row(c).AlignItems(ui.Center).Gap(t.Density.Tight).
						Padding(t.Density.Row, t.Density.Tight, t.Density.Row, t.Density.Tight).
						Radius(t.Radius.Control)
					if !active && item.Hovered() {
						row.Background(t.Color.SurfaceHover)
					}
					row.Children(func() {
						components.Icon(c, tab.icon).Size(15, 15).TextColor(fg)
						txt := ui.Text(c, tab.label).FontSize(t.Type.Body).TextColor(fg).SingleLine()
						if active {
							txt.Bold()
						}
						cntBg, cntFg := t.Color.Sunken, t.Color.FgSecondary
						if active {
							cntBg, cntFg = t.Color.AccentSubtleBg, t.Color.FgPrimary
						}
						ui.Box(c).AlignSelf(ui.Center).Padding(1, 7).Radius(t.Radius.Full).Background(cntBg).Children(func() {
							ui.Text(c, fmt.Sprintf("%d", tab.count)).FontSize(c.Theme().Rem(.86)).FontFeatures("tnum").TextColor(cntFg).SingleLine()
						})
					})
					barColor := ui.RGBA(0, 0, 0, 0)
					if active {
						barColor = t.Color.Accent
					}
					ui.Box(c).FillWidth().Height(2).Radius(t.Radius.Full).Background(barColor)
				})
			}
			ui.Box(c).Grow(1)
		})
		if tabPos >= 0 && tabPos < len(tabs) && tabs[tabPos].idx != s.libraryTab {
			s.libraryTab = tabs[tabPos].idx
		}
	})
}

func (s *viewState) libraryModelsTab(c *ui.Context, isRemote bool, node core.NodeSnapshot, reg core.Registry, pending *pendingAssetDelete) {
	t := tokens(c)
	applyMaterial(c, ui.Column(c.Key("library-installed-models")).MinWidth(0).FillWidth().Gap(t.Density.CardGap).Padding(t.Card.Padding), materialCard).Children(func() {
		studioTooltipGroup(c, ui.Row(c).FillWidth().Wrap().AlignItems(ui.Center).Gap(t.Density.Row), func() {
			heading(c, tr(c, "models.section.installed_models"), 2)
			ui.Box(c).Grow(1)
			if isRemote {
				outlineIconButton(c, reicon.FolderPlus, tr(c, "nodes.lib.add_model_dir")).
					Disabled(!node.Online || s.busy).
					OnClick(func() { s.openAddRemoteModelDir(node.Record.NodeID) })
			} else {
				outlineIconButton(c, reicon.FolderPlus, tr(c, "models.action.add_model_dir")).
					Disabled(s.busy || !s.canBrowse()).
					OnClick(func() { s.pickExtraModelsRoot(emptyText(s.settings.Effective.ModelsRoot)) })
			}
		})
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
				Icon:    reicon.Layers,
				Title:   tr(c, "models.empty.no_models"),
				Surface: emptySunken,
			})
			return
		}
		ui.Column(c).FillWidth().Children(func() {
			ui.Box(c).FillWidth().Height(1).Background(t.Color.BorderSubtle)
			if isRemote {
				assets := nodeAssetScan(node)
				for i, m := range reg.Models {
					if i > 0 {
						ui.Box(c).FillWidth().Height(1).Background(t.Color.BorderSubtle)
					}
					s.renderRemoteInstalledModelRow(c, node, assets, m, pending)
				}
				return
			}
			for i, model := range reg.Models {
				if i > 0 {
					ui.Box(c).FillWidth().Height(1).Background(t.Color.BorderSubtle)
				}
				m := model
				c.Key(m.Name)
				s.installedModelRow(c, m, pending)
			}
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
	applyMaterial(c, ui.Column(c.Key("library-installed-engines")).MinWidth(0).FillWidth().Gap(t.Density.CardGap).Padding(t.Card.Padding), materialCard).Children(func() {
		studioTooltipGroup(c, ui.Row(c).FillWidth().Wrap().AlignItems(ui.Center).Gap(t.Density.Row), func() {
			heading(c, tr(c, "models.section.installed_engines"), 2)
			if !isRemote && len(reg.Engines) > 0 {
				ui.Text(c, s.engineFit()).FontSize(t.Type.Caption).FontFeatures("tnum").TextColor(t.Color.FgSecondary)
			}
			ui.Box(c).Grow(1)
			s.renderEngineUpdateCheckButton(c)
			if !isRemote {
				btnLabel, btnIcon := tr(c, "models.action.register_local_engine"), reicon.Link
				if *wizardOpen {
					btnLabel, btnIcon = tr(c, "models.action.collapse_local_engine"), reicon.ChevronUp
				}
				outlineIconButton(c, btnIcon, btnLabel).OnClick(func() { *wizardOpen = !*wizardOpen })
			}
		})
		if !isRemote && *wizardOpen {
			applyMaterial(c, ui.Column(c).FillWidth().Gap(t.Density.CardGap).Padding(t.Card.Padding), materialInset).Children(func() {
				studioTooltipGroup(c, ui.Row(c).FillWidth().Wrap().AlignItems(ui.Center).Gap(t.Density.Row), func() {
					ui.Row(c).Grow(1).MinWidth(0).Children(func() {
						heading(c, tr(c, "models.wizard.card_title"), 3)
					})
					if outlineIconButton(c, reicon.ChevronUp, tr(c, "models.action.collapse")).Clicked() {
						*wizardOpen = false
					}
				})
				s.localEngineRegistrationView(c)
			})
		}
		if len(reg.Engines) == 0 {
			var action func()
			if !isRemote {
				action = func() {
					button(c, tr(c, "models.action.configure_local_engine")).OnClick(func() { *wizardOpen = true })
				}
			}
			emptyGuideCard(c, emptyGuideOptions{
				Icon:    reicon.Cpu,
				Title:   tr(c, "models.empty.no_engines"),
				Surface: emptySunken,
				Action:  action,
			})
			return
		}
		ui.Column(c).FillWidth().Children(func() {
			ui.Box(c).FillWidth().Height(1).Background(t.Color.BorderSubtle)
			for i, engine := range reg.Engines {
				if i > 0 {
					ui.Box(c).FillWidth().Height(1).Background(t.Color.BorderSubtle)
				}
				eng := engine
				c.Key(eng.Name)
				if isRemote {
					s.installedRemoteEngineRow(c, node, eng, pending)
				} else {
					s.installedEngineRow(c, eng, pending)
				}
			}
		})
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
		ui.Column(c).Grow(1).MinWidth(0).Gap(t.Density.Tight).Children(func() {
			ui.Row(c).Wrap().AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
				ui.Text(c, eng.Name).Bold().FontSize(t.Type.Body).TextColor(t.Color.FgPrimary).SingleLine()
				if eng.Managed {
					inlineBadge(c, tr(c, "models.engine.badge.managed"), stateSuccess, badgeOptions{Style: badgeOutline, Size: sizeSM})
				} else {
					inlineBadge(c, tr(c, "models.engine.badge.linked"), stateNeutral, badgeOptions{Style: badgeOutline, Size: sizeSM})
				}
				if eng.Version != "" {
					inlineBadge(c, eng.Version, stateNeutral, badgeOptions{Style: badgeSoft, Size: sizeSM})
				}
				s.renderEngineUpdateBadge(c, eng)
			})
			pathEl := ui.Text(c, eng.Path).FontSize(t.Type.Caption).FontFeatures("tnum").TextColor(t.Color.FgSecondary).SingleLine().TruncateMiddle()
			studioTooltipIfTruncated(c, pathEl, eng.Path, eng.Path, t.Type.Caption, false)
		})
		studioTooltipGroup(c, ui.Row(c).Shrink(0).AlignItems(ui.Center).Gap(t.Density.Row), func() {
			s.renderEngineUpdateAction(c, eng)
			if eng.Deletable {
				if dangerIconButton(c, reicon.Trash, tr(c, "nodes.lib.delete_remote_asset")).
					Label(tr(c, "nodes.lib.delete_remote_asset") + " · " + eng.Name).
					Disabled(!node.Online || s.busy).Clicked() {
					s.openRemoteDeleteConfirm(pending, node.Record.NodeID, "engine", eng.Name, eng.Path, eng.DeletePath, nil)
				}
			}
		})
	})
}
