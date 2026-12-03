package pages

import (
	"cmp"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/components"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/icons/remixicon"
)

func (s *viewState) lookupSweepForUnifiedReport(cache map[string]sweepRunLookup, report core.UnifiedReportSummary) string {
	nodeKey := cmp.Or(strings.TrimSpace(report.NodeID), core.LocalNodeID)
	lookup, ok := cache[nodeKey]
	if !ok {
		lookup = s.buildSweepRunLookupForNode(nodeKey)
		cache[nodeKey] = lookup
	}
	return lookup.sweepIDForUnifiedReport(report)
}

func filterUnifiedReports(c *ui.Context, reports []core.UnifiedReportSummary, sweepIDs map[string]string, query, sourceFilter string) []core.UnifiedReportSummary {
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" && sourceFilter == "" {
		return reports
	}
	out := make([]core.UnifiedReportSummary, 0, len(reports))
	for _, rep := range reports {
		sid := sweepIDs[rep.ReportRef]
		switch sourceFilter {
		case "standalone":
			if sid != "" {
				continue
			}
		case "sweep":
			if sid == "" {
				continue
			}
		}
		if q != "" {
			var parts []string
			parts = append(parts, rep.ReportId, rep.ReportRef, unifiedReportNodeName(c, rep), reportHeadingFor(c, rep.ReportSummary))
			if sid != "" {
				parts = append(parts, "sweep", sid, sweepShortID(sid), tr(c, "sweep.history.badge"))
			}
			for _, run := range rep.RunSummaries {
				parts = append(parts, run.RunID, run.Model, run.Engine, run.BundleLabel, run.Backend, core.ComputeBackendLabel(run.Backend), emptyText(run.Title))
			}
			if !strings.Contains(strings.ToLower(strings.Join(parts, " ")), q) {
				continue
			}
		}
		out = append(out, rep)
	}
	return out
}

func (s *viewState) reportsTableView(c *ui.Context) {
	t := tokens(c)
	if s.reportsError != nil {
		errorRecoveryBanner(c, s.reportsError, func() {
			refreshIconButton(c, tr(c, "reports.list.retry_load"), false).OnClick(s.refreshAction)
		})
		return
	}
	if !s.loaded || s.hydrating {
		applyMaterial(c, ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(t.Density.Row).Padding(t.Card.Padding), materialCard).Children(func() {
			activitySpinner(c, tr(c, "reports.list.loading"))
			ui.Text(c, tr(c, "reports.list.loading")).FontSize(t.Type.Caption).TextColor(t.Color.FgSecondary)
		})
		return
	}
	reports := s.reportSummaries()
	if len(reports) == 0 {
		emptyGuideCard(c, emptyGuideOptions{
			Icon:        remixicon.FileText,
			Title:       tr(c, "reports.list.empty_title"),
			Description: tr(c, "reports.list.empty_description"),
			Surface:     emptyCard,
			Action: func() {
				ui.Row(c).Wrap().Justify(ui.Center).AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
					primaryButton(c, tr(c, "reports.action.new_task")).OnClick(s.newBenchmark)
					if len(s.sweeps) > 0 {
						outlineButton(c, tr(c, "reports.action.view_batches")).OnClick(func() {
							s.reportsTab = reportsTabSweeps
						})
					}
				})
			},
		})
		return
	}

	lookupCache := map[string]sweepRunLookup{}
	sweepByRef := make(map[string]string, len(reports))
	hasSweepReports := false
	for _, rep := range reports {
		if sid := s.lookupSweepForUnifiedReport(lookupCache, rep); sid != "" {
			sweepByRef[rep.ReportRef] = sid
			hasSweepReports = true
		}
	}

	activeFilter := strings.TrimSpace(s.reportsUI.query) != "" || s.reportsUI.sourceFilter != ""
	showToolbar := len(reports) >= 2 || hasSweepReports || activeFilter
	filtered := filterUnifiedReports(c, reports, sweepByRef, s.reportsUI.query, s.reportsUI.sourceFilter)

	if showToolbar {
		ui.Row(c).FillWidth().Wrap().AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
			searchPlaceholder := tr(c, "reports.list.search_placeholder")
			box := studioTextBox(c, &s.reportsUI.query).Width(240).MaxWidthPercent(100).
				Placeholder(searchPlaceholder).Label(searchPlaceholder)
			if box.Focused() && s.reportsUI.query != "" && box.Shortcut(0, ui.KeyEscape) {
				s.reportsUI.query = ""
			}
			if hasSweepReports || s.reportsUI.sourceFilter != "" {
				segmentedControl(c, tr(c, "reports.list.filter_label"), &s.reportsUI.sourceFilter, []components.NativeSelectOption[string]{
					{Value: "", Label: tr(c, "dashboard.history.filter.all")},
					{Value: "standalone", Label: tr(c, "reports.list.filter.standalone")},
					{Value: "sweep", Label: tr(c, "sweep.history.badge")},
				})
			}
			ui.Box(c).Grow(1)
			countSummary := trf(c, "common.table.total_count", "count", len(reports))
			if len(filtered) != len(reports) {
				countSummary = trf(c, "common.table.filtered_count", "filtered", len(filtered), "total", len(reports))
			}
			countMinW := max(
				tabularSampleWidth(c, trf(c, "common.table.total_count", "count", len(reports)), t.Type.Caption, 400),
				tabularSampleWidth(c, trf(c, "common.table.filtered_count", "filtered", len(reports), "total", len(reports)), t.Type.Caption, 400),
			)
			ui.Box(c).MinWidth(countMinW).Shrink(0).AlignItems(ui.End).Children(func() {
				ui.Text(c, countSummary).FontSize(t.Type.Caption).FontFeatures("tnum").TextColor(t.Color.FgSecondary).SingleLine()
			})
			outlineIconButton(c, remixicon.X, tr(c, "common.table.clear_filters")).Disabled(!activeFilter).OnClick(func() {
				s.reportsUI.query = ""
				s.reportsUI.sourceFilter = ""
			})
		})
	}

	if len(filtered) == 0 {
		emptyGuideCard(c, emptyGuideOptions{
			Icon:        remixicon.FileSearch,
			Title:       tr(c, "common.table.no_match_title"),
			Description: tr(c, "common.table.no_match_desc"),
			Surface:     emptySunken,
			Action: func() {
				ghostButton(c, tr(c, "common.table.clear_filters")).OnClick(func() {
					s.reportsUI.query = ""
					s.reportsUI.sourceFilter = ""
				})
			},
		})
		return
	}

	multiSource := len(s.nodes.snapshots) > 1 || s.hasCachedRemoteReports()
	compact := compactLayout(c)
	tableCard := applyMaterial(c, ui.Column(c.Key("reports-unified-table")).FillWidth().MinWidth(0).Gap(0).Clip(), materialCard)
	tableCard.Children(func() {
		if !compact {
			renderReportsTableHeader(c)
			cardDivider(c)
		}
		for idx, report := range filtered {
			if idx > 0 {
				cardDivider(c)
			}
			sid := sweepByRef[report.ReportRef]
			s.unifiedReportTableRowWithSweep(c, report, multiSource, sid, compact)
		}
	})
}

func renderReportTableRow(
	c *ui.Context,
	report core.ReportSummary,
	rowKey, modelHint, exclusivity string,
	headerBadges func(),
	extraActions func(),
	footerNotice string,
	open func(),
	openRun func(int),
	expanded bool,
	toggleExpanded func(),
	compact bool,
) {
	t := tokens(c)
	totalRuns := len(report.RunSummaries)
	canToggle := !report.Unreadable && toggleExpanded != nil && totalRuns > 1
	metrics := summarizeReportRowMetrics(c, report)
	headingText := reportHeadingFor(c, report)
	subText := reportTableRowSubheading(c, report)

	ui.Column(c.Key(rowKey)).FillWidth().MinWidth(0).Gap(0).Children(func() {
		rowBox := ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(t.Density.Stack).
			Padding(11, t.Card.PaddingX)
		if compact {
			rowBox.Wrap()
		}
		rowBox.Children(func() {
			mainBtn := ui.Row(c.Key("open-"+rowKey)).Grow(1).MinWidth(180).AlignItems(ui.Center).Gap(t.Density.Stack).
				Padding(4, 0).Radius(t.Radius.SM)
			if compact {
				mainBtn.Wrap()
			}
			if open != nil {
				mainBtn.Role(ui.RoleButton).Focusable().Label(headingText)
				if mainBtn.Pressed() {
					mainBtn.Background(t.Color.SurfacePressed)
				} else if mainBtn.Hovered() {
					mainBtn.Background(t.Color.SurfaceHover)
				}
				mainBtn.OnClick(open)
			}
			mainBtn.Children(func() {
				ui.Row(c).Grow(1).MinWidth(170).AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
					if report.Unreadable {
						scale := t.Color.Danger
						ui.Box(c).Size(30, 30).Radius(t.Radius.SM).Shrink(0).
							Background(scale.SubtleBg).Border(1, scale.Border).
							AlignItems(ui.Center).Justify(ui.Center).Children(func() {
							components.Icon(c, remixicon.CircleAlert).Size(15, 15).TextColor(semanticAccentColor(c, scale))
						})
					} else {
						modelIconBox(c, modelHint, 30, t.Radius.SM)
					}
					ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
						ui.Row(c).FillWidth().Wrap().AlignItems(ui.Center).Gap(6).Children(func() {
							ui.Text(c, headingText).FontWeight(600).FontSize(t.Type.Body).TextColor(t.Color.FgPrimary).MinWidth(0).SingleLine().TruncateMiddle()
							if headerBadges != nil {
								headerBadges()
							}
						})
						if report.Unreadable {
							ui.Text(c, tr(c, "reports.list.unreadable_body")).FontSize(t.Type.Caption).TextColor(t.Color.Danger.Fg).SingleLine()
						} else if subText != "" {
							ui.Text(c, subText).FontSize(t.Type.Caption).FontFeatures("tnum").TextColor(t.Color.FgSecondary).SingleLine()
						}
					})
				})

				if !report.Unreadable && !compact {
					ui.Column(c).Width(reportColEngineW).Shrink(0).Gap(1).Children(func() {
						if metrics.engineCount > 1 {
							ui.Text(c, trf(c, "reports.list.engines_count", "count", metrics.engineCount)).
								FontSize(t.Type.Caption).TextColor(t.Color.FgPrimary).SingleLine()
						} else if metrics.engine != "" {
							ui.Row(c).AlignItems(ui.Center).Gap(5).Children(func() {
								renderBrandEngineIcon(c, metrics.engine, 12, t.Color.FgSecondary)
								ui.Text(c, metrics.engine).FontSize(t.Type.Caption).TextColor(t.Color.FgPrimary).SingleLine()
							})
						} else {
							ui.Text(c, "—").FontSize(t.Type.Caption).TextColor(t.Color.FgTertiary)
						}
						if metrics.backend != "" {
							ui.Text(c, metrics.backend).FontSize(t.Type.ShellLabel).TextColor(t.Color.FgTertiary).SingleLine()
						}
					})

					ui.Row(c).Width(reportColPassW).Shrink(0).AlignItems(ui.Center).Gap(8).Children(func() {
						if metrics.hasPass {
							ui.Box(c).Size(6, 6).Radius(t.Radius.Full).Shrink(0).Background(metrics.passDot)
							ui.Column(c).Grow(1).MinWidth(0).Gap(3).Children(func() {
								passLabel := metrics.passText
								if metrics.isBest {
									passLabel = trf(c, "reports.list.best_inline", "value", passLabel)
								}
								ui.Text(c, passLabel).FontSize(t.Type.Caption).FontWeight(600).FontFeatures("tnum").
									TextColor(t.Color.FgPrimary).SingleLine()
								reportRatioBar(c, metrics.passRatio, 72, 4, metrics.passDot)
							})
						} else {
							ui.Text(c, "—").FontSize(t.Type.Caption).TextColor(t.Color.FgTertiary)
						}
					})

					speedCell := ui.Column(c).Width(reportColThroughputW).Shrink(0).AlignItems(ui.End).Gap(1)
					if metrics.hasSpeed {
						speedCell.Label(metrics.speedLabel + " " + metrics.speedValue + " tok/s")
					}
					speedCell.Children(func() {
						if metrics.hasSpeed {
							ui.Row(c).Justify(ui.End).AlignItems(ui.Center).Gap(3).Children(func() {
								ui.Text(c, metrics.speedValue).FontSize(t.Type.Caption).FontWeight(600).FontFeatures("tnum").
									TextColor(t.Color.FgPrimary).SingleLine()
								ui.Text(c, "tok/s").FontSize(t.Type.Caption).TextColor(t.Color.FgTertiary).SingleLine()
							})
							ui.Text(c, metrics.speedLabel).FontSize(t.Type.ShellLabel).TextColor(t.Color.FgTertiary).SingleLine()
						} else {
							ui.Text(c, "—").FontSize(t.Type.Caption).TextColor(t.Color.FgTertiary)
						}
					})

					ui.Row(c).Width(reportColMemoryW).Shrink(0).Justify(ui.End).Children(func() {
						if metrics.hasMem {
							ui.Text(c, metrics.memText).FontSize(t.Type.Caption).FontFeatures("tnum").
								TextColor(t.Color.FgSecondary).SingleLine()
						} else {
							ui.Text(c, "—").FontSize(t.Type.Caption).TextColor(t.Color.FgTertiary)
						}
					})
				}
			})

			actionsRow := ui.Row(c).Shrink(0).Justify(ui.End).AlignItems(ui.Center).Gap(6)
			if !compact {
				actionsRow.Width(reportColActionsW)
			}
			studioTooltipGroup(c, actionsRow, func() {
				if !report.Unreadable {
					exclusivityBadge(c, exclusivity)
				}
				if extraActions != nil {
					extraActions()
				}
				outlineIconButton(c, remixicon.Eye, tr(c, "reports.list.open")).
					AlignSelf(ui.Center).
					Label(trf(c, "reports.list.open_aria", "id", report.ReportId)).
					OnClick(open)
			})
		})

		if footerNotice != "" {
			ui.Text(c, footerNotice).FontSize(t.Type.Caption).TextColor(t.Color.FgSecondary).Padding(0, t.Card.PaddingX, 10, t.Card.PaddingX)
		}

		if canToggle {
			allDecode := reportSummaryAllDecode(report)
			multiBackend := len(reportSummaryBackends(report)) > 1
			cardMeta := newReportCardMeta(c, report)

			ui.Column(c).FillWidth().Background(t.Color.Sunken).Children(func() {
				cardDivider(c)
				toggleLabel := trf(c, "reports.list.expand_runs", "count", totalRuns)
				toggleIcon := remixicon.ChevronDown
				if expanded {
					toggleLabel = tr(c, "reports.list.collapse_runs")
					toggleIcon = remixicon.ChevronUp
				}
				toggleBtn := ui.Row(c.Key(rowKey+"-toggle-runs")).FillWidth().AlignItems(ui.Center).Gap(6).
					Padding(7, t.Card.PaddingX).Role(ui.RoleButton).Focusable().Label(toggleLabel)
				if toggleBtn.Pressed() {
					toggleBtn.Background(t.Color.SurfacePressed)
				} else if toggleBtn.Hovered() {
					toggleBtn.Background(t.Color.SurfaceHover)
				}
				toggleBtn.OnClick(toggleExpanded)
				toggleBtn.Children(func() {
					components.Icon(c, toggleIcon).Size(13, 13).TextColor(t.Color.FgSecondary).Role(ui.RoleNone)
					ui.Text(c, toggleLabel).FontSize(t.Type.Caption).FontFeatures("tnum").TextColor(t.Color.FgSecondary).SingleLine()
				})

				collapseReveal(c, rowKey+"-extra-runs", expanded, 0, func() {
					for idx, run := range report.RunSummaries {
						cardDivider(c)
						renderReportSubRunRow(c, rowKey, idx, cardMeta, allDecode, multiBackend, compact, run, openRun)
					}
				})
			})
		}
	})
}
