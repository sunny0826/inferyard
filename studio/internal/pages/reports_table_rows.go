package pages

import (
	"fmt"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/components"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/icons/remixicon"
)

const (
	reportColEngineW     float32 = 128
	reportColPassW       float32 = 152
	reportColThroughputW float32 = 104
	reportColMemoryW     float32 = 76
	reportColActionsW    float32 = 126
)

func renderReportsTableHeader(c *ui.Context) {
	t := tokens(c)
	ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(t.Density.Stack).
		Padding(9, t.Card.PaddingX).Background(t.Color.Sunken).Children(func() {
		ui.Text(c, tr(c, "reports.list.col.model")).FontSize(t.Type.ShellLabel).FontWeight(600).TextColor(t.Color.FgTertiary).Grow(1).MinWidth(180).SingleLine()
		ui.Text(c, tr(c, "reports.list.col.engine")).FontSize(t.Type.ShellLabel).FontWeight(600).TextColor(t.Color.FgTertiary).Width(reportColEngineW).Shrink(0).SingleLine()
		ui.Text(c, tr(c, "reports.list.col.pass")).FontSize(t.Type.ShellLabel).FontWeight(600).TextColor(t.Color.FgTertiary).Width(reportColPassW).Shrink(0).SingleLine()
		ui.Row(c).Width(reportColThroughputW).Shrink(0).Justify(ui.End).Children(func() {
			ui.Text(c, tr(c, "reports.list.col.throughput")).FontSize(t.Type.ShellLabel).FontWeight(600).TextColor(t.Color.FgTertiary).SingleLine()
		})
		ui.Row(c).Width(reportColMemoryW).Shrink(0).Justify(ui.End).Children(func() {
			ui.Text(c, tr(c, "reports.list.col.memory")).FontSize(t.Type.ShellLabel).FontWeight(600).TextColor(t.Color.FgTertiary).SingleLine()
		})
		ui.Row(c).Width(reportColActionsW).Shrink(0).Justify(ui.End).Children(func() {
			ui.Text(c, tr(c, "reports.list.col.actions")).FontSize(t.Type.ShellLabel).FontWeight(600).TextColor(t.Color.FgTertiary).SingleLine()
		})
	})
}

func reportRatioBar(c *ui.Context, ratio float64, width, height float32, color ui.Color) {
	t := tokens(c)
	ratio = max(0, min(1, ratio))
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

type reportAggregateMetrics struct {
	engine      string
	engineCount int
	backend     string
	hasPass     bool
	passText    string
	passRatio   float64
	passDot     ui.Color
	partialPass bool
	hasSpeed    bool
	speedValue  string
	speedLabel  string
	hasMem      bool
	memText     string
	isBest      bool
}

func summarizeReportRowMetrics(c *ui.Context, report core.ReportSummary) reportAggregateMetrics {
	t := tokens(c)
	m := reportAggregateMetrics{passDot: t.Color.BorderStrong}
	if len(report.RunSummaries) == 0 {
		return m
	}
	allDecode := reportSummaryAllDecode(report)
	speedMetricKey := "sweep.table.col.throughput"
	if allDecode {
		speedMetricKey = "speed.metric.decode"
	}
	m.speedLabel = tr(c, speedMetricKey)
	engines := map[string]bool{}
	backends := reportSummaryBackends(report)
	if len(backends) == 1 {
		m.backend = core.ComputeBackendLabel(backends[0])
	}

	if len(report.RunSummaries) == 1 {
		run := report.RunSummaries[0]
		m.engine = strings.TrimSpace(run.Engine)
		if m.engine != "" {
			m.engineCount = 1
		}
		if run.Quality.Numerator != nil && run.Quality.Denominator != nil && *run.Quality.Denominator > 0 {
			m.hasPass = true
			m.passRatio = float64(*run.Quality.Numerator) / float64(*run.Quality.Denominator)
			m.passText = reportRate(run.Quality.StudioCounts)
			m.partialPass = !run.Quality.Complete
			m.passDot = reportQualityDotColor(c, run.Quality, m.passRatio)
		}
		if speed := reportListRunSpeed(run, allDecode); speed != nil {
			m.hasSpeed = true
			m.speedValue = reportDecimal(*speed)
		}
		if run.PeakRSSBytes != nil {
			m.hasMem = true
			m.memText = fmt.Sprintf("%.2f GiB", *run.PeakRSSBytes/(1<<30))
		}
		return m
	}

	m.isBest = true
	var bestPassRatio float64 = -1
	var bestSpeed float64 = -1
	var maxMem float64 = -1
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
				m.hasPass = true
				bestPassRatio = ratio
				m.passRatio = ratio
				m.passText = reportRate(run.Quality.StudioCounts)
				m.passDot = reportQualityDotColor(c, run.Quality, ratio)
			}
		}
		if speed := reportListRunSpeed(run, allDecode); speed != nil {
			if !m.hasSpeed || *speed > bestSpeed {
				m.hasSpeed = true
				bestSpeed = *speed
				m.speedValue = reportDecimal(*speed)
			}
		}
		if run.PeakRSSBytes != nil && *run.PeakRSSBytes > maxMem {
			m.hasMem = true
			maxMem = *run.PeakRSSBytes
			m.memText = fmt.Sprintf("%.2f GiB", maxMem/(1<<30))
		}
	}
	m.engineCount = len(engines)
	return m
}

func reportQualityDotColor(c *ui.Context, q core.ReportQuality, ratio float64) ui.Color {
	t := tokens(c)
	if !q.Complete {
		return t.Color.Active.Solid
	}
	if ratio < 0.5 {
		return t.Color.Warning.Solid
	}
	return t.Color.Success.Solid
}

func reportTableRowSubheading(c *ui.Context, report core.ReportSummary) string {
	var parts []string
	if len(report.RunSummaries) <= 1 {
		if label := reportBundleLabel(report); label != "" {
			parts = append(parts, label)
		}
	} else {
		if shared, ok := reportSharedBundleLabel(report); ok && shared != "" {
			parts = append(parts, shared)
		}
		parts = append(parts, trf(c, "reports.list.run_count", "count", len(report.RunIds)))
	}
	if report.ModifiedAt != nil {
		parts = append(parts, displayValue(formatTimestamp(*report.ModifiedAt)))
	}
	return joinParts(parts)
}

func renderReportSubRunRow(
	c *ui.Context,
	rowKey string,
	idx int,
	cardMeta reportCardMeta,
	allDecode, multiBackend, compact bool,
	run core.ReportListRun,
	openRun func(int),
) {
	t := tokens(c)
	q := run.Quality
	hasRatio := q.Numerator != nil && q.Denominator != nil && *q.Denominator > 0
	dotColor := t.Color.BorderStrong
	var ratio float64
	if hasRatio {
		ratio = float64(*q.Numerator) / float64(*q.Denominator)
		dotColor = reportQualityDotColor(c, q, ratio)
	}
	rowLine := reportRunLineWithMeta(c, cardMeta, run)
	speed := reportListRunSpeed(run, allDecode)

	row := ui.Row(c.Key(fmt.Sprintf("%s-run-%d", rowKey, idx))).FillWidth().AlignItems(ui.Center).Gap(t.Density.Stack).
		Padding(8, t.Card.PaddingX, 8, t.Card.PaddingX+18)
	if compact {
		row.Wrap()
	}
	if openRun != nil {
		row.Role(ui.RoleButton).Focusable().Label(rowLine)
		if row.Pressed() {
			row.Background(t.Color.SurfacePressed)
		} else if row.Hovered() {
			row.Background(t.Color.SurfaceHover)
		}
		row.OnClick(func() { openRun(idx) })
	}
	row.Children(func() {
		ui.Row(c).Grow(1).MinWidth(160).AlignItems(ui.Center).Gap(8).Children(func() {
			ui.Text(c, fmt.Sprintf("#%d", idx+1)).FontSize(t.Type.Caption).FontFeatures("tnum").
				TextColor(t.Color.FgTertiary).Width(22).Shrink(0).SingleLine()
			ui.Text(c, reportListRunTitle(run)).FontSize(t.Type.Caption).FontWeight(500).
				TextColor(t.Color.FgPrimary).Grow(1).MinWidth(0).SingleLine().TruncateMiddle()
		})
		if !compact {
			engMeta := strings.TrimSpace(run.Engine)
			if run.ContextSize != nil && *run.ContextSize > 0 {
				if engMeta != "" {
					engMeta += " · " + formatContextTokens(*run.ContextSize)
				} else {
					engMeta = formatContextTokens(*run.ContextSize)
				}
			}
			ui.Row(c).Width(reportColEngineW).Shrink(0).AlignItems(ui.Center).Gap(4).Children(func() {
				if multiBackend {
					computeBackendBadge(c, run.Backend)
				}
				ui.Text(c, nonEmptyOrMissing(c, engMeta)).FontSize(t.Type.Caption).FontFeatures("tnum").TextColor(t.Color.FgSecondary).SingleLine()
			})
			ui.Row(c).Width(reportColPassW).Shrink(0).AlignItems(ui.Center).Gap(8).Children(func() {
				if hasRatio {
					ui.Box(c).Size(6, 6).Radius(t.Radius.Full).Shrink(0).Background(dotColor)
					ui.Text(c, reportRate(q.StudioCounts)).FontSize(t.Type.Caption).FontFeatures("tnum").
						TextColor(t.Color.FgPrimary).Width(56).Shrink(0).SingleLine()
					reportRatioBar(c, ratio, 56, 4, dotColor)
				} else {
					ui.Text(c, "—").FontSize(t.Type.Caption).TextColor(t.Color.FgTertiary)
				}
			})
			ui.Row(c).Width(reportColThroughputW).Shrink(0).Justify(ui.End).AlignItems(ui.Center).Gap(3).Children(func() {
				if speed != nil {
					ui.Text(c, reportDecimal(*speed)).FontSize(t.Type.Caption).FontWeight(600).FontFeatures("tnum").
						TextColor(t.Color.FgPrimary).SingleLine()
					ui.Text(c, "tok/s").FontSize(t.Type.Caption).TextColor(t.Color.FgTertiary).SingleLine()
				} else {
					ui.Text(c, "—").FontSize(t.Type.Caption).TextColor(t.Color.FgTertiary)
				}
			})
			ui.Row(c).Width(reportColMemoryW).Shrink(0).Justify(ui.End).Children(func() {
				if run.PeakRSSBytes != nil {
					ui.Text(c, fmt.Sprintf("%.2f GiB", *run.PeakRSSBytes/(1<<30))).FontSize(t.Type.Caption).FontFeatures("tnum").
						TextColor(t.Color.FgSecondary).SingleLine()
				} else {
					ui.Text(c, "—").FontSize(t.Type.Caption).TextColor(t.Color.FgTertiary)
				}
			})
			ui.Row(c).Width(reportColActionsW).Shrink(0).Justify(ui.End).Children(func() {
				components.Icon(c, remixicon.ChevronRight).Size(14, 14).TextColor(t.Color.FgTertiary).Role(ui.RoleNone)
			})
		}
	})
}
