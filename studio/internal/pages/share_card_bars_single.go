package pages

import (
	"fmt"
	"math"
	"slices"

	"github.com/egoist/mygo/ui"
	"inferyard/studio/internal/l10n"
)

type shareCardKPIItem struct {
	label, value, unit, sub string
	accent                  bool
}

func buildShareCardReportKPIs(entry shareCardEntry, loc string) []shareCardKPIItem {
	scoreVal, scoreUnit, scoreSub := "—", "", ""
	hasScoreCounts := entry.Passed != nil && entry.Total != nil && *entry.Total > 0
	if entry.ScorePct != nil {
		scoreVal, scoreUnit = fmt.Sprintf("%.1f", *entry.ScorePct), "%"
	} else if hasScoreCounts {
		scoreVal = fmt.Sprintf("%d/%d", *entry.Passed, *entry.Total)
	}
	if hasScoreCounts {
		scoreSub = l10n.Tf(loc, "share_card.kpi.passed_of", "passed", *entry.Passed, "total", *entry.Total)
	}
	sp, metric := entry.primarySpeed()
	speedLabel, speedSub := l10n.T(loc, pick(metric == "decode", "common.metric.decode_speed", "common.metric.output_throughput")), ""
	if metric == "decode" && entry.OutputTPS != nil {
		speedSub = l10n.Tf(loc, "share_card.kpi.output_sub", "value", fmt.Sprintf("%.1f", *entry.OutputTPS))
	}
	var memSub, latSub string
	if entry.MinAvailGiB != nil {
		memSub = l10n.Tf(loc, "share_card.kpi.min_avail_sub", "value", fmt.Sprintf("%.1f", *entry.MinAvailGiB))
	}
	if entry.LatencyP95Sec != nil {
		latSub = fmt.Sprintf("P95 %.2f s", *entry.LatencyP95Sec)
	} else if entry.CompletionNum != nil && entry.CompletionDen != nil {
		latSub = l10n.Tf(loc, "share_card.kpi.completed_sub", "done", *entry.CompletionNum, "total", *entry.CompletionDen)
	}
	return []shareCardKPIItem{
		{label: l10n.T(loc, "common.metric.score"), value: scoreVal, unit: scoreUnit, sub: scoreSub, accent: true},
		{label: speedLabel, value: fmtShareFloat(sp, "%.1f"), unit: "tok/s", sub: speedSub},
		{label: l10n.T(loc, "common.metric.process_memory"), value: fmtShareFloat(entry.PeakMemGiB, "%.2f"), unit: "GiB", sub: memSub},
		{label: l10n.T(loc, "common.metric.median_latency"), value: fmtShareFloat(entry.LatencyP50Sec, "%.2f"), unit: "s", sub: latSub},
	}
}

func buildShareCardSingleKPIs(spec shareCardSpec, entry shareCardEntry, loc string) []shareCardKPIItem {
	if !spec.IsSpeedCard {
		return buildShareCardReportKPIs(entry, loc)
	}
	return []shareCardKPIItem{
		{label: l10n.T(loc, "share_card.metric.prefill_speed"), value: fmtShareFloat(entry.PrefillTPS, "%.1f"), unit: "tok/s", sub: l10n.T(loc, "share_card.unit.median"), accent: true},
		{label: l10n.T(loc, "common.metric.decode_speed"), value: fmtShareFloat(entry.DecodeTPS, "%.1f"), unit: "tok/s", sub: l10n.T(loc, "share_card.unit.median")},
		{label: l10n.T(loc, "common.metric.input_time"), value: fmtShareFloat(entry.LatencyP50Sec, "%.2f"), unit: "s", sub: shareCardContextLabel(entry.ContextSize)},
	}
}

func renderShareCardKPIGrid(c *ui.Context, pal shareCardPalette, kpis []shareCardKPIItem, portrait bool) {
	cols, valSize := pick(portrait && len(kpis) > 2, 2, len(kpis)), pick(portrait, float32(24), float32(30))
	vStack(c, 0, func() {
		ui.Box(c).FillWidth().Height(1).Background(pal.rule)
		ui.Grid(c).FillWidth().Columns(cols).Gap(18).Padding(18, 0).Children(func() {
			for _, k := range kpis {
				ui.Column(c).MinWidth(0).Gap(3).Children(func() {
					ui.Text(c, k.label).FontSize(12).FontWeight(500).TextColor(pal.muted).SingleLine()
					ui.Row(c).AlignItems(ui.End).Gap(4).Children(func() {
						vc := pick(k.value == "—", pal.faint, pick(k.accent, pal.accent, pal.ink))
						ui.Text(c, k.value).FontWeight(800).FontSize(valSize).FontFeatures("tnum").TextColor(vc).SingleLine()
						if k.unit != "" && k.value != "—" {
							ui.Text(c, k.unit).FontWeight(600).FontSize(13).TextColor(pal.muted).Padding(0, 0, 3, 0).Shrink(0).SingleLine()
						}
					})
					if k.sub != "" {
						ui.Text(c, k.sub).FontSize(11.5).FontFeatures("tnum").TextColor(pal.faint).SingleLine()
					}
				})
			}
		})
		ui.Box(c).FillWidth().Height(1).Background(pal.rule)
	})
}

func renderShareCardSpeedSamples(c *ui.Context, pal shareCardPalette, entry shareCardEntry, loc string, portrait bool) {
	bars, maxV := make([]singleBarItem, 0, len(entry.SpeedSamples)), 0.0
	for _, smp := range entry.SpeedSamples {
		if smp.Decode != nil {
			maxV = max(maxV, *smp.Decode)
			bars = append(bars, singleBarItem{Label: smp.Label, Value: *smp.Decode, HasValue: true})
		} else {
			bars = append(bars, singleBarItem{Label: smp.Label})
		}
	}
	ceil, ticks := niceAxisScale(maxV, 10)
	vStack(c, 8, func() {
		balancedText(c, l10n.T(loc, "share_card.section.speed_samples")).FontWeight(700).FontSize(14).TextColor(pal.ink)
		drawSingleVerticalBars(c, singleVerticalBarsSpec{
			pal: pal, bars: bars, maxVal: ceil, ticks: append(ticks, 0),
			formatVal: func(v float64) string { return fmt.Sprintf("%.1f", v) }, loc: loc, portrait: portrait,
		})
	})
}

func renderShareCardCategories(c *ui.Context, pal shareCardPalette, entry shareCardEntry, loc string, portrait bool) {
	uniformTotal := entry.Categories[0].Total
	mixed := slices.ContainsFunc(entry.Categories[1:], func(cat shareCardCategory) bool { return cat.Total != uniformTotal })
	bars := make([]singleBarItem, 0, len(entry.Categories))
	for _, cat := range entry.Categories {
		if cat.Total <= 0 {
			continue
		}
		bars = append(bars, singleBarItem{
			Label: cat.Label, DisplayVal: fmt.Sprintf("%d/%d", cat.Passed, cat.Total),
			Value:    pick(mixed, float64(cat.Passed)*100/float64(cat.Total), float64(cat.Passed)),
			HasValue: true, Secondary: cat.ID == "structured",
		})
	}
	if len(bars) == 0 {
		return
	}
	maxScale := pick(mixed, 100.0, float64(uniformTotal))
	ticks := []float64{maxScale, maxScale * 0.75, maxScale * 0.5, maxScale * 0.25, 0}
	note := pick(mixed, l10n.T(loc, "share_card.section.categories_mixed"), l10n.Tf(loc, "share_card.section.categories_max", "max", uniformTotal))
	vStack(c, 8, func() {
		ui.Row(c).FillWidth().AlignItems(ui.End).Justify(ui.SpaceBetween).Gap(8).Children(func() {
			balancedText(c, l10n.T(loc, "share_card.section.categories")).FontWeight(700).FontSize(14).TextColor(pal.ink).MinWidth(0)
			noteEl := ui.Text(c, note).FontSize(12).TextColor(pal.muted).Shrink(0).SingleLine()
			if !mixed {
				noteEl.FontFeatures("tnum")
			}
		})
		drawSingleVerticalBars(c, singleVerticalBarsSpec{
			pal: pal, bars: bars, maxVal: maxScale, ticks: ticks, loc: loc, portrait: portrait,
		})
	})
}

func renderShareCardSingle(c *ui.Context, pal shareCardPalette, spec shareCardSpec, loc string, portrait bool) {
	if len(spec.Entries) == 0 {
		return
	}
	entry := spec.Entries[0]
	renderShareCardKPIGrid(c, pal, buildShareCardSingleKPIs(spec, entry, loc), portrait)
	if spec.IsSpeedCard && len(entry.SpeedSamples) > 0 {
		renderShareCardSpeedSamples(c, pal, entry, loc, portrait)
		return
	}
	if len(entry.Categories) == 0 {
		return
	}
	renderShareCardCategories(c, pal, entry, loc, portrait)
}

type singleVerticalBarsSpec struct {
	pal       shareCardPalette
	bars      []singleBarItem
	maxVal    float64
	ticks     []float64
	formatVal func(float64) string
	loc       string
	portrait  bool
}

type singleBarLayout struct {
	plotX, plotW, barAreaH, baseY float32
	slotW, barW                   float32
	labelStep                     int
}

func drawSingleVerticalBars(c *ui.Context, spec singleVerticalBarsSpec) {
	if len(spec.bars) == 0 || spec.maxVal <= 0 {
		return
	}
	ui.Box(c).FillWidth().Height(pick(spec.portrait, float32(204), float32(246)) + 28).Draw(func(p *ui.Painter, r ui.Rect) {
		paintSingleVerticalBars(p, r, spec)
	})
}

func computeSingleBarLayout(p *ui.Painter, r ui.Rect, spec singleVerticalBarsSpec) (singleBarLayout, bool) {
	if r.W <= 84 || r.H <= 94 {
		return singleBarLayout{}, false
	}
	plotX, plotW, barAreaH, baseY := drawShareCardYAxis(p, r, spec.pal, spec.ticks, spec.maxVal, spec.loc, 11, 34, 60, 10, 28, 26)
	if plotW <= 40 || barAreaH <= 40 {
		return singleBarLayout{}, false
	}
	slotW := plotW / float32(len(spec.bars))
	barW := min(float32(76), max(float32(6), slotW*0.68))
	if len(spec.bars) <= 12 && slotW > 18 {
		barW = min(float32(76), max(float32(12), slotW*0.58))
	}
	if barW > slotW-2 {
		barW = max(float32(4), slotW-2)
	}
	minTickW := pick(spec.portrait, float32(36), float32(44))
	labelStep := 1
	for len(spec.bars) > 12 && float32(labelStep)*slotW < minTickW && labelStep < len(spec.bars) {
		labelStep++
	}
	return singleBarLayout{
		plotX: plotX, plotW: plotW, barAreaH: barAreaH, baseY: baseY,
		slotW: slotW, barW: barW, labelStep: labelStep,
	}, true
}

func paintSingleVerticalBars(p *ui.Painter, r ui.Rect, spec singleVerticalBarsSpec) {
	lay, ok := computeSingleBarLayout(p, r, spec)
	if !ok {
		return
	}
	p.Line(lay.plotX, lay.baseY, lay.plotX+lay.plotW, lay.baseY, 1, spec.pal.rule)
	lastValRight := lay.plotX - 100
	for i := range spec.bars {
		paintSingleBarTick(p, lay, spec, i)
		paintSingleBarItem(p, lay, spec, i, &lastValRight)
	}
}

func paintSingleBarTick(p *ui.Painter, lay singleBarLayout, spec singleVerticalBarsSpec, idx int) {
	n := len(spec.bars)
	showTick := lay.labelStep == 1 || idx%lay.labelStep == 0 || (idx == n-1 && (n-1)%lay.labelStep >= max(1, lay.labelStep/2))
	if !showTick {
		return
	}
	item := spec.bars[idx]
	cx := lay.plotX + (float32(idx)+0.5)*lay.slotW
	lblSpan := ui.Span{Text: item.Label, Size: pick(spec.portrait, float32(10.5), float32(11.5)), Weight: 600, Color: spec.pal.muted, Lang: spec.loc}
	if hasDigit(item.Label) {
		lblSpan.Features = "tnum"
	}
	fitSpan, lw := fitCanvasMiddleLine(p, lblSpan, max(16, lay.slotW*float32(lay.labelStep)-4))
	lx := max(lay.plotX, min(lay.plotX+lay.plotW-lw, cx-lw/2))
	p.RichText(lx, lay.baseY+9, 0, fitSpan)
}

func paintSingleBarItem(p *ui.Painter, lay singleBarLayout, spec singleVerticalBarsSpec, idx int, lastValRight *float32) {
	item := spec.bars[idx]
	cx := lay.plotX + (float32(idx)+0.5)*lay.slotW
	if !item.HasValue {
		if lay.labelStep == 1 || idx%lay.labelStep == 0 {
			dash := ui.Span{Text: "—", Size: 12, Weight: 500, Color: spec.pal.faint}
			dw, dh := p.MeasureText(0, dash)
			p.RichText(cx-dw/2, lay.baseY-dh-6, 0, dash)
		}
		return
	}
	valText := item.DisplayVal
	allowCompact := valText == ""
	if valText == "" && spec.formatVal != nil {
		valText = spec.formatVal(item.Value)
	}
	valSpan := ui.Span{Text: valText, Size: pick(spec.portrait, float32(11.5), float32(13)), Weight: 750, Color: spec.pal.ink, Features: "tnum"}
	valSpan, vw, vh := fitCanvasBarValue(p, valSpan, item.Value, allowCompact, max(14, lay.slotW-2))
	vx := max(lay.plotX, min(lay.plotX+lay.plotW-vw, cx-vw/2))
	if item.Value <= 0 {
		if vx >= *lastValRight+3 {
			p.RichText(vx, lay.baseY-vh-6, 0, valSpan)
			*lastValRight = vx + vw
		}
		return
	}
	hPx := max(float32(10), float32(math.Round(max(0, min(1, item.Value/spec.maxVal))*float64(lay.barAreaH))))
	barRect := ui.Rect{X: cx - lay.barW/2, Y: lay.baseY - hPx, W: lay.barW, H: hPx}
	grad := pick(item.Secondary, spec.pal.bars[1], spec.pal.singleGrad)
	drawVerticalGradientBar(p, barRect, min(float32(8), lay.barW/2), grad[0], grad[1])
	if vx >= *lastValRight+3 {
		p.RichText(vx, barRect.Y-vh-6, 0, valSpan)
		*lastValRight = vx + vw
	}
}
