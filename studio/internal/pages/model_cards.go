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
	return max(t.Radius.SM, t.Radius.Floating-4)
}

func modelCardShell(c *ui.Context, key string, selected bool, body func()) {
	modelCardShellLabeled(c, key, "", selected, body)
}

func modelCardShellLabeled(c *ui.Context, key, ariaLabel string, selected bool, body func()) {
	t := tokens(c)
	cardBox := ui.Column(c.Key(key)).FillWidth().MinWidth(0).Gap(t.Density.CardGap).
		Padding(14, 16).Radius(t.Radius.Floating)
	if ariaLabel != "" {
		cardBox.Role(ui.RoleGroup).Label(ariaLabel)
	}
	bg := t.Color.Sunken
	border := t.Color.BorderSubtle
	if c.Preferences().HighContrast {
		border = t.Color.BorderDefault
	}
	if selected {
		bg = t.Color.Surface
		if c.Theme().Dark {
			bg = t.Color.Elevated
		}
		border = t.Color.Accent
		applyShadow(cardBox, t.Elevation.XS)
		accent := t.Color.Accent
		rad := t.Radius.Floating
		cardBox.DrawOver(func(p *ui.Painter, r ui.Rect) {
			inset := ui.Rect{X: r.X + 0.75, Y: r.Y + 0.75, W: max(0, r.W-1.5), H: max(0, r.H-1.5)}
			p.Stroke(inset, accent, max(0, rad-0.75), 1.5)
		})
	} else if cardBox.Hovered() {
		// Keep clear contrast against the inner Surface spec strip on hover.
		if c.Theme().Dark {
			bg = t.Color.Sunken.Mix(t.Color.Elevated, 0.25)
		} else {
			bg = t.Color.Sunken.Mix(t.Color.Surface, 0.16)
		}
		border = t.Color.BorderStrong
		applyShadow(cardBox, t.Elevation.XS)
	}
	cardBox.Background(bg).Border(1, border).Children(body)
}

func modelCardSpecStrip(c *ui.Context, cols int, body func()) {
	t := tokens(c)
	bg := t.Color.Surface
	if c.Theme().Dark {
		bg = t.Color.Canvas.Alpha(0.55)
	}
	ui.Box(c).FillWidth().Padding(9, 12).Radius(modelCardInnerRadius(t)).
		Background(bg).Border(1, t.Color.BorderSubtle.Alpha(0.85)).Children(func() {
		ui.Grid(c).FillWidth().Columns(cols).Gap(t.Density.Row).Children(body)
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
	ui.Row(c).MinHeight(28).AlignItems(ui.Center).Gap(t.Density.Tight).
		Padding(0, t.Density.Row).Radius(t.Radius.Control).
		Background(t.Color.Surface.Alpha(0.75)).Border(1, t.Color.BorderSubtle).Children(func() {
		components.Icon(c, remixicon.HardDrive).Size(14, 14).Shrink(0).TextColor(t.Color.FgSecondary)
		ui.Text(c, label).FontSize(t.Type.Caption).TextColor(t.Color.FgSecondary).SingleLine()
	})
}

func (s *viewState) modelCardHomepageButtons(c *ui.Context, title string, links []modelHomepageLink) {
	if len(links) == 0 {
		return
	}
	t := tokens(c)
	groupBg := t.Color.Surface.Alpha(0.75)
	if c.Theme().Dark {
		groupBg = t.Color.Canvas.Alpha(0.55)
	}
	studioTooltipGroup(c, ui.Row(c).Shrink(0).Height(28).AlignItems(ui.Center).
		Radius(t.Radius.Control).Background(groupBg).Border(1, t.Color.BorderSubtle), func() {
		for i, link := range links {
			if i > 0 {
				ui.Box(c).Width(1).Height(14).Background(t.Color.BorderSubtle).Shrink(0)
			}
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
	btn := ui.Box(c.Key("homepage-"+sourceLabel+"-"+repoURL)).Size(30, 26).Shrink(0).
		AlignItems(ui.Center).Justify(ui.Center).
		Radius(max(t.Radius.SM, t.Radius.Control-1)).
		Role(ui.RoleButton).Focusable().
		Label(label)
	switch {
	case btn.Pressed():
		btn.Background(t.Color.AccentSubtleBg)
	case btn.Hovered():
		btn.Background(t.Color.AccentSubtleBg.Alpha(0.7))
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

	modelCardShellLabeled(c, "installed-model-card-"+m.Name, titleText, selected, func() {
		// Slot 1: fixed-height header
		ui.Row(c).FillWidth().MinHeight(46).AlignItems(ui.Start).Gap(t.Density.Row).Children(func() {
			modelIconBox(c, titleText+" "+s.modelIconHint(m.Name), 40, iconR)
			ui.Column(c).Grow(1).MinWidth(0).Gap(t.Density.Tight).Transition(sizeHeightTransition(c)).Children(func() {
				titleEl := ui.Text(c, titleText).Bold().FontSize(t.Type.Body).TextColor(t.Color.FgPrimary).MinWidth(0).SingleLine().TruncateMiddle()
				studioTooltipIfTruncated(c, titleEl, titleText, titleText, t.Type.Body, true)
				ui.Row(c).Wrap().AlignItems(ui.Center).Gap(t.Density.Tight).Children(func() {
					if m.Format != "" {
						inlineBadge(c, core.ModelFormatLabel(m.Format), stateNeutral, badgeOptions{Style: badgeOutline, Size: sizeSM})
					}
					if params != "" {
						inlineBadge(c, params, stateNeutral, badgeOptions{Style: badgeSoft, Size: sizeSM})
					}
					if quant != "" {
						inlineBadge(c, quant, stateNeutral, badgeOptions{Style: badgeSoft, Size: sizeSM})
					}
					s.renderModelStandaloneBadge(c, m)
				})
			})
			studioTooltipGroup(c, ui.Row(c).Shrink(0).AlignItems(ui.Center).Gap(4), func() {
				s.renderModelStandalonePrimaryAction(c, m)
				modelTaskAction(c, s, m)
				s.modelDeleteActionButton(c, m, pending)
			})
		})

		// Slot 2: fixed single-line summary slot
		modelCardSummarySlot(c, summaryText, summaryWarn)

		// Slot 3: fixed-height benchmark evidence slot (consistent across all installed cards)
		ui.Row(c).FillWidth().Height(24).AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
			s.renderModelEvidenceInline(c, m)
		})
		standaloneSub := s.prepareModelStandaloneSubrow(m)
		collapseReveal(c, "installed-model-standalone-subrow-"+m.Name, standaloneSub.visible(), 0, func() {
			s.renderModelStandaloneSubrow(c, m, standaloneSub)
		})

		ui.Spacer(c)

		// Slot 4: aligned 3-column spec strip
		sizeVal := "—"
		if m.SizeBytes != nil && *m.SizeBytes > 0 {
			sizeVal = compactAssetBytes(*m.SizeBytes)
		}
		archVal := formatModelBrandArch(m.Architecture)
		if archVal == "" && catalogMatch != nil {
			archVal = formatModelBrandArch(catalogMatch.Architecture)
		}
		if archVal == "" {
			archVal = "—"
		}
		ctxVal := "—"
		if m.ContextLength != nil && *m.ContextLength > 0 {
			ctxVal = starterContextShort(*m.ContextLength)
		} else if catalogMatch != nil && catalogMatch.RecommendedContext > 0 {
			ctxVal = starterContextShort(catalogMatch.RecommendedContext)
		}
		modelCardSpecStrip(c, 3, func() {
			modelCardMetric(c, tr(c, "models.card.metric.size"), sizeVal)
			modelCardMetric(c, tr(c, "models.card.metric.arch"), archVal)
			modelCardMetric(c, tr(c, "models.card.metric.context"), ctxVal)
		})

		// Slot 5: divider + fixed-height footer
		ui.Box(c).FillWidth().Height(1).Background(t.Color.BorderSubtle)
		ui.Row(c).FillWidth().Height(28).AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
			if len(homepages) > 0 {
				s.modelCardHomepageButtons(c, titleText, homepages)
			} else {
				modelCardLocalSourcePill(c, m.Path)
			}
			ui.Box(c).Grow(1)
			s.modelCardDirHoverButton(c, "local-"+m.Name, m.Name, m.Path, true)
		})
	})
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

	modelCardShellLabeled(c, "remote-inst-model-"+m.Path, name, selected, func() {
		ui.Row(c).FillWidth().MinHeight(46).AlignItems(ui.Start).Gap(t.Density.Row).Children(func() {
			modelIconBox(c, name, 40, iconR)
			ui.Column(c).Grow(1).MinWidth(0).Gap(t.Density.Tight).Children(func() {
				titleEl := ui.Text(c, name).Bold().FontSize(t.Type.Body).TextColor(t.Color.FgPrimary).MinWidth(0).SingleLine().TruncateMiddle()
				studioTooltipIfTruncated(c, titleEl, name, name, t.Type.Body, true)
				ui.Row(c).Wrap().AlignItems(ui.Center).Gap(t.Density.Tight).Children(func() {
					inlineBadge(c, core.ModelFormatLabel(m.Format), stateNeutral, badgeOptions{Style: badgeOutline, Size: sizeSM})
					if params != "" {
						inlineBadge(c, params, stateNeutral, badgeOptions{Style: badgeSoft, Size: sizeSM})
					}
					if quant != "" {
						inlineBadge(c, quant, stateNeutral, badgeOptions{Style: badgeSoft, Size: sizeSM})
					}
					if !m.Available {
						inlineBadge(c, tr(c, "models.badge.unavailable"), stateWarning, badgeOptions{Style: badgeDot, Size: sizeSM})
					}
				})
			})
			studioTooltipGroup(c, ui.Row(c).Shrink(0).AlignItems(ui.Center).Gap(4), func() {
				if cardPrimaryIconButton(c, remixicon.Play, tr(c, "nodes.lib.serve_on_node")).
					Label(tr(c, "nodes.lib.serve_on_node") + " · " + name).
					Disabled(!node.Online || s.busy || !m.Available).Clicked() {
					s.openServiceParamsDrawerForModel(m)
					s.navigateTo("services", "")
				}
				if m.Deletable {
					if cardDangerIconButton(c, remixicon.Trash, tr(c, "nodes.lib.delete_remote_asset")).
						Label(tr(c, "nodes.lib.delete_remote_asset") + " · " + name).
						Disabled(!node.Online || s.busy).Clicked() {
						s.openRemoteDeleteConfirm(pending, node.Record.NodeID, "model", name, m.Path, m.DeletePath, m.SizeBytes)
					}
				}
			})
		})

		modelCardSummarySlot(c, summaryText, false)

		ui.Spacer(c)

		sizeVal := "—"
		if m.SizeBytes != nil && *m.SizeBytes > 0 {
			sizeVal = formatDownloadBytes(*m.SizeBytes)
		}
		archVal := formatModelBrandArch(m.Architecture)
		if archVal == "" {
			archVal = "—"
		}
		ctxVal := "—"
		if m.ContextLength != nil && *m.ContextLength > 0 {
			ctxVal = starterContextShort(*m.ContextLength)
		}
		modelCardSpecStrip(c, 3, func() {
			modelCardMetric(c, tr(c, "models.card.metric.size"), sizeVal)
			modelCardMetric(c, tr(c, "models.card.metric.arch"), archVal)
			modelCardMetric(c, tr(c, "models.card.metric.context"), ctxVal)
		})

		ui.Box(c).FillWidth().Height(1).Background(t.Color.BorderSubtle)
		ui.Row(c).FillWidth().Height(28).AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
			if len(homepages) > 0 {
				s.modelCardHomepageButtons(c, name, homepages)
			} else {
				modelCardLocalSourcePill(c, m.Path)
			}
			ui.Box(c).Grow(1)
			s.modelCardDirHoverButton(c, "remote-"+node.Record.NodeID+"-"+m.Path, name, m.Path, false)
		})
	})
}
