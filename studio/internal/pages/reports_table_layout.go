package pages

import (
	"math"

	"github.com/egoist/mygo/ui"
	"inferyard/studio/internal/core"
)

const reportTableSidebarW float32 = 232

type reportTableLayout struct {
	compact                                                      bool
	padX, colGap, engineW, passW, throughputW, memoryW, actionsW float32
}

func (s *viewState) computeReportTableLayout(c *ui.Context, reports []core.UnifiedReportSummary, sweepByRef map[string]string) reportTableLayout {
	t, rem := tokens(c), c.Theme().Rem(1)
	padX, colGap := t.Card.Padding, t.Density.Row
	colW := func(minW, mult float32) float32 { return max(minW, float32(math.Round(float64(rem*mult)))) }
	engineW, passW, throughputW, memoryW := colW(96, 7.8), colW(108, 8.8), colW(90, 7.4), colW(64, 5.2)

	maxActions := 1
	for _, rep := range reports {
		n := 1 + pick(!rep.Unreadable && len(rep.RunSummaries) > 1, 1, 0) + pick(sweepByRef[rep.ReportRef] != "", 1, 0) + pick(rep.IsRemote && rep.SourceOnline, 2, 0)
		maxActions = max(maxActions, n)
	}
	actionsW := max(float32(44), float32(maxActions)*squareIconButtonSize(c)+float32(max(0, maxActions-1))*6)
	availW, _ := c.Size()
	if availW > 0 {
		if s.shell != nil && s.shell.LeftExpanded() {
			availW -= reportTableSidebarW
		}
		availW -= 2*t.Density.Page + 2*padX
	}
	fixedW := engineW + passW + throughputW + memoryW + actionsW + 5*colGap
	return reportTableLayout{
		compact: compactLayout(c) || (availW > 0 && availW-fixedW < 210),
		padX:    padX, colGap: colGap, engineW: engineW, passW: passW, throughputW: throughputW, memoryW: memoryW, actionsW: actionsW,
	}
}

func renderReportsTableHeader(c *ui.Context, layout reportTableLayout) {
	flexTableHeader(c, layout.padX, layout.colGap, false, []flexTableCol{
		{Title: tr(c, "reports.list.col.model")}, {Title: tr(c, "common.engine"), Width: layout.engineW},
		{Title: tr(c, "reports.metrics.answer_pass"), Width: layout.passW},
		{Title: tr(c, "reports.list.col.throughput"), Width: layout.throughputW, Right: true},
		{Title: tr(c, "common.memory"), Width: layout.memoryW, Right: true},
		{Title: tr(c, "reports.list.col.actions"), Width: layout.actionsW, Right: true},
	})
}

func reportRatioBar(c *ui.Context, ratio float64, width, height float32, color ui.Color) {
	t, ratio := tokens(c), max(0, min(1, ratio))
	ui.Box(c).Width(width).Height(height).Shrink(0).Draw(func(p *ui.Painter, r ui.Rect) {
		if r.W <= 0 || r.H <= 0 {
			return
		}
		rad := r.H / 2
		p.Fill(r, t.Color.BorderDefault, rad)
		if fillW := r.W * float32(ratio); fillW > 0 {
			p.Fill(ui.Rect{X: r.X, Y: r.Y, W: min(r.W, max(r.H, fillW)), H: r.H}, color, rad)
		}
	})
}

func reportTruncatedTooltip(c *ui.Context, el ui.Element, displayedText, fullText string, fontSize float32, weight int) {
	if isElementTextTruncated(c, el, displayedText, fullText, fontSize, weight) {
		studioTooltip(c, el, fullText)
	}
}
