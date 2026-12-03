package pages

import (
	"cmp"
	"fmt"
	"slices"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/components"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/icons/remixicon"
	"inferyard/studio/internal/l10n"
)

func sweepRecordTitleFor(c *ui.Context, rec core.SweepRecord) string {
	if rec.IsCombo() {
		return l10n.Tf(contextLocale(c), "sweep.combo.title", "engines", len(rec.Combo.Engines), "models", len(rec.Combo.Models))
	}
	return rec.Base.Model + " · " + rec.Base.Engine
}

func sweepRecordTitle(rec core.SweepRecord) string {
	return sweepRecordTitleFor(nil, rec)
}

// sweepItemParamSummary lists the tuned values in family axis order; round-1 combos read as default parameters.
func sweepItemParamSummaryFor(c *ui.Context, rec core.SweepRecord, it core.SweepItem) string {
	if len(it.Values) == 0 {
		if rec.IsCombo() {
			return l10n.T(contextLocale(c), "sweep.combo.default_params")
		}
		return ""
	}
	var parts []string
	for _, field := range core.SweepAxesForFamily(cmp.Or(it.Family, rec.Family)) {
		if v, ok := it.Values[field]; ok {
			parts = append(parts, sweepAxisLabelFor(c, field)+": "+sweepValueSummaryFor(c, field, v))
		}
	}
	return strings.Join(parts, " · ")
}

func sweepItemParamSummary(rec core.SweepRecord, it core.SweepItem) string {
	return sweepItemParamSummaryFor(nil, rec, it)
}

// sweepRound1Order shows round 1 in ranking order once promotion is frozen, unranked rows after in plan order.
func sweepRound1Order(rec core.SweepRecord, round1 []core.SweepItem) []core.SweepItem {
	if rec.Combo.PromotedAt == "" {
		return round1
	}
	metric := cmp.Or(rec.Combo.PromotedSpeedMetric, core.SweepSpeedOutput)
	r := core.RankSweepItemsBy(rec.Items, rec.SpeedFloorTPS, metric, func(it core.SweepItem) bool { return it.Round == 1 })
	pos := map[int]int{}
	for i, idx := range append(r.Qualified, r.BelowFloor...) {
		pos[idx] = i + 1
	}
	out := slices.Clone(round1)
	slices.SortStableFunc(out, func(a, b core.SweepItem) int {
		pa, pb := pos[a.Index], pos[b.Index]
		switch {
		case pa == 0 && pb == 0:
			return 0
		case pa == 0:
			return 1
		case pb == 0:
			return -1
		}
		return pa - pb
	})
	return out
}

func sweepItemCombo(it core.SweepItem) string { return it.Request.Engine + " · " + it.Request.Model }

// focusSweepItem selects the item's row and marks its detail panel for one-shot scroll/focus reveal.
func (s *viewState) focusSweepItem(rec core.SweepRecord, it core.SweepItem, save bool) {
	r := s.sweepResultUI()
	table := &r.table
	if rec.IsCombo() && it.Round != 1 {
		table = &r.table2
	}
	table.selectedKey = it.Index
	r.revealItemIndex = it.Index
	if save {
		r.saveItemIndex = it.Index
		r.saveNameDraft = sweepDefaultPresetName(rec.ID)
		r.saveConfirmOverwrite, r.saveError = false, ""
	}
}

func sweepTableHasSelectedItem(table *pageTableState, items []core.SweepItem, itemIndex int) bool {
	if table == nil {
		return false
	}
	if table.selectedKey != nil {
		return table.selectedKey == itemIndex
	}
	if table.Selected != nil && *table.Selected >= 0 && *table.Selected < len(items) {
		return items[*table.Selected].Index == itemIndex
	}
	return false
}

func (s *viewState) renderSweepRecommendation(c *ui.Context, rec core.SweepRecord) {
	rc := rec.Recommendation
	if rc == nil {
		return
	}
	if rc.Index == nil {
		s.renderSweepNoQualifiedBanner(c, rec, rc)
		return
	}
	it, ok := rec.ItemByIndex(*rc.Index)
	if !ok {
		return
	}
	t := tokens(c)
	r := s.sweepResultUI()
	okScale := stateScale(c, stateSuccess)

	borderW := t.Card.Edge
	borderColor := okScale.Border
	if c.Preferences().HighContrast {
		borderW = 1.5
		borderColor = okScale.Solid
	}
	cardEl := ui.Column(c.Key("sweep-recommend-card")).FillWidth().MinWidth(0).Gap(0).
		Radius(t.Radius.Surface).Background(t.Color.Surface).Border(borderW, borderColor).Clip()
	applyShadow(cardEl, t.Elevation.XS)

	cardEl.Children(func() {
		// Tinted semantic header band with recommendation rationale and labeled primary actions.
		ui.Row(c).FillWidth().Wrap().AlignItems(ui.Center).Gap(t.Density.Row).
			Padding(10, t.Card.PaddingX).Background(okScale.SubtleBg).Children(func() {
			ui.Row(c).Grow(1).MinWidth(200).Wrap().AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
				components.Icon(c, remixicon.CircleCheck).Size(15, 15).TextColor(semanticAccentColor(c, okScale)).Shrink(0).Role(ui.RoleNone)
				ui.Text(c, tr(c, "sweep.recommend.title")).FontWeight(600).FontSize(t.Type.Section).TextColor(okScale.Fg).SingleLine()
				inlineBadge(c, fmt.Sprintf("#%d", it.Index+1), stateSuccess, badgeOptions{Size: sizeSM, Style: badgeOutline})
				ui.Text(c, tr(c, "sweep.recommend.reason."+rc.Reason)).FontSize(t.Type.Caption).TextColor(t.Color.FgSecondary)
			})
			studioTooltipGroup(c, ui.Row(c).Shrink(0).AlignItems(ui.Center).Gap(t.Density.Row), func() {
				if it.ReportPath != "" {
					if tactileLabeledButton(c, labeledActionSecondary, remixicon.Eye, tr(c, "sweep.action.view_report")).Clicked() {
						s.openSweepReport(rec.ID, it.ReportPath)
					}
				}
				if tactileLabeledButton(c, labeledActionPrimary, remixicon.FolderPlus, tr(c, "sweep.action.save_preset")).Clicked() {
					s.focusSweepItem(rec, it, true)
				}
			})
		})
		ui.Box(c).FillWidth().Height(1).Background(okScale.Border.Alpha(.55))

		ui.Column(c).FillWidth().MinWidth(0).Gap(t.Density.Stack).Padding(t.Card.PaddingY, t.Card.PaddingX).Children(func() {
			// Winner identity block: model hero title + engine pill + individual parameter chips.
			ui.Row(c).FillWidth().MinWidth(0).AlignItems(ui.Center).Gap(t.Density.Stack).Children(func() {
				modelIconBox(c, s.modelIconHint(it.Request.Model), 36, t.Radius.Control)
				ui.Column(c).Grow(1).MinWidth(0).Gap(4).Children(func() {
					modelEl := ui.Text(c, it.Request.Model).FontWeight(600).FontSize(t.Type.CardTitle).
						TextColor(t.Color.FgPrimary).SingleLine().TruncateMiddle()
					reportTruncatedTooltip(c, modelEl, it.Request.Model, it.Request.Model, t.Type.CardTitle, 600)
					ui.Row(c).FillWidth().Wrap().AlignItems(ui.Center).Gap(6).Children(func() {
						s.enginePill(c, it.Request.Engine)
						renderSweepParamChips(c, rec, it, false)
					})
				})
			})

			// Equal-width 3-column metrics strip aligned with table column order: Pass Rate | Speed | Peak Memory.
			s.renderSweepRecommendMetrics(c, rec, it, okScale)

			// Compact single-line collapsible startup command bar with one-click copy and expand.
			if len(it.Command) > 0 {
				cmdLine := formatShellCommand(it.Command, strings.EqualFold(rec.Hardware.OS, "windows"))
				s.renderSweepCollapsibleCommandBar(c, "sweep-recommend-cmd", cmdLine, &r.recommendCmdExpanded)
			}
		})
	})
}

func (s *viewState) renderSweepRecommendMetrics(c *ui.Context, rec core.SweepRecord, it core.SweepItem, okScale stateColorScale) {
	t := tokens(c)
	pass := summarizeSweepPassRate(c, it.Metrics)
	speedLabel := sweepSpeedTitleFor(c, core.SweepDisplayMetric(rec))
	speedVal := formatSweepSpeed(it.Metrics, core.SweepDisplayMetric(rec))
	memVal := formatSweepPeakMemory(it.Metrics)
	floorNote := trf(c, "sweep.result.floor", "tps", reportDecimal(rec.SpeedFloorTPS))

	passCell := func() {
		ui.Column(c).Grow(1).Basis(0).MinWidth(0).Gap(5).Padding(12, 16).Children(func() {
			ui.Text(c, tr(c, "sweep.table.col.pass_rate")).FontSize(t.Type.ShellLabel).TextColor(t.Color.FgTertiary).SingleLine()
			ui.Row(c).AlignItems(ui.Center).Gap(6).Children(func() {
				if pass.hasValue {
					ui.Box(c).Size(7, 7).Radius(t.Radius.Full).Shrink(0).Background(pass.dot)
				}
				valColor := t.Color.FgPrimary
				if !pass.hasValue {
					valColor = t.Color.FgTertiary
				}
				ui.Text(c, pass.primary).FontWeight(600).FontSize(t.Type.Metric).FontFeatures("tnum").
					TextColor(valColor).SingleLine().Selectable()
				if pass.counts != "" {
					ui.Text(c, "("+pass.counts+")").FontSize(t.Type.Caption).FontFeatures("tnum").
						TextColor(t.Color.FgSecondary).Padding(3, 0, 0, 0).SingleLine().Selectable()
				}
			})
			if pass.complete {
				reportRatioBar(c, pass.ratio, 132, 4, pass.dot)
			}
		})
	}
	speedCell := func() {
		ui.Column(c).Grow(1).Basis(0).MinWidth(0).Gap(4).Padding(12, 16).Children(func() {
			ui.Text(c, speedLabel).FontSize(t.Type.ShellLabel).TextColor(t.Color.FgTertiary).SingleLine()
			valColor := okScale.Fg
			if speedVal == "—" {
				valColor = t.Color.FgTertiary
			}
			ui.Text(c, speedVal).Bold().FontSize(t.Type.Metric).FontFeatures("tnum").TextColor(valColor).SingleLine().Selectable()
			ui.Text(c, floorNote).FontSize(t.Type.ShellLabel).FontFeatures("tnum").TextColor(t.Color.FgTertiary).SingleLine()
		})
	}
	memCell := func() {
		ui.Column(c).Grow(1).Basis(0).MinWidth(0).Gap(4).Padding(12, 16).Children(func() {
			ui.Text(c, tr(c, "sweep.table.col.peak_memory")).FontSize(t.Type.ShellLabel).TextColor(t.Color.FgTertiary).SingleLine()
			valColor := t.Color.FgPrimary
			if memVal == "—" {
				valColor = t.Color.FgTertiary
			}
			ui.Text(c, memVal).FontWeight(600).FontSize(t.Type.Metric).FontFeatures("tnum").TextColor(valColor).SingleLine().Selectable()
		})
	}

	winW, _ := c.Size()
	if (winW > 0 && winW < 760) || c.Preferences().TextScale > 1 {
		cardInsetWell(c, ui.Column(c).FillWidth().MinWidth(0).Gap(0)).Children(func() {
			passCell()
			cardDivider(c)
			speedCell()
			cardDivider(c)
			memCell()
		})
		return
	}
	cardInsetWell(c, ui.Row(c).FillWidth().MinWidth(0).AlignItems(ui.Stretch).Gap(0)).Children(func() {
		passCell()
		cardVerticalDivider(c)
		speedCell()
		cardVerticalDivider(c)
		memCell()
	})
}

func (s *viewState) renderSweepNoQualifiedBanner(c *ui.Context, rec core.SweepRecord, rc *core.SweepRecommendation) {
	t := tokens(c)
	r := s.sweepResultUI()
	warnScale := stateScale(c, stateWarning)
	actScale := stateScale(c, stateActive)
	var round1Items, round2Items []core.SweepItem
	if rec.IsCombo() {
		for _, item := range rec.Items {
			if item.Round == 1 {
				round1Items = append(round1Items, item)
			} else {
				round2Items = append(round2Items, item)
			}
		}
		round1Items = sweepRound1Order(rec, round1Items)
	} else {
		round1Items = rec.Items
	}
	noticeBanner(c, noticeBannerOptions{
		Kind:    stateWarning,
		Size:    bannerCompact,
		Title:   tr(c, "sweep.recommend.none_title"),
		Message: trf(c, "sweep.recommend.none_message", "tps", reportDecimal(rec.SpeedFloorTPS)),
		Details: func() {
			if len(rc.Nearest) == 0 {
				return
			}
			ui.Text(c, tr(c, "sweep.recommend.nearest")).FontSize(t.Type.Caption).TextColor(t.Color.FgSecondary)
			ui.Column(c).FillWidth().Gap(t.Density.Tight).Children(func() {
				for _, idx := range rc.Nearest {
					it, ok := rec.ItemByIndex(idx)
					if !ok {
						continue
					}
					itCopy := it
					selected := sweepTableHasSelectedItem(&r.table, round1Items, itCopy.Index)
					if rec.IsCombo() && itCopy.Round != 1 {
						selected = sweepTableHasSelectedItem(&r.table2, round2Items, itCopy.Index)
					}
					metaParts := []string{itCopy.Request.Engine}
					if p := sweepItemParamSummaryFor(c, rec, itCopy); p != "" && len(itCopy.Values) > 0 {
						metaParts = append(metaParts, p)
					}
					metaText := strings.Join(metaParts, " · ")
					speedText := formatSweepSpeed(itCopy.Metrics, core.SweepDisplayMetric(rec))
					pass := summarizeSweepPassRate(c, itCopy.Metrics)
					rowLabel := fmt.Sprintf("#%d · %s · %s · %s", itCopy.Index+1, itCopy.Request.Model, metaText, speedText)
					row := ui.ButtonBase(c.Key(fmt.Sprintf("sweep-nearest-%d", itCopy.Index))).Label(rowLabel).
						AccessSelected(selected).
						FillWidth().AlignItems(ui.Center).Gap(t.Density.Row).
						Padding(t.Density.Tight+2, t.Density.Row).Radius(t.Radius.Control)
					switch {
					case selected:
						border := actScale.Border
						if c.Preferences().HighContrast {
							border = actScale.Solid
						}
						row.Background(actScale.SubtleBg).Border(1, border)
					case row.Hovered():
						row.Background(t.Color.SurfaceHover).Border(1, t.Color.BorderStrong)
					default:
						row.Background(t.Color.Surface).Border(1, t.Color.BorderSubtle)
					}
					if row.Clicked() {
						s.focusSweepItem(rec, itCopy, false)
					}
					row.Children(func() {
						idxKind := stateNeutral
						if selected {
							idxKind = stateActive
						}
						inlineBadge(c, fmt.Sprintf("#%d", itCopy.Index+1), idxKind, badgeOptions{Size: sizeSM, Style: badgeOutline})
						modelIconBox(c, s.modelIconHint(itCopy.Request.Model), 20, t.Radius.SM)
						ui.Row(c).Grow(1).MinWidth(0).AlignItems(ui.Center).Gap(6).Children(func() {
							mdl := ui.Text(c, itCopy.Request.Model).FontWeight(600).FontSize(t.Type.Caption).
								TextColor(t.Color.FgPrimary).Shrink(0).SingleLine()
							if selected {
								mdl.Bold()
							}
							metaEl := ui.Text(c, "· "+metaText).FontSize(t.Type.Caption).FontFeatures("tnum").
								TextColor(t.Color.FgSecondary).Grow(1).MinWidth(0).SingleLine().TruncateMiddle()
							reportTruncatedTooltip(c, metaEl, metaText, metaText, t.Type.Caption, 400)
						})
						if pass.hasValue {
							ui.Text(c, pass.primary).FontSize(t.Type.Caption).FontFeatures("tnum").
								TextColor(t.Color.FgSecondary).Shrink(0).SingleLine()
						}
						ui.Text(c, speedText).Bold().FontSize(t.Type.Caption).FontFeatures("tnum").
							TextColor(warnScale.Fg).Shrink(0).SingleLine()
					})
				}
			})
		},
	})
}

func (s *viewState) renderSweepComboTables(c *ui.Context, rec core.SweepRecord) {
	t := tokens(c)
	r := s.sweepResultUI()
	var round1, round2 []core.SweepItem
	for _, it := range rec.Items {
		if it.Round == 1 {
			round1 = append(round1, it)
		} else {
			round2 = append(round2, it)
		}
	}
	round1 = sweepRound1Order(rec, round1)
	promoted := rec.Combo.Promoted
	rank := func(it core.SweepItem) int {
		if it.Parent == nil {
			return len(promoted)
		}
		if i := slices.Index(promoted, *it.Parent); i >= 0 {
			return i
		}
		return len(promoted)
	}
	slices.SortStableFunc(round2, func(a, b core.SweepItem) int { return rank(a) - rank(b) })

	s.renderSweepTableSection(c, rec, sweepTableRound1, remixicon.Layers, tr(c, "sweep.combo.round1_title"), round1, promoted, &r.table)

	showRound2Pending := len(round2) == 0 && rec.Combo.PromotedAt == "" && rec.State == core.SweepStateRunning
	collapseReveal(c, "sweep-combo-r2-pending-"+rec.ID, showRound2Pending, 0, func() {
		applyMaterial(c, ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(t.Density.Row).
			Padding(t.Density.Row, t.Density.Stack), materialSunken).Children(func() {
			components.Icon(c, remixicon.Clock).Size(14, 14).TextColor(t.Color.FgSecondary).Shrink(0)
			ui.Text(c, tr(c, "sweep.combo.round2_pending")).FontSize(t.Type.Caption).TextColor(t.Color.FgSecondary)
		})
	})

	collapseReveal(c, "sweep-combo-r2-table-"+rec.ID, len(round2) > 0, 0, func() {
		s.renderSweepTableSection(c, rec, sweepTableRound2, remixicon.SlidersHorizontal, tr(c, "sweep.combo.round2_title"), round2, nil, &r.table2)
	})
}
