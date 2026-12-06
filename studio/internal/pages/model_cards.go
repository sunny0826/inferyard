package pages

import (
	"cmp"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/components"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/icons/remixicon"
	"inferyard/studio/internal/inferyard"
)

func modelCardGridColumns(c *ui.Context, count int) int {
	if count <= 0 || compactLayout(c) {
		return 1
	}
	w, _ := c.Size()
	switch {
	case w > 0 && w < 760:
		return 1
	case w >= 1380:
		return 3
	default:
		return 2
	}
}

func modelCardInnerRadius(t designTokens) float32 { return t.Radius.Inset }

func modelCardShell(c *ui.Context, key string, selected bool, body func()) {
	modelCardShellLabeled(c, key, "", selected, body)
}

func modelCardShellLabeled(c *ui.Context, key, ariaLabel string, selected bool, body func()) {
	t := tokens(c)
	rad := t.Radius.Surface
	cardBox := ui.Column(c.Key(key)).FillWidth().MinWidth(0).Gap(t.Density.CardGap).Padding(t.Card.PaddingY, t.Card.PaddingX).Radius(rad)
	if ariaLabel != "" {
		cardBox.Role(ui.RoleGroup).Label(ariaLabel)
	}
	bg, border, elev := t.Color.Surface, t.Color.BorderDefault, t.Elevation.XS
	if selected {
		if c.Theme().Dark {
			bg = t.Color.Elevated
		}
		border = t.Color.Accent
		applyAccentBorderOverlay(cardBox, t.Color.Accent, rad)
	} else if cardBox.Hovered() {
		if c.Theme().Dark {
			bg = t.Color.Elevated
		}
		border, elev = t.Color.BorderStrong, t.Elevation.MD
	}
	cardBox.Background(bg)
	if !selected {
		cardBox.Border(1, border)
	}
	applyShadow(cardBox, elev)
	cardBox.Children(body)
}

func modelCardLocalSourcePill(c *ui.Context, fullPath string) {
	t := tokens(c)
	label := tr(c, "models.card.local_file")
	if dir := localModelParentDirName(fullPath); dir != "" {
		label = trf(c, "models.card.local_badge_dir", "dir", dir)
	}
	ui.Row(c).MinHeight(t.Control.SM).AlignItems(ui.Center).Gap(t.Density.Tight + 2).Children(func() {
		components.Icon(c, remixicon.HardDrive).Size(13, 13).Shrink(0).TextColor(t.Color.FgTertiary)
		secondaryCaption(c, label).SingleLine()
	})
}

func (s *viewState) modelCardHomepageButtons(c *ui.Context, title string, links []modelHomepageLink) {
	if len(links) == 0 {
		return
	}
	t := tokens(c)
	studioTooltipGroup(c, ui.Row(c).Shrink(0).Height(t.Control.SM).AlignItems(ui.Center).Gap(t.Density.Tight), func() {
		for _, link := range links {
			s.modelCardHomepageIconButton(c, title, link.URL, link.SourceLabel)
		}
	})
}

func (s *viewState) modelCardHomepageIconButton(c *ui.Context, title, repoURL, sourceLabel string) {
	if repoURL == "" {
		return
	}
	t := tokens(c)
	label := trf(c, "models.card.homepage_label", "name", title)
	if sourceLabel != "" {
		label = trf(c, "models.card.homepage_source_label", "source", sourceLabel, "name", title)
	}
	btn := ui.Box(c.Key("homepage-"+sourceLabel+"-"+repoURL)).Size(t.Control.SM, t.Control.SM).Shrink(0).
		AlignItems(ui.Center).Justify(ui.Center).Radius(t.Radius.SM).Role(ui.RoleButton).Focusable().Label(label)
	applyHoverPressBg(btn, ui.Color{}, t.Color.SurfaceHover, t.Color.SurfacePressed, false).Children(func() {
		renderModelSourceLogo(c, repoURL, sourceLabel, 15, t.Color.FgSecondary)
	})
	studioTooltipVisual(c, btn, label+"\n"+repoURL)
	if btn.Clicked() {
		s.openDownloadURL(c, title, repoURL)
	}
}

func (s *viewState) modelDeleteActionButton(c *ui.Context, m core.ModelAsset, pending *pendingAssetDelete) {
	if m.Deletable {
		cardDangerIconButton(c, remixicon.Trash, trf(c, "models.action.delete_label", "name", m.Name)).
			Disabled(s.busy || pending.inspecting).OnClick(func() {
			s.openDeleteConfirm(pending, "model", m.Name, m.Path, m.Format, "", m.SizeBytes)
		})
	}
}

func modelCardSummarySlot(c *ui.Context, text string, warn bool) {
	t := tokens(c)
	ui.Row(c).FillWidth().Height(max(18, t.Type.Caption*1.55)).AlignItems(ui.Center).Children(func() {
		if text == "" {
			return
		}
		el := ui.Text(c, text).FontSize(t.Type.Caption).TextColor(pick(warn, stateColor(c, stateWarning), t.Color.FgSecondary)).Grow(1).MinWidth(0).SingleLine()
		studioTooltipIfTruncated(c, el, text, text, t.Type.Caption, false)
	})
}

func renderModelCardSpecRow(c *ui.Context, formatBadge string, specs []string) {
	hWrapCenter(c, 5, func() {
		if formatBadge != "" {
			inlineBadge(c, formatBadge, stateNeutral, badgeOptions{Style: badgeOutline, Size: sizeSM})
		}
		for i, spec := range specs {
			if i > 0 {
				tertiaryCaption(c, "·").SingleLine()
			}
			captionNum(c, spec).SingleLine()
		}
	}).FillWidth()
}

type installedModelCardOpts struct {
	key, title, iconHint, summaryText, sizeVal string
	selected, summaryWarn, useCatalogMeta      bool
	showFormat                                 bool
	model                                      core.ModelAsset
	catalogMatch                               *core.CatalogEntry
	homepages                                  []modelHomepageLink
	headerBadge, middleBody, footerActions     func()
}

func (s *viewState) renderInstalledModelCard(c *ui.Context, opts installedModelCardOpts) {
	t, m := tokens(c), opts.model
	var params, quant string
	if opts.catalogMatch != nil {
		params, quant = opts.catalogMatch.Parameters, opts.catalogMatch.Quantization
	}
	params, quant = cmp.Or(params, inferModelParamBadge(opts.title)), cmp.Or(quant, inferModelQuantBadge(opts.title))
	archVal := formatModelBrandArch(m.Architecture)
	if archVal == "" && opts.useCatalogMeta && opts.catalogMatch != nil {
		archVal = formatModelBrandArch(opts.catalogMatch.Architecture)
	}
	ctxVal := ""
	if m.ContextLength != nil && *m.ContextLength > 0 {
		ctxVal = starterContextShort(*m.ContextLength)
	} else if opts.useCatalogMeta && opts.catalogMatch != nil && opts.catalogMatch.RecommendedContext > 0 {
		ctxVal = starterContextShort(opts.catalogMatch.RecommendedContext)
	}

	modelCardShellLabeled(c, opts.key, opts.title, opts.selected, func() {
		ui.Row(c).FillWidth().AlignItems(ui.Start).Gap(t.Density.Row).Children(func() {
			modelIconBox(c, opts.iconHint, 36, modelCardInnerRadius(t))
			metaCol := ui.Column(c).Grow(1).MinWidth(0).Gap(3)
			if opts.middleBody != nil {
				metaCol.Transition(sizeHeightTransition(c))
			}
			metaCol.Children(func() {
				hCenter(c, 6, func() {
					titleEl := ui.Text(c, opts.title).Bold().FontSize(t.Type.Body).TextColor(t.Color.FgPrimary).Grow(1).MinWidth(0).SingleLine().TruncateMiddle()
					studioTooltipIfTruncated(c, titleEl, opts.title, opts.title, t.Type.Body, true)
					if opts.headerBadge != nil {
						opts.headerBadge()
					}
				}).FillWidth()
				renderModelCardSpecRow(c, pick(opts.showFormat, core.ModelFormatLabel(m.Format), ""), nonEmptyStrings(params, quant, archVal, ctxVal))
			})
			if opts.sizeVal != "" {
				ui.Text(c, opts.sizeVal).FontWeight(600).FontSize(t.Type.Caption).FontFeatures("tnum").
					TextColor(t.Color.FgPrimary).Shrink(0).Padding(2, 0, 0, 0).SingleLine()
			}
		})
		modelCardSummarySlot(c, opts.summaryText, opts.summaryWarn)
		if opts.middleBody != nil {
			opts.middleBody()
		}
		ui.Spacer(c)
		vStack(c, t.Density.Row, func() {
			cardDivider(c)
			hCenter(c, t.Density.Row, func() {
				if len(opts.homepages) > 0 {
					s.modelCardHomepageButtons(c, opts.title, opts.homepages)
				} else {
					modelCardLocalSourcePill(c, m.Path)
				}
				ui.Box(c).Grow(1)
				studioTooltipGroup(c, ui.Row(c).Shrink(0).AlignItems(ui.Center).Gap(4), opts.footerActions)
			}).FillWidth()
		})
	})
}

func (s *viewState) installedModelCard(c *ui.Context, m core.ModelAsset, pending *pendingAssetDelete) {
	t := tokens(c)
	titleText := cmp.Or(strings.TrimSpace(m.Name), modelLabel(m))
	homepages, catalogMatch := s.installedModelHomepages(m, s.effectiveDownloadSource())
	summaryText, summaryWarn := localModelSummaryText(c, m), false
	if !m.Available {
		if reason := cmp.Or(strings.TrimSpace(deviceLabel(m.Reason)), strings.TrimSpace(m.Reason)); reason != "" {
			summaryText, summaryWarn = trf(c, "common.unavailable_reason", "reason", reason), true
		}
	} else if catalogMatch != nil && catalogMatch.Summary != "" {
		summaryText = catalogMatch.Summary
	}
	sizeVal := ""
	if m.SizeBytes != nil && *m.SizeBytes > 0 {
		sizeVal = compactAssetBytes(*m.SizeBytes)
	}
	s.renderInstalledModelCard(c, installedModelCardOpts{
		key: "installed-model-card-" + m.Name, title: titleText, iconHint: titleText + " " + s.modelIconHint(m.Name),
		selected: (s.standalone.drawerOpen && s.standalone.modelName == m.Name) || (s.serviceParams.open && s.serviceParams.model == m.Name),
		model:    m, catalogMatch: catalogMatch, homepages: homepages, summaryText: summaryText, summaryWarn: summaryWarn,
		sizeVal: sizeVal, useCatalogMeta: true, showFormat: m.Format != "",
		headerBadge: func() { s.renderModelStandaloneBadge(c, m) },
		middleBody: func() {
			_, hasEvidence := s.modelEvidenceFor(m.Name)
			collapseReveal(c, "installed-model-evidence-"+m.Name, hasEvidence, 0, func() {
				hCenter(c, t.Density.Row, func() { s.renderModelEvidenceInline(c, m) }).FillWidth()
			})
			standaloneSub := s.prepareModelStandaloneSubrow(m)
			collapseReveal(c, "installed-model-standalone-subrow-"+m.Name, standaloneSub.visible(), 0, func() {
				s.renderModelStandaloneSubrow(c, m, standaloneSub)
			})
		},
		footerActions: func() {
			s.modelCardDirHoverButton(c, "local-"+m.Name, m.Name, m.Path, true)
			s.modelDeleteActionButton(c, m, pending)
			modelTaskAction(c, s, m)
			s.renderModelStandalonePrimaryAction(c, m)
		},
	})
}

func nonEmptyStrings(items ...string) []string {
	var out []string
	for _, item := range items {
		if trimmed := strings.TrimSpace(item); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

func (s *viewState) remoteInstalledModelCard(c *ui.Context, node core.NodeSnapshot, _ inferyard.AssetScan, m core.ModelAsset, pending *pendingAssetDelete) {
	name := cmp.Or(m.Name, remotePathBase(m.Path))
	homepages, catalogMatch := s.remoteInstalledModelHomepages(node, m, s.nodes.remoteModelSource)
	summaryText := localModelSummaryText(c, m)
	if catalogMatch != nil && catalogMatch.Summary != "" {
		summaryText = catalogMatch.Summary
	}
	sizeVal := ""
	if m.SizeBytes != nil && *m.SizeBytes > 0 {
		sizeVal = formatDownloadBytes(*m.SizeBytes)
	}
	s.renderInstalledModelCard(c, installedModelCardOpts{
		key: "remote-inst-model-" + m.Path, title: name, iconHint: name,
		selected: s.serviceParams.open && s.serviceParams.model == name,
		model:    m, catalogMatch: catalogMatch, homepages: homepages, summaryText: summaryText, sizeVal: sizeVal, showFormat: true,
		headerBadge: func() {
			if !m.Available {
				inlineBadge(c, tr(c, "common.unavailable"), stateWarning, badgeOptions{Style: badgeDot, Size: sizeSM})
			}
		},
		footerActions: func() {
			s.modelCardDirHoverButton(c, "remote-"+node.Record.NodeID+"-"+m.Path, name, m.Path, false)
			if m.Deletable {
				cardDangerIconButton(c, remixicon.Trash, tr(c, "nodes.lib.delete_remote_asset")).
					Label(tr(c, "nodes.lib.delete_remote_asset") + " · " + name).
					Disabled(!node.Online || s.busy).OnClick(func() {
					s.openRemoteDeleteConfirm(pending, node.Record.NodeID, "model", name, m.Path, m.DeletePath, m.SizeBytes)
				})
			}
			cardPrimaryIconButton(c, remixicon.Play, tr(c, "nodes.lib.serve_on_node")).
				Label(tr(c, "nodes.lib.serve_on_node") + " · " + name).
				Disabled(!node.Online || s.busy || !m.Available).OnClick(func() {
				s.openServiceParamsDrawerForModel(m)
				s.navigateTo("services", "")
			})
		},
	})
}

func (s *viewState) catalogModelCard(c *ui.Context, st *downloadsUIState, entry core.CatalogEntry) {
	activeURL, activeSourceLabel := modelCatalogSource(entry, st.modelSource)
	downloading := s.isModelEntryDownloading(entry)
	s.renderCatalogModelCard(c, catalogModelCardOpts{
		key: "downloads-model-" + entry.ID, entry: entry, selected: st.modelDrawerOpen && st.modelDrawerID == entry.ID,
		downloaded: s.isModelEntryDownloaded(entry), downloading: downloading,
		sourceLabel: activeSourceLabel, homepages: modelCatalogHomepages(entry, st.modelSource),
		onDetails: func() { st.openModelDrawer(entry.ID) },
		renderDownloadAction: func() {
			lbl := trf(c, "downloads.models.download_label", "id", entry.ID)
			if downloading {
				cardGhostIconButton(c, remixicon.Download, tr(c, "downloads.action.downloading")).Label(lbl).Disabled(true)
				return
			}
			cardPrimaryIconButton(c, remixicon.Download, tr(c, "downloads.action.download")).Label(lbl).Disabled(s.busy).OnClick(func() {
				if entry.Format == "strata_pack" {
					s.acquirePolystrataModelEntry(entry, st.modelSource)
					return
				}
				s.acquireModelSource(activeURL, "")
			})
		},
	})
}

func (s *viewState) remoteCatalogModelCard(c *ui.Context, node core.NodeSnapshot, assets inferyard.AssetScan, hw deviceObject, entry core.CatalogEntry) {
	activeURL, activeSourceLabel := modelCatalogSource(entry, s.nodes.remoteModelSource)
	title := modelCatalogTitle(entry)
	installed, downloading := remoteCatalogModelInstalled(assets, entry), remoteDownloadInFlight(node, title, activeURL)
	fitText, fitKind := remoteModelFitBadge(c, hw, entry.Bytes)
	s.renderCatalogModelCard(c, catalogModelCardOpts{
		key: "remote-cat-model-" + entry.ID, entry: entry, selected: s.nodes.remoteModelDetails == entry.ID,
		downloaded: installed, downloading: downloading, fitText: fitText, fitKind: fitKind,
		sourceLabel: activeSourceLabel, homepages: modelCatalogHomepages(entry, s.nodes.remoteModelSource),
		onDetails: func() { s.nodes.remoteModelDetails = entry.ID },
		renderDownloadAction: func() {
			dlLabel := tr(c, "nodes.lib.download_to_node")
			cardPrimaryIconButton(c, remixicon.Download, dlLabel).Label(dlLabel + " · " + title).
				Disabled(!node.Online || s.busy || installed || downloading).
				OnClick(func() { s.requestNodeDownload(node, remoteCatalogModelRequest(entry, s.nodes.remoteModelSource), nil) })
		},
	})
}

func splitCatalogModelsByPlatform(platform string, excludeStrata bool) (supported, otherPlatform []core.CatalogEntry) {
	for _, entry := range core.Catalog() {
		if entry.Kind != core.CatalogModel || !entry.Downloadable() || (excludeStrata && entry.Format == "strata_pack") {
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

func splitDownloadableCatalogModels(platform string) (supported, otherPlatform []core.CatalogEntry) {
	return splitCatalogModelsByPlatform(platform, false)
}

func (s *viewState) otherPlatformModelCard(c *ui.Context, st *downloadsUIState, entry core.CatalogEntry) {
	_, activeSourceLabel := modelCatalogSource(entry, st.modelSource)
	s.renderCatalogModelCard(c, catalogModelCardOpts{
		key: "downloads-other-model-" + entry.ID, entry: entry, selected: st.modelDrawerOpen && st.modelDrawerID == entry.ID,
		otherHost: true, sourceLabel: activeSourceLabel, homepages: modelCatalogHomepages(entry, st.modelSource),
		onDetails: func() { st.openModelDrawer(entry.ID) },
	})
}

func (s *viewState) remoteOtherPlatformModelCard(c *ui.Context, entry core.CatalogEntry) {
	_, activeSourceLabel := modelCatalogSource(entry, s.nodes.remoteModelSource)
	s.renderCatalogModelCard(c, catalogModelCardOpts{
		key: "remote-other-model-" + entry.ID, entry: entry, selected: s.nodes.remoteModelDetails == entry.ID,
		otherHost: true, sourceLabel: activeSourceLabel, homepages: modelCatalogHomepages(entry, s.nodes.remoteModelSource),
		onDetails: func() { s.nodes.remoteModelDetails = entry.ID },
	})
}

type catalogModelCardOpts struct {
	key, fitText, sourceLabel       string
	entry                           core.CatalogEntry
	selected, downloaded            bool
	downloading, otherHost          bool
	fitKind                         stateKind
	homepages                       []modelHomepageLink
	onDetails, renderDownloadAction func()
}

func (s *viewState) renderCatalogModelCard(c *ui.Context, opts catalogModelCardOpts) {
	t, entry := tokens(c), opts.entry
	title := modelCatalogTitle(entry)
	sizeText := pick(entry.Bytes > 0, catalogHumanSize(entry.Bytes), tr(c, "downloads.models.dir_weights"))
	repoSlug := ""
	if len(opts.homepages) > 0 {
		repoSlug = modelCatalogRepoSlug(opts.homepages[0].URL)
	}
	modelCardShell(c, opts.key, opts.selected, func() {
		ui.Row(c).FillWidth().AlignItems(ui.Start).Gap(t.Density.Row).Children(func() {
			modelIconBox(c, title+" "+entry.ID+" "+entry.URL, 36, modelCardInnerRadius(t))
			ui.Column(c).Grow(1).MinWidth(0).Gap(3).Transition(sizeHeightTransition(c)).Children(func() {
				hCenter(c, 6, func() {
					titleEl := ui.Text(c, title).Bold().FontSize(t.Type.Body).TextColor(t.Color.FgPrimary).Grow(1).MinWidth(0).SingleLine().TruncateMiddle()
					studioTooltipIfTruncated(c, titleEl, title, title, t.Type.Body, true)
					if opts.fitText != "" {
						inlineBadge(c, opts.fitText, opts.fitKind, badgeOptions{Style: badgeSoft, Size: sizeSM})
					}
					if opts.downloaded {
						inlineBadge(c, tr(c, "downloads.metric.downloaded"), stateSuccess, badgeOptions{Style: badgeSoft, Size: sizeSM})
					} else if opts.downloading {
						inlineBadge(c, tr(c, "common.state.downloading"), stateActive, badgeOptions{Style: badgeSoft, Size: sizeSM})
					}
				}).FillWidth()
				specParts := nonEmptyStrings(entry.Parameters, entry.Quantization)
				if entry.RecommendedContext > 0 {
					specParts = append(specParts, starterContextShort(entry.RecommendedContext))
				}
				if entry.MinRAMBytes > 0 {
					specParts = append(specParts, tr(c, "models.card.metric.ram")+" "+formatDownloadBytes(entry.MinRAMBytes))
				}
				renderModelCardSpecRow(c, core.ModelFormatLabel(modelCatalogFormat(entry)), specParts)
			})
			ui.Text(c, sizeText).FontWeight(600).FontSize(t.Type.Caption).FontFeatures("tnum").
				TextColor(t.Color.FgPrimary).Shrink(0).Padding(2, 0, 0, 0).SingleLine()
		})
		modelCardSummarySlot(c, entry.Summary, false)
		ui.Spacer(c)
		vStack(c, t.Density.Row, func() {
			cardDivider(c)
			hCenter(c, t.Density.Row, func() {
				s.modelCardHomepageButtons(c, title, opts.homepages)
				if opts.otherHost {
					platText := core.PlatformLabel(entry.Platform)
					platEl := tertiaryCaption(c, platText).MinWidth(0).SingleLine()
					studioTooltipIfTruncated(c, platEl, platText, platText, t.Type.Caption, false)
				} else {
					hCenter(c, 5, func() {
						renderBrandEngineIcon(c, entry.Family, 12, t.Color.FgSecondary)
						engText := modelCatalogEngineLabel(entry)
						engEl := secondaryCaption(c, engText).MinWidth(0).SingleLine()
						studioTooltipIfTruncated(c, engEl, engText, engText, t.Type.Caption, false)
					}).MinWidth(0)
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
						Label(trf(c, "downloads.models.details_label", "id", entry.ID)).OnClick(opts.onDetails)
					if opts.renderDownloadAction != nil {
						opts.renderDownloadAction()
					}
				})
			}).FillWidth()
		})
	})
}
