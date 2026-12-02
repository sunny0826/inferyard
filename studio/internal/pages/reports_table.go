package pages

import (
	"cmp"
	"fmt"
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
			if activeFilter {
				outlineIconButton(c, remixicon.X, tr(c, "common.table.clear_filters")).OnClick(func() {
					s.reportsUI.query = ""
					s.reportsUI.sourceFilter = ""
				})
			}
			ui.Box(c).Grow(1)
			countSummary := trf(c, "common.table.total_count", "count", len(reports))
			if len(filtered) != len(reports) {
				countSummary = trf(c, "common.table.filtered_count", "filtered", len(filtered), "total", len(reports))
			}
			ui.Text(c, countSummary).FontSize(t.Type.Caption).FontFeatures("tnum").TextColor(t.Color.FgSecondary).SingleLine()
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
	list := ui.Column(c).FillWidth().Gap(t.Density.Stack)
	items := beginStaggerList(c, list, t.Density.Stack)
	list.Children(func() {
		for _, report := range filtered {
			sid := sweepByRef[report.ReportRef]
			items.item("report-"+report.NodeID+"|"+report.ReportId+"|"+report.ReportRef, func() {
				s.unifiedReportCardWithSweep(c, report, multiSource, sid)
			})
		}
	})
	items.end()
}

func reportRatioBar(c *ui.Context, ratio float64, width, height float32, color ui.Color) {
	t := tokens(c)
	if ratio < 0 {
		ratio = 0
	} else if ratio > 1 {
		ratio = 1
	}
	ui.Box(c).Width(width).Height(height).Shrink(0).Draw(func(p *ui.Painter, r ui.Rect) {
		if r.W <= 0 || r.H <= 0 {
			return
		}
		rad := r.H / 2
		p.Fill(r, t.Color.BorderDefault, rad)
		fillW := r.W * float32(ratio)
		if fillW > 0 {
			fillW = min(r.W, max(r.H, fillW))
			p.Fill(ui.Rect{X: r.X, Y: r.Y, W: fillW, H: r.H}, color, rad)
		}
	})
}

func reportCard(c *ui.Context, report core.ReportSummary, modelHint, exclusivity string, open func()) {
	renderReportCard(c, report, report.ReportId, modelHint, exclusivity, nil, nil, "", open)
}

func renderReportCard(
	c *ui.Context,
	report core.ReportSummary,
	cardKey, modelHint, exclusivity string,
	headerBadges func(),
	extraActions func(),
	footerNotice string,
	open func(),
) {
	t := tokens(c)
	cardBox := applyMaterial(c, ui.Column(c.Key(cardKey)).FillWidth().MinWidth(0).Gap(t.Density.CardGap).Padding(t.Card.Padding), materialCard)
	if !report.Unreadable && cardBox.Hovered() && !c.Preferences().HighContrast {
		cardBox.Border(t.Card.Edge, t.Color.BorderStrong)
	}
	iconR := concentricRadius(t.Radius.Surface, t.Card.Padding)
	cardBox.Children(func() {
		ui.Row(c).FillWidth().Wrap().AlignItems(ui.Center).Gap(t.Density.Stack).Children(func() {
			headingText := reportHeadingFor(c, report)
			headerBtn := ui.Row(c.Key("open-"+cardKey)).Grow(1).MinWidth(180).AlignItems(ui.Center).Gap(t.Density.Stack).
				Padding(t.Density.Hairline, t.Density.Tight).Radius(t.Radius.Control)
			if open != nil {
				headerBtn.Role(ui.RoleButton).Focusable().Label(headingText)
				if headerBtn.Pressed() {
					headerBtn.Background(t.Color.SurfacePressed)
				} else if headerBtn.Hovered() {
					headerBtn.Background(t.Color.SurfaceHover)
				}
				headerBtn.OnClick(open)
			}
			headerBtn.Children(func() {
				if report.Unreadable {
					scale := t.Color.Danger
					ui.Box(c).Size(40, 40).Radius(iconR).Shrink(0).
						Background(scale.SubtleBg).Border(1, scale.Border).
						AlignItems(ui.Center).Justify(ui.Center).Children(func() {
						components.Icon(c, remixicon.CircleAlert).Size(18, 18).TextColor(semanticAccentColor(c, scale))
					})
				} else {
					modelIconBox(c, modelHint, 40, iconR)
				}
				ui.Column(c).Grow(1).MinWidth(0).Gap(3).Children(func() {
					ui.Row(c).Wrap().AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
						ui.Text(c, headingText).Bold().FontSize(t.Type.CardTitle).TextColor(t.Color.FgPrimary).MinWidth(0).SingleLine()
						for _, backend := range reportSummaryBackends(report) {
							computeBackendBadge(c, backend)
						}
						if headerBadges != nil {
							headerBadges()
						}
					})
					ui.Text(c, reportSubheadingFor(c, report)).FontSize(t.Type.Caption).FontFeatures("tnum").TextColor(t.Color.FgSecondary).SingleLine()
				})
			})
			studioTooltipGroup(c, ui.Row(c).Shrink(0).AlignItems(ui.Center).Gap(t.Density.Row), func() {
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
			ui.Text(c, footerNotice).FontSize(t.Type.Caption).TextColor(t.Color.FgSecondary)
		}
		if report.Unreadable {
			applyMaterial(c, ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(t.Density.Row).
				Padding(t.Density.Row, t.Density.Stack), materialSunken).Children(func() {
				components.Icon(c, remixicon.CircleAlert).Size(14, 14).TextColor(semanticAccentColor(c, t.Color.Danger))
				ui.Text(c, tr(c, "reports.list.unreadable_body")).FontSize(t.Type.Caption).TextColor(t.Color.Danger.Fg)
			})
		} else if len(report.RunSummaries) > 0 {
			applyMaterial(c, ui.Column(c).FillWidth().Gap(0).Padding(t.Density.Tight, t.Density.Stack), materialSunken).Children(func() {
				for i, run := range report.RunSummaries {
					if i > 0 {
						ui.Box(c).FillWidth().Height(1).Background(t.Color.BorderSubtle)
					}
					renderReportRunSummaryRow(c, report, run)
				}
			})
		}
	})
}

func renderReportRunSummaryRow(c *ui.Context, report core.ReportSummary, run core.ReportListRun) {
	t := tokens(c)
	q := run.Quality
	hasRatio := q.Numerator != nil && q.Denominator != nil && *q.Denominator > 0
	dotColor := t.Color.BorderStrong
	var ratio float64
	if hasRatio {
		ratio = float64(*q.Numerator) / float64(*q.Denominator)
		if q.Complete {
			dotColor = t.Color.Success.Solid
			if ratio < 0.5 {
				dotColor = t.Color.Warning.Solid
			}
		} else {
			dotColor = t.Color.Active.Solid
		}
	}
	speedText := ""
	if run.DecodeTPS != nil {
		speedText = tr(c, "speed.metric.decode") + " " + reportDecimal(*run.DecodeTPS) + " tok/s"
	} else if run.OutputTPS != nil {
		speedText = tr(c, "sweep.table.col.throughput") + " " + reportDecimal(*run.OutputTPS) + " tok/s"
	}
	engText := strings.TrimSpace(run.Engine)

	ui.Row(c).FillWidth().Wrap().AlignItems(ui.Center).Gap(t.Density.Row).Padding(t.Density.Tight+1, 0).Children(func() {
		ui.Row(c).Grow(1).MinWidth(180).AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
			ui.Box(c).Size(6, 6).Radius(t.Radius.Full).Shrink(0).Background(dotColor)
			if len(report.RunSummaries) > 1 {
				computeBackendBadge(c, run.Backend)
			}
			ui.Text(c, reportRunLineFor(c, report, run)).
				FontSize(t.Type.Caption).FontFeatures("tnum").TextColor(t.Color.FgPrimary).
				Grow(1).MinWidth(0).SingleLine().Selectable()
		})
		ui.Row(c).Shrink(0).AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
			if engText != "" {
				ui.Row(c).AlignItems(ui.Center).Gap(4).Children(func() {
					renderBrandEngineIcon(c, engText, 12, t.Color.FgSecondary)
					ui.Text(c, engText).FontSize(t.Type.Caption).TextColor(t.Color.FgSecondary).SingleLine()
				})
			}
			if speedText != "" {
				ui.Text(c, speedText).FontSize(t.Type.Caption).Bold().FontFeatures("tnum").TextColor(t.Color.FgPrimary).SingleLine()
			}
			if run.PeakRSSBytes != nil {
				ui.Text(c, fmt.Sprintf("%.2f GiB", *run.PeakRSSBytes/(1<<30))).FontSize(t.Type.Caption).FontFeatures("tnum").TextColor(t.Color.FgSecondary).SingleLine()
			}
			if hasRatio {
				reportRatioBar(c, ratio, 72, 6, dotColor)
			}
		})
	})
}

func reportHeading(report core.ReportSummary) string {
	return reportHeadingFor(nil, report)
}

func reportHeadingFor(c *ui.Context, report core.ReportSummary) string {
	if report.Unreadable {
		return trf(c, "reports.list.unreadable_heading", "id", report.ReportId)
	}
	if len(report.RunSummaries) == 0 {
		return report.ReportId
	}
	first := report.RunSummaries[0]
	if title := emptyText(first.Title); title != "" {
		return title
	}
	return reportText(first.Model)
}

func reportSubheading(report core.ReportSummary) string {
	return reportSubheadingFor(nil, report)
}

func reportSubheadingFor(c *ui.Context, report core.ReportSummary) string {
	parts := []string{}
	if len(report.RunSummaries) <= 1 {
		if label := reportBundleLabel(report); label != "" {
			parts = append(parts, label)
		}
	}
	parts = append(parts, trf(c, "reports.list.run_count", "count", len(report.RunIds)))
	if report.ModifiedAt != nil {
		parts = append(parts, trf(c, "reports.list.updated_inline", "time", displayValue(formatTimestamp(*report.ModifiedAt))))
	}
	return joinParts(parts)
}

func reportBundleLabel(report core.ReportSummary) string {
	for _, run := range report.RunSummaries {
		if run.BundleLabel != "" {
			return displayValue(run.BundleLabel)
		}
	}
	return ""
}

func reportRunLine(report core.ReportSummary, run core.ReportListRun) string {
	return reportRunLineFor(nil, report, run)
}

func reportRunLineFor(c *ui.Context, report core.ReportSummary, run core.ReportListRun) string {
	prefix := ""
	if run.Model != "" && (len(report.RunSummaries) > 1 || reportText(run.Model) != reportHeadingFor(c, report)) {
		prefix = reportText(run.Model) + " · "
	}
	if run.BundleLabel != "" && len(report.RunSummaries) > 1 {
		prefix += displayValue(run.BundleLabel) + " · "
	}
	quality := run.Quality
	if quality.Numerator == nil || quality.Denominator == nil {
		return prefix + tr(c, "reports.list.pass_unrecorded")
	}
	line := prefix + trf(c, "reports.list.pass_rate", "rate", reportRate(quality.StudioCounts))
	if !quality.Complete {
		line = trf(c, "reports.list.pass_rate_partial", "line", line)
	}
	return line
}
