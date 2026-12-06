package pages

import (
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
	if w > 0 && w < 760 {
		return 1
	}
	if w >= 1380 {
		return 3
	}
	return 2
}

func modelCardInnerRadius(t designTokens) float32 {
	return t.Radius.Inset
}

func modelCardShell(c *ui.Context, key string, selected bool, body func()) {
	modelCardShellLabeled(c, key, "", selected, body)
}

func modelCardShellLabeled(c *ui.Context, key, ariaLabel string, selected bool, body func()) {
	t := tokens(c)
	rad := t.Radius.Surface
	cardBox := ui.Column(c.Key(key)).FillWidth().MinWidth(0).Gap(t.Density.CardGap).
		Padding(t.Card.PaddingY, t.Card.PaddingX).Radius(rad)
	if ariaLabel != "" {
		cardBox.Role(ui.RoleGroup).Label(ariaLabel)
	}
	bg := t.Color.Surface
	border := t.Color.BorderDefault
	elev := t.Elevation.XS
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
		border = t.Color.BorderStrong
		elev = t.Elevation.MD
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
		ui.Text(c, label).FontSize(t.Type.Caption).TextColor(t.Color.FgSecondary).SingleLine()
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
	tip := label + "\n" + repoURL
	btn := ui.Box(c.Key("homepage-"+sourceLabel+"-"+repoURL)).Size(t.Control.SM, t.Control.SM).Shrink(0).
		AlignItems(ui.Center).Justify(ui.Center).
		Radius(t.Radius.SM).
		Role(ui.RoleButton).Focusable().
		Label(label)
	applyHoverPressBg(btn, ui.Color{}, t.Color.SurfaceHover, t.Color.SurfacePressed, false)
	btn.Children(func() {
		renderModelSourceLogo(c, repoURL, sourceLabel, 15, t.Color.FgSecondary)
	})
	studioTooltipVisual(c, btn, tip)
	if btn.Clicked() {
		s.openDownloadURL(c, title, repoURL)
	}
}

func (s *viewState) modelDeleteActionButton(c *ui.Context, m core.ModelAsset, pending *pendingAssetDelete) {
	if !m.Deletable {
		return
	}
	if cardDangerIconButton(c, remixicon.Trash, trf(c, "models.action.delete_label", "name", m.Name)).
		Disabled(s.busy || pending.inspecting).Clicked() {
		s.openDeleteConfirm(pending, "model", m.Name, m.Path, m.Format, "", m.SizeBytes)
	}
}

func modelCardSummarySlot(c *ui.Context, text string, warn bool) {
	t := tokens(c)
	slotH := max(18, t.Type.Caption*1.55)
	fg := t.Color.FgSecondary
	if warn {
		fg = stateColor(c, stateWarning)
	}
	ui.Row(c).FillWidth().Height(slotH).AlignItems(ui.Center).Children(func() {
		if text == "" {
			return
		}
		el := ui.Text(c, text).FontSize(t.Type.Caption).TextColor(fg).Grow(1).MinWidth(0).SingleLine()
		studioTooltipIfTruncated(c, el, text, text, t.Type.Caption, false)
	})
}

type installedModelCardOpts struct {
	key            string
	title          string
	iconHint       string
	selected       bool
	model          core.ModelAsset
	catalogMatch   *core.CatalogEntry
	homepages      []modelHomepageLink
	summaryText    string
	summaryWarn    bool
	sizeVal        string
	useCatalogMeta bool
	showFormat     bool
	headerBadge    func()
	middleBody     func()
	footerActions  func()
}

func (s *viewState) renderInstalledModelCard(c *ui.Context, opts installedModelCardOpts) {
	t := tokens(c)
	m := opts.model
	var params, quant string
	if opts.catalogMatch != nil {
		params, quant = opts.catalogMatch.Parameters, opts.catalogMatch.Quantization
	}
	if params == "" {
		params = inferModelParamBadge(opts.title)
	}
	if quant == "" {
		quant = inferModelQuantBadge(opts.title)
	}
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
				ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(6).Children(func() {
					titleEl := ui.Text(c, opts.title).Bold().FontSize(t.Type.Body).TextColor(t.Color.FgPrimary).Grow(1).MinWidth(0).SingleLine().TruncateMiddle()
					studioTooltipIfTruncated(c, titleEl, opts.title, opts.title, t.Type.Body, true)
					if opts.headerBadge != nil {
						opts.headerBadge()
					}
				})
				ui.Row(c).FillWidth().Wrap().AlignItems(ui.Center).Gap(5).Children(func() {
					if opts.showFormat {
						inlineBadge(c, core.ModelFormatLabel(m.Format), stateNeutral, badgeOptions{Style: badgeOutline, Size: sizeSM})
					}
					for i, spec := range nonEmptyStrings(params, quant, archVal, ctxVal) {
						if i > 0 {
							ui.Text(c, "·").FontSize(t.Type.Caption).TextColor(t.Color.FgTertiary).SingleLine()
						}
						ui.Text(c, spec).FontSize(t.Type.Caption).FontFeatures("tnum").TextColor(t.Color.FgSecondary).SingleLine()
					}
				})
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

		ui.Column(c).FillWidth().Gap(t.Density.Row).Children(func() {
			cardDivider(c)
			ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
				if len(opts.homepages) > 0 {
					s.modelCardHomepageButtons(c, opts.title, opts.homepages)
				} else {
					modelCardLocalSourcePill(c, m.Path)
				}
				ui.Box(c).Grow(1)
				studioTooltipGroup(c, ui.Row(c).Shrink(0).AlignItems(ui.Center).Gap(4), opts.footerActions)
			})
		})
	})
}

func (s *viewState) installedModelCard(c *ui.Context, m core.ModelAsset, pending *pendingAssetDelete) {
	t := tokens(c)
	titleText := strings.TrimSpace(m.Name)
	if titleText == "" {
		titleText = modelLabel(m)
	}
	homepages, catalogMatch := s.installedModelHomepages(m, s.effectiveDownloadSource())
	summaryText, summaryWarn := localModelSummaryText(c, m), false
	if !m.Available {
		reason := strings.TrimSpace(deviceLabel(m.Reason))
		if reason == "" {
			reason = strings.TrimSpace(m.Reason)
		}
		if reason != "" {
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
		key:            "installed-model-card-" + m.Name,
		title:          titleText,
		iconHint:       titleText + " " + s.modelIconHint(m.Name),
		selected:       (s.standalone.drawerOpen && s.standalone.modelName == m.Name) || (s.serviceParams.open && s.serviceParams.model == m.Name),
		model:          m,
		catalogMatch:   catalogMatch,
		homepages:      homepages,
		summaryText:    summaryText,
		summaryWarn:    summaryWarn,
		sizeVal:        sizeVal,
		useCatalogMeta: true,
		showFormat:     m.Format != "",
		headerBadge:    func() { s.renderModelStandaloneBadge(c, m) },
		middleBody: func() {
			_, hasEvidence := s.modelEvidenceFor(m.Name)
			collapseReveal(c, "installed-model-evidence-"+m.Name, hasEvidence, 0, func() {
				ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
					s.renderModelEvidenceInline(c, m)
				})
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
	name := m.Name
	if name == "" {
		name = remotePathBase(m.Path)
	}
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
		key:          "remote-inst-model-" + m.Path,
		title:        name,
		iconHint:     name,
		selected:     s.serviceParams.open && s.serviceParams.model == name,
		model:        m,
		catalogMatch: catalogMatch,
		homepages:    homepages,
		summaryText:  summaryText,
		sizeVal:      sizeVal,
		showFormat:   true,
		headerBadge: func() {
			if !m.Available {
				inlineBadge(c, tr(c, "common.unavailable"), stateWarning, badgeOptions{Style: badgeDot, Size: sizeSM})
			}
		},
		footerActions: func() {
			s.modelCardDirHoverButton(c, "remote-"+node.Record.NodeID+"-"+m.Path, name, m.Path, false)
			if m.Deletable {
				if cardDangerIconButton(c, remixicon.Trash, tr(c, "nodes.lib.delete_remote_asset")).
					Label(tr(c, "nodes.lib.delete_remote_asset") + " · " + name).
					Disabled(!node.Online || s.busy).Clicked() {
					s.openRemoteDeleteConfirm(pending, node.Record.NodeID, "model", name, m.Path, m.DeletePath, m.SizeBytes)
				}
			}
			if cardPrimaryIconButton(c, remixicon.Play, tr(c, "nodes.lib.serve_on_node")).
				Label(tr(c, "nodes.lib.serve_on_node") + " · " + name).
				Disabled(!node.Online || s.busy || !m.Available).Clicked() {
				s.openServiceParamsDrawerForModel(m)
				s.navigateTo("services", "")
			}
		},
	})
}
