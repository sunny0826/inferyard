package pages

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/icons/reicon"
	"inferyard/studio/internal/l10n"
)

func (s *viewState) renderPreparingSweepRow(c *ui.Context, activeID string) {
	t := tokens(c)
	r := s.sweepResultUI()
	cardEl, rowR := compactCard(c, ui.Column(c.Key("bench-sweep-prep-"+activeID)).FillWidth(), t.Density.Tight)
	iconR := concentricRadius(rowR, t.Density.Row)
	cardEl.Children(func() {
		listRow(c, listRowOptions{
			Radius:    rowR,
			BoldTitle: true,
			Leading:   func() { engineIconBox(c, s.engineIconHint(s.engine), 32, iconR) },
			Title:     tr(c, "sweep.tab"),
			Subtitle:  tr(c, "sweep.state.preparing"),
			Trailing: func() {
				ui.Row(c).AlignItems(ui.Center).Gap(t.Density.Tight).Children(func() {
					inlineBadge(c, tr(c, "sweep.state.preparing"), stateActive, badgeOptions{Size: sizeSM, Style: badgeDot})
					if outlineIconButton(c, reicon.Square, tr(c, "sweep.action.cancel")).Disabled(r.cancellingID == activeID).Clicked() {
						s.cancelSweep(activeID)
					}
				})
			},
		})
	})
}

func (s *viewState) renderReadOnlySweepsFallback(c *ui.Context) {
	if s.sweepsError != nil {
		errorView(c, s.sweepsError)
	}
	if len(s.sweeps) == 0 {
		return
	}
	section(c, tr(c, "sweep.list.saved_group"), func() {
		for _, rec := range s.sweeps {
			s.renderSweepListRow(c, rec)
		}
	})
}

// renderSweepListRow renders one sweep batch row inside the Benchmarks list.
func (s *viewState) renderSweepListRow(c *ui.Context, rec core.SweepRecord) {
	t := tokens(c)
	done, failed, excluded, skipped, _ := sweepProgressCounts(rec)
	total := len(rec.Items)
	finished := done + failed + excluded + skipped
	recCopy := rec
	title := sweepRecordTitle(rec)
	sub := trf(c, "sweep.list.subtitle", "done", done, "total", total, "elapsed", sweepElapsedText(rec, time.Now))
	cardEl, rowR := compactCard(c, ui.Column(c.Key("bench-sweep-"+rec.ID)).FillWidth(), t.Density.Tight)
	iconR := concentricRadius(rowR, t.Density.Row)
	cardEl.Children(func() {
		listRow(c, listRowOptions{
			Radius:    rowR,
			BoldTitle: true,
			Leading:   func() { engineIconBox(c, s.engineIconHint(recCopy.Base.Engine), 32, iconR) },
			Title:     title,
			Subtitle:  sub,
			Trailing: func() {
				ui.Row(c).AlignItems(ui.Center).Gap(t.Density.Tight).Children(func() {
					computeBackendBadge(c, s.engineComputeBackendByName(recCopy.Base.Engine))
					inlineBadge(c, tr(c, "sweep.tab"), stateNeutral, badgeOptions{Size: sizeSM, Style: badgeOutline})
					inlineBadge(c, sweepStateLabel(recCopy.State), sweepStateKind(recCopy.State), badgeOptions{Size: sizeSM, Style: badgeDot})
					if recCopy.State == core.SweepStateInterrupted && !s.sweepContinueBlocked(recCopy) {
						if outlineIconButton(c, reicon.Play, tr(c, "sweep.action.continue")).Disabled(s.busy || s.activeSweepID() != "").Clicked() {
							s.continueSweep(recCopy.ID, false)
						}
					}
				})
			},
			OnClick: func() { s.openSweep(recCopy.ID) },
		})
		if recCopy.State == core.SweepStateRunning && total > 0 {
			ui.Box(c).FillWidth().Padding(0, t.Density.Stack, t.Density.Tight, t.Density.Stack).Children(func() {
				progressBar(c, float64(finished)/float64(total), title).Height(4)
			})
		}
	})
}

func (s *viewState) renderRunningSweeps(c *ui.Context) bool {
	activeID := s.activeSweepID()
	found, listedActive := false, false
	for _, rec := range s.sweeps {
		if rec.State != core.SweepStateRunning || !s.sweepOnActiveNode(rec) {
			continue
		}
		found = true
		if rec.ID == activeID {
			listedActive = true
		}
		s.renderSweepListRow(c, rec)
	}
	if activeID != "" && !listedActive && !s.remoteView() {
		found = true
		s.renderPreparingSweepRow(c, activeID)
	}
	return found
}

func (s *viewState) renderInterruptedSweepsSection(c *ui.Context) {
	var interrupted []core.SweepRecord
	for _, rec := range s.sweeps {
		if rec.State == core.SweepStateInterrupted && s.sweepOnActiveNode(rec) {
			interrupted = append(interrupted, rec)
		}
	}
	if len(interrupted) == 0 {
		return
	}
	section(c, tr(c, "sweep.list.interrupted_group"), func() {
		for _, rec := range interrupted {
			s.renderSweepListRow(c, rec)
		}
	})
}

func sweepNeedsQualityBackfill(rec core.SweepRecord) bool {
	for _, it := range rec.Items {
		if it.Metrics != nil && it.Metrics.QualityComplete == nil && strings.TrimSpace(it.ReportPath) != "" {
			return true
		}
	}
	return false
}

func preserveSweepQualityBackfill(next *core.SweepRecord, prev core.SweepRecord) {
	if next == nil || next.ID != prev.ID || len(next.Items) != len(prev.Items) {
		return
	}
	for i := range next.Items {
		cur, old := &next.Items[i], prev.Items[i]
		if cur.Metrics == nil || cur.Metrics.QualityComplete != nil || old.Metrics == nil || old.Metrics.QualityComplete == nil {
			continue
		}
		if cur.RunID != old.RunID || cur.ReportPath != old.ReportPath {
			continue
		}
		v := *old.Metrics.QualityComplete
		cur.Metrics.QualityComplete = &v
		if !v {
			cur.Metrics.Rate = nil
		} else if cur.Metrics.Rate == nil && old.Metrics.Rate != nil {
			r := *old.Metrics.Rate
			cur.Metrics.Rate = &r
		}
	}
}

func sweepHardwareSummary(hw core.SweepHardware) string {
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
				parts = append(parts, l10n.TRf("sweep.hw.vram", "gib", vram))
			}
		}
		if mem, ok := sweepDeviceBytes(obj["memory_total_bytes"]); ok && mem > 0 {
			parts = append(parts, l10n.TRf("sweep.hw.ram", "gib", formatGiB(mem)))
		}
		if obj.flag("apple_silicon") {
			parts = append(parts, l10n.TR("sweep.hw.apple_silicon"))
		}
	}
	if hw.OS != "" || hw.Arch != "" {
		parts = append(parts, strings.Trim(hw.OS+"/"+hw.Arch, "/"))
	}
	if v := strings.TrimSpace(hw.EngineVersion); v != "" {
		parts = append(parts, l10n.TRf("sweep.hw.engine_version", "version", v))
	}
	for _, name := range slices.Sorted(maps.Keys(hw.EngineVersions)) {
		if v := strings.TrimSpace(hw.EngineVersions[name]); v != "" {
			parts = append(parts, name+" "+v)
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

func sweepProgressCounts(rec core.SweepRecord) (done, failed, excluded, skipped, active int) {
	for _, it := range rec.Items {
		switch it.Status {
		case core.SweepItemDone:
			done++
		case core.SweepItemFailed:
			failed++
		case core.SweepItemExcluded:
			excluded++
		case core.SweepItemSkipped:
			skipped++
		default:
			active++
		}
	}
	return
}

// sweepElapsedText includes final service teardown by taking the latest of rec.UpdatedAt and item FinishedAt.
func sweepElapsedText(rec core.SweepRecord, nowFn func() time.Time) string {
	start, err := time.Parse(time.RFC3339Nano, rec.CreatedAt)
	if err != nil {
		return "—"
	}
	var end time.Time
	if rec.State == core.SweepStateRunning {
		end = nowFn()
	} else {
		if t, err := time.Parse(time.RFC3339Nano, rec.UpdatedAt); err == nil {
			end = t
		}
		for _, it := range rec.Items {
			if t, err := time.Parse(time.RFC3339Nano, it.FinishedAt); err == nil && t.After(end) {
				end = t
			}
		}
	}
	if end.Before(start) || end.IsZero() {
		return "—"
	}
	return formatDuration(end.Sub(start))
}

func formatSweepPassRate(m *core.ReportCompareMetrics) string {
	if m == nil || (m.Passed == nil && m.Valid == nil) {
		return "—"
	}
	if m.QualityComplete != nil && *m.QualityComplete && m.Passed != nil && m.Valid != nil && *m.Valid > 0 {
		rate := float64(*m.Passed) * 100 / float64(*m.Valid)
		return fmt.Sprintf("%.1f%% (%d/%d)", rate, *m.Passed, *m.Valid)
	}
	return reportNumber(m.Passed) + " / " + reportNumber(m.Valid)
}

// sweepOutputThroughput is the speed the floor is checked against (report output throughput).
func sweepOutputThroughput(m *core.ReportCompareMetrics) *float64 { return core.SweepSpeedTPS(m) }

func formatSweepOutputThroughput(m *core.ReportCompareMetrics) string {
	v := sweepOutputThroughput(m)
	if v == nil {
		return "—"
	}
	return reportDecimal(*v) + " tok/s"
}

func formatSweepPeakMemory(m *core.ReportCompareMetrics) string {
	if m == nil || m.PeakMemoryBytes == nil {
		return "—"
	}
	return fmt.Sprintf("%.2f GiB", *m.PeakMemoryBytes/(1<<30))
}
