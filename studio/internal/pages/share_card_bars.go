package pages

import (
	"fmt"
	"math"
	"slices"
	"strings"

	"github.com/egoist/mygo/ui"
	"inferyard/studio/internal/design"
)

type qwenMetricPanel struct {
	Title, Subtitle string
	Max             float64
	Ticks           []float64
	Values          []*float64
	Format          func(float64) string
}

type singleBarItem struct {
	Label, DisplayVal   string
	Value               float64
	HasValue, Secondary bool
}

type shareCardLeaderboardRow struct {
	entry                       shareCardEntry
	ratio                       float32
	isLead                      bool
	leftCol, rightCol           ui.Color
	mainText, unitText, subText string
}

type leaderboardScaleConfig struct {
	useSpeed bool
	maxVal   float64
}

func leaderboardRowSubText(entry shareCardEntry, useSpeed bool) string {
	var subParts []string
	if useSpeed && entry.Passed != nil && entry.Total != nil && *entry.Total > 0 {
		subParts = append(subParts, fmt.Sprintf("%d/%d", *entry.Passed, *entry.Total))
	} else if useSpeed && entry.ScorePct != nil {
		subParts = append(subParts, fmt.Sprintf("%.1f%%", *entry.ScorePct))
	}
	if entry.PeakMemGiB != nil {
		subParts = append(subParts, fmt.Sprintf("%.1f GiB", *entry.PeakMemGiB))
	}
	return strings.Join(subParts, " · ")
}

func buildShareCardLeaderboardRow(pal shareCardPalette, entry shareCardEntry, idx int, v *float64, cfg leaderboardScaleConfig) shareCardLeaderboardRow {
	var ratio float32
	if v != nil && *v > 0 && cfg.maxVal > 0 {
		ratio = float32(max(0.06, min(1, *v/cfg.maxVal)))
	}
	isLead := idx == 0 || entry.Hero
	slot := pick(isLead, 0, pick(idx <= 2, 1, 3))
	mainText, unitText := "—", ""
	if v != nil {
		mainText, unitText = pick(cfg.useSpeed, fmt.Sprintf("%.1f", *v), fmt.Sprintf("%.1f%%", *v)), pick(cfg.useSpeed, "tok/s", "")
	}
	return shareCardLeaderboardRow{
		entry: entry, ratio: ratio, isLead: isLead,
		rightCol: pal.bars[slot][0], leftCol: pal.bars[slot][1],
		mainText: mainText, unitText: unitText, subText: leaderboardRowSubText(entry, cfg.useSpeed),
	}
}

func prepareShareCardLeaderboardRows(c *ui.Context, pal shareCardPalette, entries []shareCardEntry, useSpeed bool, valueOf func(shareCardEntry) *float64, maxVal float64) (rows []shareCardLeaderboardRow, numColW, mainSize, subSize float32) {
	rows = make([]shareCardLeaderboardRow, len(entries))
	mainSamples, subSamples := make([]string, 0, len(entries)), make([]string, 0, len(entries))
	var maxMainW, maxSubW, unitPad float32
	if useSpeed {
		uw, _ := c.MeasureText(0, ui.Span{Text: "tok/s", Size: 11.5, Weight: 550})
		unitPad = uw + 4
	}
	cfg := leaderboardScaleConfig{useSpeed: useSpeed, maxVal: maxVal}
	for i, entry := range entries {
		row := buildShareCardLeaderboardRow(pal, entry, i, valueOf(entry), cfg)
		mw, _ := c.MeasureText(0, ui.Span{Text: row.mainText, Size: 16, Weight: 750, Features: "tnum"})
		maxMainW = max(maxMainW, mw+pick(row.unitText != "", unitPad, 0))
		if row.subText != "" {
			sw, _ := c.MeasureText(0, ui.Span{Text: row.subText, Size: 11, Features: "tnum"})
			maxSubW, subSamples = max(maxSubW, sw), append(subSamples, row.subText)
		}
		mainSamples = append(mainSamples, row.mainText)
		rows[i] = row
	}
	numColW = max(float32(132), min(float32(216), max(maxMainW, maxSubW)+6))
	mainSize = fitMetricScale(c, mainSamples, 16, 750, max(60, numColW-unitPad))
	subSize = fitMetricScale(c, subSamples, 11, 400, numColW)
	return rows, numColW, mainSize, subSize
}

func topRoundedBarPath(r ui.Rect, radius float32) *ui.Path {
	rad := max(float32(0), min(radius, r.W/2, r.H))
	x0, y0, x1, y1 := r.X, r.Y, r.X+r.W, r.Y+r.H
	p := &ui.Path{}
	p.MoveTo(x0, y1)
	p.LineTo(x0, y0+rad)
	if rad > 0 {
		p.QuadTo(x0, y0, x0+rad, y0)
	}
	p.LineTo(x1-rad, y0)
	if rad > 0 {
		p.QuadTo(x1, y0, x1, y0+rad)
	}
	p.LineTo(x1, y1)
	p.Close()
	return p
}

func drawVerticalGradientBar(p *ui.Painter, r ui.Rect, radius float32, topCol, botCol ui.Color) {
	if r.W > 0 && r.H > 0 {
		p.FillPathGradient(topRoundedBarPath(r, radius), ui.LinearGradient{From: topCol, To: botCol, Angle: 180, Oklab: true})
	}
}

func drawHorizontalGradientBar(p *ui.Painter, r ui.Rect, radius float32, leftCol, rightCol ui.Color) {
	if r.W > 0 && r.H > 0 {
		p.FillGradient(r, ui.LinearGradient{From: leftCol, To: rightCol, Angle: 90, Oklab: true}, min(radius, r.H/2, r.W/2))
	}
}

func drawShareCardYAxis(p *ui.Painter, r ui.Rect, pal shareCardPalette, ticks []float64, maxVal float64, loc string, fontSize, minAxisW, maxAxisW, axisGap, topPad, botPad float32) (plotX, plotW, barAreaH, baseY float32) {
	axisW := minAxisW
	for _, tk := range ticks {
		lbl := ui.Span{Text: formatAxisTick(tk), Size: fontSize, Weight: 500, Color: pal.faint, Features: "tnum", Lang: loc}
		if lw, _ := p.MeasureText(0, lbl); lw > axisW {
			axisW = min(maxAxisW, lw)
		}
	}
	plotX, plotW, barAreaH = r.X+axisW+axisGap, r.W-axisW-axisGap, r.H-topPad-botPad
	baseY = r.Y + topPad + barAreaH
	for _, tk := range ticks {
		y := baseY - float32(max(0, min(1, tk/maxVal)))*barAreaH
		p.Line(plotX, y, plotX+plotW, y, 1, pal.grid)
		lbl := ui.Span{Text: formatAxisTick(tk), Size: fontSize, Weight: 500, Color: pal.faint, Features: "tnum", Lang: loc}
		lw, lh := p.MeasureText(0, lbl)
		p.RichText(r.X+axisW-lw, y-lh/2, 0, lbl)
	}
	return plotX, plotW, barAreaH, baseY
}

func qwenBarGradientForSlot(pal shareCardPalette, idx int, twoUp bool) (ui.Color, ui.Color) {
	slot := pick(twoUp, pick(idx == 0, 0, 3), min(idx, len(pal.bars)-1))
	return pal.bars[slot][0], pal.bars[slot][1]
}

func fitCanvasBarValue(p *ui.Painter, span ui.Span, rawVal float64, allowCompact bool, maxW float32) (ui.Span, float32, float32) {
	w, h := p.MeasureText(0, span)
	if maxW <= 0 || w <= maxW {
		return span, w, h
	}
	origSize := span.Size
	scaled := span
	scaled.Size = max(origSize*0.85, origSize*(maxW/w))
	sw, sh := p.MeasureText(0, scaled)
	if sw <= maxW {
		return scaled, sw, sh
	}
	if allowCompact && math.Abs(rawVal) >= 1000 {
		compact := span
		compact.Text = design.CompactNumber(rawVal)
		cw, ch := p.MeasureText(0, compact)
		if cw <= maxW {
			return compact, cw, ch
		}
		compact.Size = max(origSize*0.85, origSize*(maxW/cw))
		cw, ch = p.MeasureText(0, compact)
		if cw < sw {
			return compact, cw, ch
		}
	}
	return scaled, sw, sh
}

type qwenMetricDrawSpec struct {
	pal     shareCardPalette
	panel   qwenMetricPanel
	entries []shareCardEntry
	loc     string
	twoUp   bool
}

type qwenBarGeom struct {
	plotX, plotW, barAreaH, baseY float32
	startX, barW, gap, maxValW    float32
}

func drawQwenMetricPanel(c *ui.Context, pal shareCardPalette, panel qwenMetricPanel, entries []shareCardEntry, loc string, twoUp bool) {
	spec := qwenMetricDrawSpec{pal: pal, panel: panel, entries: entries, loc: loc, twoUp: twoUp}
	vStack(c, 4, func() {
		ui.Text(c, panel.Title).FontWeight(700).FontSize(13.5).TextColor(pal.ink).SingleLine().TruncateMiddle()
		ui.Text(c, panel.Subtitle).FontSize(11).TextColor(pal.muted).SingleLine().TruncateMiddle()
		ui.Box(c).FillWidth().Height(164).Draw(func(p *ui.Painter, r ui.Rect) {
			paintQwenMetricPanel(p, r, spec)
		})
	}).MinWidth(0)
}

func paintQwenMetricPanel(p *ui.Painter, r ui.Rect, spec qwenMetricDrawSpec) {
	if r.W <= 36 || r.H <= 40 || len(spec.entries) == 0 || spec.panel.Max <= 0 {
		return
	}
	plotX, plotW, barAreaH, baseY := drawShareCardYAxis(p, r, spec.pal, spec.panel.Ticks, spec.panel.Max, spec.loc, 10.5, 30, 56, 8, 24, 2)
	n, gap := len(spec.entries), pick(spec.twoUp, float32(18), float32(9))
	slotW := (plotW - gap*float32(max(0, n-1))) / float32(n)
	barW := pick(spec.twoUp, min(float32(62), max(float32(20), slotW)), min(float32(52), max(float32(16), slotW)))
	if barW > slotW && slotW > 4 {
		barW = slotW
	}
	geom := qwenBarGeom{
		plotX: plotX, plotW: plotW, barAreaH: barAreaH, baseY: baseY,
		startX:  plotX + max(float32(0), (plotW-(barW*float32(n)+gap*float32(max(0, n-1))))/2),
		barW:    barW,
		gap:     gap,
		maxValW: max(float32(16), barW+gap-3),
	}
	for i := range spec.entries {
		paintQwenMetricBar(p, geom, spec, i)
	}
}

func paintQwenMetricBar(p *ui.Painter, geom qwenBarGeom, spec qwenMetricDrawSpec, idx int) {
	entry, bx := spec.entries[idx], geom.startX+float32(idx)*(geom.barW+geom.gap)
	var valPtr *float64
	if idx < len(spec.panel.Values) {
		valPtr = spec.panel.Values[idx]
	}
	if valPtr == nil {
		dash := ui.Span{Text: "—", Size: 11.5, Weight: 500, Color: spec.pal.faint}
		dw, dh := p.MeasureText(0, dash)
		p.RichText(bx+(geom.barW-dw)/2, geom.baseY-dh-4, 0, dash)
		return
	}
	val := *valPtr
	valSpan := ui.Span{
		Text: spec.panel.Format(val), Size: pick(entry.Hero, float32(12), float32(11.5)),
		Weight: pick(entry.Hero, 750, 550), Color: pick(entry.Hero, spec.pal.ink, spec.pal.muted), Features: "tnum",
	}
	valSpan, vw, vh := fitCanvasBarValue(p, valSpan, val, true, geom.maxValW)
	vx := max(geom.plotX, min(geom.plotX+geom.plotW-vw, bx+(geom.barW-vw)/2))
	if val <= 0 {
		p.Line(bx, geom.baseY, bx+geom.barW, geom.baseY, 2, spec.pal.rule)
		p.RichText(vx, geom.baseY-vh-4, 0, valSpan)
		return
	}
	hPx := max(float32(24), float32(math.Round(max(0, min(1, val/spec.panel.Max))*float64(geom.barAreaH))))
	barRect := ui.Rect{X: bx, Y: geom.baseY - hPx, W: geom.barW, H: hPx}
	topCol, botCol := qwenBarGradientForSlot(spec.pal, idx, spec.twoUp)
	drawVerticalGradientBar(p, barRect, 6, topCol, botCol)
	medSize, medTop := pick(hPx < 42, float32(18), float32(22)), float32(7)
	if medSize > geom.barW-4 {
		medSize = max(float32(10), geom.barW-4)
	}
	if hPx < 42 {
		medTop = max(float32(2), (hPx-medSize)/2)
	}
	medBox := ui.Rect{X: barRect.X + (barRect.W-medSize)/2, Y: barRect.Y + medTop, W: medSize, H: medSize}
	drawBrandMedallion(p, medBox, 5, entry.BrandHint, spec.pal)
	p.RichText(vx, barRect.Y-vh-4, 0, valSpan)
}

type leaderboardRowLayout struct {
	numColW, mainSize, subSize float32
	portrait                   bool
}

func renderShareCardLeaderboard(c *ui.Context, pal shareCardPalette, spec shareCardSpec, loc string, portrait bool) {
	if len(spec.Entries) == 0 {
		return
	}
	entries := slices.Clone(spec.Entries)
	speedMetric := shareCardBatchSpeedMetric(entries)
	useSpeed := speedMetric != ""
	valueOf := func(e shareCardEntry) *float64 { return pick(useSpeed, e.speedForMetric(speedMetric), e.ScorePct) }
	slices.SortStableFunc(entries, func(a, b shareCardEntry) int { return cmpDescFloatPtr(valueOf(a), valueOf(b)) })
	entries = entries[:min(8, len(entries))]

	maxVal := 0.0
	for _, e := range entries {
		if v := valueOf(e); v != nil {
			maxVal = max(maxVal, *v)
		}
	}
	if !useSpeed {
		maxVal = 100
	} else if maxVal <= 0 {
		maxVal = 1
	}

	rows, numColW, mainSize, subSize := prepareShareCardLeaderboardRows(c, pal, entries, useSpeed, valueOf, maxVal)
	lay := leaderboardRowLayout{numColW: numColW, mainSize: mainSize, subSize: subSize, portrait: portrait}
	vStack(c, 14, func() {
		for _, r := range rows {
			renderShareCardLeaderboardRow(c, pal, r, lay)
		}
	})
}

func renderShareCardLeaderboardRow(c *ui.Context, pal shareCardPalette, r shareCardLeaderboardRow, lay leaderboardRowLayout) {
	identity := func() { renderLeaderboardRowIdentity(c, pal, r) }
	barBox := func() {
		ui.Box(c).FillWidth().Height(26).Draw(func(p *ui.Painter, rect ui.Rect) {
			if r.ratio > 0 && rect.W > 0 {
				drawHorizontalGradientBar(p, ui.Rect{X: rect.X, Y: rect.Y, W: max(float32(10), rect.W*r.ratio), H: rect.H}, 6, r.leftCol, r.rightCol)
			}
		})
	}
	numCol := func() { renderLeaderboardRowNumbers(c, pal, r, lay) }
	if lay.portrait {
		vStack(c, 6, func() {
			ui.Row(c).FillWidth().AlignItems(ui.Center).Justify(ui.SpaceBetween).Gap(10).Children(func() {
				ui.Box(c).Grow(1).MinWidth(0).Children(identity)
				numCol()
			})
			barBox()
		})
		return
	}
	hCenter(c, 16, func() {
		ui.Box(c).Width(250).Shrink(0).MinWidth(0).Children(identity)
		ui.Box(c).Grow(1).MinWidth(0).Children(barBox)
		ui.Box(c).Width(lay.numColW).Shrink(0).AlignItems(ui.End).Children(numCol)
	}).FillWidth()
}

func renderLeaderboardRowIdentity(c *ui.Context, pal shareCardPalette, r shareCardLeaderboardRow) {
	hCenter(c, 10, func() {
		shareCardBrandBox(c, 28, 7, 5, r.entry.BrandHint, pal)
		ui.Column(c).MinWidth(0).Gap(1).Children(func() {
			ui.Text(c, r.entry.Name).FontWeight(pick(r.isLead, 750, 650)).FontSize(13.5).TextColor(pal.ink).SingleLine().TruncateMiddle()
			if r.entry.Subtitle != "" {
				ui.Text(c, r.entry.Subtitle).FontSize(11).FontFeatures("tnum").TextColor(pal.muted).SingleLine().TruncateMiddle()
			}
		})
	}).MinWidth(0)
}

func renderLeaderboardRowNumbers(c *ui.Context, pal shareCardPalette, r shareCardLeaderboardRow, lay leaderboardRowLayout) {
	ui.Column(c).AlignItems(ui.End).Gap(1).Shrink(0).Children(func() {
		ui.Row(c).AlignItems(ui.End).Gap(3).Children(func() {
			ui.Text(c, r.mainText).FontWeight(750).FontSize(lay.mainSize).FontFeatures("tnum").TextColor(pick(r.isLead, pal.accent, pal.ink)).SingleLine()
			if r.unitText != "" {
				ui.Text(c, r.unitText).FontWeight(550).FontSize(11.5).TextColor(pal.muted).Padding(0, 0, 1, 0).Shrink(0).SingleLine()
			}
		})
		if r.subText != "" {
			ui.Text(c, r.subText).FontSize(lay.subSize).FontFeatures("tnum").TextColor(pal.muted).SingleLine()
		}
	})
}
