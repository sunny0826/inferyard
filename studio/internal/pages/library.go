package pages

import (
	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/components"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/icons/remixicon"
)

func (s *viewState) modelsPageView(c *ui.Context) {
	t := tokens(c)
	isRemote := s.remoteView()
	node := s.activeNode()
	nodeID := s.activeNodeID()
	reg := s.activeRegistry()
	if isRemote && s.nodes.remoteModelSource == "" {
		s.nodes.remoteModelSource = s.effectiveDownloadSource()
	}

	host := ui.Column(c.Key("models-page-host-" + nodeID)).FillWidth().Gap(t.Density.Section)
	pending := ui.Local(host, "pending-delete", func() pendingAssetDelete { return pendingAssetDelete{} })

	host.Children(func() {
		collapseReveal(c, "models-remote-offline-"+nodeID, isRemote && !node.Online, 0, func() {
			s.libraryRemoteOfflineStrip(c, node)
		})
		s.renderActiveDownloadsCard(c)
		s.libraryModelsTab(c, isRemote, node, reg, pending)
	})

	s.assetDeleteDialog(c, pending)
	s.renderActiveLibraryDrawers(c)
}

func (s *viewState) enginesPageView(c *ui.Context) {
	t := tokens(c)
	isRemote := s.remoteView()
	node := s.activeNode()
	nodeID := s.activeNodeID()
	reg := s.activeRegistry()

	host := ui.Column(c.Key("engines-page-host-" + nodeID)).FillWidth().Gap(t.Density.Section)
	pending := ui.Local(host, "pending-delete", func() pendingAssetDelete { return pendingAssetDelete{} })
	wizardOpen := ui.Local(host, "local-engine-wizard-open", func() bool { return false })
	if !isRemote && s.wizardOpenRequested {
		*wizardOpen = true
		s.wizardOpenRequested = false
	}

	host.Children(func() {
		collapseReveal(c, "engines-remote-offline-"+nodeID, isRemote && !node.Online, 0, func() {
			s.libraryRemoteOfflineStrip(c, node)
		})
		s.renderActiveDownloadsCard(c)
		s.libraryEnginesTab(c, isRemote, node, reg, pending, wizardOpen)
	})

	s.assetDeleteDialog(c, pending)
	s.renderActiveLibraryDrawers(c)
}

func (s *viewState) libraryRemoteOfflineStrip(c *ui.Context, node core.NodeSnapshot) {
	t := tokens(c)
	nodeID := node.Record.NodeID
	checking := s.nodeChecking(nodeID)
	scale := stateScale(c, stateWarning)
	applyNeutralNoticeStrip(c, ui.Row(c).FillWidth().Wrap().AlignItems(ui.Center).Gap(t.Density.Row), scale, false).Children(func() {
		components.Icon(c, remixicon.Clock).Size(15, 15).Shrink(0).TextColor(semanticAccentColor(c, scale)).Role(ui.RoleNone)
		ui.Text(c, tr(c, "nodes.lib.offline_strip")).FontSize(t.Type.Caption).TextColor(t.Color.FgPrimary).Grow(1).MinWidth(200)
		refreshIconButton(c, tr(c, "nodes.action.check"), checking).
			Disabled(checking || s.busy).OnClick(func() { s.checkNode(nodeID) })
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
				outlineIconButton(c, remixicon.FolderPlus, tr(c, "nodes.lib.add_model_dir")).
					Disabled(!node.Online || s.busy).
					OnClick(func() { s.openAddRemoteModelDir(node.Record.NodeID) })
			} else {
				outlineIconButton(c, remixicon.FolderPlus, tr(c, "models.action.add_model_dir")).
					Disabled(s.busy || !s.canBrowse()).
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
				Icon:    remixicon.Layers,
				Title:   tr(c, "models.empty.no_models"),
				Surface: emptySunken,
				Action: func() {
					button(c, tr(c, "overview.action.view_recommendations")).OnClick(func() {
						s.navigateTo("overview", "")
					})
				},
			})
			return
		}
		filtered := s.filterInstalledModels(reg.Models, s.modelLibrary.installedQuery)
		ui.Column(c.Key("library-installed-models-results-"+node.Record.NodeID)).FillWidth().MinHeight(220).Gap(t.Density.CardGap).Transition(sizeHeightTransition(c)).Children(func() {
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
				ui.Text(c, s.engineFit()).FontSize(t.Type.Caption).FontFeatures("tnum").TextColor(t.Color.FgTertiary)
			}
			ui.Box(c).Grow(1)
			s.renderEngineUpdateCheckButton(c)
			if !isRemote {
				btnLabel, btnIcon := tr(c, "models.action.register_local_engine"), remixicon.Link
				if *wizardOpen {
					btnLabel, btnIcon = tr(c, "models.action.collapse_local_engine"), remixicon.ChevronUp
				}
				outlineIconButton(c, btnIcon, btnLabel).OnClick(func() { *wizardOpen = !*wizardOpen })
			}
		})
		collapseReveal(c, "library-local-engine-wizard", !isRemote && *wizardOpen, 0, func() {
			applyMaterial(c, ui.Column(c).FillWidth().Gap(t.Density.CardGap).Padding(t.Card.PaddingY, t.Card.PaddingX), materialCard).Children(func() {
				studioTooltipGroup(c, ui.Row(c).FillWidth().Wrap().AlignItems(ui.Center).Gap(t.Density.Row), func() {
					ui.Row(c).Grow(1).MinWidth(0).Children(func() {
						heading(c, tr(c, "models.wizard.card_title"), 3)
					})
					if outlineIconButton(c, remixicon.ChevronUp, tr(c, "models.action.collapse")).Clicked() {
						*wizardOpen = false
					}
				})
				s.localEngineRegistrationView(c)
			})
		})
		if len(reg.Engines) == 0 {
			var action func()
			if !isRemote {
				action = func() {
					ui.Row(c).Wrap().AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
						button(c, tr(c, "overview.action.view_recommendations")).OnClick(func() {
							s.navigateTo("overview", "")
						})
						button(c, tr(c, "models.action.configure_local_engine")).OnClick(func() { *wizardOpen = true })
					})
				}
			}
			emptyGuideCard(c, emptyGuideOptions{
				Icon:    remixicon.Cpu,
				Title:   tr(c, "models.empty.no_engines"),
				Surface: emptySunken,
				Action:  action,
			})
		} else {
			applyMaterial(c, ui.Column(c).MinWidth(0).FillWidth().Padding(4, t.Card.PaddingX).Gap(0), materialCard).Children(func() {
				for i, engine := range orderedEngineRows(reg.Engines) {
					if i > 0 {
						cardDivider(c)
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
		ui.Column(c).Grow(1).MinWidth(0).Gap(t.Density.Tight).Children(func() {
			ui.Row(c).Wrap().AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
				ui.Text(c, eng.Name).Bold().FontSize(t.Type.Body).TextColor(t.Color.FgPrimary).SingleLine()
				computeBackendBadge(c, s.engineComputeBackend(eng))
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
			ui.Box(c.Key("remote-eng-update-slot-" + eng.Path)).
				MinWidth(t.Control.MD).MinHeight(t.Control.MD).
				AlignItems(ui.Center).Justify(ui.Center).
				Children(func() {
					s.renderEngineUpdateAction(c, eng)
				})
			s.engineHomepageButton(c, eng)
			if eng.Deletable {
				if dangerIconButton(c, remixicon.Trash, tr(c, "nodes.lib.delete_remote_asset")).
					Label(tr(c, "nodes.lib.delete_remote_asset") + " · " + eng.Name).
					Disabled(!node.Online || s.busy).Clicked() {
					s.openRemoteDeleteConfirm(pending, node.Record.NodeID, "engine", eng.Name, eng.Path, eng.DeletePath, nil)
				}
			}
		})
	})
}
