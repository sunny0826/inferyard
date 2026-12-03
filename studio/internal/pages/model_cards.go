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

func modelCardSpecStrip(c *ui.Context, cols int, body func()) {
	t := tokens(c)
	cardInsetWell(c, ui.Box(c).FillWidth().Padding(10, 14)).Children(func() {
		ui.Grid(c).FillWidth().Columns(cols).Gap(t.Density.Stack).Children(body)
	})
}

func modelCardMetric(c *ui.Context, label, value string) {
	t := tokens(c)
	ui.Column(c).MinWidth(0).Gap(2).Children(func() {
		ui.Text(c, label).FontSize(t.Type.ShellDetail).TextColor(t.Color.FgTertiary).SingleLine()
		valEl := ui.Text(c, value).FontSize(t.Type.Caption).Bold().FontFeatures("tnum").TextColor(t.Color.FgPrimary).MinWidth(0).SingleLine()
		studioTooltipIfTruncated(c, valEl, value, value, t.Type.Caption, true)
	})
}

func modelCardEngineMetric(c *ui.Context, engineFamily, label, value string) {
	t := tokens(c)
	ui.Column(c).MinWidth(0).Gap(2).Children(func() {
		ui.Text(c, label).FontSize(t.Type.ShellDetail).TextColor(t.Color.FgTertiary).SingleLine()
		ui.Row(c).MinWidth(0).AlignItems(ui.Center).Gap(t.Density.Tight).Children(func() {
			renderBrandEngineIcon(c, engineFamily, 12, t.Color.FgSecondary)
			valEl := ui.Text(c, value).FontSize(t.Type.Caption).Bold().TextColor(t.Color.FgPrimary).MinWidth(0).SingleLine()
			studioTooltipIfTruncated(c, valEl, value, value, t.Type.Caption, true)
		})
	})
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
	switch {
	case btn.Pressed():
		btn.Background(t.Color.SurfacePressed)
	case btn.Hovered():
		btn.Background(t.Color.SurfaceHover)
	}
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

func (s *viewState) installedModelCard(c *ui.Context, m core.ModelAsset, pending *pendingAssetDelete) {
	t := tokens(c)
	titleText := strings.TrimSpace(m.Name)
	if titleText == "" {
		titleText = modelLabel(m)
	}
	selected := (s.standalone.drawerOpen && s.standalone.modelName == m.Name) || (s.serviceParams.open && s.serviceParams.model == m.Name)
	homepages, catalogMatch := s.installedModelHomepages(m, s.effectiveDownloadSource())
	params := ""
	quant := ""
	if catalogMatch != nil {
		params = catalogMatch.Parameters
		quant = catalogMatch.Quantization
	}
	if params == "" {
		params = inferModelParamBadge(m.Name)
	}
	if quant == "" {
		quant = inferModelQuantBadge(m.Name)
	}
	iconR := modelCardInnerRadius(t)

	summaryText := localModelSummaryText(c, m)
	summaryWarn := false
	if !m.Available {
		reason := strings.TrimSpace(deviceLabel(m.Reason))
		if reason == "" {
			reason = strings.TrimSpace(m.Reason)
		}
		if reason != "" {
			summaryText = trf(c, "models.detail.unavailable_reason", "reason", reason)
			summaryWarn = true
		}
	} else if catalogMatch != nil && catalogMatch.Summary != "" {
		summaryText = catalogMatch.Summary
	}

	sizeVal := ""
	if m.SizeBytes != nil && *m.SizeBytes > 0 {
		sizeVal = compactAssetBytes(*m.SizeBytes)
	}
	archVal := formatModelBrandArch(m.Architecture)
	if archVal == "" && catalogMatch != nil {
		archVal = formatModelBrandArch(catalogMatch.Architecture)
	}
	ctxVal := ""
	if m.ContextLength != nil && *m.ContextLength > 0 {
		ctxVal = starterContextShort(*m.ContextLength)
	} else if catalogMatch != nil && catalogMatch.RecommendedContext > 0 {
		ctxVal = starterContextShort(catalogMatch.RecommendedContext)
	}

	modelCardShellLabeled(c, "installed-model-card-"+m.Name, titleText, selected, func() {
		// Tier 1: Identity + quiet inline spec row + right-aligned file size anchor
		ui.Row(c).FillWidth().AlignItems(ui.Start).Gap(t.Density.Row).Children(func() {
			modelIconBox(c, titleText+" "+s.modelIconHint(m.Name), 36, iconR)
			ui.Column(c).Grow(1).MinWidth(0).Gap(3).Transition(sizeHeightTransition(c)).Children(func() {
				ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(6).Children(func() {
					titleEl := ui.Text(c, titleText).Bold().FontSize(t.Type.Body).TextColor(t.Color.FgPrimary).Grow(1).MinWidth(0).SingleLine().TruncateMiddle()
					studioTooltipIfTruncated(c, titleEl, titleText, titleText, t.Type.Body, true)
					s.renderModelStandaloneBadge(c, m)
				})
				ui.Row(c).FillWidth().Wrap().AlignItems(ui.Center).Gap(5).Children(func() {
					if m.Format != "" {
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
			if sizeVal != "" {
				ui.Text(c, sizeVal).FontWeight(600).FontSize(t.Type.Caption).FontFeatures("tnum").
					TextColor(t.Color.FgPrimary).Shrink(0).Padding(2, 0, 0, 0).SingleLine()
			}
		})

		// Tier 2: Fixed single-line summary + measured benchmark proof (quiet when unmeasured)
		modelCardSummarySlot(c, summaryText, summaryWarn)

		if _, hasEvidence := s.modelEvidenceFor(m.Name); hasEvidence {
			ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
				s.renderModelEvidenceInline(c, m)
			})
		}
		standaloneSub := s.prepareModelStandaloneSubrow(m)
		collapseReveal(c, "installed-model-standalone-subrow-"+m.Name, standaloneSub.visible(), 0, func() {
			s.renderModelStandaloneSubrow(c, m, standaloneSub)
		})

		ui.Spacer(c)

		// Tier 3: Unified footer bar — source links on left, all actions aligned on right
		ui.Column(c).FillWidth().Gap(t.Density.Row).Children(func() {
			cardDivider(c)
			ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
				if len(homepages) > 0 {
					s.modelCardHomepageButtons(c, titleText, homepages)
				} else {
					modelCardLocalSourcePill(c, m.Path)
				}
				ui.Box(c).Grow(1)
				studioTooltipGroup(c, ui.Row(c).Shrink(0).AlignItems(ui.Center).Gap(4), func() {
					s.modelCardDirHoverButton(c, "local-"+m.Name, m.Name, m.Path, true)
					s.modelDeleteActionButton(c, m, pending)
					modelTaskAction(c, s, m)
					s.renderModelStandalonePrimaryAction(c, m)
				})
			})
		})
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
	t := tokens(c)
	name := m.Name
	if name == "" {
		name = remotePathBase(m.Path)
	}
	selected := s.serviceParams.open && s.serviceParams.model == name
	homepages, catalogMatch := s.remoteInstalledModelHomepages(node, m, s.nodes.remoteModelSource)
	params := ""
	quant := ""
	if catalogMatch != nil {
		params = catalogMatch.Parameters
		quant = catalogMatch.Quantization
	}
	if params == "" {
		params = inferModelParamBadge(name)
	}
	if quant == "" {
		quant = inferModelQuantBadge(name)
	}
	iconR := modelCardInnerRadius(t)

	summaryText := localModelSummaryText(c, m)
	if catalogMatch != nil && catalogMatch.Summary != "" {
		summaryText = catalogMatch.Summary
	}

	sizeVal := ""
	if m.SizeBytes != nil && *m.SizeBytes > 0 {
		sizeVal = formatDownloadBytes(*m.SizeBytes)
	}
	archVal := formatModelBrandArch(m.Architecture)
	ctxVal := ""
	if m.ContextLength != nil && *m.ContextLength > 0 {
		ctxVal = starterContextShort(*m.ContextLength)
	}

	modelCardShellLabeled(c, "remote-inst-model-"+m.Path, name, selected, func() {
		ui.Row(c).FillWidth().AlignItems(ui.Start).Gap(t.Density.Row).Children(func() {
			modelIconBox(c, name, 36, iconR)
			ui.Column(c).Grow(1).MinWidth(0).Gap(3).Children(func() {
				ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(6).Children(func() {
					titleEl := ui.Text(c, name).Bold().FontSize(t.Type.Body).TextColor(t.Color.FgPrimary).Grow(1).MinWidth(0).SingleLine().TruncateMiddle()
					studioTooltipIfTruncated(c, titleEl, name, name, t.Type.Body, true)
					if !m.Available {
						inlineBadge(c, tr(c, "models.badge.unavailable"), stateWarning, badgeOptions{Style: badgeDot, Size: sizeSM})
					}
				})
				ui.Row(c).FillWidth().Wrap().AlignItems(ui.Center).Gap(5).Children(func() {
					inlineBadge(c, core.ModelFormatLabel(m.Format), stateNeutral, badgeOptions{Style: badgeOutline, Size: sizeSM})
					for i, spec := range nonEmptyStrings(params, quant, archVal, ctxVal) {
						if i > 0 {
							ui.Text(c, "·").FontSize(t.Type.Caption).TextColor(t.Color.FgTertiary).SingleLine()
						}
						ui.Text(c, spec).FontSize(t.Type.Caption).FontFeatures("tnum").TextColor(t.Color.FgSecondary).SingleLine()
					}
				})
			})
			if sizeVal != "" {
				ui.Text(c, sizeVal).FontWeight(600).FontSize(t.Type.Caption).FontFeatures("tnum").
					TextColor(t.Color.FgPrimary).Shrink(0).Padding(2, 0, 0, 0).SingleLine()
			}
		})

		modelCardSummarySlot(c, summaryText, false)

		ui.Spacer(c)

		ui.Column(c).FillWidth().Gap(t.Density.Row).Children(func() {
			cardDivider(c)
			ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
				if len(homepages) > 0 {
					s.modelCardHomepageButtons(c, name, homepages)
				} else {
					modelCardLocalSourcePill(c, m.Path)
				}
				ui.Box(c).Grow(1)
				studioTooltipGroup(c, ui.Row(c).Shrink(0).AlignItems(ui.Center).Gap(4), func() {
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
				})
			})
		})
	})
}
