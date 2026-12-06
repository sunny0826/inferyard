package pages

import (
	"fmt"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/components"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/icons/remixicon"
)

func reportListRunTitle(run core.ReportListRun) string {
	if title := emptyText(run.Title); title != "" {
		return displayValue(title)
	}
	return reportText(run.Model)
}

func reportDistinctModelCount(report core.ReportSummary) int {
	seen := map[string]bool{}
	for _, run := range report.RunSummaries {
		if m := reportListRunTitle(run); m != "" && m != "—" {
			seen[m] = true
		}
	}
	return len(seen)
}

func reportSharedBundleLabel(report core.ReportSummary) (string, bool) {
	if len(report.RunSummaries) == 0 {
		return "", false
	}
	shared := ""
	for _, run := range report.RunSummaries {
		b := strings.TrimSpace(run.BundleLabel)
		if b == "" || (shared != "" && shared != b) {
			return "", false
		}
		shared = b
	}
	return displayValue(shared), true
}

func reportSummaryAllDecode(report core.ReportSummary) bool {
	if len(report.RunSummaries) == 0 {
		return false
	}
	for _, run := range report.RunSummaries {
		if run.DecodeTPS == nil {
			return false
		}
	}
	return true
}

func reportListRunSpeed(run core.ReportListRun, preferDecode bool) *float64 {
	return pick(preferDecode, run.DecodeTPS, run.OutputTPS)
}

func reportHeadingFor(c *ui.Context, report core.ReportSummary) string {
	if report.Unreadable {
		return trf(c, "reports.list.unreadable_heading", "id", report.ReportId)
	}
	if len(report.RunSummaries) == 0 {
		return report.ReportId
	}
	primary := reportListRunTitle(report.RunSummaries[0])
	if models := reportDistinctModelCount(report); models > 1 {
		return trf(c, "reports.list.multi_model_heading", "model", primary, "count", models)
	}
	return primary
}

func reportSubheadingFor(c *ui.Context, report core.ReportSummary) string {
	var parts []string
	if len(report.RunSummaries) <= 1 {
		parts = appendNonEmpty(parts, reportBundleLabel(report))
	} else if shared, ok := reportSharedBundleLabel(report); ok {
		parts = appendNonEmpty(parts, shared)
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

func shortReportBundleLabel(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if head, _, ok := strings.Cut(trimmed, " · "); ok && strings.TrimSpace(head) != "" {
		return strings.TrimSpace(head)
	}
	return trimmed
}

func joinNonEmptyParts(parts ...string) string {
	return strings.Join(nonEmptyStrings(parts...), " · ")
}

type reportCardMeta struct {
	multi, sharedBundle, multiContext bool
	heading                           string
}

func newReportCardMeta(c *ui.Context, report core.ReportSummary) reportCardMeta {
	_, sharedBundle := reportSharedBundleLabel(report)
	return reportCardMeta{
		multi: len(report.RunSummaries) > 1, sharedBundle: sharedBundle,
		multiContext: reportSummaryMultiContext(report), heading: reportHeadingFor(c, report),
	}
}

func reportRunLineWithMeta(c *ui.Context, meta reportCardMeta, run core.ReportListRun) string {
	var prefixParts []string
	if run.Model != "" && (meta.multi || reportText(run.Model) != meta.heading) {
		prefixParts = append(prefixParts, reportListRunTitle(run))
	}
	if meta.multi {
		prefixParts = appendNonEmpty(prefixParts, run.Engine)
		if run.ContextSize != nil && *run.ContextSize > 0 && meta.multiContext {
			prefixParts = append(prefixParts, formatContextTokens(*run.ContextSize))
		}
		if !meta.sharedBundle && run.BundleLabel != "" {
			prefixParts = append(prefixParts, displayValue(run.BundleLabel))
		}
	}
	prefix := ""
	if len(prefixParts) > 0 {
		prefix = strings.Join(prefixParts, " · ") + " · "
	}
	q := run.Quality
	if q.Numerator == nil || q.Denominator == nil {
		return prefix + tr(c, "reports.list.pass_unrecorded")
	}
	line := prefix + trf(c, "reports.list.pass_rate", "rate", reportRate(q.StudioCounts))
	if !q.Complete {
		return trf(c, "reports.list.pass_rate_partial", "line", line)
	}
	return line
}

func reportSummaryMultiContext(report core.ReportSummary) bool {
	seen := map[int64]bool{}
	for _, run := range report.RunSummaries {
		if run.ContextSize != nil && *run.ContextSize > 0 {
			seen[*run.ContextSize] = true
		}
	}
	return len(seen) > 1
}

type reportAggregateMetrics struct {
	engine, backend, contextText, passText, speedValue, speedLabel, memText string
	engineCount                                                             int
	hasPass, partialPass, hasSpeed, hasMem, isBest                          bool
	passRatio                                                               float64
	passDot                                                                 ui.Color
}

func summarizeReportRowMetrics(c *ui.Context, report core.ReportSummary) reportAggregateMetrics {
	m := reportAggregateMetrics{passDot: tokens(c).Color.BorderStrong}
	if len(report.RunSummaries) == 0 {
		return m
	}
	allDecode, single := reportSummaryAllDecode(report), len(report.RunSummaries) == 1
	m.speedLabel, m.isBest = tr(c, pick(allDecode, "speed.metric.decode", "common.metric.output_throughput")), !single
	engines := map[string]bool{}
	if backends := reportSummaryBackends(report); len(backends) == 1 {
		m.backend = core.ComputeBackendLabel(backends[0])
	}
	if single && report.RunSummaries[0].ContextSize != nil && *report.RunSummaries[0].ContextSize > 0 {
		m.contextText = formatContextTokens(*report.RunSummaries[0].ContextSize)
	}
	var bestPassRatio, bestSpeed, maxMem float64 = -1, -1, -1
	for _, run := range report.RunSummaries {
		if eng := strings.TrimSpace(run.Engine); eng != "" {
			if m.engine == "" {
				m.engine = eng
			}
			engines[eng] = true
		}
		if run.Quality.Numerator != nil && run.Quality.Denominator != nil && *run.Quality.Denominator > 0 {
			ratio := float64(*run.Quality.Numerator) / float64(*run.Quality.Denominator)
			if !m.hasPass || ratio > bestPassRatio {
				m.hasPass, bestPassRatio, m.passRatio = true, ratio, ratio
				m.passText, m.partialPass, m.passDot = reportRate(run.Quality.StudioCounts), single && !run.Quality.Complete, reportQualityDotColor(c, run.Quality, ratio)
			}
		}
		if speed := reportListRunSpeed(run, allDecode); speed != nil && (!m.hasSpeed || *speed > bestSpeed) {
			m.hasSpeed, bestSpeed, m.speedValue = true, *speed, reportDecimal(*speed)
		}
		if run.PeakRSSBytes != nil && (!m.hasMem || *run.PeakRSSBytes > maxMem) {
			m.hasMem, maxMem, m.memText = true, *run.PeakRSSBytes, fmt.Sprintf("%.2f GiB", *run.PeakRSSBytes/(1<<30))
		}
	}
	m.engineCount = len(engines)
	return m
}

func reportQualityDotColor(c *ui.Context, q core.ReportQuality, ratio float64) ui.Color {
	t := tokens(c)
	return pick(!q.Complete, t.Color.Active.Solid, pick(ratio < 0.5, t.Color.Warning.Solid, t.Color.Success.Solid))
}

func formatReportListTimestamp(raw string) (short, full string) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", ""
	}
	parsed, err := time.Parse(time.RFC3339Nano, trimmed)
	if err != nil {
		d := displayValue(trimmed)
		return d, d
	}
	local := parsed.Local()
	return local.Format(pick(local.Year() == time.Now().Year(), "01-02 15:04", "2006-01-02")), local.Format("2006-01-02 15:04:05")
}

func renderReportEngineCell(c *ui.Context, metrics reportAggregateMetrics, width float32) {
	t := tokens(c)
	ui.Column(c).Width(width).Shrink(0).MinWidth(0).Gap(2).Children(func() {
		switch {
		case metrics.engineCount > 1:
			engCountText := trf(c, "reports.list.engines_count", "count", metrics.engineCount)
			engCountEl := ui.Text(c, engCountText).FontSize(t.Type.Caption).FontFeatures("tnum").TextColor(t.Color.FgPrimary).MinWidth(0).SingleLine()
			reportTruncatedTooltip(c, engCountEl, engCountText, engCountText, t.Type.Caption, 400)
			if metrics.backend != "" {
				ui.Text(c, metrics.backend).FontSize(t.Type.ShellLabel).TextColor(t.Color.FgTertiary).SingleLine()
			}
		case metrics.engine != "":
			hCenter(c, 5, func() {
				renderBrandEngineIcon(c, metrics.engine, 12, t.Color.FgSecondary)
				engEl := ui.Text(c, metrics.engine).FontSize(t.Type.Caption).TextColor(t.Color.FgPrimary).MinWidth(0).Shrink(1).SingleLine().TruncateMiddle()
				reportTruncatedTooltip(c, engEl, metrics.engine, metrics.engine, t.Type.Caption, 400)
			}).FillWidth().MinWidth(0)
			if sub := joinNonEmptyParts(metrics.backend, metrics.contextText); sub != "" {
				ui.Text(c, sub).FontSize(t.Type.ShellLabel).FontFeatures("tnum").TextColor(t.Color.FgTertiary).SingleLine()
			}
		case metrics.backend != "":
			secondaryCaption(c, metrics.backend).SingleLine()
			if metrics.contextText != "" {
				ui.Text(c, metrics.contextText).FontSize(t.Type.ShellLabel).FontFeatures("tnum").TextColor(t.Color.FgTertiary).SingleLine()
			}
		case metrics.contextText != "":
			captionNum(c, metrics.contextText).SingleLine()
		default:
			tertiaryCaption(c, "—")
		}
	})
}

func renderReportPassCell(c *ui.Context, metrics reportAggregateMetrics, width float32) {
	t := tokens(c)
	ui.Column(c).Width(width).Shrink(0).MinWidth(0).Gap(4).Children(func() {
		if !metrics.hasPass {
			tertiaryCaption(c, "—")
			return
		}
		passLabel := pick(metrics.isBest, trf(c, "reports.list.best_inline", "value", metrics.passText), metrics.passText)
		hCenter(c, 6, func() {
			ui.Box(c).Size(6, 6).Radius(t.Radius.Full).Shrink(0).Background(metrics.passDot)
			ui.Text(c, passLabel).FontSize(t.Type.Caption).FontWeight(600).FontFeatures("tnum").TextColor(t.Color.FgPrimary).SingleLine()
		}).FillWidth()
		reportRatioBar(c, metrics.passRatio, min(width-16, 88), 4, metrics.passDot)
	})
}

func renderReportSpeedCell(c *ui.Context, metrics reportAggregateMetrics, width float32) {
	t := tokens(c)
	cell := ui.Column(c).Width(width).Shrink(0).AlignItems(ui.End).Gap(2)
	if metrics.hasSpeed {
		cell.Label(metrics.speedLabel + " " + metrics.speedValue + " tok/s")
	}
	cell.Children(func() {
		if !metrics.hasSpeed {
			tertiaryCaption(c, "—")
			return
		}
		ui.Row(c).Justify(ui.End).AlignItems(ui.Center).Gap(3).Children(func() {
			ui.Text(c, metrics.speedValue).FontSize(t.Type.Caption).FontWeight(600).FontFeatures("tnum").TextColor(t.Color.FgPrimary).Shrink(0).SingleLine()
			ui.Text(c, "tok/s").FontSize(t.Type.ShellLabel).TextColor(t.Color.FgTertiary).Shrink(0).SingleLine()
		})
		ui.Text(c, metrics.speedLabel).FontSize(t.Type.ShellLabel).TextColor(t.Color.FgTertiary).SingleLine()
	})
}

func renderReportMemoryCell(c *ui.Context, metrics reportAggregateMetrics, width float32) {
	ui.Row(c).Width(width).Shrink(0).Justify(ui.End).Children(func() {
		if metrics.hasMem {
			captionNum(c, metrics.memText).SingleLine()
		} else {
			tertiaryCaption(c, "—")
		}
	})
}

func renderReportCompactMetrics(c *ui.Context, metrics reportAggregateMetrics) {
	t := tokens(c)
	var engineSummary string
	switch {
	case metrics.engineCount > 1:
		engineSummary = joinNonEmptyParts(trf(c, "reports.list.engines_count", "count", metrics.engineCount), metrics.backend)
	case metrics.engine != "":
		engineSummary = joinNonEmptyParts(metrics.engine, metrics.backend, metrics.contextText)
	default:
		engineSummary = joinNonEmptyParts(metrics.backend, metrics.contextText)
	}
	if engineSummary == "" && !metrics.hasPass && !metrics.hasSpeed && !metrics.hasMem {
		return
	}
	hWrapCenter(c, 10, func() {
		if engineSummary != "" {
			hCenter(c, 4, func() {
				if metrics.engineCount <= 1 && metrics.engine != "" {
					renderBrandEngineIcon(c, metrics.engine, 11, t.Color.FgSecondary)
				}
				engSumEl := captionNum(c, engineSummary).MinWidth(0).SingleLine()
				reportTruncatedTooltip(c, engSumEl, engineSummary, engineSummary, t.Type.Caption, 400)
			}).MinWidth(0)
		}
		if metrics.hasPass {
			passLabel := pick(metrics.isBest, trf(c, "reports.list.best_inline", "value", metrics.passText), metrics.passText)
			hCenter(c, 5, func() {
				ui.Box(c).Size(6, 6).Radius(t.Radius.Full).Shrink(0).Background(metrics.passDot)
				ui.Text(c, passLabel).FontSize(t.Type.Caption).FontWeight(600).FontFeatures("tnum").TextColor(t.Color.FgPrimary).Shrink(0).SingleLine()
				reportRatioBar(c, metrics.passRatio, 44, 4, metrics.passDot)
			})
		}
		if metrics.hasSpeed {
			hCenter(c, 4, func() {
				ui.Text(c, metrics.speedValue+" tok/s").FontSize(t.Type.Caption).FontWeight(600).FontFeatures("tnum").TextColor(t.Color.FgPrimary).Shrink(0).SingleLine()
				ui.Text(c, metrics.speedLabel).FontSize(t.Type.ShellLabel).TextColor(t.Color.FgTertiary).Shrink(0).SingleLine()
			}).Label(metrics.speedLabel + " " + metrics.speedValue + " tok/s")
		}
		if metrics.hasMem {
			captionNum(c, metrics.memText).SingleLine()
		}
	}).FillWidth().Padding(3, 0, 0, 0)
}

func renderReportSubRunRow(c *ui.Context, rowKey string, idx, totalRuns int, cardMeta reportCardMeta, allDecode, multiBackend bool, layout reportTableLayout, run core.ReportListRun, openRun func(int)) {
	t, q := tokens(c), run.Quality
	hasRatio := q.Numerator != nil && q.Denominator != nil && *q.Denominator > 0
	dotColor, ratio := t.Color.BorderStrong, 0.0
	if hasRatio {
		ratio = float64(*q.Numerator) / float64(*q.Denominator)
		dotColor = reportQualityDotColor(c, q, ratio)
	}
	rowLine, speed := reportRunLineWithMeta(c, cardMeta, run), reportListRunSpeed(run, allDecode)
	engMeta := strings.TrimSpace(run.Engine)
	if engMeta == "" && !multiBackend {
		engMeta = core.ComputeBackendLabel(run.Backend)
	}
	if run.ContextSize != nil && *run.ContextSize > 0 {
		engMeta = joinNonEmptyParts(engMeta, formatContextTokens(*run.ContextSize))
	}

	leftPad, guideX, guideColor := layout.padX+36, layout.padX+14, t.Color.BorderDefault
	setupRow := func(el ui.Element) {
		if openRun != nil {
			el.Role(ui.RoleButton).Focusable().Label(rowLine).OnClick(func() { openRun(idx) })
			applyHoverPressBg(el, ui.Color{}, t.Color.SurfaceHover, t.Color.SurfacePressed, false)
		}
		el.Draw(func(p *ui.Painter, r ui.Rect) {
			y0, h := r.Y, r.H
			if idx == 0 {
				y0, h = y0+6, h-6
			}
			if idx == totalRuns-1 {
				h -= 6
			}
			if h > 0 {
				p.Fill(ui.Rect{X: r.X + guideX, Y: y0, W: 2, H: h}, guideColor, 1)
			}
		})
	}
	key := fmt.Sprintf("%s-run-%d", rowKey, idx)
	if layout.compact {
		row := ui.Column(c.Key(key)).FillWidth().Gap(3).Padding(7, layout.padX, 7, leftPad)
		setupRow(row)
		row.Children(func() {
			hCenter(c, 6, func() {
				mutedNum(c, fmt.Sprintf("#%d", idx+1)).Width(22).Shrink(0).SingleLine()
				ui.Text(c, reportListRunTitle(run)).FontSize(t.Type.Caption).FontWeight(500).TextColor(t.Color.FgPrimary).Grow(1).MinWidth(0).SingleLine().TruncateMiddle()
				components.Icon(c, remixicon.ChevronRight).Size(14, 14).TextColor(t.Color.FgTertiary).Shrink(0).Role(ui.RoleNone)
			}).FillWidth()
			hWrapCenter(c, 8, func() {
				if multiBackend {
					computeBackendBadge(c, run.Backend)
				}
				if engMeta != "" {
					captionNum(c, engMeta).SingleLine()
				}
				if hasRatio {
					hCenter(c, 4, func() {
						ui.Box(c).Size(5, 5).Radius(t.Radius.Full).Shrink(0).Background(dotColor)
						ui.Text(c, reportRate(q.StudioCounts)).FontSize(t.Type.Caption).FontWeight(500).FontFeatures("tnum").TextColor(t.Color.FgPrimary).SingleLine()
					})
				}
				if speed != nil {
					ui.Text(c, reportDecimal(*speed)+" tok/s").FontSize(t.Type.Caption).FontWeight(500).FontFeatures("tnum").TextColor(t.Color.FgPrimary).SingleLine()
				}
				if run.PeakRSSBytes != nil {
					captionNum(c, fmt.Sprintf("%.2f GiB", *run.PeakRSSBytes/(1<<30))).SingleLine()
				}
			}).FillWidth().Padding(0, 0, 0, 28)
		})
		return
	}

	row := ui.Row(c.Key(key)).FillWidth().AlignItems(ui.Center).Gap(layout.colGap).Padding(7, layout.padX, 7, leftPad)
	setupRow(row)
	row.Children(func() {
		ui.Row(c).Grow(1).MinWidth(0).AlignItems(ui.Center).Gap(8).Children(func() {
			mutedNum(c, fmt.Sprintf("#%d", idx+1)).Width(24).Shrink(0).SingleLine()
			title := reportListRunTitle(run)
			titleEl := ui.Text(c, title).FontSize(t.Type.Caption).FontWeight(500).TextColor(t.Color.FgPrimary).Grow(1).MinWidth(0).SingleLine().TruncateMiddle()
			reportTruncatedTooltip(c, titleEl, title, title, t.Type.Caption, 500)
		})
		ui.Row(c).Width(layout.engineW).Shrink(0).MinWidth(0).AlignItems(ui.Center).Gap(4).Children(func() {
			if hasBadge := multiBackend && computeBackendBadge(c, run.Backend); engMeta != "" || !hasBadge {
				captionNum(c, nonEmptyOrMissing(c, engMeta)).MinWidth(0).Shrink(1).SingleLine().TruncateMiddle()
			}
		})
		ui.Row(c).Width(layout.passW).Shrink(0).AlignItems(ui.Center).Gap(6).Children(func() {
			if hasRatio {
				ui.Box(c).Size(6, 6).Radius(t.Radius.Full).Shrink(0).Background(dotColor)
				ui.Text(c, reportRate(q.StudioCounts)).FontSize(t.Type.Caption).FontFeatures("tnum").TextColor(t.Color.FgPrimary).Width(54).Shrink(0).SingleLine()
				reportRatioBar(c, ratio, max(24, layout.passW-76), 4, dotColor)
			} else {
				tertiaryCaption(c, "—")
			}
		})
		ui.Row(c).Width(layout.throughputW).Shrink(0).Justify(ui.End).AlignItems(ui.Center).Gap(3).Children(func() {
			if speed != nil {
				ui.Text(c, reportDecimal(*speed)).FontSize(t.Type.Caption).FontWeight(600).FontFeatures("tnum").TextColor(t.Color.FgPrimary).SingleLine()
				ui.Text(c, "tok/s").FontSize(t.Type.ShellLabel).TextColor(t.Color.FgTertiary).SingleLine()
			} else {
				tertiaryCaption(c, "—")
			}
		})
		ui.Row(c).Width(layout.memoryW).Shrink(0).Justify(ui.End).Children(func() {
			if run.PeakRSSBytes != nil {
				captionNum(c, fmt.Sprintf("%.2f GiB", *run.PeakRSSBytes/(1<<30))).SingleLine()
			} else {
				tertiaryCaption(c, "—")
			}
		})
		ui.Row(c).Width(layout.actionsW).Shrink(0).Justify(ui.End).Padding(0, 9, 0, 0).Children(func() {
			components.Icon(c, remixicon.ChevronRight).Size(14, 14).TextColor(t.Color.FgTertiary).Role(ui.RoleNone)
		})
	})
}
