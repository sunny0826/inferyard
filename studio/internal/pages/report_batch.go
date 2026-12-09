package pages

import (
	"cmp"
	"fmt"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/components"
	"inferyard/studio/internal/core"
	remixicon "inferyard/studio/internal/icons/kubai"
)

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

	studioTooltipGroup(c, ui.Row(c).Wrap().MinWidth(0).MaxWidthPercent(100).AlignItems(ui.Center).Gap(t.Density.Tight+2), func() {
		secondaryCaption(c, pickerLabel).SingleLine().Shrink(0).Role(ui.RoleNone)
		chosen := r.run
		selectRun := studioSelect(c.Key("report-run-select"), &chosen)
		if !selectRun.Open() && r.runQuery != "" {
			r.runQuery = ""
		}
		var triggerTitleEl ui.Element
		selectRun.Trigger.Grow(1).MinWidth(180).MaxWidth(360).MaxWidthPercent(100).Label(pickerLabel).Value(currentAria).Children(func() {
			hCenter(c, t.Density.Tight+2, func() {
				ui.Box(c).Size(6, 6).Radius(t.Radius.Full).Shrink(0).Background(reportRunDotColor(c, current))
				mutedNum(c, fmt.Sprintf("#%d", r.run+1)).MinWidth(c.Theme().Rem(2.4)).SingleLine().Shrink(0)
				renderBrandModelIcon(c, reportModel(current), 14)
				triggerTitleEl = ui.Text(c, currentTitle).Bold().FontSize(t.Type.Caption).FontFeatures("tnum").TextColor(t.Color.FgPrimary).Grow(1).MinWidth(0).SingleLine().TruncateMiddle()
				if currentMetric != "" {
					captionNum(c, currentMetric).SingleLine().Shrink(0)
				}
			}).FillWidth().MinWidth(0)
		})
		tooltipOnParentIfTruncated(c, selectRun.Trigger, triggerTitleEl, currentTitle, currentTitle, t.Type.Caption, 700)
		selectRun.Popup(func(panel ui.Element) {
			winW, _ := c.Size()
			popupMaxW := float32(560)
			if winW > 0 {
				popupMaxW = min(popupMaxW, max(float32(260), winW-32))
			}
			panel.MinWidth(min(float32(440), popupMaxW)).MaxWidth(popupMaxW)
			vStack(c, t.Density.Tight, func() {
				if len(runs) >= 6 {
					selectRun.SearchField(&r.runQuery).Placeholder(tr(c, "reports.detail.search_runs_placeholder")).Label(tr(c, "reports.detail.search_runs_aria"))
				}
				matched := 0
				verticalFadeScroll(c, "report-run-picker", 320, pickerLabel, func() {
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
									mutedNum(c, fmt.Sprintf("#%d", i+1)).MinWidth(c.Theme().Rem(2.4)).Shrink(0).SingleLine()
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
				{Title: "#", Width: c.Theme().Rem(4.2)}, {Title: tr(c, "common.model"), MinWidth: c.Theme().Rem(14)}, {Title: tr(c, "common.engine"), MinWidth: c.Theme().Rem(10.5)},
			}
			bundleCol := -1
			if facets.multiBundle {
				bundleCol = len(columns)
				columns = append(columns, ui.TableColumn{Title: tr(c, "common.task_set"), MinWidth: c.Theme().Rem(10)})
			}
			qualityCol := len(columns)
			speedCol, latencyCol, memCol := qualityCol+1, qualityCol+2, qualityCol+3
			columns = append(columns,
				ui.TableColumn{Title: tr(c, "reports.metrics.answer_pass"), MinWidth: c.Theme().Rem(11.5)},
				ui.TableColumn{Title: speedColTitle, MinWidth: c.Theme().Rem(13.5)},
				ui.TableColumn{Title: tr(c, "common.metric.median_latency"), MinWidth: c.Theme().Rem(12.5)},
				ui.TableColumn{Title: tr(c, "common.metric.process_memory"), MinWidth: c.Theme().Rem(9.5)},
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
							studioTooltipIfTruncated(c, el, modelName, modelName, t.Type.Body, active)
						}).FillWidth().MinWidth(0)
					case 2:
						rawEng := reportRunEngine(run)
						eng := cmp.Or(rawEng, core.ComputeBackendLabel(run.Profile.Engine.Backend))
						if run.ContextSize != nil && *run.ContextSize > 0 && facets.multiContext {
							eng = strings.Join(appendNonEmpty(nil, eng, formatContextTokens(*run.ContextSize)), " · ")
						}
						colFg := pick(eng == "", t.Color.FgTertiary, t.Color.FgSecondary)
						hasEng := eng != ""
						eng = cmp.Or(eng, "—")
						renderText := func() {
							engEl := ui.Text(c, eng).FontSize(t.Type.Caption).FontFeatures("tnum").TextColor(colFg).MinWidth(0).SingleLine().TruncateMiddle()
							if hasEng {
								studioTooltipIfTruncated(c, engEl, eng, eng, t.Type.Caption, false)
							}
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
						bEl := ui.Text(c, b).FontSize(t.Type.Caption).TextColor(pick(b == "—", t.Color.FgTertiary, t.Color.FgSecondary)).MinWidth(0).SingleLine().TruncateMiddle()
						if b != "—" {
							studioTooltipIfTruncated(c, bEl, b, b, t.Type.Caption, false)
						}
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
