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
	"inferyard/studio/internal/icons/remixicon"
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
					if outlineIconButton(c, remixicon.Square, tr(c, "sweep.action.cancel")).Disabled(r.cancellingID == activeID).Clicked() {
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
	s.renderSweepListRowWithTask(c, rec, nil)
}

func (s *viewState) renderSweepListRowWithTask(c *ui.Context, rec core.SweepRecord, liveTask *core.RunTask) {
	t := tokens(c)
	done, failed, excluded, skipped, _ := sweepProgressCounts(rec)
	total := len(rec.Items)
	finished := done + failed + excluded + skipped
	recCopy := rec
	title := sweepRecordTitleFor(c, rec)
	sub := trf(c, "sweep.list.subtitle", "done", done, "total", total, "elapsed", sweepElapsedTextFor(contextLocale(c), rec, time.Now))
	multiEngineCombo := recCopy.IsCombo() && len(recCopy.Combo.Engines) > 1
	singleEngine := strings.TrimSpace(recCopy.Base.Engine)
	if singleEngine == "" && recCopy.IsCombo() && len(recCopy.Combo.Engines) == 1 {
		singleEngine = strings.TrimSpace(recCopy.Combo.Engines[0])
	}
	cardEl, rowR := compactCard(c, ui.Column(c.Key("bench-sweep-"+rec.ID)).FillWidth(), t.Density.Tight)
	iconR := concentricRadius(rowR, t.Density.Row)
	cardEl.Children(func() {
		listRow(c, listRowOptions{
			Radius:    rowR,
			BoldTitle: true,
			Leading: func() {
				if multiEngineCombo {
					ui.Box(c).Size(32, 32).Radius(iconR).Shrink(0).AlignSelf(ui.Center).
						Background(brandIconTileBg(c)).Border(1, t.Color.BorderSubtle).
						AlignItems(ui.Center).Justify(ui.Center).Children(func() {
						components.Icon(c, remixicon.SlidersHorizontal).Size(16, 16).TextColor(t.Color.FgPrimary)
					})
					return
				}
				engineIconBox(c, s.engineIconHint(singleEngine), 32, iconR)
			},
			Title:    title,
			Subtitle: sub,
			Trailing: func() {
				ui.Row(c).AlignItems(ui.Center).Gap(t.Density.Tight).Children(func() {
					if !multiEngineCombo && singleEngine != "" {
						computeBackendBadge(c, s.engineComputeBackendByName(singleEngine))
					}
					inlineBadge(c, tr(c, "sweep.tab"), stateNeutral, badgeOptions{Size: sizeSM, Style: badgeOutline})
					inlineBadge(c, sweepStateLabelFor(c, recCopy.State), sweepStateKind(recCopy.State), badgeOptions{Size: sizeSM, Style: badgeDot}).
						MinWidth(sweepStateBadgeMinWidth(c))
					if recCopy.State == core.SweepStateInterrupted && !s.sweepContinueBlocked(recCopy) {
						if outlineIconButton(c, remixicon.Play, tr(c, "sweep.action.continue")).Disabled(s.busy || s.activeSweepID() != "").Clicked() {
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
		if recCopy.State == core.SweepStateRunning {
			s.renderSweepActiveTrialStrip(c, recCopy, liveTask, concentricRadius(rowR, t.Density.Tight))
		}
	})
}

func sweepRunningItem(rec core.SweepRecord, liveTask *core.RunTask) *core.SweepItem {
	if liveTask != nil {
		tid := strings.TrimSpace(liveTask.TaskId)
		for i := range rec.Items {
			if tid != "" && strings.TrimSpace(rec.Items[i].TaskID) == tid {
				return &rec.Items[i]
			}
		}
	}
	for i := range rec.Items {
		if rec.Items[i].Status == core.SweepItemRunning {
			return &rec.Items[i]
		}
	}
	return nil
}

func (s *viewState) renderSweepActiveTrialStrip(c *ui.Context, rec core.SweepRecord, liveTask *core.RunTask, radius float32) {
	item := sweepRunningItem(rec, liveTask)
	t := tokens(c)
	var effTask core.RunTask
	if liveTask != nil {
		effTask = s.effectiveLiveTask(s.enrichTaskForDisplay(*liveTask))
	}
	model := strings.TrimSpace(effTask.ModelName)
	engine := strings.TrimSpace(effTask.EngineName)
	family := strings.TrimSpace(effTask.EngineFamily)
	if item != nil {
		if model == "" {
			model = strings.TrimSpace(item.Request.Model)
		}
		if engine == "" {
			engine = strings.TrimSpace(item.Request.Engine)
		}
		if family == "" {
			family = cmp.Or(item.Family, rec.Family)
		}
	} else {
		if model == "" && !rec.IsCombo() {
			model = strings.TrimSpace(rec.Base.Model)
		}
		if engine == "" && !rec.IsCombo() {
			engine = strings.TrimSpace(rec.Base.Engine)
		}
		if family == "" {
			family = rec.Family
		}
	}
	var itemParts []string
	if model != "" {
		itemParts = append(itemParts, model)
	}
	if engine != "" && (rec.IsCombo() || model == "") {
		itemParts = append(itemParts, engine)
	}
	if item != nil && len(item.Values) > 0 {
		if params := sweepItemParamSummaryFor(c, rec, *item); params != "" {
			itemParts = append(itemParts, params)
		}
	}
	trialSummary := strings.Join(itemParts, " · ")
	if trialSummary == "" {
		trialSummary = cmp.Or(emptyText(effTask.Bundle), rec.Bundle, core.SweepBundle)
	}
	headingText := trf(c, "sweep.list.current_trial", "item", trialSummary)

	sub := ""
	liveProgress := -1.0
	taskBackend := ""
	exclusivity := ""
	statusLabel := ""
	statusKind := stateActive
	if liveTask != nil {
		sub = s.benchmarkLiveProgressText(c, effTask)
		if prog := s.activeTaskProgress(effTask); prog != nil && prog.Total != nil && *prog.Total > 0 {
			if prog.Done > 0 || prog.CurrentCaseId != nil {
				liveProgress = progressValue(prog.Done, prog.Total)
			}
		}
		taskBackend = effTask.Backend
		if taskBackend == "" && engine != "" && !s.remoteView() {
			taskBackend = s.engineComputeBackendByName(engine)
		}
		exclusivity = effTask.Exclusivity
		statusLabel = taskLabelFor(contextLocale(c), effTask)
		statusKind = runTaskStateKind(effTask)
	} else {
		sub = tr(c, "common.task.prep.starting_engine")
		if engine != "" && !s.remoteView() {
			taskBackend = s.engineComputeBackendByName(engine)
		}
	}

	engHint := s.engineIconHint(cmp.Or(engine, family))
	iconR := concentricRadius(radius, t.Density.Tight)
	ui.Box(c).FillWidth().Padding(t.Density.Tight, t.Density.Stack, t.Density.Tight, t.Density.Stack).Children(func() {
		strip := ui.Column(c.Key("bench-sweep-trial-"+rec.ID)).FillWidth().Gap(t.Density.Tight).
			Padding(t.Density.Row, t.Density.Stack).Radius(radius).Label(headingText).
			Background(t.Color.Sunken).Border(1, t.Color.BorderSubtle).
			Role(ui.RoleButton).Focusable().OnClick(func() {
			if liveTask != nil {
				s.selectTask(liveTask.TaskId)
			} else {
				s.openSweep(rec.ID)
			}
		})
		if strip.Hovered() {
			strip.Background(t.Color.SurfaceHover)
		}
		strip.Children(func() {
			ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
				engineIconBox(c, engHint, 24, iconR)
				ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
					ui.Text(c, headingText).FontSize(t.Type.Caption).Bold().TextColor(t.Color.FgPrimary).SingleLine()
					ui.Box(c).FillWidth().MinHeight(captionLineHeight(c)).Children(func() {
						if sub != "" {
							ui.Text(c, sub).FontSize(t.Type.Caption).FontFeatures("tnum").TextColor(t.Color.FgSecondary).SingleLine()
						}
					})
				})
				ui.Row(c).Shrink(0).AlignItems(ui.Center).Gap(t.Density.Tight).Children(func() {
					computeBackendBadge(c, taskBackend)
					if exclusivity != "" {
						exclusivityBadge(c, exclusivity)
					}
					if statusLabel != "" {
						inlineBadge(c, statusLabel, statusKind, badgeOptions{Size: sizeSM, Style: badgeDot}).
							MinWidth(taskStatusBadgeMinWidth(c))
					}
				})
			})
			progressBar(c, liveProgress, headingText).Height(3)
		})
	})
}

func (s *viewState) renderRunningSweeps(c *ui.Context, items *staggerList, tasks []core.RunTask, lookup sweepRunLookup) (bool, map[string]bool) {
	activeID := s.activeSweepID()
	found, listedActive := false, false
	absorbed := map[string]bool{}
	liveBySweep := map[string]*core.RunTask{}
	for i := range tasks {
		task := tasks[i]
		if terminal(task.State) || task.Queued || task.State == "queued" {
			continue
		}
		if sid := lookup.sweepIDForTask(task); sid != "" {
			if _, exists := liveBySweep[sid]; !exists {
				taskCopy := task
				liveBySweep[sid] = &taskCopy
			}
		}
	}
	for _, rec := range s.sweeps {
		if rec.State != core.SweepStateRunning || !s.sweepOnActiveNode(rec) {
			continue
		}
		found = true
		if rec.ID == activeID {
			listedActive = true
		}
		liveTask := liveBySweep[rec.ID]
		if liveTask != nil {
			absorbed[liveTask.TaskId] = true
		}
		recCopy, liveCopy := rec, liveTask
		items.item("sweep-"+recCopy.ID, func() { s.renderSweepListRowWithTask(c, recCopy, liveCopy) })
	}
	if activeID != "" && !listedActive && !s.remoteView() {
		found = true
		items.item("sweep-prep-"+activeID, func() { s.renderPreparingSweepRow(c, activeID) })
	}
	return found, absorbed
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
	return sweepHardwareSummaryFor(l10n.CurrentLocale(), hw)
}

func sweepHardwareSummaryFor(loc string, hw core.SweepHardware) string {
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
	return sweepElapsedTextFor(l10n.CurrentLocale(), rec, nowFn)
}

func sweepElapsedTextFor(loc string, rec core.SweepRecord, nowFn func() time.Time) string {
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
	return formatDurationFor(loc, end.Sub(start))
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

// formatSweepSpeed shows the speed the floor is checked against under the batch's metric.
func formatSweepSpeed(m *core.ReportCompareMetrics, metric string) string {
	v := core.SweepSpeedTPS(m, metric)
	if v == nil {
		return "—"
	}
	return reportDecimal(*v) + " tok/s"
}

// sweepSpeedTitleFor labels the speed column with the metric the batch ranks by.
func sweepSpeedTitleFor(c *ui.Context, metric string) string {
	loc := contextLocale(c)
	if metric == core.SweepSpeedDecode {
		return l10n.T(loc, "sweep.table.col.decode")
	}
	return l10n.T(loc, "sweep.table.col.throughput")
}

func sweepSpeedTitle(metric string) string {
	return sweepSpeedTitleFor(nil, metric)
}

func formatSweepPeakMemory(m *core.ReportCompareMetrics) string {
	if m == nil || m.PeakMemoryBytes == nil {
		return "—"
	}
	return fmt.Sprintf("%.2f GiB", *m.PeakMemoryBytes/(1<<30))
}
