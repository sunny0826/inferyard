package pages

import (
	"fmt"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/components"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/icons/remixicon"
)

func (s *viewState) renderRecentServicesBlock(c *ui.Context) {
	entries, unavailableKeys := s.visibleRecentServiceEntries()
	if len(entries) == 0 {
		return
	}
	t := tokens(c)
	ui.Column(c.Key("recent-services-block")).FillWidth().Gap(t.Density.CardGap).Children(func() {
		ui.Row(c).FillWidth().MinHeight(badgeRowMinHeight(c)).AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
			ui.Row(c).Grow(1).MinWidth(0).AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
				heading(c, tr(c, "services.section.recent"), 3)
				if len(entries) > 1 {
					inlineBadge(c, fmt.Sprintf("%d", len(entries)), stateNeutral, badgeOptions{Size: sizeSM, Style: badgeSoft})
				}
			})
			if len(unavailableKeys) > 0 {
				pruneLabel := trf(c, "services.recent.action.prune_unavailable", "count", len(unavailableKeys))
				pruneBtn := quietTextActionButton(c, pruneLabel)
				if pruneBtn.Clicked() {
					s.pruneUnavailableRecentPresets(unavailableKeys)
				}
			}
		})
		s.renderRecentServicesSurface(c, entries)
	})
}

func quietTextActionButton(c *ui.Context, label string) ui.Element {
	t := tokens(c)
	b := ui.ButtonBase(c).
		Shrink(0).
		Height(24).
		Padding(0, t.Density.Row).
		Radius(t.Radius.XS).
		AlignItems(ui.Center).
		Justify(ui.Center).
		Label(label)
	if b.Pressed() {
		b.Background(t.Color.SurfacePressed)
	} else if b.Hovered() {
		b.Background(t.Color.SurfaceHover)
	}
	b.Children(func() {
		fg := t.Color.FgSecondary
		if b.Hovered() || b.Pressed() {
			fg = t.Color.FgPrimary
		}
		ui.Text(c, label).FontSize(t.Type.Caption).FontFeatures("tnum").TextColor(fg).SingleLine()
	})
	return b
}

func (s *viewState) renderRecentServicesSurface(c *ui.Context, entries []recentServiceEntry) {
	t := tokens(c)
	canLaunchBase := s.activeCanLaunchService()
	compact := compactLayout(c)

	collapsible := len(entries) > recentServicesCollapseThreshold
	expanded := !collapsible || s.recentServicesExpandedForActiveNode()
	visibleCount := len(entries)
	if collapsible && !expanded {
		visibleCount = recentServicesDefaultVisible
	}
	hiddenCount := len(entries) - visibleCount

	outerR := t.Radius.LG
	pad := t.Density.Tight
	rowR := concentricRadius(outerR, pad)

	surface := applyMaterial(c, ui.Column(c.Key("recent-services-surface")).FillWidth().Padding(pad), materialCard).Radius(outerR)
	surface.Children(func() {
		list := ui.Column(c.Key("recent-services-list")).FillWidth()
		items := beginStaggerList(c, list, 0)
		list.Children(func() {
			for i := 0; i < visibleCount; i++ {
				entry := entries[i]
				key := "recent-row-" + recentPresetUniqueID(entry.preset)
				items.item(key, func() {
					if i > 0 {
						s.renderRecentRowDivider(c, entry.preset, entries[i-1].preset)
					}
					s.renderRecentServiceRow(c, entry, rowR, canLaunchBase, compact)
				})
			}
		})
		items.end()

		if collapsible {
			s.renderRecentCollapseFooter(c, expanded, hiddenCount, rowR)
		}
	})
}

func (s *viewState) renderRecentRowDivider(c *ui.Context, current, prev core.ServicePreset) {
	t := tokens(c)
	bg := t.Color.BorderSubtle
	if s.isRecentPresetSelected(current) || s.isRecentPresetSelected(prev) {
		bg = ui.RGBA(0, 0, 0, 0)
	}
	ui.Box(c).FillWidth().Padding(1, 10, 1, 52).Children(func() {
		ui.Box(c).FillWidth().Height(1).Background(bg)
	})
}

func (s *viewState) renderRecentCollapseFooter(c *ui.Context, expanded bool, hiddenCount int, rowR float32) {
	t := tokens(c)
	var label string
	var icon func() *ui.SVG
	if expanded {
		label = tr(c, "services.recent.action.collapse")
		icon = remixicon.ChevronUp
	} else {
		label = trf(c, "services.recent.action.expand_more", "count", hiddenCount)
		icon = remixicon.ChevronDown
	}
	footer := ui.ButtonBase(c.Key("recent-services-toggle-expand")).
		FillWidth().
		Height(30).
		Margin(t.Density.Tight, 0, 0, 0).
		Padding(0, t.Density.Stack).
		Radius(max(t.Radius.SM, rowR-2)).
		AlignItems(ui.Center).
		Justify(ui.Center).
		Background(t.Color.Sunken).
		Label(label)
	if footer.Pressed() {
		footer.Background(t.Color.SurfacePressed)
	} else if footer.Hovered() {
		footer.Background(t.Color.SurfaceHover)
	}
	if footer.Clicked() {
		s.setRecentServicesExpandedForActiveNode(!expanded)
	}
	footer.Children(func() {
		ui.Row(c).AlignItems(ui.Center).Gap(t.Density.Tight).Children(func() {
			fg := t.Color.FgSecondary
			if footer.Hovered() || footer.Pressed() {
				fg = t.Color.FgPrimary
			}
			ui.Text(c, label).FontSize(t.Type.Caption).FontFeatures("tnum").TextColor(fg).SingleLine()
			components.Icon(c, icon).Size(13, 13).TextColor(fg).Role(ui.RoleNone)
		})
	})
}

func (s *viewState) renderRecentServiceRow(c *ui.Context, entry recentServiceEntry, rowR float32, canLaunchBase, compact bool) {
	t := tokens(c)
	preset := entry.preset
	presetName := strings.TrimSpace(preset.PresetName)
	displayTitle := recentPresetDisplayTitle(preset.Model)
	selected := s.isRecentPresetSelected(preset)
	preparing := s.standalone.isPreparing(preset.Model)
	canLaunch := canLaunchBase && !preparing && entry.modelAvailable && !entry.memBlocked
	agoLabel, fullTS := s.formatRecentStartedAgo(c, preset.LastStartedAt, compact)
	rowKey := "recent-svc-" + recentPresetUniqueID(preset)

	row := ui.Row(c.Key(rowKey)).FillWidth().AlignItems(ui.Center).Gap(t.Density.Row).
		Padding(t.Density.Row, 10).Radius(rowR).MinHeight(54)
	if selected {
		row.Background(t.Color.AccentSelection)
		accent := t.Color.Accent
		row.Draw(func(p *ui.Painter, r ui.Rect) {
			barH := max(0, r.H-20)
			if barH <= 0 {
				return
			}
			p.Fill(ui.Rect{X: r.X + 2, Y: r.Y + 10, W: 3, H: barH}, accent, 1.5)
		})
	} else if row.Hovered() {
		row.Background(t.Color.SurfaceHover)
	}

	row.Children(func() {
		bodyLabel := preset.Model
		if presetName != "" {
			bodyLabel += " · " + presetName
		}
		body := ui.Row(c.Key("body-"+rowKey)).Grow(1).MinWidth(0).AlignItems(ui.Center).Gap(10).
			Role(ui.RoleButton).Focusable().Label(tr(c, "services.recent.action.params") + " · " + bodyLabel)
		if body.Clicked() {
			s.openServiceParamsDrawerForPreset(preset)
		}
		body.Children(func() {
			if entry.modelAvailable {
				modelIconBox(c, s.modelIconHint(preset.Model), 32, t.Radius.SM)
			} else {
				ui.Box(c).Size(32, 32).Radius(t.Radius.SM).Shrink(0).AlignSelf(ui.Center).
					Background(t.Color.Sunken).Border(1, t.Color.BorderSubtle).
					AlignItems(ui.Center).Justify(ui.Center).Children(func() {
					renderBrandModelIcon(c, s.modelIconHint(preset.Model), 20)
				})
			}

			ui.Column(c).Grow(1).MinWidth(0).Gap(t.Density.Hairline).Children(func() {
				ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(6).Children(func() {
					titleColor := t.Color.FgPrimary
					if !entry.modelAvailable {
						titleColor = t.Color.FgTertiary
					}
					titleEl := ui.Text(c, displayTitle).FontSize(t.Type.Body).TextColor(titleColor).MinWidth(0).SingleLine().TruncateMiddle()
					if entry.modelAvailable {
						titleEl.Bold()
					}
					recentTitleTooltip(c, titleEl, displayTitle, preset.Model, t.Type.Body, entry.modelAvailable)

					if entry.modelAvailable {
						s.enginePill(c, preset.Engine)
					}
					if presetName != "" {
						inlineBadge(c, presetName, stateNeutral, badgeOptions{Size: sizeSM, Style: badgeOutline})
					}
					if preset.LANAccess && entry.modelAvailable {
						inlineBadge(c, tr(c, "services.recent.badge.lan_short"), stateWarning, badgeOptions{Size: sizeSM})
					}
					if !entry.modelAvailable {
						inlineBadge(c, tr(c, "services.recent.badge.model_missing"), stateNeutral, badgeOptions{Size: sizeSM, Style: badgeOutline})
					}
				})

				s.renderRecentMetadataRow(c, entry, agoLabel, compact)
			})
		})

		if !compact && agoLabel != "" {
			agoMinW := max(float32(68), tabularSampleWidth(c, "Yesterday", t.Type.Caption, 400))
			ui.Box(c).MinWidth(agoMinW).Shrink(0).AlignItems(ui.End).Children(func() {
				timeEl := ui.Text(c, agoLabel).FontSize(t.Type.Caption).FontFeatures("tnum").TextColor(t.Color.FgTertiary).SingleLine()
				if fullTS != "" {
					studioTooltip(c, timeEl, fullTS)
				}
			})
		}

		studioTooltipGroup(c, ui.Row(c).Shrink(0).AlignItems(ui.Center).Gap(t.Density.Tight), func() {
			removeLabel := tr(c, "services.recent.action.remove")
			if presetName != "" {
				removeLabel = tr(c, "services.recent.action.delete_preset")
			}
			removeAccessible := removeLabel + " · " + bodyLabel

			if !entry.modelAvailable {
				if recentVisibleDangerIconButton(c, remixicon.Trash, removeLabel).Label(removeAccessible).Clicked() {
					s.requestDeleteRecentPreset(preset)
				}
				return
			}

			if cardDangerIconButton(c, remixicon.X, removeLabel).Label(removeAccessible).Clicked() {
				s.requestDeleteRecentPreset(preset)
			}

			paramsLabel := tr(c, "services.recent.action.params")
			var paramsBtn ui.Element
			if entry.memBlocked || selected {
				paramsBtn = recentEmphasizedParamsButton(c, paramsLabel, selected)
			} else {
				paramsBtn = cardGhostIconButton(c, remixicon.SlidersHorizontal, paramsLabel)
			}
			if paramsBtn.Label(paramsLabel + " · " + preset.Model).Clicked() {
				s.openServiceParamsDrawerForPreset(preset)
			}

			launchIcon := remixicon.Play
			launchLabel := tr(c, "services.recent.action.start")
			if entry.siblingRunning {
				launchIcon = remixicon.RotateCw
				launchLabel = tr(c, "services.recent.action.switch_restart")
			}
			disabledReason := s.recentLaunchDisabledReason(c, entry, canLaunchBase, preparing)
			renderLaunch := func() ui.Element {
				tip := launchLabel
				if disabledReason != "" {
					tip = ""
				}
				return cardPrimaryIconButton(c, launchIcon, tip).
					Label(launchLabel + " · " + preset.Model).
					Disabled(!canLaunch)
			}
			var launchBtn ui.Element
			if !canLaunch && disabledReason != "" {
				launchBtn = iconButtonWithTooltip(c, disabledReason, renderLaunch)
			} else {
				launchBtn = renderLaunch()
			}
			if launchBtn.Clicked() {
				restartID := ""
				if entry.siblingRunning {
					restartID = entry.runningSvc.ServiceID
				}
				s.startFromPresetWithRestart(preset, restartID)
			}
		})
	})
}

func (s *viewState) renderRecentMetadataRow(c *ui.Context, entry recentServiceEntry, agoLabel string, compact bool) {
	t := tokens(c)
	preset := entry.preset
	ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(5).Children(func() {
		if ctx := formatContextTokens(entry.ctxSize); ctx != "" {
			recentMetaChip(c, ctx, false)
		}
		if entry.modelAvailable {
			for _, chip := range s.recentPresetTuningChips(c, entry.family, preset) {
				recentMetaChip(c, chip, false)
			}
			if entry.memBlocked {
				recentMetaChip(c, trf(c, "services.recent.chip.memory_shortfall",
					"est", fmt.Sprintf("%.1f", entry.budget.EstimatedGB),
					"remaining", fmt.Sprintf("%.1f", entry.budget.RemainingGB),
				), true)
			} else if entry.budget.Known && entry.budget.EstimatedGB > 0 {
				recentMetaChip(c, trf(c, "services.recent.chip.memory_est", "est", fmt.Sprintf("%.1f", entry.budget.EstimatedGB)), false)
			}
		}

		var tailParts []string
		tailColor := t.Color.FgSecondary
		if !entry.modelAvailable {
			if eng := strings.TrimSpace(preset.Engine); eng != "" {
				tailParts = append(tailParts, eng)
			}
		} else if entry.siblingRunning {
			tailParts = append(tailParts, tr(c, "services.recent.sibling_running"))
			tailColor = t.Color.Success.Fg
		} else if !entry.memBlocked {
			if preset.Port > 0 {
				tailParts = append(tailParts, fmt.Sprintf(":%d", preset.Port))
			} else if !compact {
				tailParts = append(tailParts, tr(c, "services.recent.port_auto"))
			}
		}
		if compact && agoLabel != "" {
			tailParts = append(tailParts, agoLabel)
		}
		if len(tailParts) > 0 {
			tailText := "· " + strings.Join(tailParts, " · ")
			tailEl := ui.Text(c, tailText).
				FontSize(t.Type.Caption).FontFeatures("tnum").TextColor(tailColor).MinWidth(0).SingleLine()
			hoverTooltipIfTruncated(c, tailEl, tailText, strings.Join(tailParts, " · "), t.Type.Caption, 400)
		}
	})
}

func recentMetaChip(c *ui.Context, label string, danger bool) {
	t := tokens(c)
	bg := t.Color.Sunken
	fg := t.Color.FgSecondary
	if danger {
		bg = t.Color.Danger.SubtleBg
		fg = t.Color.Danger.Fg
	}
	chip := ui.Row(c).Shrink(0).AlignSelf(ui.Center).AlignItems(ui.Center).Height(18).
		Padding(0, 5).Radius(t.Radius.XS).Background(bg)
	if c.Preferences().HighContrast {
		border := t.Color.BorderDefault
		if danger {
			border = t.Color.Danger.Border
		}
		chip.Border(1, border)
	}
	chip.Children(func() {
		txt := ui.Text(c, label).FontSize(t.Type.ShellLabel).FontFeatures("tnum").TextColor(fg).SingleLine()
		if danger {
			txt.Bold()
		}
	})
}

func recentTitleTooltip(c *ui.Context, el ui.Element, displayedText, fullText string, fontSize float32, bold bool) {
	if fullText == "" || !el.Valid() {
		return
	}
	cutOff := displayedText != fullText
	if !cutOff {
		availW := el.LayoutBounds().W
		if availW <= 0 {
			availW = el.Bounds().W
		}
		if availW > 0 {
			span := ui.Span{Text: displayedText, Size: fontSize}
			if bold {
				span.Weight = 700
			}
			natW, _ := c.MeasureText(0, span)
			cutOff = natW > availW+1
		}
	}
	if cutOff {
		studioTooltip(c, el, fullText)
	}
}

func recentEmphasizedParamsButton(c *ui.Context, label string, selected bool) ui.Element {
	t := tokens(c)
	border := t.Color.BorderStrong
	fg := t.Color.FgPrimary
	bg := t.Color.Surface
	if selected {
		border = t.Color.Accent.Alpha(.38)
		fg = t.Color.Accent
		bg = t.Color.AccentSubtleBg
	}
	return cardSquareIconButton(
		c, remixicon.SlidersHorizontal, label, 28, 14,
		bg, t.Color.SurfaceHover, t.Color.SurfacePressed,
		border, t.Color.BorderStrong, t.Color.BorderStrong,
		fg, fg,
	)
}

func recentVisibleDangerIconButton(c *ui.Context, icon func() *ui.SVG, label string) ui.Element {
	t := tokens(c)
	theme := c.Theme()
	danger := t.State.Danger
	return cardSquareIconButton(
		c, icon, label, 28, 14,
		t.Color.Surface, theme.Surface.Mix(danger, .14), theme.Surface.Mix(danger, .24),
		t.Color.BorderDefault, danger.Alpha(.48), danger.Alpha(.68),
		t.Color.FgSecondary, danger,
	)
}
