package pages

import (
	"github.com/egoist/mygo/ui"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/icons/remixicon"
	"inferyard/studio/internal/inferyard"
)

func (s *viewState) catalogModelCard(c *ui.Context, st *downloadsUIState, entry core.CatalogEntry) {
	activeURL, activeSourceLabel := modelCatalogSource(entry, st.modelSource)
	homepages := modelCatalogHomepages(entry, st.modelSource)
	downloaded := s.isModelEntryDownloaded(entry)
	downloading := s.isModelEntryDownloading(entry)
	selected := st.modelDrawerOpen && st.modelDrawerID == entry.ID

	s.renderCatalogModelCard(c, catalogModelCardOpts{
		key:         "downloads-model-" + entry.ID,
		entry:       entry,
		selected:    selected,
		downloaded:  downloaded,
		downloading: downloading,
		sourceLabel: activeSourceLabel,
		homepages:   homepages,
		onDetails:   func() { st.openModelDrawer(entry.ID) },
		renderDownloadAction: func() {
			if downloading {
				cardGhostIconButton(c, remixicon.Download, tr(c, "downloads.action.downloading")).
					Label(trf(c, "downloads.models.download_label", "id", entry.ID)).Disabled(true)
			} else {
				cardPrimaryIconButton(c, remixicon.Download, tr(c, "downloads.action.download")).
					Label(trf(c, "downloads.models.download_label", "id", entry.ID)).Disabled(s.busy).OnClick(func() {
					if entry.Format == "strata_pack" {
						s.acquirePolystrataModelEntry(entry, st.modelSource)
						return
					}
					s.acquireModelSource(activeURL, "")
				})
			}
		},
	})
}

func (s *viewState) remoteCatalogModelCard(c *ui.Context, node core.NodeSnapshot, assets inferyard.AssetScan, hw deviceObject, entry core.CatalogEntry) {
	activeURL, activeSourceLabel := modelCatalogSource(entry, s.nodes.remoteModelSource)
	homepages := modelCatalogHomepages(entry, s.nodes.remoteModelSource)
	title := modelCatalogTitle(entry)
	installed := remoteCatalogModelInstalled(assets, entry)
	downloading := remoteDownloadInFlight(node, title, activeURL)
	fitText, fitKind := remoteModelFitBadge(c, hw, entry.Bytes)

	s.renderCatalogModelCard(c, catalogModelCardOpts{
		key:         "remote-cat-model-" + entry.ID,
		entry:       entry,
		selected:    s.nodes.remoteModelDetails == entry.ID,
		downloaded:  installed,
		downloading: downloading,
		fitText:     fitText,
		fitKind:     fitKind,
		sourceLabel: activeSourceLabel,
		homepages:   homepages,
		onDetails:   func() { s.nodes.remoteModelDetails = entry.ID },
		renderDownloadAction: func() {
			dlLabel := tr(c, "nodes.lib.download_to_node")
			cardPrimaryIconButton(c, remixicon.Download, dlLabel).
				Label(dlLabel + " · " + title).
				Disabled(!node.Online || s.busy || installed || downloading).
				OnClick(func() {
					s.requestNodeDownload(node, remoteCatalogModelRequest(entry, s.nodes.remoteModelSource), nil)
				})
		},
	})
}

func splitDownloadableCatalogModels(platform string) (supported, otherPlatform []core.CatalogEntry) {
	for _, entry := range core.Catalog() {
		if entry.Kind != core.CatalogModel || !entry.Downloadable() {
			continue
		}
		if entry.Platform == "any" || entry.Platform == platform {
			supported = append(supported, entry)
		} else {
			otherPlatform = append(otherPlatform, entry)
		}
	}
	return supported, otherPlatform
}

func splitRemoteDownloadableCatalogModels(platform string) (supported, otherPlatform []core.CatalogEntry) {
	for _, entry := range core.Catalog() {
		if entry.Kind != core.CatalogModel || !entry.Downloadable() || entry.Format == "strata_pack" {
			continue
		}
		if entry.Platform == "any" || entry.Platform == platform {
			supported = append(supported, entry)
		} else {
			otherPlatform = append(otherPlatform, entry)
		}
	}
	return supported, otherPlatform
}

func (s *viewState) otherPlatformModelCard(c *ui.Context, st *downloadsUIState, entry core.CatalogEntry) {
	_, activeSourceLabel := modelCatalogSource(entry, st.modelSource)
	homepages := modelCatalogHomepages(entry, st.modelSource)
	s.renderCatalogModelCard(c, catalogModelCardOpts{
		key:         "downloads-other-model-" + entry.ID,
		entry:       entry,
		selected:    st.modelDrawerOpen && st.modelDrawerID == entry.ID,
		otherHost:   true,
		sourceLabel: activeSourceLabel,
		homepages:   homepages,
		onDetails:   func() { st.openModelDrawer(entry.ID) },
	})
}

func (s *viewState) remoteOtherPlatformModelCard(c *ui.Context, entry core.CatalogEntry) {
	_, activeSourceLabel := modelCatalogSource(entry, s.nodes.remoteModelSource)
	homepages := modelCatalogHomepages(entry, s.nodes.remoteModelSource)
	s.renderCatalogModelCard(c, catalogModelCardOpts{
		key:         "remote-other-model-" + entry.ID,
		entry:       entry,
		selected:    s.nodes.remoteModelDetails == entry.ID,
		otherHost:   true,
		sourceLabel: activeSourceLabel,
		homepages:   homepages,
		onDetails:   func() { s.nodes.remoteModelDetails = entry.ID },
	})
}

type catalogModelCardOpts struct {
	key                  string
	entry                core.CatalogEntry
	selected             bool
	downloaded           bool
	downloading          bool
	otherHost            bool
	fitText              string
	fitKind              stateKind
	sourceLabel          string
	homepages            []modelHomepageLink
	onDetails            func()
	renderDownloadAction func()
}

func (s *viewState) renderCatalogModelCard(c *ui.Context, opts catalogModelCardOpts) {
	t := tokens(c)
	entry := opts.entry
	title := modelCatalogTitle(entry)
	sizeText := tr(c, "downloads.models.dir_weights")
	if entry.Bytes > 0 {
		sizeText = catalogHumanSize(entry.Bytes)
	}
	ramText := "—"
	if entry.MinRAMBytes > 0 {
		ramText = formatDownloadBytes(entry.MinRAMBytes)
	}
	ctxText := "—"
	if entry.RecommendedContext > 0 {
		ctxText = starterContextShort(entry.RecommendedContext)
	}
	repoSlug := ""
	if len(opts.homepages) > 0 {
		repoSlug = modelCatalogRepoSlug(opts.homepages[0].URL)
	}

	modelCardShell(c, opts.key, opts.selected, func() {
		ui.Row(c).FillWidth().AlignItems(ui.Start).Gap(t.Density.Row).Children(func() {
			modelIconBox(c, title+" "+entry.ID+" "+entry.URL, 36, modelCardInnerRadius(t))
			ui.Column(c).Grow(1).MinWidth(0).Gap(3).Transition(sizeHeightTransition(c)).Children(func() {
				ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(6).Children(func() {
					titleEl := ui.Text(c, title).Bold().FontSize(t.Type.Body).TextColor(t.Color.FgPrimary).Grow(1).MinWidth(0).SingleLine().TruncateMiddle()
					studioTooltipIfTruncated(c, titleEl, title, title, t.Type.Body, true)
					if opts.fitText != "" {
						inlineBadge(c, opts.fitText, opts.fitKind, badgeOptions{Style: badgeSoft, Size: sizeSM})
					}
					if opts.downloaded {
						inlineBadge(c, tr(c, "downloads.metric.downloaded"), stateSuccess, badgeOptions{Style: badgeSoft, Size: sizeSM})
					} else if opts.downloading {
						inlineBadge(c, tr(c, "downloads.stage.downloading"), stateActive, badgeOptions{Style: badgeSoft, Size: sizeSM})
					}
				})
				specParts := nonEmptyStrings(entry.Parameters, entry.Quantization)
				if ctxText != "—" {
					specParts = append(specParts, ctxText)
				}
				if ramText != "—" {
					specParts = append(specParts, tr(c, "models.card.metric.ram")+" "+ramText)
				}
				ui.Row(c).FillWidth().Wrap().AlignItems(ui.Center).Gap(5).Children(func() {
					inlineBadge(c, core.ModelFormatLabel(modelCatalogFormat(entry)), stateNeutral, badgeOptions{Style: badgeOutline, Size: sizeSM})
					for i, spec := range specParts {
						if i > 0 {
							ui.Text(c, "·").FontSize(t.Type.Caption).TextColor(t.Color.FgTertiary).SingleLine()
						}
						ui.Text(c, spec).FontSize(t.Type.Caption).FontFeatures("tnum").TextColor(t.Color.FgSecondary).SingleLine()
					}
				})
			})
			ui.Text(c, sizeText).FontWeight(600).FontSize(t.Type.Caption).FontFeatures("tnum").
				TextColor(t.Color.FgPrimary).Shrink(0).Padding(2, 0, 0, 0).SingleLine()
		})

		modelCardSummarySlot(c, entry.Summary, false)

		ui.Spacer(c)

		ui.Column(c).FillWidth().Gap(t.Density.Row).Children(func() {
			cardDivider(c)
			ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
				s.modelCardHomepageButtons(c, title, opts.homepages)
				if opts.otherHost {
					platText := core.PlatformLabel(entry.Platform)
					platEl := ui.Text(c, platText).FontSize(t.Type.Caption).TextColor(t.Color.FgTertiary).MinWidth(0).SingleLine()
					studioTooltipIfTruncated(c, platEl, platText, platText, t.Type.Caption, false)
				} else {
					ui.Row(c).AlignItems(ui.Center).Gap(5).MinWidth(0).Children(func() {
						renderBrandEngineIcon(c, entry.Family, 12, t.Color.FgSecondary)
						engText := modelCatalogEngineLabel(entry)
						engEl := ui.Text(c, engText).FontSize(t.Type.Caption).TextColor(t.Color.FgSecondary).MinWidth(0).SingleLine()
						studioTooltipIfTruncated(c, engEl, engText, engText, t.Type.Caption, false)
					})
				}
				if repoSlug != "" && !compactLayout(c) {
					displayedSlug := "· " + repoSlug
					slugEl := ui.Text(c, displayedSlug).FontSize(t.Type.ShellDetail).TextColor(t.Color.FgTertiary).Grow(1).MinWidth(0).SingleLine().TruncateMiddle()
					studioTooltipIfTruncated(c, slugEl, displayedSlug, repoSlug, t.Type.ShellDetail, false)
				} else {
					ui.Box(c).Grow(1)
				}
				studioTooltipGroup(c, ui.Row(c).Shrink(0).AlignItems(ui.Center).Gap(4), func() {
					cardGhostIconButton(c, remixicon.Info, tr(c, "downloads.models.details_urls")).
						Label(trf(c, "downloads.models.details_label", "id", entry.ID)).
						OnClick(opts.onDetails)
					if opts.renderDownloadAction != nil {
						opts.renderDownloadAction()
					}
				})
			})
		})
	})
}
