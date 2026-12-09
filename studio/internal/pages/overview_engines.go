package pages

import (
	"github.com/egoist/mygo/ui"
	"inferyard/studio/internal/core"
	remixicon "inferyard/studio/internal/icons/kubai"
)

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
	ui.Row(c.Key("remote-inst-eng-"+eng.Path)).FillWidth().MinWidth(0).AlignItems(ui.Center).Gap(t.Density.Stack).
		Padding(t.Density.Stack, t.Density.Tight).Children(func() {
		engineIconBox(c, engineFamilyTitle(eng.Family, eng.Name)+" "+eng.Family, 36, t.Radius.Control)
		vGrow(c, t.Density.Tight, func() {
			hWrapCenter(c, t.Density.Row, func() {
				truncTextMiddle(c, eng.Name, t.Type.Body, 700, t.Color.FgPrimary, false).Shrink(1)
				computeBackendBadge(c, s.engineComputeBackend(eng))
				smBadge(c, tr(c, pick(eng.Managed, "models.engine.badge.managed", "common.badge.linked")), pick(eng.Managed, stateSuccess, stateNeutral), badgeOutline)
				if eng.Version != "" {
					smBadge(c, eng.Version, stateNeutral, badgeSoft)
				}
				s.renderEngineUpdateBadge(c, eng)
			}).MinWidth(0)
			truncText(c, eng.Path, t.Type.Caption, 400, t.Color.FgSecondary, true).TruncateMiddle()
		})
		studioTooltipGroup(c, ui.Row(c).Shrink(0).AlignItems(ui.Center).Gap(t.Density.Row), func() {
			slotSz := squareIconButtonSize(c)
			ui.Box(c.Key("remote-eng-update-slot-" + eng.Path)).MinWidth(slotSz).MinHeight(slotSz).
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
