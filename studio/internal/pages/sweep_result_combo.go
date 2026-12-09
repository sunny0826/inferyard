package pages

import (
	"cmp"
	"fmt"
	"slices"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/components"
	"inferyard/studio/internal/core"
	remixicon "inferyard/studio/internal/icons/kubai"
	"inferyard/studio/internal/l10n"
)

func sweepRecordTitleFor(c *ui.Context, rec core.SweepRecord) string {
	if rec.IsCombo() {
		return l10n.Tf(contextLocale(c), "sweep.combo.title", "engines", len(rec.Combo.Engines), "models", len(rec.Combo.Models))
	}
	return rec.Base.Model + " · " + rec.Base.Engine
}

func sweepRecordTitle(rec core.SweepRecord) string { return sweepRecordTitleFor(nil, rec) }

func sweepItemParamSummaryFor(c *ui.Context, rec core.SweepRecord, it core.SweepItem) string {
	if len(it.Values) == 0 {
		return pick(rec.IsCombo(), l10n.T(contextLocale(c), "sweep.combo.default_params"), "")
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

func sweepRound1Order(rec core.SweepRecord, round1 []core.SweepItem) []core.SweepItem {
	if rec.Combo.PromotedAt == "" {
		return round1
	}
	r := core.RankSweepItemsBy(rec.Items, rec.SpeedFloorTPS, cmp.Or(rec.Combo.PromotedSpeedMetric, core.SweepSpeedOutput), func(it core.SweepItem) bool { return it.Round == 1 })
	pos := map[int]int{}
	for i, idx := range append(r.Qualified, r.BelowFloor...) {
		pos[idx] = i + 1
	}
	out := slices.Clone(round1)
	slices.SortStableFunc(out, func(a, b core.SweepItem) int {
		pa, pb := pos[a.Index], pos[b.Index]
		if pa == 0 || pb == 0 {
			return pick(pa == pb, 0, pick(pa == 0, 1, -1))
		}
		return pa - pb
	})
	return out
}

func sweepItemCombo(it core.SweepItem) string { return it.Request.Engine + " · " + it.Request.Model }

func (s *viewState) focusSweepItem(rec core.SweepRecord, it core.SweepItem, save bool) {
	r := s.sweepResultUI()
	table := pick(rec.IsCombo() && it.Round != 1, &r.table2, &r.table)
	table.selectedKey, r.revealItemIndex = it.Index, it.Index
	if save {
		r.saveItemIndex, r.saveNameDraft, r.saveConfirmOverwrite, r.saveError = it.Index, sweepDefaultPresetName(rec.ID), false, ""
	}
}

func sweepTableHasSelectedItem(table *pageTableState, itemIndex int) bool {
	return table != nil && table.selectedKey != nil && table.selectedKey == itemIndex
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
	t, r, okScale := tokens(c), s.sweepResultUI(), stateScale(c, stateSuccess)
	hc := c.Preferences().HighContrast
	cardEl := ui.Column(c.Key("sweep-recommend-card")).FillWidth().MinWidth(0).Gap(0).
		Radius(t.Radius.Surface).Background(t.Color.Surface).
		Border(pick(hc, float32(1.5), t.Card.Edge), pick(hc, okScale.Solid, okScale.Border)).Clip()
	applyShadow(cardEl, t.Elevation.XS)

	cardEl.Children(func() {
		hWrap(c, t.Density.Row, func() {
			ui.Row(c).Grow(1).MinWidth(200).Wrap().AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
				components.Icon(c, remixicon.CircleCheck).Size(15, 15).TextColor(semanticAccentColor(c, okScale)).Shrink(0).Role(ui.RoleNone)
				ui.Text(c, tr(c, "sweep.recommend.title")).FontWeight(600).FontSize(t.Type.Section).TextColor(okScale.Fg).SingleLine()
				smBadge(c, fmt.Sprintf("#%d", it.Index+1), stateSuccess, badgeOutline)
				secondaryCaption(c, tr(c, "sweep.recommend.reason."+rc.Reason))
			})
			studioTooltipGroup(c, ui.Row(c).Shrink(0).AlignItems(ui.Center).Gap(t.Density.Row), func() {
				if it.ReportPath != "" {
					tactileLabeledButton(c, labeledActionSecondary, remixicon.Eye, tr(c, "common.action.view_report")).
						OnClick(func() { s.openSweepReport(rec.ID, it.ReportPath) })
				}
				tactileLabeledButton(c, labeledActionSecondary, remixicon.FolderPlus, tr(c, "sweep.action.save_preset")).
					OnClick(func() { s.focusSweepItem(rec, it, true) })
				tactileLabeledButton(c, labeledActionPrimary, remixicon.Play, tr(c, "common.action.run_with_config")).
					OnClick(func() { s.openServiceParamsFromSweepItem(rec, it) })
			})
		}).Padding(10, t.Card.PaddingX).Background(okScale.SubtleBg)
		ui.Box(c).FillWidth().Height(1).Background(okScale.Border.Alpha(.55))

		vStack(c, t.Density.Stack, func() {
			hRow(c, t.Density.Stack, func() {
				modelIconBox(c, s.modelIconHint(it.Request.Model), 36, t.Radius.Control)
				vGrow(c, 4, func() {
					modelEl := ui.Text(c, it.Request.Model).FontWeight(600).FontSize(t.Type.CardTitle).TextColor(t.Color.FgPrimary).SingleLine().TruncateMiddle()
					reportTruncatedTooltip(c, modelEl, it.Request.Model, it.Request.Model, t.Type.CardTitle, 600)
					hWrap(c, 6, func() {
						s.enginePill(c, it.Request.Engine)
						renderSweepParamChips(c, rec, it, false)
					})
				})
			}).MinWidth(0)

			s.renderSweepRecommendMetrics(c, rec, it, okScale)
			if len(it.Command) > 0 {
				cmdLine := formatShellCommand(it.Command, strings.EqualFold(rec.Hardware.OS, "windows"))
				s.renderSweepCollapsibleCommandBar(c, "sweep-recommend-cmd", cmdLine, &r.recommendCmdExpanded)
			}
		}).MinWidth(0).Padding(t.Card.PaddingY, t.Card.PaddingX)
	})
}

func (s *viewState) renderSweepRecommendMetrics(c *ui.Context, rec core.SweepRecord, it core.SweepItem, okScale stateColorScale) {
	t := tokens(c)
	pass := summarizeSweepPassRate(c, it.Metrics)
	speedLabel, speedVal := sweepSpeedTitleFor(c, core.SweepDisplayMetric(rec)), formatSweepSpeed(it.Metrics, core.SweepDisplayMetric(rec))
	memVal, floorNote := formatSweepPeakMemory(it.Metrics), trf(c, "sweep.result.floor", "tps", reportDecimal(rec.SpeedFloorTPS))
	metricCell := func(gap float32, label string, body func()) func() {
		return func() {
			ui.Column(c).Grow(1).Basis(0).MinWidth(0).Gap(gap).Padding(12, 16).Children(func() {
				ui.Text(c, label).FontSize(t.Type.ShellLabel).TextColor(t.Color.FgTertiary).SingleLine()
				body()
			})
		}
	}
	cells := []func(){
		metricCell(5, tr(c, "common.metric.pass_rate"), func() {
			hCenter(c, 6, func() {
				if pass.hasValue {
					ui.Box(c).Size(7, 7).Radius(t.Radius.Full).Shrink(0).Background(pass.dot)
				}
				ui.Text(c, pass.primary).FontWeight(600).FontSize(t.Type.Metric).FontFeatures("tnum").
					TextColor(pick(pass.hasValue, t.Color.FgPrimary, t.Color.FgTertiary)).SingleLine().Selectable()
				if pass.counts != "" {
					captionNum(c, "("+pass.counts+")").Padding(3, 0, 0, 0).SingleLine().Selectable()
				}
			})
			if pass.complete {
				reportRatioBar(c, pass.ratio, 132, 4, pass.dot)
			}
		}),
		metricCell(4, speedLabel, func() {
			ui.Text(c, speedVal).Bold().FontSize(t.Type.Metric).FontFeatures("tnum").
				TextColor(pick(speedVal == "—", t.Color.FgTertiary, okScale.Fg)).SingleLine().Selectable()
			ui.Text(c, floorNote).FontSize(t.Type.ShellLabel).FontFeatures("tnum").TextColor(t.Color.FgTertiary).SingleLine()
		}),
		metricCell(4, tr(c, "sweep.table.col.peak_memory"), func() {
			ui.Text(c, memVal).FontWeight(600).FontSize(t.Type.Metric).FontFeatures("tnum").
				TextColor(pick(memVal == "—", t.Color.FgTertiary, t.Color.FgPrimary)).SingleLine().Selectable()
		}),
	}
	winW, _ := c.Size()
	stacked := (winW > 0 && winW < 760) || c.Preferences().TextScale > 1
	container, div := ui.Row(c).FillWidth().MinWidth(0).AlignItems(ui.Stretch).Gap(0), cardVerticalDivider
	if stacked {
		container, div = ui.Column(c).FillWidth().MinWidth(0).Gap(0), cardDivider
	}
	cardInsetWell(c, container).Children(func() {
		for i, cell := range cells {
			if i > 0 {
				div(c)
			}
			cell()
		}
	})
}

func (s *viewState) renderSweepNoQualifiedBanner(c *ui.Context, rec core.SweepRecord, rc *core.SweepRecommendation) {
	t, r, warnScale := tokens(c), s.sweepResultUI(), stateScale(c, stateWarning)
	noticeBanner(c, noticeBannerOptions{
		Kind: stateWarning, Size: bannerCompact,
		Title: tr(c, "sweep.recommend.none_title"), Message: trf(c, "sweep.recommend.none_message", "tps", reportDecimal(rec.SpeedFloorTPS)),
		Details: func() {
			if len(rc.Nearest) == 0 {
				return
			}
			secondaryCaption(c, tr(c, "sweep.recommend.nearest"))
			vStack(c, t.Density.Tight, func() {
				for _, idx := range rc.Nearest {
					it, ok := rec.ItemByIndex(idx)
					if !ok {
						continue
					}
					itCopy := it
					selected := sweepTableHasSelectedItem(pick(rec.IsCombo() && itCopy.Round != 1, &r.table2, &r.table), itCopy.Index)
					metaParts := []string{itCopy.Request.Engine}
					if len(itCopy.Values) > 0 {
						metaParts = appendNonEmpty(metaParts, sweepItemParamSummaryFor(c, rec, itCopy))
					}
					metaText := strings.Join(metaParts, " · ")
					speedText, pass := formatSweepSpeed(itCopy.Metrics, core.SweepDisplayMetric(rec)), summarizeSweepPassRate(c, itCopy.Metrics)
					row := ui.ButtonBase(c.Key(fmt.Sprintf("sweep-nearest-%d", itCopy.Index))).
						Label(fmt.Sprintf("#%d · %s · %s · %s", itCopy.Index+1, itCopy.Request.Model, metaText, speedText)).
						AccessSelected(selected).FillWidth().AlignItems(ui.Center).Gap(t.Density.Row).
						Padding(t.Density.Tight+2, t.Density.Row).Radius(t.Radius.Control).
						OnClick(func() { s.focusSweepItem(rec, itCopy, false) })
					applySweepSelectableStyle(c, row, selected, t.Color.BorderStrong, t.Color.BorderSubtle)
					truncatedMeta := false
					row.Children(func() {
						smBadge(c, fmt.Sprintf("#%d", itCopy.Index+1), pick(selected, stateActive, stateNeutral), badgeOutline)
						modelIconBox(c, s.modelIconHint(itCopy.Request.Model), 20, t.Radius.SM)
						ui.Row(c).Grow(1).MinWidth(0).AlignItems(ui.Center).Gap(6).Children(func() {
							ui.Box(c).MinWidth(boldStableWidth(c, itCopy.Request.Model, t.Type.Caption)).Shrink(0).Children(func() {
								mdl := ui.Text(c, itCopy.Request.Model).FontWeight(600).FontSize(t.Type.Caption).TextColor(t.Color.FgPrimary).SingleLine()
								if selected {
									mdl.Bold()
								}
							})
							metaEl := captionNum(c, "· "+metaText).Grow(1).MinWidth(0).SingleLine().TruncateMiddle()
							truncatedMeta = isElementTextTruncated(c, metaEl, "· "+metaText, "· "+metaText, t.Type.Caption, 400)
						})
						if pass.hasValue {
							captionNum(c, pass.primary).Shrink(0).SingleLine()
						}
						ui.Text(c, speedText).Bold().FontSize(t.Type.Caption).FontFeatures("tnum").TextColor(warnScale.Fg).Shrink(0).SingleLine()
					})
					if truncatedMeta {
						studioTooltip(c, row, itCopy.Request.Model+" · "+metaText)
					}
				}
			})
		},
	})
}

func (s *viewState) renderSweepComboTables(c *ui.Context, rec core.SweepRecord) {
	t, r := tokens(c), s.sweepResultUI()
	var round1, round2 []core.SweepItem
	for _, it := range rec.Items {
		if it.Round == 1 {
			round1 = append(round1, it)
		} else {
			round2 = append(round2, it)
		}
	}
	round1, promoted := sweepRound1Order(rec, round1), rec.Combo.Promoted
	rank := func(it core.SweepItem) int {
		if it.Parent != nil {
			if i := slices.Index(promoted, *it.Parent); i >= 0 {
				return i
			}
		}
		return len(promoted)
	}
	slices.SortStableFunc(round2, func(a, b core.SweepItem) int { return rank(a) - rank(b) })
	s.renderSweepTableSection(c, sweepTableSectionSpec{
		rec: rec, kind: sweepTableRound1, icon: remixicon.Layers,
		title: tr(c, "sweep.combo.round1_title"), items: round1, promoted: promoted, table: &r.table,
	})

	collapseReveal(c, "sweep-combo-r2-pending-"+rec.ID, len(round2) == 0 && rec.Combo.PromotedAt == "" && rec.State == core.SweepStateRunning, 0, func() {
		applyMaterial(c, ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(t.Density.Row).Padding(t.Density.Row, t.Density.Stack), materialSunken).Children(func() {
			components.Icon(c, remixicon.Clock).Size(14, 14).TextColor(t.Color.FgSecondary).Shrink(0)
			secondaryCaption(c, tr(c, "sweep.combo.round2_pending"))
		})
	})
	collapseReveal(c, "sweep-combo-r2-table-"+rec.ID, len(round2) > 0, 0, func() {
		s.renderSweepTableSection(c, sweepTableSectionSpec{
			rec: rec, kind: sweepTableRound2, icon: remixicon.SlidersHorizontal,
			title: tr(c, "sweep.combo.round2_title"), items: round2, table: &r.table2,
		})
	})
}
