package pages

import (
	"cmp"
	"fmt"

	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/components"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/icons/remixicon"
	"inferyard/studio/internal/l10n"
)

func (s *viewState) loadReportComparison() {
	left, right := s.nodes.compareLeftRef, s.nodes.compareRightRef
	if left == "" || right == "" || left == right {
		s.nodes.compareErr = &core.ApiError{Code: "invalid_request", Message: l10n.TR("nodes.compare.select_two")}
		return
	}
	compare := s.nodes.compareReportsFn
	if compare == nil && s.service != nil {
		compare = s.service.CompareReports
	}
	if compare == nil {
		return
	}
	s.nodes.comparePickerOpen = false
	s.nodes.compareOpen = true
	s.nodes.compareLoading = true
	s.nodes.compareErr = nil
	if s.preview != nil {
		comparison, err := compare(left, right)
		s.nodes.comparison, s.nodes.compareErr, s.nodes.compareLoading = comparison, err, false
		return
	}
	s.workAs("compare-reports", func() (string, *core.ApiError) {
		comparison, err := compare(left, right)
		s.updateView(func() {
			s.nodes.comparison, s.nodes.compareErr, s.nodes.compareLoading = comparison, err, false
		})
		return "", err
	})
}

func (s *viewState) reportCompareView(c *ui.Context) {
	defer s.reportComparePicker(c)
	if s.nodes.compareLoading {
		ui.Column(c.Key("report-compare-loading")).FillWidth().MinHeight(360).
			Gap(tokens(c).Density.Section).Transition(sizeHeightTransition(c)).Children(func() {
			pageLoadingSkeleton(c)
		})
		return
	}
	if s.nodes.compareErr != nil {
		errorView(c, s.nodes.compareErr)
		return
	}
	comparison := s.nodes.comparison
	if comparison == nil {
		return
	}
	leftHeader := s.comparisonReportNameFor(c, comparison.LeftRef)
	rightHeader := s.comparisonReportNameFor(c, comparison.RightRef)
	s.compareQualitySummary(c, comparison, leftHeader, rightHeader)
	for _, run := range comparison.Runs {
		s.compareRunCard(c, run, leftHeader, rightHeader)
	}
	s.compareCasesCard(c, comparison.Cases, leftHeader, rightHeader)
}

func compareColumnWidth(c *ui.Context) float32 {
	if compactLayout(c) {
		return c.Theme().Space(36)
	}
	return c.Theme().Space(48)
}

func compareThreeColRow(c *ui.Context, leading, left, right func()) {
	t := tokens(c)
	colW := compareColumnWidth(c)
	ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(t.Density.Stack).Padding(t.Density.Tight+1, 0).Children(func() {
		ui.Box(c).Grow(1).MinWidth(0).Children(leading)
		ui.Box(c).Width(colW).Shrink(0).AlignItems(ui.End).Children(left)
		ui.Box(c).Width(colW).Shrink(0).AlignItems(ui.End).Children(right)
	})
}

func compareHeaderStrip(c *ui.Context, titleEl func(), leftHeader, rightHeader string) {
	compareHeaderStripWithBackends(c, titleEl, leftHeader, rightHeader, nil, nil)
}

func compareHeaderStripWithBackends(c *ui.Context, titleEl func(), leftHeader, rightHeader string, leftBackends, rightBackends []string) {
	t := tokens(c)
	colW := compareColumnWidth(c)
	ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(t.Density.Stack).Children(func() {
		ui.Box(c).Grow(1).MinWidth(0).Children(titleEl)
		ui.Column(c).Width(colW).Shrink(0).AlignItems(ui.End).Gap(2).Children(func() {
			el := ui.Text(c, leftHeader).Bold().FontSize(t.Type.Caption).TextColor(t.Color.FgSecondary).MaxWidth(colW).SingleLine().TruncateMiddle()
			studioTooltipIfTruncated(c, el, leftHeader, leftHeader, t.Type.Caption, true)
			if len(leftBackends) > 0 {
				ui.Row(c).Wrap().Justify(ui.End).AlignItems(ui.Center).Gap(t.Density.Tight).Children(func() {
					for _, b := range leftBackends {
						computeBackendBadge(c, b)
					}
				})
			}
		})
		ui.Column(c).Width(colW).Shrink(0).AlignItems(ui.End).Gap(2).Children(func() {
			el := ui.Text(c, rightHeader).Bold().FontSize(t.Type.Caption).TextColor(t.Color.FgSecondary).MaxWidth(colW).SingleLine().TruncateMiddle()
			studioTooltipIfTruncated(c, el, rightHeader, rightHeader, t.Type.Caption, true)
			if len(rightBackends) > 0 {
				ui.Row(c).Wrap().Justify(ui.End).AlignItems(ui.Center).Gap(t.Density.Tight).Children(func() {
					for _, b := range rightBackends {
						computeBackendBadge(c, b)
					}
				})
			}
		})
	})
}

func singleBackendSlice(b string) []string {
	if b == "" {
		return nil
	}
	return []string{b}
}

func (s *viewState) compareQualitySummary(c *ui.Context, comparison *core.ReportComparison, leftHeader, rightHeader string) {
	t := tokens(c)
	leftBackends := comparison.LeftBackends
	if len(leftBackends) == 0 {
		leftBackends = singleBackendSlice(comparison.LeftBackend)
	}
	rightBackends := comparison.RightBackends
	if len(rightBackends) == 0 {
		rightBackends = singleBackendSlice(comparison.RightBackend)
	}
	applyMaterial(c, ui.Column(c).FillWidth().MinWidth(0).Gap(t.Density.Row).Padding(t.Card.Padding), materialCard).Children(func() {
		compareHeaderStripWithBackends(c, func() {
			heading(c, tr(c, "nodes.compare.quality"), 2)
		}, leftHeader, rightHeader, leftBackends, rightBackends)
		reportKVDivider(c)
		compareThreeColRow(c,
			func() {
				ui.Text(c, tr(c, "nodes.compare.quality")).FontSize(t.Type.Caption).TextColor(t.Color.FgSecondary).SingleLine()
			},
			func() {
				val := formatCompareQuality(comparison.LeftQuality)
				col := t.Color.FgPrimary
				if val == compareMissing {
					col = t.Color.FgTertiary
				}
				ui.Text(c, val).Bold().FontSize(t.Type.Metric).FontFeatures("tnum").TextColor(col).SingleLine()
			},
			func() {
				val := formatCompareQuality(comparison.RightQuality)
				col := t.Color.FgPrimary
				if val == compareMissing {
					col = t.Color.FgTertiary
				}
				ui.Text(c, val).Bold().FontSize(t.Type.Metric).FontFeatures("tnum").TextColor(col).SingleLine()
			},
		)
	})
}

func (s *viewState) compareRunCard(c *ui.Context, run core.ReportCompareRun, leftHeader, rightHeader string) {
	t := tokens(c)
	applyMaterial(c, ui.Column(c).FillWidth().MinWidth(0).Gap(t.Density.Tight).Padding(t.Card.Padding), materialCard).Children(func() {
		compareHeaderStripWithBackends(c, func() {
			ui.Row(c).AlignItems(ui.Center).Gap(t.Density.Row).MinWidth(0).Children(func() {
				modelIconBox(c, s.modelIconHint(run.Model), 28, t.Radius.Inset)
				modelEl := ui.Text(c, run.Model).Bold().FontSize(t.Type.CardTitle).MinWidth(0).SingleLine().TruncateMiddle()
				studioTooltipIfTruncated(c, modelEl, run.Model, run.Model, t.Type.CardTitle, true)
			})
		}, leftHeader, rightHeader, singleBackendSlice(run.LeftBackend), singleBackendSlice(run.RightBackend))
		speedMetric := cmp.Or(run.SpeedMetric, core.CompareSpeedOutput)
		speedKey, ratioKey := compareSpeedKeys(speedMetric)
		speedLabel, ratioLabel := tr(c, speedKey), tr(c, ratioKey)
		rightRatio := compareMissing
		if run.SpeedupRatio != nil {
			rightRatio = trf(c, "nodes.compare.ratio", "ratio", fmt.Sprintf("%.2f", *run.SpeedupRatio))
		}
		rows := [][3]string{
			{tr(c, "nodes.compare.models"), compareSideModel(run.Left != nil, run.LeftModel, run.Model), compareSideModel(run.Right != nil, run.RightModel, run.Model)},
			{tr(c, "nodes.compare.quality"), formatCompareQuality(ptrMetrics(run.Left)), formatCompareQuality(ptrMetrics(run.Right))},
			{tr(c, "nodes.compare.latency_p50"), formatCompareNumber(metricValue(run.Left, "latency_p50"), "ms"), formatCompareNumber(metricValue(run.Right, "latency_p50"), "ms")},
			{tr(c, "nodes.compare.latency_p95"), formatCompareNumber(metricValue(run.Left, "latency_p95"), "ms"), formatCompareNumber(metricValue(run.Right, "latency_p95"), "ms")},
			{speedLabel, formatCompareNumber(core.CompareSpeed(run.Left, speedMetric), "tok/s"), formatCompareNumber(core.CompareSpeed(run.Right, speedMetric), "tok/s")},
			{ratioLabel, compareMissing, rightRatio},
			{tr(c, "nodes.compare.memory"), formatCompareBytes(metricValue(run.Left, "memory")), formatCompareBytes(metricValue(run.Right, "memory"))},
		}
		for _, row := range rows {
			reportKVDivider(c)
			compareMetricRow(c, row[0], row[1], row[2])
		}
	})
}

func compareMetricRow(c *ui.Context, label, left, right string) {
	t := tokens(c)
	colW := compareColumnWidth(c)
	renderCell := func(val string) {
		col := t.Color.FgPrimary
		if val == compareMissing {
			col = t.Color.FgTertiary
		}
		el := ui.Text(c, val).FontSize(t.Type.Body).FontFeatures("tnum").TextColor(col).
			MaxWidth(colW).SingleLine().TruncateMiddle().Selectable()
		if val != compareMissing {
			studioTooltipIfTruncated(c, el, val, val, t.Type.Body, false)
		}
	}
	compareThreeColRow(c,
		func() { ui.Text(c, label).FontSize(t.Type.Caption).TextColor(t.Color.FgSecondary).SingleLine() },
		func() { renderCell(left) },
		func() { renderCell(right) },
	)
}

func (s *viewState) compareCasesCard(c *ui.Context, cases []core.ReportCompareCase, leftHeader, rightHeader string) {
	if len(cases) == 0 {
		return
	}
	t := tokens(c)
	colW := compareColumnWidth(c)
	applyMaterial(c, ui.Column(c).FillWidth().MinWidth(0).Gap(t.Density.Tight).Padding(t.Card.Padding), materialCard).Children(func() {
		compareHeaderStrip(c, func() {
			ui.Row(c).AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
				components.Icon(c, remixicon.FileText).Size(15, 15).Shrink(0).TextColor(t.Color.FgSecondary)
				heading(c, tr(c, "nodes.compare.cases"), 2)
			})
		}, leftHeader, rightHeader)
		for _, item := range cases {
			reportKVDivider(c)
			leftVal := compareRequestSummaryFor(c, item.Left)
			rightVal := compareRequestSummaryFor(c, item.Right)
			compareThreeColRow(c,
				func() {
					caseEl := ui.Text(c, item.CaseID).FontSize(t.Type.Caption).FontFeatures("tnum").SingleLine().TruncateMiddle()
					studioTooltipIfTruncated(c, caseEl, item.CaseID, item.CaseID, t.Type.Caption, false)
				},
				func() {
					col := t.Color.FgPrimary
					if leftVal == compareMissing {
						col = t.Color.FgTertiary
					}
					el := ui.Text(c, leftVal).FontSize(t.Type.Caption).FontFeatures("tnum").TextColor(col).MaxWidth(colW).SingleLine().TruncateMiddle()
					if leftVal != compareMissing {
						studioTooltipIfTruncated(c, el, leftVal, leftVal, t.Type.Caption, false)
					}
				},
				func() {
					col := t.Color.FgPrimary
					if rightVal == compareMissing {
						col = t.Color.FgTertiary
					}
					el := ui.Text(c, rightVal).FontSize(t.Type.Caption).FontFeatures("tnum").TextColor(col).MaxWidth(colW).SingleLine().TruncateMiddle()
					if rightVal != compareMissing {
						studioTooltipIfTruncated(c, el, rightVal, rightVal, t.Type.Caption, false)
					}
				},
			)
		}
	})
}

// compareSpeedKeys labels the speed row and ratio with the metric the comparison actually uses.
func compareSpeedKeys(metric string) (speed, ratio string) {
	if metric == core.CompareSpeedDecode {
		return "nodes.compare.decode", "nodes.compare.speedup_decode"
	}
	return "nodes.compare.output", "nodes.compare.speedup"
}
