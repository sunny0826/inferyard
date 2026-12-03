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
	if table.selectedKey == itemIndex {
		return true
	}
	if table.selectedKey == nil && len(items) > 0 && (table.Selected == nil || *table.Selected < 0 || *table.Selected >= len(items)) {
		return items[0].Index == itemIndex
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
	t := tokens(c)
	r := s.sweepResultUI()
	if rc.Index == nil {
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
						desc := sweepItemCombo(itCopy)
						if p := sweepItemParamSummaryFor(c, rec, itCopy); p != "" && len(itCopy.Values) > 0 {
							desc += " · " + p
						}
						speedText := formatSweepSpeed(itCopy.Metrics, core.SweepDisplayMetric(rec))
						rowLabel := fmt.Sprintf("#%d · %s · %s", itCopy.Index+1, desc, speedText)
						row := ui.ButtonBase(c.Key(fmt.Sprintf("sweep-nearest-%d", itCopy.Index))).Label(rowLabel).
							AccessSelected(selected).
							FillWidth().AlignItems(ui.Center).Gap(t.Density.Row).
							Padding(t.Density.Tight+1, t.Density.Row).Radius(t.Radius.Control)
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
							txt := ui.Text(c, desc).FontSize(t.Type.Caption).FontFeatures("tnum").TextColor(t.Color.FgPrimary).Grow(1).MinWidth(0).SingleLine()
							if selected {
								txt.Bold()
							}
							studioTooltipIfTruncated(c, txt, desc, desc, t.Type.Caption, selected)
							ui.Text(c, speedText).Bold().FontSize(t.Type.Caption).FontFeatures("tnum").TextColor(warnScale.Fg).SingleLine()
						})
					}
				})
			},
		})
		return
	}
	it, ok := rec.ItemByIndex(*rc.Index)
	if !ok {
		return
	}
	okScale := stateScale(c, stateSuccess)
	cardEl := ui.Column(c.Key("sweep-recommend-card")).FillWidth().MinWidth(0).Gap(t.Density.Stack).
		Padding(t.Card.PaddingY, t.Card.PaddingX).Radius(t.Radius.Surface).
		Background(t.Color.Surface).Border(1.5, okScale.Border)
	applyShadow(cardEl, t.Elevation.MD)
	cardEl.Children(func() {
		ui.Row(c).FillWidth().Wrap().AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
			ui.Row(c).Grow(1).MinWidth(200).Wrap().AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
				ui.Box(c).Size(24, 24).Radius(t.Radius.Full).Shrink(0).
					Background(okScale.SubtleBg).Border(1, okScale.Border).
					AlignItems(ui.Center).Justify(ui.Center).Children(func() {
					components.Icon(c, remixicon.CircleCheck).Size(14, 14).TextColor(okScale.Fg)
				})
				heading(c, tr(c, "sweep.recommend.title"), 2)
				inlineBadge(c, fmt.Sprintf("#%d", it.Index+1), stateSuccess, badgeOptions{Size: sizeSM, Style: badgeSoft})
				ui.Text(c, tr(c, "sweep.recommend.reason."+rc.Reason)).FontSize(t.Type.Caption).TextColor(t.Color.FgSecondary)
			})
			studioTooltipGroup(c, ui.Row(c).Shrink(0).AlignItems(ui.Center).Gap(t.Density.Row), func() {
				if it.ReportPath != "" {
					if outlineIconButton(c, remixicon.Eye, tr(c, "sweep.action.view_report")).Clicked() {
						s.openSweepReport(rec.ID, it.ReportPath)
					}
				}
				if primaryIconButton(c, remixicon.FolderPlus, tr(c, "sweep.action.save_preset")).Clicked() {
					s.focusSweepItem(rec, it, true)
				}
			})
		})

		ui.Row(c).FillWidth().Wrap().AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
			modelIconBox(c, s.modelIconHint(it.Request.Model), 26, t.Radius.SM)
			ui.Text(c, it.Request.Model).Bold().FontSize(t.Type.Body).TextColor(t.Color.FgPrimary)
			s.enginePill(c, it.Request.Engine)
			if p := sweepItemParamSummaryFor(c, rec, it); p != "" {
				inlineBadge(c, p, stateNeutral, badgeOptions{Size: sizeSM, Style: badgeOutline})
			}
		})

		speedLabel := sweepSpeedTitleFor(c, core.SweepDisplayMetric(rec))
		speedVal := formatSweepSpeed(it.Metrics, core.SweepDisplayMetric(rec))
		renderMetricCol := func(label, val string, valColor ui.Color) {
			ui.Column(c).Grow(1).MinWidth(140).Gap(2).Children(func() {
				ui.Text(c, label).FontSize(t.Type.ShellLabel).TextColor(t.Color.FgTertiary).SingleLine()
				ui.Text(c, val).Bold().FontSize(t.Type.Metric).FontFeatures("tnum").TextColor(valColor).SingleLine().Selectable()
			})
		}
		cardInsetWell(c, ui.Row(c).FillWidth().Wrap().AlignItems(ui.Stretch).Padding(12, 16).Gap(t.Density.Section)).Children(func() {
			renderMetricCol(speedLabel, speedVal, okScale.Fg)
			if !compactLayout(c) {
				cardVerticalDivider(c)
			}
			renderMetricCol(tr(c, "sweep.table.col.pass_rate"), formatSweepPassRate(it.Metrics), t.Color.FgPrimary)
			if !compactLayout(c) {
				cardVerticalDivider(c)
			}
			renderMetricCol(tr(c, "sweep.table.col.peak_memory"), formatSweepPeakMemory(it.Metrics), t.Color.FgPrimary)
		})

		if len(it.Command) > 0 {
			cmdLine := formatShellCommand(it.Command, strings.EqualFold(rec.Hardware.OS, "windows"))
			s.renderSweepCommandBar(c, "sweep-recommend-cmd", cmdLine, false)
		}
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

	cellColor := func(it core.SweepItem) ui.Color {
		if it.Status == core.SweepItemExcluded {
			return t.Color.FgTertiary
		}
		return t.Color.FgPrimary
	}

	idxRem, engMin, mdlMin, comboMin, paramMin := float32(4.8), float32(10.0), float32(12.0), float32(11.0), float32(11.0)
	if compactLayout(c) {
		idxRem, engMin, mdlMin, comboMin, paramMin = 4.0, 6.8, 8.0, 7.4, 7.4
	}
	cols1 := append([]ui.TableColumn{
		{Title: "#", Width: sweepRem(c, idxRem), Fixed: true},
		{Title: tr(c, "sweep.combo.col.engine"), Width: 0, MinWidth: sweepRem(c, engMin)},
		{Title: tr(c, "sweep.combo.col.model"), Width: 0, MinWidth: sweepRem(c, mdlMin)},
	}, sweepMetricColumnsFor(c, rec)...)
	s.renderSweepTable(c, rec, remixicon.Layers, tr(c, "sweep.combo.round1_title"), round1, cols1, &r.table, func(it core.SweepItem, col int) {
		fg := cellColor(it)
		switch col {
		case 0:
			sweepIndexCell(c, rec, it)
		case 1:
			ui.Row(c).AlignItems(ui.Center).Gap(t.Density.Tight + 1).MinWidth(0).Children(func() {
				engineIconBox(c, s.engineIconHint(it.Request.Engine), 18, t.Radius.SM)
				ui.Text(c, it.Request.Engine).FontSize(t.Type.Caption).FontFeatures("tnum").TextColor(fg).SingleLine().Grow(1).MinWidth(0)
			})
		case 2:
			ui.Row(c).AlignItems(ui.Center).Gap(t.Density.Tight + 1).MinWidth(0).Children(func() {
				modelIconBox(c, s.modelIconHint(it.Request.Model), 18, t.Radius.SM)
				ui.Text(c, it.Request.Model).FontSize(t.Type.Caption).FontFeatures("tnum").TextColor(fg).SingleLine().MinWidth(0)
				if slices.Contains(promoted, it.Index) {
					inlineBadge(c, tr(c, "sweep.combo.promoted"), stateSuccess, badgeOptions{Size: sizeSM, Style: badgeOutline})
				}
			})
		default:
			s.renderSweepMetricCell(c, rec, it, col-3)
		}
	})

	showRound2Pending := len(round2) == 0 && rec.Combo.PromotedAt == "" && rec.State == core.SweepStateRunning
	collapseReveal(c, "sweep-combo-r2-pending-"+rec.ID, showRound2Pending, 0, func() {
		applyMaterial(c, ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(t.Density.Row).
			Padding(t.Density.Row, t.Density.Stack), materialSunken).Children(func() {
			components.Icon(c, remixicon.Clock).Size(14, 14).TextColor(t.Color.FgSecondary).Shrink(0)
			ui.Text(c, tr(c, "sweep.combo.round2_pending")).FontSize(t.Type.Caption).TextColor(t.Color.FgSecondary)
		})
	})

	collapseReveal(c, "sweep-combo-r2-table-"+rec.ID, len(round2) > 0, 0, func() {
		cols2 := append([]ui.TableColumn{
			{Title: "#", Width: sweepRem(c, idxRem), Fixed: true},
			{Title: tr(c, "sweep.combo.col.combo"), Width: 0, MinWidth: sweepRem(c, comboMin)},
			{Title: tr(c, "sweep.combo.col.params"), Width: 0, MinWidth: sweepRem(c, paramMin)},
		}, sweepMetricColumnsFor(c, rec)...)
		s.renderSweepTable(c, rec, remixicon.SlidersHorizontal, tr(c, "sweep.combo.round2_title"), round2, cols2, &r.table2, func(it core.SweepItem, col int) {
			fg := cellColor(it)
			switch col {
			case 0:
				sweepIndexCell(c, rec, it)
			case 1:
				ui.Row(c).AlignItems(ui.Center).Gap(t.Density.Tight + 1).MinWidth(0).Children(func() {
					modelIconBox(c, s.modelIconHint(it.Request.Model), 18, t.Radius.SM)
					ui.Text(c, sweepItemCombo(it)).FontSize(t.Type.Caption).FontFeatures("tnum").TextColor(fg).SingleLine().Grow(1).MinWidth(0)
				})
			case 2:
				ui.Text(c, sweepItemParamSummaryFor(c, rec, it)).FontSize(t.Type.Caption).FontFeatures("tnum").TextColor(fg).SingleLine()
			default:
				s.renderSweepMetricCell(c, rec, it, col-3)
			}
		})
	})
}
