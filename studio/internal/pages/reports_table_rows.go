package pages

import (
	"fmt"
	"math"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/components"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/icons/remixicon"
)

const reportTableSidebarW float32 = 232

type reportTableLayout struct {
	compact     bool
	padX        float32
	colGap      float32
	engineW     float32
	passW       float32
	throughputW float32
	memoryW     float32
	actionsW    float32
}

func (s *viewState) computeReportTableLayout(c *ui.Context, reports []core.UnifiedReportSummary, sweepByRef map[string]string) reportTableLayout {
	t := tokens(c)
	padX := t.Card.Padding
	colGap := t.Density.Row
	rem := c.Theme().Rem(1)

	engineW := max(float32(96), float32(math.Round(float64(rem*7.8))))
	passW := max(float32(108), float32(math.Round(float64(rem*8.8))))
	throughputW := max(float32(90), float32(math.Round(float64(rem*7.4))))
	memoryW := max(float32(64), float32(math.Round(float64(rem*5.2))))

	maxActions := 1
	for _, rep := range reports {
		n := 1
		if !rep.Unreadable && len(rep.RunSummaries) > 1 {
			n++
		}
		if sweepByRef[rep.ReportRef] != "" {
			n++
		}
		if rep.IsRemote && rep.SourceOnline {
			n += 2
		}
		if n > maxActions {
			maxActions = n
		}
	}
	btnW := t.Control.MD
	actionsW := max(float32(44), float32(maxActions)*btnW+float32(max(0, maxActions-1))*6)

	winW, _ := c.Size()
	availW := winW
	if availW > 0 {
		if s.shell != nil && s.shell.LeftExpanded() {
			availW -= reportTableSidebarW
		}
		availW -= 2*t.Density.Page + 2*padX
	}
	fixedW := engineW + passW + throughputW + memoryW + actionsW + 5*colGap
	compact := compactLayout(c) || (availW > 0 && availW-fixedW < 210)

	return reportTableLayout{
		compact:     compact,
		padX:        padX,
		colGap:      colGap,
		engineW:     engineW,
		passW:       passW,
		throughputW: throughputW,
		memoryW:     memoryW,
		actionsW:    actionsW,
	}
}

func renderReportsTableHeader(c *ui.Context, layout reportTableLayout) {
	t := tokens(c)
	ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(layout.colGap).
		Padding(8, layout.padX).Background(t.Color.Sunken).Children(func() {
		ui.Text(c, tr(c, "reports.list.col.model")).FontSize(t.Type.ShellLabel).FontWeight(600).TextColor(t.Color.FgTertiary).Grow(1).MinWidth(0).SingleLine()
		ui.Text(c, tr(c, "reports.list.col.engine")).FontSize(t.Type.ShellLabel).FontWeight(600).TextColor(t.Color.FgTertiary).Width(layout.engineW).Shrink(0).SingleLine()
		ui.Text(c, tr(c, "reports.list.col.pass")).FontSize(t.Type.ShellLabel).FontWeight(600).TextColor(t.Color.FgTertiary).Width(layout.passW).Shrink(0).SingleLine()
		ui.Row(c).Width(layout.throughputW).Shrink(0).Justify(ui.End).Children(func() {
			ui.Text(c, tr(c, "reports.list.col.throughput")).FontSize(t.Type.ShellLabel).FontWeight(600).TextColor(t.Color.FgTertiary).SingleLine()
		})
		ui.Row(c).Width(layout.memoryW).Shrink(0).Justify(ui.End).Children(func() {
			ui.Text(c, tr(c, "reports.list.col.memory")).FontSize(t.Type.ShellLabel).FontWeight(600).TextColor(t.Color.FgTertiary).SingleLine()
		})
		ui.Row(c).Width(layout.actionsW).Shrink(0).Justify(ui.End).Children(func() {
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

func reportTruncatedTooltip(c *ui.Context, el ui.Element, displayedText, fullText string, fontSize float32, weight int) {
	if fullText == "" || !el.Valid() {
		return
	}
	cutOff := displayedText != fullText
	if !cutOff {
		availW := el.LayoutBounds().W
		if availW <= 0 {
			availW = el.Bounds().W
		}
		if availW > 0 {
			span := ui.Span{Text: displayedText, Size: fontSize, Weight: weight}
			natW, _ := c.MeasureText(0, span)
			cutOff = natW > availW+1
		}
	}
	if cutOff {
		studioTooltip(c, el, fullText)
	}
}

func renderReportEngineCell(c *ui.Context, metrics reportAggregateMetrics, width float32) {
	t := tokens(c)
	ui.Column(c).Width(width).Shrink(0).MinWidth(0).Gap(2).Children(func() {
		switch {
		case metrics.engineCount > 1:
			engCountText := trf(c, "reports.list.engines_count", "count", metrics.engineCount)
			engCountEl := ui.Text(c, engCountText).
				FontSize(t.Type.Caption).FontFeatures("tnum").TextColor(t.Color.FgPrimary).MinWidth(0).SingleLine()
			reportTruncatedTooltip(c, engCountEl, engCountText, engCountText, t.Type.Caption, 400)
			if metrics.backend != "" {
				ui.Text(c, metrics.backend).FontSize(t.Type.ShellLabel).TextColor(t.Color.FgTertiary).SingleLine()
			}
		case metrics.engine != "":
			ui.Row(c).FillWidth().MinWidth(0).AlignItems(ui.Center).Gap(5).Children(func() {
				renderBrandEngineIcon(c, metrics.engine, 12, t.Color.FgSecondary)
				engEl := ui.Text(c, metrics.engine).FontSize(t.Type.Caption).TextColor(t.Color.FgPrimary).MinWidth(0).Shrink(1).SingleLine().TruncateMiddle()
				reportTruncatedTooltip(c, engEl, metrics.engine, metrics.engine, t.Type.Caption, 400)
			})
			if sub := joinNonEmptyParts(metrics.backend, metrics.contextText); sub != "" {
				ui.Text(c, sub).FontSize(t.Type.ShellLabel).FontFeatures("tnum").TextColor(t.Color.FgTertiary).SingleLine()
			}
		case metrics.backend != "":
			ui.Text(c, metrics.backend).FontSize(t.Type.Caption).TextColor(t.Color.FgSecondary).SingleLine()
			if metrics.contextText != "" {
				ui.Text(c, metrics.contextText).FontSize(t.Type.ShellLabel).FontFeatures("tnum").TextColor(t.Color.FgTertiary).SingleLine()
			}
		case metrics.contextText != "":
			ui.Text(c, metrics.contextText).FontSize(t.Type.Caption).FontFeatures("tnum").TextColor(t.Color.FgSecondary).SingleLine()
		default:
			ui.Text(c, "—").FontSize(t.Type.Caption).TextColor(t.Color.FgTertiary)
		}
	})
}

func renderReportPassCell(c *ui.Context, metrics reportAggregateMetrics, width float32) {
	t := tokens(c)
	ui.Column(c).Width(width).Shrink(0).MinWidth(0).Gap(4).Children(func() {
		if !metrics.hasPass {
			ui.Text(c, "—").FontSize(t.Type.Caption).TextColor(t.Color.FgTertiary)
			return
		}
		passLabel := metrics.passText
		if metrics.isBest {
			passLabel = trf(c, "reports.list.best_inline", "value", passLabel)
		}
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(6).Children(func() {
			ui.Box(c).Size(6, 6).Radius(t.Radius.Full).Shrink(0).Background(metrics.passDot)
			ui.Text(c, passLabel).FontSize(t.Type.Caption).FontWeight(600).FontFeatures("tnum").
				TextColor(t.Color.FgPrimary).SingleLine()
		})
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
			ui.Text(c, "—").FontSize(t.Type.Caption).TextColor(t.Color.FgTertiary)
			return
		}
		ui.Row(c).Justify(ui.End).AlignItems(ui.Center).Gap(3).Children(func() {
			ui.Text(c, metrics.speedValue).FontSize(t.Type.Caption).FontWeight(600).FontFeatures("tnum").
				TextColor(t.Color.FgPrimary).Shrink(0).SingleLine()
			ui.Text(c, "tok/s").FontSize(t.Type.ShellLabel).TextColor(t.Color.FgTertiary).Shrink(0).SingleLine()
		})
		ui.Text(c, metrics.speedLabel).FontSize(t.Type.ShellLabel).TextColor(t.Color.FgTertiary).SingleLine()
	})
}

func renderReportMemoryCell(c *ui.Context, metrics reportAggregateMetrics, width float32) {
	t := tokens(c)
	ui.Row(c).Width(width).Shrink(0).Justify(ui.End).Children(func() {
		if metrics.hasMem {
			ui.Text(c, metrics.memText).FontSize(t.Type.Caption).FontFeatures("tnum").
				TextColor(t.Color.FgSecondary).SingleLine()
		} else {
			ui.Text(c, "—").FontSize(t.Type.Caption).TextColor(t.Color.FgTertiary)
		}
	})
}

func renderReportCompactMetrics(c *ui.Context, metrics reportAggregateMetrics) {
	t := tokens(c)
	engineSummary := ""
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
	ui.Row(c).FillWidth().Wrap().AlignItems(ui.Center).Gap(10).Padding(3, 0, 0, 0).Children(func() {
		if engineSummary != "" {
			ui.Row(c).MinWidth(0).AlignItems(ui.Center).Gap(4).Children(func() {
				if metrics.engineCount <= 1 && metrics.engine != "" {
					renderBrandEngineIcon(c, metrics.engine, 11, t.Color.FgSecondary)
				}
				engSumEl := ui.Text(c, engineSummary).FontSize(t.Type.Caption).FontFeatures("tnum").TextColor(t.Color.FgSecondary).MinWidth(0).SingleLine()
				reportTruncatedTooltip(c, engSumEl, engineSummary, engineSummary, t.Type.Caption, 400)
			})
		}
		if metrics.hasPass {
			passLabel := metrics.passText
			if metrics.isBest {
				passLabel = trf(c, "reports.list.best_inline", "value", passLabel)
			}
			ui.Row(c).AlignItems(ui.Center).Gap(5).Children(func() {
				ui.Box(c).Size(6, 6).Radius(t.Radius.Full).Shrink(0).Background(metrics.passDot)
				ui.Text(c, passLabel).FontSize(t.Type.Caption).FontWeight(600).FontFeatures("tnum").TextColor(t.Color.FgPrimary).Shrink(0).SingleLine()
				reportRatioBar(c, metrics.passRatio, 44, 4, metrics.passDot)
			})
		}
		if metrics.hasSpeed {
			ui.Row(c).AlignItems(ui.Center).Gap(4).Label(metrics.speedLabel + " " + metrics.speedValue + " tok/s").Children(func() {
				ui.Text(c, metrics.speedValue+" tok/s").FontSize(t.Type.Caption).FontWeight(600).FontFeatures("tnum").TextColor(t.Color.FgPrimary).Shrink(0).SingleLine()
				ui.Text(c, metrics.speedLabel).FontSize(t.Type.ShellLabel).TextColor(t.Color.FgTertiary).Shrink(0).SingleLine()
			})
		}
		if metrics.hasMem {
			ui.Text(c, metrics.memText).FontSize(t.Type.Caption).FontFeatures("tnum").TextColor(t.Color.FgSecondary).SingleLine()
		}
	})
}

func renderReportSubRunRow(
	c *ui.Context,
	rowKey string,
	idx, totalRuns int,
	cardMeta reportCardMeta,
	allDecode, multiBackend bool,
	layout reportTableLayout,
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

	engMeta := strings.TrimSpace(run.Engine)
	if engMeta == "" && !multiBackend {
		engMeta = core.ComputeBackendLabel(run.Backend)
	}
	if run.ContextSize != nil && *run.ContextSize > 0 {
		ctxStr := formatContextTokens(*run.ContextSize)
		if engMeta != "" {
			engMeta += " · " + ctxStr
		} else {
			engMeta = ctxStr
		}
	}

	leftPad := layout.padX + 36
	guideX := layout.padX + 14
	guideColor := t.Color.BorderDefault
	drawGuide := func(el ui.Element) {
		el.Draw(func(p *ui.Painter, r ui.Rect) {
			y0, h := r.Y, r.H
			if idx == 0 {
				y0 += 6
				h -= 6
			}
			if idx == totalRuns-1 {
				h -= 6
			}
			if h <= 0 {
				return
			}
			p.Fill(ui.Rect{X: r.X + guideX, Y: y0, W: 2, H: h}, guideColor, 1)
		})
	}

	if layout.compact {
		row := ui.Column(c.Key(fmt.Sprintf("%s-run-%d", rowKey, idx))).FillWidth().Gap(3).
			Padding(7, layout.padX, 7, leftPad)
		if openRun != nil {
			row.Role(ui.RoleButton).Focusable().Label(rowLine)
			if row.Pressed() {
				row.Background(t.Color.SurfacePressed)
			} else if row.Hovered() {
				row.Background(t.Color.SurfaceHover)
			}
			row.OnClick(func() { openRun(idx) })
		}
		drawGuide(row)
		row.Children(func() {
			ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(6).Children(func() {
				ui.Text(c, fmt.Sprintf("#%d", idx+1)).FontSize(t.Type.Caption).FontFeatures("tnum").
					TextColor(t.Color.FgTertiary).Width(22).Shrink(0).SingleLine()
				ui.Text(c, reportListRunTitle(run)).FontSize(t.Type.Caption).FontWeight(500).
					TextColor(t.Color.FgPrimary).Grow(1).MinWidth(0).SingleLine().TruncateMiddle()
				components.Icon(c, remixicon.ChevronRight).Size(14, 14).TextColor(t.Color.FgTertiary).Shrink(0).Role(ui.RoleNone)
			})
			ui.Row(c).FillWidth().Wrap().AlignItems(ui.Center).Gap(8).Padding(0, 0, 0, 28).Children(func() {
				if multiBackend {
					computeBackendBadge(c, run.Backend)
				}
				if engMeta != "" {
					ui.Text(c, engMeta).FontSize(t.Type.Caption).FontFeatures("tnum").TextColor(t.Color.FgSecondary).SingleLine()
				}
				if hasRatio {
					ui.Row(c).AlignItems(ui.Center).Gap(4).Children(func() {
						ui.Box(c).Size(5, 5).Radius(t.Radius.Full).Shrink(0).Background(dotColor)
						ui.Text(c, reportRate(q.StudioCounts)).FontSize(t.Type.Caption).FontWeight(500).FontFeatures("tnum").TextColor(t.Color.FgPrimary).SingleLine()
					})
				}
				if speed != nil {
					ui.Text(c, reportDecimal(*speed)+" tok/s").FontSize(t.Type.Caption).FontWeight(500).FontFeatures("tnum").TextColor(t.Color.FgPrimary).SingleLine()
				}
				if run.PeakRSSBytes != nil {
					ui.Text(c, fmt.Sprintf("%.2f GiB", *run.PeakRSSBytes/(1<<30))).FontSize(t.Type.Caption).FontFeatures("tnum").TextColor(t.Color.FgSecondary).SingleLine()
				}
			})
		})
		return
	}

	row := ui.Row(c.Key(fmt.Sprintf("%s-run-%d", rowKey, idx))).FillWidth().AlignItems(ui.Center).Gap(layout.colGap).
		Padding(7, layout.padX, 7, leftPad)
	if openRun != nil {
		row.Role(ui.RoleButton).Focusable().Label(rowLine)
		if row.Pressed() {
			row.Background(t.Color.SurfacePressed)
		} else if row.Hovered() {
			row.Background(t.Color.SurfaceHover)
		}
		row.OnClick(func() { openRun(idx) })
	}
	drawGuide(row)
	row.Children(func() {
		ui.Row(c).Grow(1).MinWidth(0).AlignItems(ui.Center).Gap(8).Children(func() {
			ui.Text(c, fmt.Sprintf("#%d", idx+1)).FontSize(t.Type.Caption).FontFeatures("tnum").
				TextColor(t.Color.FgTertiary).Width(24).Shrink(0).SingleLine()
			title := reportListRunTitle(run)
			titleEl := ui.Text(c, title).FontSize(t.Type.Caption).FontWeight(500).
				TextColor(t.Color.FgPrimary).Grow(1).MinWidth(0).SingleLine().TruncateMiddle()
			reportTruncatedTooltip(c, titleEl, title, title, t.Type.Caption, 500)
		})
		ui.Row(c).Width(layout.engineW).Shrink(0).MinWidth(0).AlignItems(ui.Center).Gap(4).Children(func() {
			hasBadge := multiBackend && computeBackendBadge(c, run.Backend)
			if engMeta != "" || !hasBadge {
				ui.Text(c, nonEmptyOrMissing(c, engMeta)).FontSize(t.Type.Caption).FontFeatures("tnum").
					TextColor(t.Color.FgSecondary).MinWidth(0).Shrink(1).SingleLine().TruncateMiddle()
			}
		})
		ui.Row(c).Width(layout.passW).Shrink(0).AlignItems(ui.Center).Gap(6).Children(func() {
			if hasRatio {
				ui.Box(c).Size(6, 6).Radius(t.Radius.Full).Shrink(0).Background(dotColor)
				ui.Text(c, reportRate(q.StudioCounts)).FontSize(t.Type.Caption).FontFeatures("tnum").
					TextColor(t.Color.FgPrimary).Width(54).Shrink(0).SingleLine()
				reportRatioBar(c, ratio, max(24, layout.passW-76), 4, dotColor)
			} else {
				ui.Text(c, "—").FontSize(t.Type.Caption).TextColor(t.Color.FgTertiary)
			}
		})
		ui.Row(c).Width(layout.throughputW).Shrink(0).Justify(ui.End).AlignItems(ui.Center).Gap(3).Children(func() {
			if speed != nil {
				ui.Text(c, reportDecimal(*speed)).FontSize(t.Type.Caption).FontWeight(600).FontFeatures("tnum").
					TextColor(t.Color.FgPrimary).SingleLine()
				ui.Text(c, "tok/s").FontSize(t.Type.ShellLabel).TextColor(t.Color.FgTertiary).SingleLine()
			} else {
				ui.Text(c, "—").FontSize(t.Type.Caption).TextColor(t.Color.FgTertiary)
			}
		})
		ui.Row(c).Width(layout.memoryW).Shrink(0).Justify(ui.End).Children(func() {
			if run.PeakRSSBytes != nil {
				ui.Text(c, fmt.Sprintf("%.2f GiB", *run.PeakRSSBytes/(1<<30))).FontSize(t.Type.Caption).FontFeatures("tnum").
					TextColor(t.Color.FgSecondary).SingleLine()
			} else {
				ui.Text(c, "—").FontSize(t.Type.Caption).TextColor(t.Color.FgTertiary)
			}
		})
		ui.Row(c).Width(layout.actionsW).Shrink(0).Justify(ui.End).Padding(0, 9, 0, 0).Children(func() {
			components.Icon(c, remixicon.ChevronRight).Size(14, 14).TextColor(t.Color.FgTertiary).Role(ui.RoleNone)
		})
	})
}
