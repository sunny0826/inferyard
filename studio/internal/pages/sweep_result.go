package pages

import (
	"fmt"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/components"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/icons/remixicon"
	"inferyard/studio/internal/l10n"
)

func sweepStateKind(state string) stateKind {
	switch state {
	case core.SweepStateRunning:
		return stateActive
	case core.SweepStateCompleted:
		return stateSuccess
	case core.SweepStateInterrupted:
		return stateWarning
	default:
		return stateNeutral
	}
}

func sweepItemStateKind(status string) stateKind {
	switch status {
	case core.SweepItemRunning:
		return stateActive
	case core.SweepItemDone:
		return stateSuccess
	case core.SweepItemFailed:
		return stateDanger
	case core.SweepItemExcluded, core.SweepItemSkipped:
		return stateWarning
	default:
		return stateNeutral
	}
}

func sweepStateLabelFor(c *ui.Context, state string) string {
	return l10n.T(contextLocale(c), "sweep.state."+state)
}

func sweepItemStatusLabelFor(c *ui.Context, status string) string {
	return l10n.T(contextLocale(c), "sweep.item.status."+status)
}

func sweepIsRecommendedItem(rec core.SweepRecord, index int) bool {
	return rec.Recommendation != nil && rec.Recommendation.Index != nil && *rec.Recommendation.Index == index
}

// sweepResultView renders the live progress and final result page for an opened sweep batch.
func (s *viewState) sweepResultView(c *ui.Context) {
	t := tokens(c)
	r := s.sweepResultUI()
	if r.loadError != nil {
		errorView(c, r.loadError)
		return
	}
	rec, ok := s.findSweepRecord(r.openedID)
	if !ok {
		if s.sweepsError != nil {
			errorView(c, s.sweepsError)
			return
		}
		ui.Text(c, tr(c, "sweep.result.not_found")).FontSize(t.Type.Body).TextColor(t.Color.FgSecondary)
		return
	}

	showContinueConfirm := r.continueConfirmID == rec.ID && r.continuingID != rec.ID && len(r.continueConfirmServices) > 0
	hasRecommend := rec.Recommendation != nil
	if hasRecommend && rec.Recommendation.Index != nil {
		_, hasRecommend = rec.ItemByIndex(*rec.Recommendation.Index)
	}
	ui.Column(c.Key("sweep-result-" + rec.ID)).FillWidth().MinWidth(0).Gap(t.Density.Section).Children(func() {
		collapseReveal(c, "sweep-continue-confirm-"+rec.ID, showContinueConfirm, 0, func() {
			noticeBanner(c, noticeBannerOptions{
				Kind:    stateWarning,
				Size:    bannerCompact,
				Message: trf(c, "sweep.confirm.services", "services", strings.Join(r.continueConfirmServices, ", ")),
				Actions: func() {
					if outlineButton(c, tr(c, "common.cancel")).Clicked() {
						r.continueConfirmID = ""
						r.continueConfirmServices = nil
					}
					if primaryButton(c, tr(c, "sweep.confirm.stop_and_continue")).Disabled(s.busy || s.activeSweepID() != "" || s.sweepContinueBlocked(rec)).Clicked() {
						s.continueSweep(rec.ID, true)
					}
				},
			})
		})

		s.renderSweepSummaryCard(c, rec)
		collapseReveal(c, "sweep-recommend-"+rec.ID, hasRecommend, 0, func() {
			s.renderSweepRecommendation(c, rec)
		})
		if rec.IsCombo() {
			s.renderSweepComboTables(c, rec)
			return
		}
		s.renderSweepItemsTable(c, rec)
	})
}

func (s *viewState) renderSweepSummaryCard(c *ui.Context, rec core.SweepRecord) {
	t := tokens(c)
	done, failed, excluded, skipped, active := sweepProgressCounts(rec)
	total := len(rec.Items)
	finished := done + failed + excluded + skipped

	breakdown := trf(c, "sweep.kpi.breakdown", "failed", failed, "excluded", excluded)
	if skipped > 0 {
		breakdown = trf(c, "sweep.kpi.breakdown_skipped", "failed", failed, "excluded", excluded, "skipped", skipped)
	}

	ui.Column(c.Key("sweep-summary-"+rec.ID)).FillWidth().MinWidth(0).Gap(t.Density.CardGap).Children(func() {
		ui.Row(c).FillWidth().Wrap().AlignItems(ui.Center).Gap(t.Density.Stack).Padding(0, 2).Children(func() {
			if rec.IsCombo() {
				ui.Box(c).Size(32, 32).Radius(t.Radius.Control).Shrink(0).
					Background(t.Color.Surface).Border(1, t.Color.BorderSubtle).
					AlignItems(ui.Center).Justify(ui.Center).Children(func() {
					components.Icon(c, remixicon.Layers).Size(16, 16).TextColor(t.Color.FgSecondary)
				})
			} else {
				modelIconBox(c, s.modelIconHint(rec.Base.Model), 32, t.Radius.Control)
			}
			ui.Column(c).Grow(1).MinWidth(180).Gap(2).Children(func() {
				ui.Row(c).Wrap().AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
					heading(c, trf(c, "sweep.result.summary_title", "id", sweepShortID(rec.ID)), 2)
					inlineBadge(c, tr(c, "sweep.tab"), stateNeutral, badgeOptions{Size: sizeSM, Style: badgeOutline})
					if !rec.IsCombo() && strings.TrimSpace(rec.Base.Engine) != "" {
						s.enginePill(c, rec.Base.Engine)
					}
					if strings.TrimSpace(rec.Bundle) != "" {
						inlineBadge(c, trf(c, "sweep.bundle.summary", "bundle", rec.Bundle), stateNeutral, badgeOptions{Size: sizeSM, Style: badgeOutline})
					}
					if rec.ReasoningMode != "" {
						thinkKind := stateNeutral
						if core.NormalizeReasoningMode(rec.ReasoningMode) == core.ReasoningModeOn {
							thinkKind = stateInfo
						}
						inlineBadge(c, trf(c, "dashboard.exec.thinking_badge", "state", reasoningModeSummaryLabel(rec.ReasoningMode)), thinkKind, badgeOptions{Size: sizeSM, Style: badgeSoft})
					}
					if s.sweepResultUI().staleIDs[rec.ID] {
						inlineBadge(c, tr(c, "sweep.result.stale"), stateWarning, badgeOptions{Size: sizeSM})
					}
				})
				ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(6).Children(func() {
					components.Icon(c, remixicon.Cpu).Size(13, 13).TextColor(t.Color.FgTertiary).Shrink(0)
					ui.Text(c, sweepHardwareSummaryFor(contextLocale(c), rec.Hardware)).FontSize(t.Type.Caption).FontFeatures("tnum").TextColor(t.Color.FgSecondary).Grow(1).MinWidth(0).Selectable()
				})
			})
		})

		kpiStrip(c, []kpiStripItem{
			{
				Icon:  remixicon.CircleCheck,
				Label: tr(c, "sweep.kpi.progress"),
				Value: fmt.Sprintf("%d / %d", done, total),
				Sub:   breakdown,
			},
			{
				Icon:  remixicon.Gauge,
				Label: tr(c, "sweep.kpi.speed_floor"),
				Value: "≥ " + reportDecimal(rec.SpeedFloorTPS),
				Unit:  "tok/s",
				Sub:   sweepSpeedTitleFor(c, core.SweepDisplayMetric(rec)),
			},
			{
				Icon:  remixicon.Clock,
				Label: tr(c, "sweep.kpi.elapsed"),
				Value: sweepElapsedTextFor(contextLocale(c), rec, time.Now),
				Sub:   sweepStateLabelFor(c, rec.State),
			},
		})

		collapseReveal(c, "sweep-summary-progress-"+rec.ID, rec.State == core.SweepStateRunning && total > 0, 0, func() {
			pct := finished * 100 / total
			progLabel := trf(c, "sweep.result.progress", "finished", finished, "total", total, "remaining", active)
			applyMaterial(c, ui.Column(c).FillWidth().Gap(t.Density.Tight).Padding(12, t.Card.PaddingX), materialCard).Children(func() {
				ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
					ui.Text(c, progLabel).FontSize(t.Type.Caption).FontFeatures("tnum").TextColor(t.Color.FgSecondary).Grow(1).MinWidth(0)
					ui.Text(c, fmt.Sprintf("%d%%", pct)).Bold().FontSize(t.Type.Caption).FontFeatures("tnum").TextColor(stateColor(c, stateActive)).SingleLine()
				})
				progressBar(c, float64(finished)/float64(total), progLabel)
			})
		})
	})
}

func sweepKPITile(c *ui.Context, label, value, sub string) {
	t := tokens(c)
	applyMaterial(c, ui.Column(c).FillWidth().MinWidth(0).Gap(2).Padding(t.Density.Row, t.Density.Stack), materialSunken).Children(func() {
		ui.Text(c, label).FontSize(t.Type.Caption).TextColor(t.Color.FgSecondary).SingleLine()
		ui.Text(c, value).Bold().FontSize(t.Type.Metric).FontFeatures("tnum").TextColor(t.Color.FgPrimary).SingleLine().Selectable()
		if sub != "" {
			ui.Text(c, sub).FontSize(t.Type.Caption).FontFeatures("tnum").TextColor(t.Color.FgSecondary).SingleLine()
		}
	})
}

func sweepRem(c *ui.Context, rem float32) float32 {
	if c == nil {
		return rem * 12.48
	}
	return c.Theme().Rem(rem)
}

func sweepTableColumns(rec core.SweepRecord) []ui.TableColumn {
	return sweepTableColumnsFor(nil, rec)
}

func sweepTableColumnsFor(c *ui.Context, rec core.SweepRecord) []ui.TableColumn {
	idxRem, minAxisRem := float32(4.8), float32(7.0)
	if c != nil && compactLayout(c) {
		idxRem, minAxisRem = 4.0, 5.6
	}
	cols := make([]ui.TableColumn, 0, len(rec.Axes)+5)
	cols = append(cols, ui.TableColumn{Title: "#", Width: sweepRem(c, idxRem), Fixed: true})
	for _, axis := range rec.Axes {
		cols = append(cols, ui.TableColumn{Title: sweepAxisLabelFor(c, axis.Field), Width: 0, MinWidth: sweepRem(c, minAxisRem)})
	}
	return append(cols, sweepMetricColumnsFor(c, rec)...)
}

func sweepMetricColumnsFor(c *ui.Context, rec core.SweepRecord) []ui.TableColumn {
	loc := contextLocale(c)
	metric := core.SweepDisplayMetric(rec)
	statusW, statusMin := float32(12.2), float32(9.6)
	speedW, speedMin := float32(10.8), float32(8.8)
	passW, passMin := float32(10.0), float32(8.6)
	memW, memMin := float32(8.4), float32(7.0)
	if c != nil && compactLayout(c) {
		statusW, statusMin = 9.0, 7.8
		speedW, speedMin = 7.6, 6.8
		passW, passMin = 8.8, 7.8
		memW, memMin = 6.2, 5.6
	}
	return []ui.TableColumn{
		{Title: l10n.T(loc, "sweep.table.col.status"), Width: sweepRem(c, statusW), MinWidth: sweepRem(c, statusMin)},
		{Title: sweepSpeedTitleFor(c, metric), Width: sweepRem(c, speedW), MinWidth: sweepRem(c, speedMin)},
		{Title: l10n.T(loc, "sweep.table.col.pass_rate"), Width: sweepRem(c, passW), MinWidth: sweepRem(c, passMin)},
		{Title: l10n.T(loc, "sweep.table.col.peak_memory"), Width: sweepRem(c, memW), MinWidth: sweepRem(c, memMin)},
	}
}

func (s *viewState) renderSweepItemsTable(c *ui.Context, rec core.SweepRecord) {
	t := tokens(c)
	axisCount := len(rec.Axes)
	s.renderSweepTable(c, rec, remixicon.SlidersHorizontal, tr(c, "sweep.result.items_title"), rec.Items, sweepTableColumnsFor(c, rec), &s.sweepResultUI().table, func(it core.SweepItem, col int) {
		switch {
		case col == 0:
			sweepIndexCell(c, rec, it)
		case col <= axisCount:
			axis := rec.Axes[col-1]
			valColor := t.Color.FgPrimary
			if it.Status == core.SweepItemExcluded {
				valColor = t.Color.FgTertiary
			}
			ui.Text(c, sweepValueSummaryFor(c, axis.Field, it.Values[axis.Field])).FontSize(t.Type.Caption).FontFeatures("tnum").TextColor(valColor).SingleLine()
		default:
			s.renderSweepMetricCell(c, rec, it, col-axisCount-1)
		}
	})
}

func sweepIndexCell(c *ui.Context, rec core.SweepRecord, it core.SweepItem) {
	t := tokens(c)
	label := fmt.Sprintf("#%d", it.Index+1)
	if sweepIsRecommendedItem(rec, it.Index) {
		scale := stateScale(c, stateSuccess)
		ui.Row(c).AlignItems(ui.Center).Gap(3).Children(func() {
			components.Icon(c, remixicon.Star).Size(11, 11).TextColor(scale.Fg).Shrink(0)
			ui.Text(c, label).Bold().FontSize(t.Type.Caption).FontFeatures("tnum").TextColor(scale.Fg).SingleLine()
		})
		return
	}
	ui.Text(c, label).FontSize(t.Type.Caption).FontFeatures("tnum").TextColor(t.Color.FgSecondary).SingleLine()
}

// renderSweepMetricCell draws the shared status / speed / pass-rate / memory columns, numbered from 0.
func (s *viewState) renderSweepMetricCell(c *ui.Context, rec core.SweepRecord, it core.SweepItem, col int) {
	t := tokens(c)
	winner := sweepIsRecommendedItem(rec, it.Index)
	renderMetric := func(val string, highlight bool) {
		txt := ui.Text(c, val).FontSize(t.Type.Caption).FontFeatures("tnum").SingleLine()
		switch {
		case val == "—":
			txt.TextColor(t.Color.FgTertiary)
		case highlight:
			txt.Bold().TextColor(stateScale(c, stateSuccess).Fg)
		default:
			txt.TextColor(t.Color.FgPrimary)
		}
	}
	switch col {
	case 0:
		ui.Row(c).AlignItems(ui.Center).Gap(t.Density.Tight).Children(func() {
			inlineBadge(c, sweepItemStatusLabelFor(c, it.Status), sweepItemStateKind(it.Status), badgeOptions{Size: sizeSM, Style: badgeDot})
			if it.Exclusivity == core.ExclusivityExternal {
				inlineBadge(c, tr(c, "sweep.result.interfered"), stateWarning, badgeOptions{Size: sizeSM})
			}
			if core.SweepUnranked(it, core.SweepDisplayMetric(rec)) {
				inlineBadge(c, tr(c, "sweep.result.unranked"), stateNeutral, badgeOptions{Size: sizeSM, Style: badgeOutline})
			} else if sweepBelowFloor(rec, it) {
				inlineBadge(c, tr(c, "sweep.result.below_floor"), stateWarning, badgeOptions{Size: sizeSM, Style: badgeOutline})
			}
		})
	case 1:
		renderMetric(formatSweepSpeed(it.Metrics, core.SweepDisplayMetric(rec)), winner)
	case 2:
		renderMetric(formatSweepPassRate(it.Metrics), false)
	case 3:
		renderMetric(formatSweepPeakMemory(it.Metrics), false)
	}
}

func sweepBelowFloor(rec core.SweepRecord, it core.SweepItem) bool {
	speed := core.SweepSpeedTPS(it.Metrics, core.SweepDisplayMetric(rec))
	return it.Status == core.SweepItemDone && speed != nil && *speed < rec.SpeedFloorTPS
}

// renderSweepTable shows items inside a section card with an inset table and integrated selected-row inspector.
func (s *viewState) renderSweepTable(
	c *ui.Context,
	rec core.SweepRecord,
	icon func() *ui.SVG,
	title string,
	items []core.SweepItem,
	cols []ui.TableColumn,
	table *pageTableState,
	cell func(core.SweepItem, int),
) {
	r := s.sweepResultUI()
	trailing := func() {
		inlineBadge(c, fmt.Sprintf("%d", len(items)), stateNeutral, badgeOptions{Size: sizeSM, Style: badgeSoft})
	}
	reportSectionCard(c, icon, title, trailing, func() {
		selectableTable(table, func(i int) any { return items[i].Index }, func(i int) string { return fmt.Sprintf("#%d", items[i].Index+1) })
		applyMaterial(c, ui.Box(c).FillWidth().MinWidth(0).Clip(), materialInset).Children(func() {
			pageTable(c, table, title, cols, len(items), func(row, col int) { cell(items[row], col) }).Shrink(0)
		})
		if len(items) == 0 {
			return
		}
		sel := 0
		if table.Selected != nil && *table.Selected >= 0 && *table.Selected < len(items) {
			sel = *table.Selected
		}
		s.renderSweepItemDetail(c, rec, items[sel], r, table)
	})
}
