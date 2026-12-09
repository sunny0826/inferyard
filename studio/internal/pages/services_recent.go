package pages

import (
	"fmt"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/components"
	"inferyard/studio/internal/core"
	remixicon "inferyard/studio/internal/icons/kubai"
)

func (s *viewState) renderRecentServicesBlock(c *ui.Context) {
	entries, unavailableKeys := s.visibleRecentServiceEntries()
	if len(entries) == 0 {
		return
	}
	t := tokens(c)
	vStack(c.Key("recent-services-block"), t.Density.CardGap, func() {
		hRow(c, t.Density.Row, func() {
			hRow(c, t.Density.Row, func() {
				heading(c, tr(c, "services.section.recent"), 3)
				if len(entries) > 1 {
					smBadge(c, fmt.Sprintf("%d", len(entries)), stateNeutral, badgeSoft)
				}
			}).Grow(1).MinWidth(0)
			if len(unavailableKeys) > 0 {
				quietTextActionButton(c, trf(c, "services.recent.action.prune_unavailable", "count", len(unavailableKeys))).
					OnClick(func() { s.pruneUnavailableRecentPresets(unavailableKeys) })
			}
		}).MinHeight(badgeRowMinHeight(c))
		s.renderRecentServicesSurface(c, entries)
	})
}

func quietTextActionButton(c *ui.Context, label string) ui.Element {
	t := tokens(c)
	b := ui.ButtonBase(c).Shrink(0).MinHeight(24).Padding(2, t.Density.Row).Radius(t.Radius.XS).
		AlignItems(ui.Center).Justify(ui.Center).Label(label)
	applyHoverPressBg(b, ui.Color{}, t.Color.SurfaceHover, t.Color.SurfacePressed, false)
	b.Children(func() {
		fg := pick(b.Hovered() || b.Pressed(), t.Color.FgPrimary, t.Color.FgSecondary)
		ui.Text(c, label).FontSize(t.Type.Caption).FontFeatures("tnum").TextColor(fg).SingleLine()
	})
	return b
}

func (s *viewState) renderRecentServicesSurface(c *ui.Context, entries []recentServiceEntry) {
	t := tokens(c)
	canLaunchBase, compact := s.activeCanLaunchService(), compactLayout(c)
	collapsible := len(entries) > recentServicesCollapseThreshold
	expanded := !collapsible || s.recentServicesExpandedForActiveNode()
	visibleCount := pick(collapsible && !expanded, recentServicesDefaultVisible, len(entries))
	outerR, pad := t.Radius.LG, t.Density.Tight
	rowR := concentricRadius(outerR, pad)

	applyMaterial(c, ui.Column(c.Key("recent-services-surface")).FillWidth().Padding(pad), materialCard).Radius(outerR).Children(func() {
		staggerColumn(c, "recent-services-list", 0, func(items *staggerList) {
			for i := 0; i < visibleCount; i++ {
				entry := entries[i]
				items.item("recent-row-"+recentPresetUniqueID(entry.preset), func() {
					if i > 0 {
						s.renderRecentRowDivider(c, entry.preset, entries[i-1].preset)
					}
					s.renderRecentServiceRow(c, entry, rowR, canLaunchBase, compact)
				})
			}
		})
		if collapsible {
			s.renderRecentCollapseFooter(c, expanded, len(entries)-visibleCount, rowR)
		}
	})
}

func (s *viewState) renderRecentRowDivider(c *ui.Context, current, prev core.ServicePreset) {
	t := tokens(c)
	bg := pick(s.isRecentPresetSelected(current) || s.isRecentPresetSelected(prev), ui.RGBA(0, 0, 0, 0), t.Color.BorderSubtle)
	ui.Box(c).FillWidth().Padding(1, 10, 1, 52).Children(func() { ui.Box(c).FillWidth().Height(1).Background(bg) })
}

func (s *viewState) renderRecentCollapseFooter(c *ui.Context, expanded bool, hiddenCount int, rowR float32) {
	t := tokens(c)
	label := pick(expanded, tr(c, "services.recent.action.collapse"), trf(c, "services.recent.action.expand_more", "count", hiddenCount))
	icon := pick(expanded, remixicon.ChevronUp, remixicon.ChevronDown)
	footer := ui.ButtonBase(c.Key("recent-services-toggle-expand")).FillWidth().MinHeight(30).
		Margin(t.Density.Tight, 0, 0, 0).Padding(4, t.Density.Stack).Radius(max(t.Radius.SM, rowR-2)).
		AlignItems(ui.Center).Justify(ui.Center).Label(label).
		OnClick(func() { s.setRecentServicesExpandedForActiveNode(!expanded) })
	applyHoverPressBg(footer, t.Color.Sunken, t.Color.SurfaceHover, t.Color.SurfacePressed, false)
	footer.Children(func() {
		hCenter(c, t.Density.Tight, func() {
			fg := pick(footer.Hovered() || footer.Pressed(), t.Color.FgPrimary, t.Color.FgSecondary)
			ui.Text(c, label).FontSize(t.Type.Caption).FontFeatures("tnum").TextColor(fg).SingleLine()
			components.Icon(c, icon).Size(13, 13).TextColor(fg).Role(ui.RoleNone)
		})
	})
}

func (s *viewState) renderRecentServiceRow(c *ui.Context, entry recentServiceEntry, rowR float32, canLaunchBase, compact bool) {
	t := tokens(c)
	preset := entry.preset
	presetName, displayTitle := strings.TrimSpace(preset.PresetName), recentPresetDisplayTitle(preset.Model)
	selected, preparing := s.isRecentPresetSelected(preset), s.standalone.isPreparing(preset.Model)
	canLaunch := canLaunchBase && !preparing && entry.modelAvailable && !entry.memBlocked
	agoLabel, fullTS := s.formatRecentStartedAgo(c, preset.LastStartedAt, compact)
	rowKey := "recent-svc-" + recentPresetUniqueID(preset)

	row := ui.Row(c.Key(rowKey)).FillWidth().AlignItems(ui.Center).Gap(t.Density.Row).
		Padding(t.Density.Row, 10).Radius(rowR).MinHeight(54)
	if selected {
		accent := t.Color.Accent
		row.Background(t.Color.AccentSelection).Draw(func(p *ui.Painter, r ui.Rect) {
			if barH := max(0, r.H-20); barH > 0 {
				p.Fill(ui.Rect{X: r.X + 2, Y: r.Y + 10, W: 3, H: barH}, accent, 1.5)
			}
		})
	} else if row.Hovered() {
		row.Background(t.Color.SurfaceHover)
	}

	row.Children(func() {
		bodyLabel := preset.Model + pick(presetName != "", " · "+presetName, "")
		body := ui.Row(c.Key("body-"+rowKey)).Grow(1).MinWidth(0).ClipX().AlignItems(ui.Center).Gap(10).
			Role(ui.RoleButton).Focusable().Label(tr(c, "common.params") + " · " + bodyLabel).
			OnClick(func() { s.openServiceParamsDrawerForPreset(preset) })
		var titleEl, presetEl, tailEl ui.Element
		var tailText, tailJoined string
		titleWeight := pick(entry.modelAvailable, 700, 400)
		titleNatW, _ := c.MeasureText(0, ui.Span{Text: displayTitle, Size: t.Type.Body, Weight: titleWeight})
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
			vGrow(c, t.Density.Hairline, func() {
				hWrap(c, 6, func() {
					titleEl = truncTextNoFocus(c, displayTitle, t.Type.Body, titleWeight,
						pick(entry.modelAvailable, t.Color.FgPrimary, t.Color.FgTertiary), false, true).
						MinWidth(min(float32(140), titleNatW+2)).MaxWidthPercent(100)
					if entry.modelAvailable {
						s.enginePill(c, preset.Engine)
					}
					if presetName != "" {
						presetEl = smBadge(c, presetName, stateNeutral, badgeOutline)
					}
					if preset.LANAccess && entry.modelAvailable {
						smBadge(c, tr(c, "common.lan"), stateWarning, badgeSoft)
					}
					if !entry.modelAvailable {
						smBadge(c, tr(c, "services.recent.badge.model_missing"), stateNeutral, badgeOutline)
					}
				}).MinWidth(0)
				tailEl, tailText, tailJoined = s.renderRecentMetadataRow(c, entry, agoLabel, compact)
			})
		})
		var bodyTips []string
		if isElementTextTruncated(c, titleEl, displayTitle, preset.Model, t.Type.Body, titleWeight) {
			bodyTips = append(bodyTips, preset.Model)
		}
		if presetName != "" && presetEl.Valid() {
			presetNatW, _ := c.MeasureText(0, ui.Span{Text: presetName, Size: c.Theme().Rem(.86)})
			if bw := presetEl.LayoutBounds().W; bw > 0 && presetNatW > bw {
				bodyTips = append(bodyTips, presetName)
			}
		}
		if tailJoined != "" && tailEl.Valid() && isElementTextTruncated(c, tailEl, tailText, tailJoined, t.Type.Caption, 400) {
			bodyTips = append(bodyTips, tailJoined)
		}
		if len(bodyTips) > 0 {
			studioTooltip(c, body, strings.Join(bodyTips, "\n"))
		}

		if !compact && agoLabel != "" {
			agoMinW := max(float32(68), tabularSampleWidth(c, "Yesterday", t.Type.Caption, 400))
			ui.Box(c).MinWidth(agoMinW).Shrink(0).AlignItems(ui.End).Children(func() {
				timeEl := mutedNum(c, agoLabel).SingleLine()
				if fullTS != "" {
					studioTooltip(c, timeEl, fullTS)
				}
			})
		}

		studioTooltipGroup(c, ui.Row(c).Shrink(0).AlignItems(ui.Center).Gap(t.Density.Tight), func() {
			removeLabel := tr(c, pick(presetName != "", "services.recent.action.delete_preset", "services.recent.action.remove"))
			removeAccessible := removeLabel + " · " + bodyLabel
			if !entry.modelAvailable {
				recentVisibleDangerIconButton(c, remixicon.Trash, removeLabel).Label(removeAccessible).
					OnClick(func() { s.requestDeleteRecentPreset(preset) })
				return
			}
			cardDangerIconButton(c, remixicon.X, removeLabel).Label(removeAccessible).
				OnClick(func() { s.requestDeleteRecentPreset(preset) })

			paramsLabel := tr(c, "common.params")
			paramsBtn := cardGhostIconButton(c, remixicon.SlidersHorizontal, paramsLabel)
			if entry.memBlocked || selected {
				paramsBtn = recentEmphasizedParamsButton(c, paramsLabel, selected)
			}
			paramsBtn.Label(paramsLabel + " · " + preset.Model).
				OnClick(func() { s.openServiceParamsDrawerForPreset(preset) })

			launchIcon := pick(entry.siblingRunning, remixicon.RotateCw, remixicon.Play)
			launchLabel := tr(c, pick(entry.siblingRunning, "services.recent.action.switch_restart", "common.start"))
			disabledReason := s.recentLaunchDisabledReason(c, entry, canLaunchBase, preparing)
			iconButtonWithTooltip(c, disabledReason, func() ui.Element {
				return cardPrimaryIconButton(c, launchIcon, pick(disabledReason == "", launchLabel, "")).
					Label(launchLabel + " · " + preset.Model).Disabled(!canLaunch)
			}).OnClick(func() {
				s.startFromPresetWithRestart(preset, pick(entry.siblingRunning, entry.runningSvc.ServiceID, ""))
			})
		})
	})
}

func (s *viewState) renderRecentMetadataRow(c *ui.Context, entry recentServiceEntry, agoLabel string, compact bool) (ui.Element, string, string) {
	t := tokens(c)
	preset := entry.preset
	var tailEl ui.Element
	var tailText, joined string
	hWrap(c, 5, func() {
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
					"remaining", fmt.Sprintf("%.1f", entry.budget.RemainingGB)), true)
			} else if entry.budget.Known && entry.budget.EstimatedGB > 0 {
				recentMetaChip(c, trf(c, "services.recent.chip.memory_est", "est", fmt.Sprintf("%.1f", entry.budget.EstimatedGB)), false)
			}
		}

		var tailParts []string
		tailColor := t.Color.FgSecondary
		switch {
		case !entry.modelAvailable:
			tailParts = appendNonEmpty(tailParts, strings.TrimSpace(preset.Engine))
		case entry.siblingRunning:
			tailParts = append(tailParts, tr(c, "services.recent.sibling_running"))
			tailColor = t.Color.Success.Fg
		case !entry.memBlocked:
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
			joined = strings.Join(tailParts, " · ")
			tailText = "· " + joined
			tailEl = truncTextNoFocus(c, tailText, t.Type.Caption, 400, tailColor, true, false).MaxWidthPercent(100)
		}
	}).MinWidth(0)
	return tailEl, tailText, joined
}

func recentMetaChip(c *ui.Context, label string, danger bool) {
	t := tokens(c)
	bg := pick(danger, t.Color.Danger.SubtleBg, t.Color.Sunken)
	fg := pick(danger, t.Color.Danger.Fg, t.Color.FgSecondary)
	chip := ui.Row(c).Shrink(0).MaxWidthPercent(100).MinWidth(0).AlignSelf(ui.Center).AlignItems(ui.Center).
		MinHeight(max(float32(18), c.Theme().Rem(1.4))).Padding(1, 5).Radius(t.Radius.XS).Background(bg)
	if c.Preferences().HighContrast {
		chip.Border(1, pick(danger, t.Color.Danger.Border, t.Color.BorderDefault))
	}
	var txt ui.Element
	chip.Children(func() {
		txt = ui.Text(c, label).FontSize(t.Type.ShellLabel).FontFeatures("tnum").TextColor(fg).MinWidth(0).SingleLine()
		if danger {
			txt.Bold()
		}
	})
	tooltipOnParentIfTruncated(c, chip, txt, label, label, t.Type.ShellLabel, pick(danger, 700, 400))
}

func recentEmphasizedParamsButton(c *ui.Context, label string, selected bool) ui.Element {
	t := tokens(c)
	border := pick(selected, t.Color.Accent.Alpha(.38), t.Color.BorderStrong)
	fg := pick(selected, t.Color.Accent, t.Color.FgPrimary)
	bg := pick(selected, t.Color.AccentSubtleBg, t.Color.Surface)
	return cardSquareIconButton(c, remixicon.SlidersHorizontal, label, cardSquareButtonStyle{
		iconSize: 14, bg: bg, hoverBg: t.Color.SurfaceHover, pressedBg: t.Color.SurfacePressed,
		border: border, hoverBorder: t.Color.BorderStrong, pressedBorder: t.Color.BorderStrong,
		fg: fg, hoverFg: fg,
	})
}

func recentVisibleDangerIconButton(c *ui.Context, icon func() *ui.SVG, label string) ui.Element {
	t, theme := tokens(c), c.Theme()
	danger := t.State.Danger
	return cardSquareIconButton(c, icon, label, cardSquareButtonStyle{
		iconSize: 14, bg: t.Color.Surface, hoverBg: theme.Surface.Mix(danger, .14), pressedBg: theme.Surface.Mix(danger, .24),
		border: t.Color.BorderDefault, hoverBorder: danger.Alpha(.48), pressedBorder: danger.Alpha(.68),
		fg: t.Color.FgSecondary, hoverFg: danger,
	})
}
