package pages

import (
	"fmt"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/components"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/icons/remixicon"
)

func (r *reportViewState) selectRun(index int) {
	if r.index == nil || index < 0 || index >= len(r.index.Runs) || index == r.run {
		return
	}
	r.run = index
	r.runQuery = ""
	r.categories, r.requests = pageTableState{}, pageTableState{}
	r.requestsPage = 0
	r.requestsQuery, r.requestsFilter = "", ""
	r.detailCaseOpen, r.detailCaseIndex = false, -1
	r.svgIndex = 0
	r.releaseSVGStage()
}

func (r *reportViewState) runPicker(c *ui.Context, facets reportBatchFacets) {
	t := tokens(c)
	runs := r.index.Runs
	pickerLabel := tr(c, "reports.detail.select_run")
	current := runs[r.run]
	currentAria := reportRunLabelFor(c, r.run, current, facets)
	currentTitle := reportRunTriggerTitle(current, facets)
	currentMetric := reportRunCompactMetricFor(c, current, facets.allDecodeSpeed)

	studioTooltipGroup(c, ui.Row(c).AlignItems(ui.Center).Gap(t.Density.Tight+2).Shrink(0), func() {
		ui.Text(c, pickerLabel).FontSize(t.Type.Caption).TextColor(t.Color.FgSecondary).SingleLine().Shrink(0).Role(ui.RoleNone)
		chosen := r.run
		selectRun := studioSelect(c.Key("report-run-select"), &chosen)
		if !selectRun.Open() && r.runQuery != "" {
			r.runQuery = ""
		}
		var triggerTitleEl ui.Element
		selectRun.Trigger.Width(340).MaxWidthPercent(100).Label(pickerLabel).Value(currentAria).Children(func() {
			ui.Row(c).FillWidth().MinWidth(0).AlignItems(ui.Center).Gap(t.Density.Tight + 2).Children(func() {
				ui.Box(c).Size(6, 6).Radius(t.Radius.Full).Shrink(0).Background(reportRunDotColor(c, current))
				ui.Text(c, fmt.Sprintf("#%d", r.run+1)).FontSize(t.Type.Caption).FontFeatures("tnum").
					TextColor(t.Color.FgTertiary).Width(c.Theme().Rem(2.1)).SingleLine().Shrink(0)
				renderBrandModelIcon(c, reportModel(current), 14)
				triggerTitleEl = ui.Text(c, currentTitle).Bold().FontSize(t.Type.Caption).FontFeatures("tnum").TextColor(t.Color.FgPrimary).Grow(1).MinWidth(0).SingleLine().TruncateMiddle()
				if currentMetric != "" {
					ui.Text(c, currentMetric).FontSize(t.Type.Caption).FontFeatures("tnum").TextColor(t.Color.FgSecondary).SingleLine().Shrink(0)
				}
			})
		})
		tooltipOnParentIfTruncated(c, selectRun.Trigger, triggerTitleEl, currentTitle, currentTitle, t.Type.Caption, 700)
		selectRun.Popup(func(panel ui.Element) {
			panel.MinWidth(440).MaxWidth(560)
			ui.Column(c).FillWidth().Gap(t.Density.Tight).Children(func() {
				if len(runs) >= 6 {
					selectRun.SearchField(&r.runQuery).
						Placeholder(tr(c, "reports.detail.search_runs_placeholder")).
						Label(tr(c, "reports.detail.search_runs_aria"))
				}
				matched := 0
				components.ScrollView(c, components.ScrollViewOptions{}).Label(pickerLabel).MaxHeight(320).Children(func() {
					ui.Column(c).FillWidth().Gap(t.Density.Hairline).Children(func() {
						for i, run := range runs {
							if !reportRunMatchesQuery(i, run, r.runQuery) {
								continue
							}
							matched++
							selected := i == r.run
							itemLabel := reportRunLabelFor(c, i, run, facets)
							sub := strings.Join(reportRunSubtitleParts(run, facets), " · ")
							scoreLine := reportRunScoreSummaryFor(c, run)
							perfLine := reportRunPerfSummary(run, facets.allDecodeSpeed)
							item := selectRun.Item(i).Label(itemLabel)
							var titleEl, subEl ui.Element
							modelText := reportModel(run)
							item.Children(func() {
								ui.Row(c).FillWidth().MinWidth(0).AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
									ui.Box(c).Size(6, 6).Radius(t.Radius.Full).Shrink(0).Background(reportRunDotColor(c, run))
									ui.Text(c, fmt.Sprintf("#%d", i+1)).FontSize(t.Type.Caption).FontFeatures("tnum").
										TextColor(t.Color.FgTertiary).Width(c.Theme().Rem(2.1)).Shrink(0).SingleLine()
									ui.Box(c).Size(16, 16).Shrink(0).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
										renderBrandModelIcon(c, modelText, 15)
									})
									ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
										titleEl = ui.Text(c, modelText).FontSize(t.Type.Body).TextColor(t.Color.FgPrimary).MinWidth(0).SingleLine().TruncateMiddle()
										if selected {
											titleEl.Bold()
										}
										if sub != "" {
											subEl = ui.Text(c, sub).FontSize(t.Type.Caption).FontFeatures("tnum").TextColor(t.Color.FgSecondary).MinWidth(0).SingleLine()
										}
									})
									ui.Column(c).Shrink(0).AlignItems(ui.End).Gap(1).Children(func() {
										scoreCol := t.Color.FgPrimary
										if scoreLine == "—" {
											scoreCol = t.Color.FgTertiary
										}
										ui.Text(c, scoreLine).Bold().FontSize(t.Type.Caption).FontFeatures("tnum").TextColor(scoreCol).SingleLine()
										if perfLine != "" {
											ui.Text(c, perfLine).FontSize(t.Type.Caption).FontFeatures("tnum").TextColor(t.Color.FgSecondary).SingleLine()
										}
									})
									ui.Box(c).Width(14).Shrink(0).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
										if selected {
											components.Icon(c, remixicon.Check).Size(13, 13).TextColor(t.Color.Accent).Role(ui.RoleNone)
										}
									})
								})
							})
							w := 400
							if selected {
								w = 700
							}
							var tips []string
							if isElementTextTruncated(c, titleEl, modelText, modelText, t.Type.Body, w) {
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
		if outlineIconButton(c, remixicon.ArrowLeft, tr(c, "reports.detail.prev_run")).Disabled(r.run <= 0).Clicked() {
			r.selectRun(r.run - 1)
		}
		if outlineIconButton(c, remixicon.ArrowRight, tr(c, "reports.detail.next_run")).Disabled(r.run >= len(runs)-1).Clicked() {
			r.selectRun(r.run + 1)
		}
	})
}

func (r *reportViewState) batchOverviewView(c *ui.Context, facets reportBatchFacets) {
	t := tokens(c)
	runs := r.index.Runs
	if len(runs) <= 1 {
		return
	}
	trailing := func() {
		studioTooltipGroup(c, ui.Row(c).AlignItems(ui.Center).Gap(t.Density.Row).Shrink(0), func() {
			inlineBadge(c, trf(c, "reports.list.run_count", "count", len(runs)), stateNeutral, badgeOptions{Size: sizeSM, Style: badgeSoft})
			if !r.overviewCollapsed {
				sortAria := tr(c, "reports.batch.sort_aria")
				segmentedControl(c, sortAria, &r.overviewSort, []components.NativeSelectOption[int]{
					{Value: batchOverviewSortDefault, Label: batchSortOptionLabel(c, batchOverviewSortDefault)},
					{Value: batchOverviewSortQuality, Label: batchSortOptionLabel(c, batchOverviewSortQuality)},
					{Value: batchOverviewSortSpeed, Label: batchSortOptionLabel(c, batchOverviewSortSpeed)},
				})
			}
			toggleIcon := remixicon.ChevronUp
			toggleLabel := tr(c, "reports.batch.collapse")
			if r.overviewCollapsed {
				toggleIcon = remixicon.ChevronDown
				toggleLabel = tr(c, "reports.batch.expand")
			}
			if outlineIconButton(c, toggleIcon, toggleLabel).Expanded(!r.overviewCollapsed).Clicked() {
				r.overviewCollapsed = !r.overviewCollapsed
			}
		})
	}

	body := func() {
		collapseReveal(c, "report-batch-overview-body", !r.overviewCollapsed, 0, func() {
			ordered := orderedBatchRunIndices(runs, r.overviewSort, facets.allDecodeSpeed)
			speedColTitle := tr(c, "reports.batch.col_output_tps")
			if facets.allDecodeSpeed {
				speedColTitle = tr(c, "reports.batch.col_decode_tps")
			}
			columns := []ui.TableColumn{
				{Title: "#", Width: c.Theme().Rem(4.2)},
				{Title: tr(c, "reports.detail.profile.model"), MinWidth: c.Theme().Rem(13.8)},
				{Title: tr(c, "reports.detail.profile.engine"), MinWidth: c.Theme().Rem(7.0)},
			}
			bundleCol := -1
			if facets.multiBundle {
				bundleCol = len(columns)
				columns = append(columns, ui.TableColumn{Title: tr(c, "reports.detail.profile.bundle"), MinWidth: c.Theme().Rem(8.5)})
			}
			qualityCol := len(columns)
			speedCol := qualityCol + 1
			latencyCol := qualityCol + 2
			memCol := qualityCol + 3
			columns = append(columns,
				ui.TableColumn{Title: tr(c, "reports.metrics.answer_pass"), MinWidth: c.Theme().Rem(10.8)},
				ui.TableColumn{Title: speedColTitle, MinWidth: c.Theme().Rem(10.7)},
				ui.TableColumn{Title: tr(c, "reports.batch.col_median_latency"), MinWidth: c.Theme().Rem(6.8)},
				ui.TableColumn{Title: tr(c, "reports.batch.col_process_memory"), MinWidth: c.Theme().Rem(6.2)},
			)

			r.overview.selectedKey = r.run
			selectableTable(
				&r.overview,
				func(row int) any { return ordered[row] },
				func(row int) string {
					idx := ordered[row]
					return reportRunLabelFor(c, idx, runs[idx], facets)
				},
			)
			applyMaterial(c, ui.Box(c).FillWidth().MinWidth(0).Clip(), materialInset).Children(func() {
				pageTable(c.Key("report-batch-overview"), &r.overview, tr(c, "reports.batch.aria_label"), columns, len(ordered), func(row, col int) {
					idx := ordered[row]
					run := runs[idx]
					active := idx == r.run
					switch col {
					case 0:
						ui.Row(c).AlignItems(ui.Center).Gap(t.Density.Tight).Children(func() {
							ui.Box(c).Size(6, 6).Radius(t.Radius.Full).Shrink(0).Background(reportRunDotColor(c, run))
							ui.Text(c, fmt.Sprintf("#%d", idx+1)).FontSize(t.Type.Caption).FontFeatures("tnum").TextColor(t.Color.FgSecondary).SingleLine()
						})
					case 1:
						baseModel := reportModel(run)
						modelName := baseModel
						if facets.comboCounts[reportRunComboKey(run)] > 1 {
							if ts := shortRunIDTime(run.Source.RunID); ts != "" {
								modelName += " · " + ts
							}
						}
						ui.Row(c).FillWidth().MinWidth(0).AlignItems(ui.Center).Gap(t.Density.Tight + 2).Children(func() {
							ui.Box(c).Size(15, 15).Shrink(0).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
								renderBrandModelIcon(c, baseModel, 14)
							})
							el := ui.Text(c, modelName).FontFeatures("tnum").Grow(1).MinWidth(0).SingleLine().TruncateMiddle()
							w := 400
							if active {
								el.Bold()
								w = 700
							}
							hoverTooltipIfTruncated(c, el, modelName, modelName, t.Type.Body, w)
						})
					case 2:
						rawEng := reportRunEngine(run)
						eng := rawEng
						if eng == "" {
							eng = core.ComputeBackendLabel(run.Profile.Engine.Backend)
						}
						if run.ContextSize != nil && *run.ContextSize > 0 && facets.multiContext {
							if eng != "" {
								eng += " · " + formatContextTokens(*run.ContextSize)
							} else {
								eng = formatContextTokens(*run.ContextSize)
							}
						}
						colFg := t.Color.FgSecondary
						if eng == "" {
							eng, colFg = "—", t.Color.FgTertiary
						}
						if rawEng != "" {
							ui.Row(c).FillWidth().MinWidth(0).AlignItems(ui.Center).Gap(t.Density.Tight).Children(func() {
								renderBrandEngineIcon(c, rawEng, 13, colFg)
								engEl := ui.Text(c, eng).FontSize(t.Type.Caption).FontFeatures("tnum").TextColor(colFg).MinWidth(0).SingleLine()
								hoverTooltipIfTruncated(c, engEl, eng, eng, t.Type.Caption, 400)
							})
						} else {
							engEl := ui.Text(c, eng).FontSize(t.Type.Caption).FontFeatures("tnum").TextColor(colFg).MinWidth(0).SingleLine()
							hoverTooltipIfTruncated(c, engEl, eng, eng, t.Type.Caption, 400)
						}
					case bundleCol:
						b := reportText(run.Facets.BundleLabel)
						colFg := t.Color.FgSecondary
						if b == "—" {
							colFg = t.Color.FgTertiary
						}
						bEl := ui.Text(c, b).FontSize(t.Type.Caption).TextColor(colFg).MinWidth(0).SingleLine()
						hoverTooltipIfTruncated(c, bEl, b, b, t.Type.Caption, 400)
					case qualityCol:
						q := run.Dashboard.Quality
						if q.Numerator != nil && q.Denominator != nil && *q.Denominator > 0 {
							ratio := float64(*q.Numerator) / float64(*q.Denominator)
							barColor := t.Color.Success.Solid
							if !q.Complete {
								barColor = t.Color.Active.Solid
							} else if ratio < 0.5 {
								barColor = t.Color.Warning.Solid
							}
							ui.Row(c).AlignItems(ui.Center).Gap(t.Density.Tight + 2).Children(func() {
								ui.Text(c, reportRunScoreSummaryFor(c, run)).FontFeatures("tnum").Shrink(0).SingleLine()
								reportRatioBar(c, ratio, 34, 4, barColor)
							})
						} else {
							ui.Text(c, "—").TextColor(t.Color.FgTertiary).SingleLine()
						}
					case speedCol:
						speed := reportRunSpeedValue(run, facets.allDecodeSpeed)
						if speed == nil {
							ui.Text(c, "—").TextColor(t.Color.FgTertiary).SingleLine()
						} else {
							ui.Text(c, reportDecimal(*speed)).FontFeatures("tnum").SingleLine()
						}
					case latencyCol:
						lat := reportScaled(run.Dashboard.Latency.P50, 1000, "s")
						colFg := t.Color.FgPrimary
						if lat == "—" {
							colFg = t.Color.FgTertiary
						}
						ui.Text(c, lat).FontFeatures("tnum").TextColor(colFg).SingleLine()
					case memCol:
						mem := reportScaled(run.Dashboard.SampledPeakRSSBytes, 1<<30, "GiB")
						colFg := t.Color.FgPrimary
						if mem == "—" {
							colFg = t.Color.FgTertiary
						}
						ui.Text(c, mem).FontFeatures("tnum").TextColor(colFg).SingleLine()
					}
				}).MaxHeight(c.Theme().Space(10)*6 + c.Theme().Space(9))
			})
			if r.overview.clicked || r.overview.submitted {
				if chosen, ok := r.overview.selectedKey.(int); ok {
					r.selectRun(chosen)
				}
			}
		})
	}
	reportSectionCard(c, remixicon.List, tr(c, "reports.batch.title"), trailing, body)
}
