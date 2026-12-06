package pages

import (
	"fmt"
	"math"

	"github.com/egoist/mygo/ui"
)

type qwenMetricPanel struct {
	Title    string
	Subtitle string
	Max      float64
	Ticks    []float64
	Values   []*float64
	Format   func(float64) string
}

type singleBarItem struct {
	Label      string
	DisplayVal string
	Value      float64
	HasValue   bool
	Secondary  bool
}

func topRoundedBarPath(r ui.Rect, radius float32) *ui.Path {
	rad := min(radius, r.W/2, r.H)
	if rad < 0 {
		rad = 0
	}
	x0, y0 := r.X, r.Y
	x1, y1 := r.X+r.W, r.Y+r.H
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
	if r.W <= 0 || r.H <= 0 {
		return
	}
	path := topRoundedBarPath(r, radius)
	p.FillPathGradient(path, ui.LinearGradient{
		From:  topCol,
		To:    botCol,
		Angle: 180,
		Oklab: true,
	})
}

func drawHorizontalGradientBar(p *ui.Painter, r ui.Rect, radius float32, leftCol, rightCol ui.Color) {
	if r.W <= 0 || r.H <= 0 {
		return
	}
	rad := min(radius, r.H/2, r.W/2)
	p.FillGradient(r, ui.LinearGradient{
		From:  leftCol,
		To:    rightCol,
		Angle: 90,
		Oklab: true,
	}, rad)
}

func drawBrandMedallion(p *ui.Painter, cx, cy, boxSize, radius float32, brandHint string, pal shareCardPalette) {
	box := ui.Rect{X: cx - boxSize/2, Y: cy - boxSize/2, W: boxSize, H: boxSize}
	p.Fill(box, pal.logoBg, radius)
	iconPad := max(float32(3), boxSize*0.18)
	iconRect := ui.Rect{
		X: box.X + iconPad,
		Y: box.Y + iconPad,
		W: box.W - 2*iconPad,
		H: box.H - 2*iconPad,
	}
	svg, mono := resolveBrandModelIcon(brandHint)
	if svg == nil {
		return
	}
	if mono {
		p.Icon(svg, iconRect, ui.Hex("#18181b"))
		return
	}
	p.Image(svg, iconRect, ui.Contain)
}

func niceAxisScale(maxVal float64, minCeil float64) (float64, []float64) {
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
	var step float64
	switch {
	case norm <= 1.0:
		step = 1 * exp
	case norm <= 1.5:
		step = 1.5 * exp
	case norm <= 2.0:
		step = 2 * exp
	case norm <= 2.5:
		step = 2.5 * exp
	case norm <= 5.0:
		step = 5 * exp
	default:
		step = 10 * exp
	}
	if step >= 1 {
		step = math.Ceil(step)
	}
	steps := int(math.Ceil(target / step))
	if steps < 3 {
		steps = 3
	}
	if steps > 4 {
		step *= 2
		steps = max(3, int(math.Ceil(target/step)))
	}
	ceil := step * float64(steps)
	ticks := make([]float64, 0, steps)
	for i := steps; i >= 1; i-- {
		ticks = append(ticks, step*float64(i))
	}
	return ceil, ticks
}

func formatAxisTick(v float64) string {
	if math.Abs(v-math.Round(v)) < 0.05 {
		return fmt.Sprintf("%.0f", math.Round(v))
	}
	return fmt.Sprintf("%.1f", v)
}

func qwenBarGradientForSlot(pal shareCardPalette, idx int, twoUp bool) (ui.Color, ui.Color) {
	if twoUp {
		if idx == 0 {
			return pal.bars[0][0], pal.bars[0][1]
		}
		return pal.bars[3][0], pal.bars[3][1]
	}
	slot := min(idx, len(pal.bars)-1)
	return pal.bars[slot][0], pal.bars[slot][1]
}

func drawQwenMetricPanel(c *ui.Context, pal shareCardPalette, panel qwenMetricPanel, entries []shareCardEntry, loc string, twoUp bool) {
	ui.Column(c).FillWidth().MinWidth(0).Gap(4).Children(func() {
		ui.Text(c, panel.Title).FontWeight(700).FontSize(13.5).TextColor(pal.ink).SingleLine().TruncateMiddle()
		ui.Text(c, panel.Subtitle).FontSize(11).TextColor(pal.muted).SingleLine().TruncateMiddle()
		ui.Box(c).FillWidth().Height(164).Draw(func(p *ui.Painter, r ui.Rect) {
			if r.W <= 36 || r.H <= 40 || len(entries) == 0 || panel.Max <= 0 {
				return
			}
			const (
				axisGap float32 = 8
				topPad  float32 = 24
				botPad  float32 = 2
			)
			axisW := float32(30)
			for _, tk := range panel.Ticks {
				lbl := ui.Span{Text: formatAxisTick(tk), Size: 10.5, Weight: 500, Color: pal.faint, Features: "tnum", Lang: loc}
				if lw, _ := p.MeasureText(0, lbl); lw > axisW {
					axisW = min(56, lw)
				}
			}
			plotX := r.X + axisW + axisGap
			plotW := r.W - axisW - axisGap
			barAreaH := r.H - topPad - botPad
			baseY := r.Y + topPad + barAreaH

			yFor := func(v float64) float32 {
				ratio := max(0, min(1, v/panel.Max))
				return baseY - float32(ratio)*barAreaH
			}

			for _, tk := range panel.Ticks {
				y := yFor(tk)
				p.Line(plotX, y, plotX+plotW, y, 1, pal.grid)
				lbl := ui.Span{Text: formatAxisTick(tk), Size: 10.5, Weight: 500, Color: pal.faint, Features: "tnum", Lang: loc}
				lw, lh := p.MeasureText(0, lbl)
				p.RichText(r.X+axisW-lw, y-lh/2, 0, lbl)
			}

			n := len(entries)
			gap := float32(9)
			if twoUp {
				gap = 18
			}
			slotW := (plotW - gap*float32(max(0, n-1))) / float32(n)
			barW := min(float32(52), max(float32(22), slotW))
			if twoUp {
				barW = min(float32(62), max(float32(30), slotW))
			}
			totalBarsW := barW*float32(n) + gap*float32(max(0, n-1))
			startX := plotX + max(float32(0), (plotW-totalBarsW)/2)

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
				weight := 550
				txtCol := pal.muted
				txtSize := float32(11.5)
				if entry.Hero {
					weight = 750
					txtCol = pal.ink
					txtSize = 12
				}
				valSpan := ui.Span{Text: panel.Format(val), Size: txtSize, Weight: weight, Color: txtCol, Features: "tnum"}
				vw, vh := p.MeasureText(0, valSpan)
				if val <= 0 {
					p.Line(bx, baseY, bx+barW, baseY, 2, pal.rule)
					p.RichText(bx+(barW-vw)/2, baseY-vh-4, 0, valSpan)
					continue
				}
				hPx := float32(math.Round(max(0, min(1, val/panel.Max)) * float64(barAreaH)))
				if hPx < 24 {
					hPx = 24
				}
				barRect := ui.Rect{X: bx, Y: baseY - hPx, W: barW, H: hPx}
				topCol, botCol := qwenBarGradientForSlot(pal, i, twoUp)
				drawVerticalGradientBar(p, barRect, 6, topCol, botCol)

				medSize := float32(22)
				medTop := float32(7)
				if hPx < 42 {
					medSize = 18
					medTop = max(float32(2), (hPx-medSize)/2)
				}
				drawBrandMedallion(p, barRect.X+barRect.W/2, barRect.Y+medTop+medSize/2, medSize, 5, entry.BrandHint, pal)
				p.RichText(barRect.X+(barRect.W-vw)/2, barRect.Y-vh-4, 0, valSpan)
			}
		})
	})
}

func drawSingleVerticalBars(
	c *ui.Context,
	pal shareCardPalette,
	bars []singleBarItem,
	maxVal float64,
	ticks []float64,
	formatVal func(float64) string,
	loc string,
	portrait bool,
) {
	if len(bars) == 0 || maxVal <= 0 {
		return
	}
	chartH := float32(246)
	if portrait {
		chartH = 204
	}
	ui.Box(c).FillWidth().Height(chartH + 28).Draw(func(p *ui.Painter, r ui.Rect) {
		const (
			axisGap float32 = 10
			topPad  float32 = 28
			labelH  float32 = 26
		)
		axisW := float32(34)
		for _, tk := range ticks {
			lbl := ui.Span{Text: formatAxisTick(tk), Size: 11, Weight: 500, Color: pal.faint, Features: "tnum", Lang: loc}
			if lw, _ := p.MeasureText(0, lbl); lw > axisW {
				axisW = min(60, lw)
			}
		}
		plotX := r.X + axisW + axisGap
		plotW := r.W - axisW - axisGap
		barAreaH := r.H - topPad - labelH
		baseY := r.Y + topPad + barAreaH
		if plotW <= 40 || barAreaH <= 40 {
			return
		}
		yFor := func(v float64) float32 {
			return baseY - float32(max(0, min(1, v/maxVal)))*barAreaH
		}
		for _, tk := range ticks {
			y := yFor(tk)
			p.Line(plotX, y, plotX+plotW, y, 1, pal.grid)
			lbl := ui.Span{Text: formatAxisTick(tk), Size: 11, Weight: 500, Color: pal.faint, Features: "tnum", Lang: loc}
			lw, lh := p.MeasureText(0, lbl)
			p.RichText(r.X+axisW-lw, y-lh/2, 0, lbl)
		}
		p.Line(plotX, baseY, plotX+plotW, baseY, 1, pal.rule)

		n := len(bars)
		slotW := plotW / float32(n)
		barW := min(float32(76), max(float32(24), slotW*0.58))
		for i, item := range bars {
			cx := plotX + (float32(i)+0.5)*slotW
			lblSpan := ui.Span{Text: item.Label, Size: 11.5, Weight: 600, Color: pal.muted, Lang: loc}
			if hasDigit(item.Label) {
				lblSpan.Features = "tnum"
			}
			if portrait {
				lblSpan.Size = 10.5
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
			valSpan := ui.Span{Text: valText, Size: 13, Weight: 750, Color: pal.ink, Features: "tnum"}
			if portrait {
				valSpan.Size = 11.5
			}
			vw, vh := p.MeasureText(0, valSpan)
			if item.Value <= 0 {
				p.RichText(cx-vw/2, baseY-vh-6, 0, valSpan)
				continue
			}
			hPx := max(float32(10), float32(math.Round(max(0, min(1, item.Value/maxVal))*float64(barAreaH))))
			barRect := ui.Rect{X: cx - barW/2, Y: baseY - hPx, W: barW, H: hPx}
			topCol, botCol := pal.singleGrad[0], pal.singleGrad[1]
			if item.Secondary {
				topCol, botCol = pal.bars[1][0], pal.bars[1][1]
			}
			drawVerticalGradientBar(p, barRect, 8, topCol, botCol)
			p.RichText(cx-vw/2, barRect.Y-vh-6, 0, valSpan)
		}
	})
}
