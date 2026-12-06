package pages

import (
	"fmt"
	"math"

	"github.com/egoist/mygo/ui"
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

func drawShareCardBrandIcon(p *ui.Painter, iconRect ui.Rect, brandHint string, monoColor ui.Color) {
	svg, mono := resolveBrandModelIcon(brandHint)
	if svg == nil {
		return
	}
	if mono {
		p.Icon(svg, iconRect, monoColor)
		return
	}
	p.Image(svg, iconRect, ui.Contain)
}

func shareCardBrandBox(c *ui.Context, size, radius, pad float32, brandHint string, pal shareCardPalette) {
	ui.Box(c).Size(size, size).Radius(radius).Background(pal.soft).Shrink(0).
		AlignItems(ui.Center).Justify(ui.Center).Draw(func(p *ui.Painter, r ui.Rect) {
		drawShareCardBrandIcon(p, ui.Rect{X: r.X + pad, Y: r.Y + pad, W: r.W - 2*pad, H: r.H - 2*pad}, brandHint, pal.ink)
	})
}

func drawBrandMedallion(p *ui.Painter, cx, cy, boxSize, radius float32, brandHint string, pal shareCardPalette) {
	box := ui.Rect{X: cx - boxSize/2, Y: cy - boxSize/2, W: boxSize, H: boxSize}
	p.Fill(box, pal.logoBg, radius)
	iconPad := max(float32(3), boxSize*0.18)
	drawShareCardBrandIcon(p, ui.Rect{X: box.X + iconPad, Y: box.Y + iconPad, W: box.W - 2*iconPad, H: box.H - 2*iconPad}, brandHint, ui.Hex("#18181b"))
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

func niceAxisScale(maxVal, minCeil float64) (float64, []float64) {
	if maxVal <= 0 {
		maxVal = minCeil
	}
	target := max(maxVal*1.12, minCeil)
	if target <= 20 && minCeil == 20 {
		return 20, []float64{20, 15, 10, 5}
	}
	if target <= 100 && minCeil == 100 {
		return 100, []float64{100, 75, 50, 25}
	}
	rawStep := target / 3.0
	exp := math.Pow(10, math.Floor(math.Log10(rawStep)))
	norm := rawStep / exp
	mult := 10.0
	for _, cand := range []float64{1.0, 1.5, 2.0, 2.5, 5.0} {
		if norm <= cand {
			mult = cand
			break
		}
	}
	step := mult * exp
	if step >= 1 {
		step = math.Ceil(step)
	}
	steps := max(3, int(math.Ceil(target/step)))
	if steps > 4 {
		step *= 2
		steps = max(3, int(math.Ceil(target/step)))
	}
	ticks := make([]float64, 0, steps)
	for i := steps; i >= 1; i-- {
		ticks = append(ticks, step*float64(i))
	}
	return step * float64(steps), ticks
}

func formatAxisTick(v float64) string {
	if math.Abs(v-math.Round(v)) < 0.05 {
		return fmt.Sprintf("%.0f", math.Round(v))
	}
	return fmt.Sprintf("%.1f", v)
}

func qwenBarGradientForSlot(pal shareCardPalette, idx int, twoUp bool) (ui.Color, ui.Color) {
	slot := pick(twoUp, pick(idx == 0, 0, 3), min(idx, len(pal.bars)-1))
	return pal.bars[slot][0], pal.bars[slot][1]
}

func drawQwenMetricPanel(c *ui.Context, pal shareCardPalette, panel qwenMetricPanel, entries []shareCardEntry, loc string, twoUp bool) {
	vStack(c, 4, func() {
		ui.Text(c, panel.Title).FontWeight(700).FontSize(13.5).TextColor(pal.ink).SingleLine().TruncateMiddle()
		ui.Text(c, panel.Subtitle).FontSize(11).TextColor(pal.muted).SingleLine().TruncateMiddle()
		ui.Box(c).FillWidth().Height(164).Draw(func(p *ui.Painter, r ui.Rect) {
			if r.W <= 36 || r.H <= 40 || len(entries) == 0 || panel.Max <= 0 {
				return
			}
			plotX, plotW, barAreaH, baseY := drawShareCardYAxis(p, r, pal, panel.Ticks, panel.Max, loc, 10.5, 30, 56, 8, 24, 2)
			n, gap := len(entries), pick(twoUp, float32(18), float32(9))
			slotW := (plotW - gap*float32(max(0, n-1))) / float32(n)
			barW := pick(twoUp, min(float32(62), max(float32(30), slotW)), min(float32(52), max(float32(22), slotW)))
			startX := plotX + max(float32(0), (plotW-(barW*float32(n)+gap*float32(max(0, n-1))))/2)

			for i, entry := range entries {
				bx := startX + float32(i)*(barW+gap)
				var valPtr *float64
				if i < len(panel.Values) {
					valPtr = panel.Values[i]
				}
				if valPtr == nil {
					dash := ui.Span{Text: "—", Size: 11.5, Weight: 500, Color: pal.faint}
					dw, dh := p.MeasureText(0, dash)
					p.RichText(bx+(barW-dw)/2, baseY-dh-4, 0, dash)
					continue
				}
				val := *valPtr
				valSpan := ui.Span{
					Text: panel.Format(val), Size: pick(entry.Hero, float32(12), float32(11.5)),
					Weight: pick(entry.Hero, 750, 550), Color: pick(entry.Hero, pal.ink, pal.muted), Features: "tnum",
				}
				vw, vh := p.MeasureText(0, valSpan)
				if val <= 0 {
					p.Line(bx, baseY, bx+barW, baseY, 2, pal.rule)
					p.RichText(bx+(barW-vw)/2, baseY-vh-4, 0, valSpan)
					continue
				}
				hPx := max(float32(24), float32(math.Round(max(0, min(1, val/panel.Max))*float64(barAreaH))))
				barRect := ui.Rect{X: bx, Y: baseY - hPx, W: barW, H: hPx}
				topCol, botCol := qwenBarGradientForSlot(pal, i, twoUp)
				drawVerticalGradientBar(p, barRect, 6, topCol, botCol)
				medSize, medTop := pick(hPx < 42, float32(18), float32(22)), float32(7)
				if hPx < 42 {
					medTop = max(float32(2), (hPx-medSize)/2)
				}
				drawBrandMedallion(p, barRect.X+barRect.W/2, barRect.Y+medTop+medSize/2, medSize, 5, entry.BrandHint, pal)
				p.RichText(barRect.X+(barRect.W-vw)/2, barRect.Y-vh-4, 0, valSpan)
			}
		})
	}).MinWidth(0)
}

func drawSingleVerticalBars(c *ui.Context, pal shareCardPalette, bars []singleBarItem, maxVal float64, ticks []float64, formatVal func(float64) string, loc string, portrait bool) {
	if len(bars) == 0 || maxVal <= 0 {
		return
	}
	ui.Box(c).FillWidth().Height(pick(portrait, float32(204), float32(246)) + 28).Draw(func(p *ui.Painter, r ui.Rect) {
		if r.W <= 84 || r.H <= 94 {
			return
		}
		plotX, plotW, barAreaH, baseY := drawShareCardYAxis(p, r, pal, ticks, maxVal, loc, 11, 34, 60, 10, 28, 26)
		if plotW <= 40 || barAreaH <= 40 {
			return
		}
		p.Line(plotX, baseY, plotX+plotW, baseY, 1, pal.rule)
		slotW := plotW / float32(len(bars))
		barW := min(float32(76), max(float32(24), slotW*0.58))
		for i, item := range bars {
			cx := plotX + (float32(i)+0.5)*slotW
			lblSpan := ui.Span{Text: item.Label, Size: pick(portrait, float32(10.5), float32(11.5)), Weight: 600, Color: pal.muted, Lang: loc}
			if hasDigit(item.Label) {
				lblSpan.Features = "tnum"
			}
			fitSpan, lw := fitCanvasSingleLine(p, lblSpan, max(16, slotW-4))
			p.RichText(cx-lw/2, baseY+9, 0, fitSpan)
			if !item.HasValue {
				dash := ui.Span{Text: "—", Size: 12, Weight: 500, Color: pal.faint}
				dw, dh := p.MeasureText(0, dash)
				p.RichText(cx-dw/2, baseY-dh-6, 0, dash)
				continue
			}
			valText := item.DisplayVal
			if valText == "" && formatVal != nil {
				valText = formatVal(item.Value)
			}
			valSpan := ui.Span{Text: valText, Size: pick(portrait, float32(11.5), float32(13)), Weight: 750, Color: pal.ink, Features: "tnum"}
			vw, vh := p.MeasureText(0, valSpan)
			if item.Value <= 0 {
				p.RichText(cx-vw/2, baseY-vh-6, 0, valSpan)
				continue
			}
			hPx := max(float32(10), float32(math.Round(max(0, min(1, item.Value/maxVal))*float64(barAreaH))))
			barRect := ui.Rect{X: cx - barW/2, Y: baseY - hPx, W: barW, H: hPx}
			grad := pick(item.Secondary, pal.bars[1], pal.singleGrad)
			drawVerticalGradientBar(p, barRect, 8, grad[0], grad[1])
			p.RichText(cx-vw/2, barRect.Y-vh-6, 0, valSpan)
		}
	})
}
