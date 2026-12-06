package pages

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/components"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/icons/remixicon"
)

const (
	batchOverviewSortDefault = iota
	batchOverviewSortQuality
	batchOverviewSortSpeed
)

type reportBatchFacets struct {
	multiModel, multiEngine, multiContext, multiBundle, allDecodeSpeed bool
	comboCounts                                                        map[string]int
}

func analyzeReportBatch(runs []core.ReportRun) reportBatchFacets {
	f := reportBatchFacets{allDecodeSpeed: len(runs) > 0, comboCounts: make(map[string]int, len(runs))}
	models, engines, contexts, bundles := map[string]bool{}, map[string]bool{}, map[int64]bool{}, map[string]bool{}
	for _, run := range runs {
		if m := reportModel(run); m != "" && m != "—" {
			models[m] = true
		}
		if e := reportRunEngine(run); e != "" {
			engines[e] = true
		}
		if run.ContextSize != nil && *run.ContextSize > 0 {
			contexts[*run.ContextSize] = true
		}
		if b := strings.TrimSpace(run.Facets.BundleLabel); b != "" {
			bundles[b] = true
		}
		if run.Dashboard.Throughput == nil || run.Dashboard.Throughput.DecodeTokensPerSecond == nil {
			f.allDecodeSpeed = false
		}
		f.comboCounts[reportRunComboKey(run)]++
	}
	f.multiModel, f.multiEngine, f.multiContext, f.multiBundle = len(models) > 1, len(engines) > 1, len(contexts) > 1, len(bundles) > 1
	return f
}

func reportRunComboKey(run core.ReportRun) string {
	var ctx int64
	if run.ContextSize != nil {
		ctx = *run.ContextSize
	}
	return fmt.Sprintf("%s\x00%s\x00%d\x00%s", reportModel(run), reportRunEngine(run), ctx, strings.TrimSpace(run.Facets.BundleLabel))
}

func reportRunEngine(run core.ReportRun) string { return core.ReportEngineDisplay(run.Profile.Engine) }

func shortRunIDTime(runID string) string {
	trimmed := strings.TrimSpace(runID)
	if trimmed == "" {
		return ""
	}
	prefix, _, _ := strings.Cut(trimmed, "-")
	if ts, err := time.Parse("20060102T150405Z", prefix); err == nil {
		return ts.Local().Format("01-02 15:04:05")
	}
	if len(trimmed) > 16 {
		return trimmed[:12] + "…"
	}
	return trimmed
}

func reportRunDotColor(c *ui.Context, run core.ReportRun) ui.Color {
	q := run.Dashboard.Quality
	if q.Numerator == nil || q.Denominator == nil || *q.Denominator <= 0 {
		return tokens(c).Color.BorderStrong
	}
	return reportQualityDotColor(c, q, float64(*q.Numerator)/float64(*q.Denominator))
}

func reportRunSpeedValue(run core.ReportRun, preferDecode bool) *float64 {
	if tp := run.Dashboard.Throughput; tp != nil {
		return pick(preferDecode, tp.DecodeTokensPerSecond, tp.OutputTokensPerSecond)
	}
	return nil
}

func reportRunQualityRatio(run core.ReportRun) (float64, bool) {
	q := run.Dashboard.Quality
	if !q.Complete || q.Numerator == nil || q.Denominator == nil || *q.Denominator <= 0 {
		return 0, false
	}
	return float64(*q.Numerator) / float64(*q.Denominator), true
}

func reportRunScoreSummaryFor(c *ui.Context, run core.ReportRun) string {
	q := run.Dashboard.Quality
	if q.Numerator != nil && q.Denominator != nil && *q.Denominator > 0 {
		counts := reportRate(q.StudioCounts)
		if q.Complete {
			return fmt.Sprintf("%.1f%% (%s)", float64(*q.Numerator)*100/float64(*q.Denominator), strings.ReplaceAll(counts, " ", ""))
		}
		return counts
	}
	if run.Dashboard.Latency.P50 != nil {
		return reportScaled(run.Dashboard.Latency.P50, 1000, "s")
	}
	if run.Summary.CompletionRate.Denominator != nil && *run.Summary.CompletionRate.Denominator > 0 {
		return reportRate(run.Summary.CompletionRate)
	}
	return "—"
}

func reportRunCompactMetricFor(c *ui.Context, run core.ReportRun, preferDecode bool) string {
	var parts []string
	if q := run.Dashboard.Quality; q.Numerator != nil && q.Denominator != nil && *q.Denominator > 0 {
		parts = append(parts, pick(q.Complete, fmt.Sprintf("%.1f%%", float64(*q.Numerator)*100/float64(*q.Denominator)), strings.ReplaceAll(reportRate(q.StudioCounts), " ", "")))
	}
	if speed := reportRunSpeedValue(run, preferDecode); speed != nil {
		parts = append(parts, reportDecimal(*speed)+" tok/s")
	} else if len(parts) == 0 && run.Dashboard.Latency.P50 != nil {
		parts = append(parts, reportScaled(run.Dashboard.Latency.P50, 1000, "s"))
	}
	return strings.Join(parts, " · ")
}

func reportRunPerfSummary(run core.ReportRun, preferDecode bool) string {
	var parts []string
	if speed := reportRunSpeedValue(run, preferDecode); speed != nil {
		parts = append(parts, reportDecimal(*speed)+" tok/s")
	}
	if run.Dashboard.SampledPeakRSSBytes != nil {
		parts = append(parts, reportScaled(run.Dashboard.SampledPeakRSSBytes, 1<<30, "GiB"))
	}
	return strings.Join(parts, " · ")
}

func reportRunSubtitleParts(run core.ReportRun, facets reportBatchFacets) []string {
	parts := appendNonEmpty(nil, cmp.Or(reportRunEngine(run), core.ComputeBackendLabel(run.Profile.Engine.Backend)))
	if run.ContextSize != nil && *run.ContextSize > 0 {
		parts = append(parts, formatContextTokens(*run.ContextSize))
	}
	if facets.multiBundle && strings.TrimSpace(run.Facets.BundleLabel) != "" {
		parts = append(parts, displayValue(run.Facets.BundleLabel))
	}
	if facets.comboCounts[reportRunComboKey(run)] > 1 || len(parts) == 0 {
		parts = appendNonEmpty(parts, shortRunIDTime(run.Source.RunID))
	}
	return parts
}

func reportRunTriggerTitle(run core.ReportRun, facets reportBatchFacets) string {
	parts := []string{reportModel(run)}
	if eng := reportRunEngine(run); eng != "" && (facets.multiEngine || !facets.multiModel) {
		parts = append(parts, eng)
	}
	if run.ContextSize != nil && *run.ContextSize > 0 && facets.multiContext {
		parts = append(parts, formatContextTokens(*run.ContextSize))
	}
	if facets.multiBundle && strings.TrimSpace(run.Facets.BundleLabel) != "" {
		parts = append(parts, displayValue(run.Facets.BundleLabel))
	}
	if facets.comboCounts[reportRunComboKey(run)] > 1 {
		parts = appendNonEmpty(parts, shortRunIDTime(run.Source.RunID))
	}
	return strings.Join(parts, " · ")
}

func reportRunLabelFor(c *ui.Context, index int, run core.ReportRun, facets reportBatchFacets) string {
	var parts []string
	if index >= 0 {
		parts = append(parts, fmt.Sprintf("#%d", index+1))
	}
	parts = append(parts, reportModel(run))
	parts = append(parts, reportRunSubtitleParts(run, facets)...)
	return strings.Join(appendNonEmpty(parts, reportRunCompactMetricFor(c, run, facets.allDecodeSpeed)), " · ")
}

func reportRunMatchesQuery(index int, run core.ReportRun, query string) bool {
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" {
		return true
	}
	fields := []string{fmt.Sprintf("#%d", index+1), reportModel(run), run.Model, reportRunEngine(run), run.Facets.BundleLabel, run.Source.RunID, run.Profile.Engine.Backend}
	if run.ContextSize != nil && *run.ContextSize > 0 {
		fields = append(fields, formatContextTokens(*run.ContextSize))
	}
	return slices.ContainsFunc(fields, func(f string) bool { return f != "" && strings.Contains(strings.ToLower(f), q) })
}

func orderedBatchRunIndices(runs []core.ReportRun, sortMode int, preferDecode bool) []int {
	indices := make([]int, len(runs))
	for i := range runs {
		indices[i] = i
	}
	if sortMode == batchOverviewSortDefault {
		return indices
	}
	compareQuality := func(a, b int) int {
		ra, oka := reportRunQualityRatio(runs[a])
		rb, okb := reportRunQualityRatio(runs[b])
		if oka != okb {
			return pick(oka, -1, 1)
		}
		if !oka {
			return 0
		}
		return cmp.Compare(rb, ra)
	}
	compareSpeed := func(a, b int) int {
		return cmpDescFloatPtr(reportRunSpeedValue(runs[a], preferDecode), reportRunSpeedValue(runs[b], preferDecode))
	}
	slices.SortStableFunc(indices, func(a, b int) int {
		first, second := compareQuality, compareSpeed
		if sortMode == batchOverviewSortSpeed {
			first, second = compareSpeed, compareQuality
		}
		return cmp.Or(first(a, b), second(a, b), cmp.Compare(a, b))
	})
	return indices
}

func batchSortOptionLabel(c *ui.Context, mode int) string {
	switch mode {
	case batchOverviewSortQuality:
		return tr(c, "reports.batch.sort_quality")
	case batchOverviewSortSpeed:
		return tr(c, "reports.batch.sort_speed")
	default:
		return tr(c, "reports.batch.sort_default")
	}
}

func (r *reportViewState) selectRun(index int) {
	if r.index == nil || index < 0 || index >= len(r.index.Runs) || index == r.run {
		return
	}
	r.run, r.runQuery, r.requestsPage, r.requestsQuery, r.requestsFilter = index, "", 0, "", ""
	r.categories, r.requests = pageTableState{}, pageTableState{}
	r.detailCaseOpen, r.detailCaseIndex, r.svgIndex = false, -1, 0
	r.releaseSVGStage()
}

func (r *reportViewState) runPicker(c *ui.Context, facets reportBatchFacets) {
	t, runs := tokens(c), r.index.Runs
	pickerLabel, current := tr(c, "reports.detail.select_run"), runs[r.run]
	currentAria, currentTitle, currentMetric := reportRunLabelFor(c, r.run, current, facets), reportRunTriggerTitle(current, facets), reportRunCompactMetricFor(c, current, facets.allDecodeSpeed)

	studioTooltipGroup(c, ui.Row(c).AlignItems(ui.Center).Gap(t.Density.Tight+2).Shrink(0), func() {
		secondaryCaption(c, pickerLabel).SingleLine().Shrink(0).Role(ui.RoleNone)
		chosen := r.run
		selectRun := studioSelect(c.Key("report-run-select"), &chosen)
		if !selectRun.Open() && r.runQuery != "" {
			r.runQuery = ""
		}
		var triggerTitleEl ui.Element
		selectRun.Trigger.Width(340).MaxWidthPercent(100).Label(pickerLabel).Value(currentAria).Children(func() {
			hCenter(c, t.Density.Tight+2, func() {
				ui.Box(c).Size(6, 6).Radius(t.Radius.Full).Shrink(0).Background(reportRunDotColor(c, current))
				mutedNum(c, fmt.Sprintf("#%d", r.run+1)).Width(c.Theme().Rem(2.1)).SingleLine().Shrink(0)
				renderBrandModelIcon(c, reportModel(current), 14)
				triggerTitleEl = ui.Text(c, currentTitle).Bold().FontSize(t.Type.Caption).FontFeatures("tnum").TextColor(t.Color.FgPrimary).Grow(1).MinWidth(0).SingleLine().TruncateMiddle()
				if currentMetric != "" {
					captionNum(c, currentMetric).SingleLine().Shrink(0)
				}
			}).FillWidth().MinWidth(0)
		})
		tooltipOnParentIfTruncated(c, selectRun.Trigger, triggerTitleEl, currentTitle, currentTitle, t.Type.Caption, 700)
		selectRun.Popup(func(panel ui.Element) {
			panel.MinWidth(440).MaxWidth(560)
			vStack(c, t.Density.Tight, func() {
				if len(runs) >= 6 {
					selectRun.SearchField(&r.runQuery).Placeholder(tr(c, "reports.detail.search_runs_placeholder")).Label(tr(c, "reports.detail.search_runs_aria"))
				}
				matched := 0
				components.ScrollView(c, components.ScrollViewOptions{}).Label(pickerLabel).MaxHeight(320).Children(func() {
					vStack(c, t.Density.Hairline, func() {
						for i, run := range runs {
							if !reportRunMatchesQuery(i, run, r.runQuery) {
								continue
							}
							matched++
							selected := i == r.run
							sub := strings.Join(reportRunSubtitleParts(run, facets), " · ")
							scoreLine, perfLine, modelText := reportRunScoreSummaryFor(c, run), reportRunPerfSummary(run, facets.allDecodeSpeed), reportModel(run)
							item := selectRun.Item(i).Label(reportRunLabelFor(c, i, run, facets))
							var titleEl, subEl ui.Element
							item.Children(func() {
								hCenter(c, t.Density.Row, func() {
									ui.Box(c).Size(6, 6).Radius(t.Radius.Full).Shrink(0).Background(reportRunDotColor(c, run))
									mutedNum(c, fmt.Sprintf("#%d", i+1)).Width(c.Theme().Rem(2.1)).Shrink(0).SingleLine()
									ui.Box(c).Size(16, 16).Shrink(0).AlignItems(ui.Center).Justify(ui.Center).Children(func() { renderBrandModelIcon(c, modelText, 15) })
									vGrow(c, 1, func() {
										titleEl = ui.Text(c, modelText).FontSize(t.Type.Body).TextColor(t.Color.FgPrimary).MinWidth(0).SingleLine().TruncateMiddle()
										if selected {
											titleEl.Bold()
										}
										if sub != "" {
											subEl = captionNum(c, sub).MinWidth(0).SingleLine()
										}
									})
									ui.Column(c).Shrink(0).AlignItems(ui.End).Gap(1).Children(func() {
										ui.Text(c, scoreLine).Bold().FontSize(t.Type.Caption).FontFeatures("tnum").TextColor(pick(scoreLine == "—", t.Color.FgTertiary, t.Color.FgPrimary)).SingleLine()
										if perfLine != "" {
											captionNum(c, perfLine).SingleLine()
										}
									})
									ui.Box(c).Width(14).Shrink(0).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
										if selected {
											components.Icon(c, remixicon.Check).Size(13, 13).TextColor(t.Color.Accent).Role(ui.RoleNone)
										}
									})
								}).FillWidth().MinWidth(0)
							})
							var tips []string
							if isElementTextTruncated(c, titleEl, modelText, modelText, t.Type.Body, pick(selected, 700, 400)) {
								tips = append(tips, modelText)
							}
							if sub != "" && isElementTextTruncated(c, subEl, sub, sub, t.Type.Caption, 400) {
								tips = append(tips, sub)
							}
							if len(tips) > 0 {
								studioTooltip(c, item, strings.Join(tips, "\n"))
							}
						}
					})
				})
				if matched == 0 {
					ui.Box(c).FillWidth().Padding(t.Density.Row, t.Density.Stack).Children(func() {
						prettyText(c, tr(c, "reports.detail.search_runs_empty")).FontSize(t.Type.Caption).TextColor(t.Color.FgSecondary)
					})
				}
			})
		})
		if selectRun.Trigger.Changed() {
			r.selectRun(chosen)
		}
		outlineIconButton(c, remixicon.ArrowLeft, tr(c, "reports.detail.prev_run")).Disabled(r.run <= 0).OnClick(func() { r.selectRun(r.run - 1) })
		outlineIconButton(c, remixicon.ArrowRight, tr(c, "reports.detail.next_run")).Disabled(r.run >= len(runs)-1).OnClick(func() { r.selectRun(r.run + 1) })
	})
}

func (r *reportViewState) batchOverviewView(c *ui.Context, facets reportBatchFacets) {
	t, runs := tokens(c), r.index.Runs
	if len(runs) <= 1 {
		return
	}
	trailing := func() {
		studioTooltipGroup(c, ui.Row(c).AlignItems(ui.Center).Gap(t.Density.Row).Shrink(0), func() {
			smBadge(c, trf(c, "reports.list.run_count", "count", len(runs)), stateNeutral, badgeSoft)
			if !r.overviewCollapsed {
				segmentedControl(c, tr(c, "reports.batch.sort_aria"), &r.overviewSort, []components.NativeSelectOption[int]{
					{Value: batchOverviewSortDefault, Label: batchSortOptionLabel(c, batchOverviewSortDefault)},
					{Value: batchOverviewSortQuality, Label: batchSortOptionLabel(c, batchOverviewSortQuality)},
					{Value: batchOverviewSortSpeed, Label: batchSortOptionLabel(c, batchOverviewSortSpeed)},
				})
			}
			outlineIconButton(c, pick(r.overviewCollapsed, remixicon.ChevronDown, remixicon.ChevronUp), tr(c, pick(r.overviewCollapsed, "reports.batch.expand", "reports.batch.collapse"))).
				Expanded(!r.overviewCollapsed).OnClick(func() { r.overviewCollapsed = !r.overviewCollapsed })
		})
	}
	reportSectionCard(c, remixicon.List, tr(c, "reports.batch.title"), trailing, func() {
		collapseReveal(c, "report-batch-overview-body", !r.overviewCollapsed, 0, func() {
			ordered := orderedBatchRunIndices(runs, r.overviewSort, facets.allDecodeSpeed)
			speedColTitle := tr(c, pick(facets.allDecodeSpeed, "common.col.decode_tps", "reports.throughput.output_tokens_per_sec"))
			columns := []ui.TableColumn{
				{Title: "#", Width: c.Theme().Rem(4.2)}, {Title: tr(c, "common.model"), MinWidth: c.Theme().Rem(13.8)}, {Title: tr(c, "common.engine"), MinWidth: c.Theme().Rem(7.0)},
			}
			bundleCol := -1
			if facets.multiBundle {
				bundleCol = len(columns)
				columns = append(columns, ui.TableColumn{Title: tr(c, "common.task_set"), MinWidth: c.Theme().Rem(8.5)})
			}
			qualityCol := len(columns)
			speedCol, latencyCol, memCol := qualityCol+1, qualityCol+2, qualityCol+3
			columns = append(columns,
				ui.TableColumn{Title: tr(c, "reports.metrics.answer_pass"), MinWidth: c.Theme().Rem(10.8)},
				ui.TableColumn{Title: speedColTitle, MinWidth: c.Theme().Rem(10.7)},
				ui.TableColumn{Title: tr(c, "common.metric.median_latency"), MinWidth: c.Theme().Rem(6.8)},
				ui.TableColumn{Title: tr(c, "common.metric.process_memory"), MinWidth: c.Theme().Rem(6.2)},
			)

			r.overview.selectedKey = r.run
			selectableTable(&r.overview, func(row int) any { return ordered[row] }, func(row int) string {
				return reportRunLabelFor(c, ordered[row], runs[ordered[row]], facets)
			})
			applyMaterial(c, ui.Box(c).FillWidth().MinWidth(0).Clip(), materialInset).Children(func() {
				pageTable(c.Key("report-batch-overview"), &r.overview, tr(c, "reports.batch.aria_label"), columns, len(ordered), func(row, col int) {
					idx := ordered[row]
					run, active := runs[idx], idx == r.run
					switch col {
					case 0:
						hCenter(c, t.Density.Tight, func() {
							ui.Box(c).Size(6, 6).Radius(t.Radius.Full).Shrink(0).Background(reportRunDotColor(c, run))
							captionNum(c, fmt.Sprintf("#%d", idx+1)).SingleLine()
						})
					case 1:
						baseModel := reportModel(run)
						modelName := baseModel
						if facets.comboCounts[reportRunComboKey(run)] > 1 {
							if ts := shortRunIDTime(run.Source.RunID); ts != "" {
								modelName += " · " + ts
							}
						}
						hCenter(c, t.Density.Tight+2, func() {
							ui.Box(c).Size(15, 15).Shrink(0).AlignItems(ui.Center).Justify(ui.Center).Children(func() { renderBrandModelIcon(c, baseModel, 14) })
							el := ui.Text(c, modelName).FontFeatures("tnum").Grow(1).MinWidth(0).SingleLine().TruncateMiddle()
							if active {
								el.Bold()
							}
							hoverTooltipIfTruncated(c, el, modelName, modelName, t.Type.Body, pick(active, 700, 400))
						}).FillWidth().MinWidth(0)
					case 2:
						rawEng := reportRunEngine(run)
						eng := cmp.Or(rawEng, core.ComputeBackendLabel(run.Profile.Engine.Backend))
						if run.ContextSize != nil && *run.ContextSize > 0 && facets.multiContext {
							eng = strings.Join(appendNonEmpty(nil, eng, formatContextTokens(*run.ContextSize)), " · ")
						}
						colFg := pick(eng == "", t.Color.FgTertiary, t.Color.FgSecondary)
						eng = cmp.Or(eng, "—")
						renderText := func() {
							engEl := ui.Text(c, eng).FontSize(t.Type.Caption).FontFeatures("tnum").TextColor(colFg).MinWidth(0).SingleLine()
							hoverTooltipIfTruncated(c, engEl, eng, eng, t.Type.Caption, 400)
						}
						if rawEng != "" {
							hCenter(c, t.Density.Tight, func() {
								renderBrandEngineIcon(c, rawEng, 13, colFg)
								renderText()
							}).FillWidth().MinWidth(0)
						} else {
							renderText()
						}
					case bundleCol:
						b := reportText(run.Facets.BundleLabel)
						bEl := ui.Text(c, b).FontSize(t.Type.Caption).TextColor(pick(b == "—", t.Color.FgTertiary, t.Color.FgSecondary)).MinWidth(0).SingleLine()
						hoverTooltipIfTruncated(c, bEl, b, b, t.Type.Caption, 400)
					case qualityCol:
						if q := run.Dashboard.Quality; q.Numerator != nil && q.Denominator != nil && *q.Denominator > 0 {
							ratio := float64(*q.Numerator) / float64(*q.Denominator)
							barColor := pick(!q.Complete, t.Color.Active.Solid, pick(ratio < 0.5, t.Color.Warning.Solid, t.Color.Success.Solid))
							hCenter(c, t.Density.Tight+2, func() {
								ui.Text(c, reportRunScoreSummaryFor(c, run)).FontFeatures("tnum").Shrink(0).SingleLine()
								reportRatioBar(c, ratio, 34, 4, barColor)
							})
						} else {
							ui.Text(c, "—").TextColor(t.Color.FgTertiary).SingleLine()
						}
					case speedCol:
						if speed := reportRunSpeedValue(run, facets.allDecodeSpeed); speed == nil {
							ui.Text(c, "—").TextColor(t.Color.FgTertiary).SingleLine()
						} else {
							ui.Text(c, reportDecimal(*speed)).FontFeatures("tnum").SingleLine()
						}
					case latencyCol:
						lat := reportScaled(run.Dashboard.Latency.P50, 1000, "s")
						ui.Text(c, lat).FontFeatures("tnum").TextColor(pick(lat == "—", t.Color.FgTertiary, t.Color.FgPrimary)).SingleLine()
					case memCol:
						mem := reportScaled(run.Dashboard.SampledPeakRSSBytes, 1<<30, "GiB")
						ui.Text(c, mem).FontFeatures("tnum").TextColor(pick(mem == "—", t.Color.FgTertiary, t.Color.FgPrimary)).SingleLine()
					}
				}).MaxHeight(c.Theme().Space(10)*6 + c.Theme().Space(9))
			})
			if r.overview.clicked || r.overview.submitted {
				if chosen, ok := r.overview.selectedKey.(int); ok {
					r.selectRun(chosen)
				}
			}
		})
	})
}
