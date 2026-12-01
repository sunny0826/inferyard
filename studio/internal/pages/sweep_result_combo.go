package pages

import (
	"cmp"
	"fmt"
	"slices"
	"strings"

	"github.com/egoist/mygo/ui"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/l10n"
)

func sweepRecordTitle(rec core.SweepRecord) string {
	if rec.IsCombo() {
		return l10n.TRf("sweep.combo.title", "engines", len(rec.Combo.Engines), "models", len(rec.Combo.Models))
	}
	return rec.Base.Model + " · " + rec.Base.Engine
}

// sweepItemParamSummary lists the tuned values in family axis order; round-1 combos read as default parameters.
func sweepItemParamSummary(rec core.SweepRecord, it core.SweepItem) string {
	if len(it.Values) == 0 {
		if rec.IsCombo() {
			return l10n.TR("sweep.combo.default_params")
		}
		return ""
	}
	var parts []string
	for _, field := range core.SweepAxesForFamily(cmp.Or(it.Family, rec.Family)) {
		if v, ok := it.Values[field]; ok {
			parts = append(parts, sweepAxisLabel(field)+": "+sweepValueSummary(field, v))
		}
	}
	return strings.Join(parts, " · ")
}

// sweepRound1Order shows round 1 in ranking order once promotion is frozen, unranked rows after in plan order.
func sweepRound1Order(rec core.SweepRecord, round1 []core.SweepItem) []core.SweepItem {
	if rec.Combo.PromotedAt == "" {
		return round1
	}
	// Order round 1 by the metric it was promoted under so the order matches the frozen promoted badges.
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

// focusSweepItem selects the item's row so its detail card, with save and report actions, shows below the table.
func (s *viewState) focusSweepItem(rec core.SweepRecord, it core.SweepItem, save bool) {
	r := s.sweepResultUI()
	table := &r.table
	if rec.IsCombo() && it.Round != 1 {
		table = &r.table2
	}
	table.selectedKey = it.Index
	if save {
		r.saveItemIndex = it.Index
		r.saveNameDraft = sweepDefaultPresetName(rec.ID)
		r.saveConfirmOverwrite, r.saveError = false, ""
	}
}

func (s *viewState) renderSweepRecommendation(c *ui.Context, rec core.SweepRecord) {
	rc := rec.Recommendation
	if rc == nil {
		return
	}
	t := tokens(c)
	if rc.Index == nil {
		noticeBanner(c, noticeBannerOptions{Kind: stateWarning, Size: bannerCompact,
			Title:   tr(c, "sweep.recommend.none_title"),
			Message: trf(c, "sweep.recommend.none_message", "tps", reportDecimal(rec.SpeedFloorTPS)),
			Details: func() {
				if len(rc.Nearest) > 0 {
					ui.Text(c, tr(c, "sweep.recommend.nearest")).FontSize(t.Type.Caption).TextColor(t.Color.FgSecondary)
				}
				for _, idx := range rc.Nearest {
					it, ok := rec.ItemByIndex(idx)
					if !ok {
						continue
					}
					line := fmt.Sprintf("#%d · %s", it.Index+1, sweepItemCombo(it))
					if p := sweepItemParamSummary(rec, it); p != "" && len(it.Values) > 0 {
						line += " · " + p
					}
					line += " · " + formatSweepSpeed(it.Metrics, core.SweepDisplayMetric(rec))
					ui.Text(c, line).FontSize(t.Type.Caption).FontFeatures("tnum").TextColor(t.Color.FgPrimary)
				}
			}})
		return
	}
	it, ok := rec.ItemByIndex(*rc.Index)
	if !ok {
		return
	}
	card(c, tr(c, "sweep.recommend.title"), func() {
		ui.Row(c).FillWidth().Wrap().AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
			ui.Text(c, sweepItemCombo(it)).Bold().FontSize(t.Type.Body).TextColor(t.Color.FgPrimary).Grow(1).MinWidth(0)
			inlineBadge(c, fmt.Sprintf("#%d", it.Index+1), stateSuccess, badgeOptions{Size: sizeSM, Style: badgeOutline})
		})
		if p := sweepItemParamSummary(rec, it); p != "" {
			ui.Text(c, p).FontSize(t.Type.Caption).FontFeatures("tnum").TextColor(t.Color.FgSecondary)
		}
		if len(it.Command) > 0 {
			applyMaterial(c, ui.Row(c.Key("sweep-recommend-cmd")).FillWidth().Padding(t.Density.Tight, t.Density.Row), materialSunken).Children(func() {
				ui.Text(c, formatShellCommand(it.Command, strings.EqualFold(rec.Hardware.OS, "windows"))).
					FontSize(t.Type.Caption).FontFeatures("tnum").TextColor(t.Color.FgPrimary).Selectable().Grow(1).MinWidth(0)
			})
		}
		metrics := []string{
			sweepSpeedTitle(core.SweepDisplayMetric(rec)) + " " + formatSweepSpeed(it.Metrics, core.SweepDisplayMetric(rec)),
			tr(c, "sweep.table.col.pass_rate") + " " + formatSweepPassRate(it.Metrics),
			tr(c, "sweep.table.col.peak_memory") + " " + formatSweepPeakMemory(it.Metrics),
		}
		ui.Text(c, strings.Join(metrics, " · ")).FontSize(t.Type.Caption).FontFeatures("tnum").TextColor(t.Color.FgPrimary)
		ui.Text(c, tr(c, "sweep.recommend.reason."+rc.Reason)).FontSize(t.Type.Caption).TextColor(t.Color.FgSecondary)
		ui.Row(c).FillWidth().Wrap().AlignItems(ui.Center).Gap(t.Density.Tight).Children(func() {
			if primaryButton(c, tr(c, "sweep.action.save_preset")).Clicked() {
				s.focusSweepItem(rec, it, true)
			}
			if it.ReportPath != "" && outlineButton(c, tr(c, "sweep.action.view_report")).Clicked() {
				s.openSweepReport(rec.ID, it.ReportPath)
			}
		})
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

	text := func(v string, color ui.Color) {
		ui.Text(c, v).FontSize(t.Type.Caption).FontFeatures("tnum").TextColor(color).SingleLine()
	}
	cols1 := append([]ui.TableColumn{{Title: "#", Width: 44}, {Title: l10n.TR("sweep.combo.col.engine"), Width: 200},
		{Title: l10n.TR("sweep.combo.col.model"), Width: 260}}, sweepMetricColumns(rec)...)
	s.renderSweepTable(c, rec, tr(c, "sweep.combo.round1_title"), round1, cols1, &r.table, func(it core.SweepItem, col int) {
		switch col {
		case 0:
			text(fmt.Sprintf("#%d", it.Index+1), t.Color.FgSecondary)
		case 1:
			text(it.Request.Engine, t.Color.FgPrimary)
		case 2:
			ui.Row(c).AlignItems(ui.Center).Gap(t.Density.Tight).Children(func() {
				text(it.Request.Model, t.Color.FgPrimary)
				if slices.Contains(promoted, it.Index) {
					inlineBadge(c, tr(c, "sweep.combo.promoted"), stateSuccess, badgeOptions{Size: sizeSM, Style: badgeOutline})
				}
			})
		default:
			s.renderSweepMetricCell(c, rec, it, col-3)
		}
	})
	if len(round2) == 0 {
		if rec.Combo.PromotedAt == "" && rec.State == core.SweepStateRunning {
			ui.Text(c, tr(c, "sweep.combo.round2_pending")).FontSize(t.Type.Caption).TextColor(t.Color.FgSecondary)
		}
		return
	}
	cols2 := append([]ui.TableColumn{{Title: "#", Width: 44}, {Title: l10n.TR("sweep.combo.col.combo"), Width: 260},
		{Title: l10n.TR("sweep.combo.col.params"), Width: 260}}, sweepMetricColumns(rec)...)
	s.renderSweepTable(c, rec, tr(c, "sweep.combo.round2_title"), round2, cols2, &r.table2, func(it core.SweepItem, col int) {
		switch col {
		case 0:
			text(fmt.Sprintf("#%d", it.Index+1), t.Color.FgSecondary)
		case 1:
			text(sweepItemCombo(it), t.Color.FgPrimary)
		case 2:
			text(sweepItemParamSummary(rec, it), t.Color.FgPrimary)
		default:
			s.renderSweepMetricCell(c, rec, it, col-3)
		}
	})
}
