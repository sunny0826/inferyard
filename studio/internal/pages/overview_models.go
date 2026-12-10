package pages

import (
	"github.com/egoist/mygo/ui"
	"inferyard/studio/internal/core"
	remixicon "inferyard/studio/internal/icons/kubai"
)

func (s *viewState) renderInstalledModelsHeader(c *ui.Context, isRemote bool, node core.NodeSnapshot, reg core.Registry) {
	t := tokens(c)
	studioTooltipGroup(c, ui.Row(c).FillWidth().Wrap().AlignItems(ui.Center).Gap(t.Density.Row), func() {
		ui.Box(c.Key("installed-models-heading")).Shrink(0).MinWidth(0).
			Transition(siblingPositionTransition(c)).Children(func() {
			heading(c, tr(c, "models.section.installed_models"), 2)
		})
		ui.Box(c).Grow(1)
		if len(reg.Models) > 0 {
			ui.Box(c.Key("installed-models-search-wrap")).Shrink(0).MaxWidthPercent(100).
				Transition(collapseTransition(c)).Children(func() {
				modelCardSearchControl(c, "installed-models-search", &s.modelLibrary.installedQuery, tr(c, "models.search.installed_placeholder"))
			})
		}
		ui.Box(c.Key("installed-models-add-dir")).Shrink(0).Transition(siblingPositionTransition(c)).Children(func() {
			if isRemote {
				outlineIconButton(c, remixicon.FolderPlus, tr(c, "nodes.lib.add_model_dir")).Disabled(!node.Online || s.busy).
					OnClick(func() { s.openAddRemoteModelDir(node.Record.NodeID) })
			} else {
				outlineIconButton(c, remixicon.FolderPlus, tr(c, "models.action.add_model_dir")).Disabled(s.busy || !s.canBrowse()).
					OnClick(func() { s.pickExtraModelsRoot(emptyText(s.settings.Effective.ModelsRoot)) })
			}
		})
	})
}

func (s *viewState) renderInstalledModelsResults(c *ui.Context, isRemote bool, node core.NodeSnapshot, reg core.Registry, pending *pendingAssetDelete) {
	t := tokens(c)
	ui.Column(c.Key("library-installed-models-results-" + node.Record.NodeID)).FillWidth().MinHeight(220).Gap(t.Density.CardGap).Transition(sizeHeightTransition(c)).Children(func() {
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
		if len(filtered) == 0 {
			modelCardSearchNoMatch(c, func() { s.modelLibrary.installedQuery = "" })
			return
		}
		cols := modelCardGridColumns(c, len(filtered))
		pageItems, _, totalPages := paginateModelSlice(filtered, &s.modelLibrary.installedPage, modelCardPageSize(cols))
		grid := ui.Grid(c.Key("library-installed-models-grid")).FillWidth().Columns(cols).Gap(t.Density.CardGap)
		gridW := containerWidth(c, grid, 0)
		perCardW := max(float32(220), (gridW-t.Density.CardGap*float32(max(0, cols-1)))/float32(max(1, cols)))
		grid.Children(func() {
			withContainerWidthHint(c, perCardW, func() {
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
		})
		modelCardPaginationBar(c, "installed-models-pager", &s.modelLibrary.installedPage, totalPages, len(filtered))
	})
}

func (s *viewState) libraryModelsTab(c *ui.Context, isRemote bool, node core.NodeSnapshot, reg core.Registry, pending *pendingAssetDelete) {
	t := tokens(c)
	ui.Column(c.Key("library-installed-models")).MinWidth(0).FillWidth().Gap(t.Density.CardGap).Children(func() {
		s.renderInstalledModelsHeader(c, isRemote, node, reg)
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
		s.renderInstalledModelsResults(c, isRemote, node, reg, pending)
	})

	if isRemote {
		s.renderRemoteModelsCatalog(c, node, nodeAssetScan(node))
	} else {
		s.downloadsModelsTab(c)
	}
}
