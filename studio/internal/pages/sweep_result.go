package pages

import (
	"cmp"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/components"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/dots"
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

func sweepBelowFloor(rec core.SweepRecord, it core.SweepItem) bool {
	speed := core.SweepSpeedTPS(it.Metrics, core.SweepDisplayMetric(rec))
	return it.Status == core.SweepItemDone && speed != nil && *speed < rec.SpeedFloorTPS
}

func formatSweepEngineVersion(name, version string) string {
	name = strings.TrimSpace(name)
	version = strings.TrimSpace(version)
	if version == "" {
		return name
	}
	if name == "" {
		return version
	}
	if strings.Contains(strings.ToLower(name), strings.ToLower(version)) {
		return name
	}
	return name + " " + version
}

func sweepMachineHardwareParts(loc string, hw core.SweepHardware) []string {
	var parts []string
	if obj, err := parseDeviceSnapshot(hw.Hardware); err == nil && len(obj) > 0 {
		if nested := obj.object("hardware"); len(nested) > 0 {
			obj = nested
		}
		if cpu := strings.TrimSpace(fmt.Sprint(obj["cpu_model"])); obj["cpu_model"] != nil && cpu != "" {
			parts = append(parts, cpu)
		}
		for _, item := range obj.object("gpu").list("devices") {
			g := deviceItem(item)
			name := ""
			if g["name"] != nil {
				name = strings.TrimSpace(fmt.Sprint(g["name"]))
			}
			vram := ""
			if b, ok := sweepDeviceBytes(g["memory_total_bytes"]); ok && b > 0 {
				vram = formatGiB(b) + " GiB"
			}
			switch {
			case name != "" && vram != "":
				parts = append(parts, fmt.Sprintf("%s (%s)", name, vram))
			case name != "":
				parts = append(parts, name)
			case vram != "":
				parts = append(parts, l10n.Tf(loc, "sweep.hw.vram", "gib", vram))
			}
		}
		if mem, ok := sweepDeviceBytes(obj["memory_total_bytes"]); ok && mem > 0 {
			parts = append(parts, l10n.Tf(loc, "sweep.hw.ram", "gib", formatGiB(mem)))
		}
		if obj.flag("apple_silicon") {
			parts = append(parts, l10n.T(loc, "sweep.hw.apple_silicon"))
		}
	}
	if hw.OS != "" || hw.Arch != "" {
		parts = append(parts, strings.Trim(hw.OS+"/"+hw.Arch, "/"))
	}
	if v := strings.TrimSpace(hw.EngineVersion); v != "" {
		parts = append(parts, l10n.Tf(loc, "sweep.hw.engine_version", "version", v))
	}
	return parts
}

func sweepMachineHardwareSummaryFor(loc string, hw core.SweepHardware) string {
	parts := sweepMachineHardwareParts(loc, hw)
	if len(parts) == 0 {
		return "—"
	}
	return strings.Join(parts, " · ")
}

func sweepMachineHardwareSummaryForRecord(loc string, rec core.SweepRecord) string {
	hw := rec.Hardware
	if !rec.IsCombo() && strings.TrimSpace(hw.EngineVersion) != "" &&
		strings.Contains(strings.ToLower(rec.Base.Engine), strings.ToLower(strings.TrimSpace(hw.EngineVersion))) {
		hw.EngineVersion = ""
	}
	return sweepMachineHardwareSummaryFor(loc, hw)
}

func sweepHardwareSummary(hw core.SweepHardware) string {
	return sweepHardwareSummaryFor(l10n.CurrentLocale(), hw)
}

func sweepHardwareSummaryFor(loc string, hw core.SweepHardware) string {
	parts := sweepMachineHardwareParts(loc, hw)
	for _, name := range slices.Sorted(maps.Keys(hw.EngineVersions)) {
		if v := strings.TrimSpace(hw.EngineVersions[name]); v != "" {
			parts = append(parts, formatSweepEngineVersion(name, v))
		}
	}
	if len(parts) == 0 {
		return "—"
	}
	return strings.Join(parts, " · ")
}

func sweepDeviceBytes(raw any) (int64, bool) {
	switch v := raw.(type) {
	case int64:
		return v, true
	case float64:
		return int64(v), true
	case fmt.Stringer:
		var n int64
		if _, err := fmt.Sscan(v.String(), &n); err == nil {
			return n, true
		}
	}
	return 0, false
}

type sweepPassRateDisplay struct {
	hasValue bool
	complete bool
	primary  string
	counts   string
	ratio    float64
	dot      ui.Color
}

func summarizeSweepPassRate(c *ui.Context, m *core.ReportCompareMetrics) sweepPassRateDisplay {
	t := tokens(c)
	out := sweepPassRateDisplay{primary: "—", dot: t.Color.BorderStrong}
	if m == nil || (m.Passed == nil && m.Valid == nil) {
		return out
	}
	out.hasValue = true
	if m.QualityComplete != nil && *m.QualityComplete && m.Passed != nil && m.Valid != nil && *m.Valid > 0 {
		ratio := float64(*m.Passed) / float64(*m.Valid)
		out.complete = true
		out.ratio = max(0, min(1, ratio))
		out.primary = fmt.Sprintf("%.1f%%", ratio*100)
		out.counts = fmt.Sprintf("%d/%d", *m.Passed, *m.Valid)
		if ratio < 0.5 {
			out.dot = t.Color.Warning.Solid
		} else {
			out.dot = t.Color.Success.Solid
		}
		return out
	}
	out.primary = reportNumber(m.Passed) + " / " + reportNumber(m.Valid)
	out.dot = t.Color.Active.Solid
	return out
}

type sweepParamPair struct {
	label string
	value string
}

func sweepParamPairsFor(c *ui.Context, rec core.SweepRecord, it core.SweepItem) []sweepParamPair {
	if len(it.Values) == 0 {
		return nil
	}
	var pairs []sweepParamPair
	for _, field := range core.SweepAxesForFamily(cmp.Or(it.Family, rec.Family)) {
		if v, ok := it.Values[field]; ok {
			pairs = append(pairs, sweepParamPair{
				label: sweepAxisLabelFor(c, field),
				value: sweepValueSummaryFor(c, field, v),
			})
		}
	}
	return pairs
}

func renderSweepParamChips(c *ui.Context, rec core.SweepRecord, it core.SweepItem, muted bool) {
	t := tokens(c)
	pairs := sweepParamPairsFor(c, rec, it)
	if len(pairs) == 0 {
		if rec.IsCombo() {
			inlineBadge(c, tr(c, "sweep.combo.default_params"), stateNeutral, badgeOptions{Size: sizeSM, Style: badgeOutline})
		}
		return
	}
	for _, pair := range pairs {
		chipBg := t.Color.Sunken
		border := t.Color.BorderSubtle
		keyFg := t.Color.FgTertiary
		valFg := t.Color.FgPrimary
		if muted {
			valFg = t.Color.FgTertiary
		}
		ui.Row(c).Shrink(0).AlignSelf(ui.Center).AlignItems(ui.Center).Gap(4).
			Padding(2, 7).Radius(t.Radius.SM).
			Background(chipBg).Border(1, border).Children(func() {
			ui.Text(c, pair.label).FontSize(c.Theme().Rem(.84)).TextColor(keyFg).SingleLine()
			ui.Text(c, pair.value).FontWeight(600).FontSize(c.Theme().Rem(.84)).FontFeatures("tnum").TextColor(valFg).SingleLine()
		})
	}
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
	loc := contextLocale(c)
	done, failed, excluded, skipped, active := sweepProgressCounts(rec)
	total := len(rec.Items)
	finished := done + failed + excluded + skipped

	breakdown := trf(c, "sweep.kpi.breakdown", "failed", failed, "excluded", excluded)
	if skipped > 0 {
		breakdown = trf(c, "sweep.kpi.breakdown_skipped", "failed", failed, "excluded", excluded, "skipped", skipped)
	}

	machineHW := sweepMachineHardwareSummaryForRecord(loc, rec)
	fullHW := sweepHardwareSummaryFor(loc, rec.Hardware)
	if !rec.IsCombo() && strings.TrimSpace(rec.Hardware.EngineVersion) != "" &&
		strings.Contains(strings.ToLower(rec.Base.Engine), strings.ToLower(strings.TrimSpace(rec.Hardware.EngineVersion))) {
		fullHW = machineHW
	}

	ui.Column(c.Key("sweep-summary-"+rec.ID)).FillWidth().MinWidth(0).Gap(t.Density.CardGap).Children(func() {
		ui.Column(c).FillWidth().MinWidth(0).Gap(5).Padding(0, 2).Children(func() {
			ui.Row(c).FillWidth().Wrap().AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
				ui.Text(c, trf(c, "sweep.result.summary_title", "id", sweepShortID(rec.ID))).
					FontWeight(600).FontSize(t.Type.Body).FontFeatures("tnum").TextColor(t.Color.FgPrimary).SingleLine()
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
					inlineBadge(c, trf(c, "dashboard.exec.thinking_badge", "state", reasoningModeSummaryLabelFor(c, rec.ReasoningMode)), thinkKind, badgeOptions{Size: sizeSM, Style: badgeSoft})
				}
				if s.sweepResultUI().staleIDs[rec.ID] {
					inlineBadge(c, tr(c, "sweep.result.stale"), stateWarning, badgeOptions{Size: sizeSM})
				}
			})
			ui.Row(c).FillWidth().MinWidth(0).AlignItems(ui.Center).Gap(6).Children(func() {
				components.Icon(c, remixicon.Cpu).Size(13, 13).TextColor(t.Color.FgTertiary).Shrink(0).Role(ui.RoleNone)
				hwEl := ui.Text(c, machineHW).FontSize(t.Type.Caption).FontFeatures("tnum").
					TextColor(t.Color.FgSecondary).Grow(1).MinWidth(0).SingleLine().Selectable()
				reportTruncatedTooltip(c, hwEl, machineHW, fullHW, t.Type.Caption, 400)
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
				Value: sweepElapsedTextFor(loc, rec, time.Now),
				Sub:   sweepStateLabelFor(c, rec.State),
			},
		})

		collapseReveal(c, "sweep-summary-progress-"+rec.ID, rec.State == core.SweepStateRunning && total > 0, 0, func() {
			pct := finished * 100 / total
			progLabel := trf(c, "sweep.result.progress", "finished", finished, "total", total, "remaining", active)
			applyMaterial(c, ui.Column(c).FillWidth().Gap(t.Density.Tight).Padding(12, t.Card.PaddingX), materialCard).Children(func() {
				ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
					dotMatrix(c, dotMatrixOptions{
						Key:        "sweep-progress-ring-" + rec.ID,
						Pattern:    dots.PatternProgressRing,
						Lattice:    dots.LatticeCircle,
						Size:       16,
						Grid:       7,
						Value:      float64(finished) / float64(total),
						Color:      stateColor(c, stateActive),
						Decorative: true,
					})
					ui.Text(c, progLabel).FontSize(t.Type.Caption).FontFeatures("tnum").TextColor(t.Color.FgSecondary).Grow(1).MinWidth(0)
					ui.Text(c, fmt.Sprintf("%d%%", pct)).Bold().FontSize(t.Type.Caption).FontFeatures("tnum").TextColor(stateColor(c, stateActive)).SingleLine()
				})
				progressBar(c, float64(finished)/float64(total), progLabel)
			})
		})
	})
}

func (s *viewState) renderSweepItemsTable(c *ui.Context, rec core.SweepRecord) {
	s.renderSweepTableSection(c, rec, sweepTableParams, remixicon.SlidersHorizontal, tr(c, "sweep.result.items_title"), rec.Items, nil, &s.sweepResultUI().table)
}
