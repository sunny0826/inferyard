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

func prepareShareCardLeaderboardRows(c *ui.Context, pal shareCardPalette, entries []shareCardEntry, useSpeed bool, valueOf func(shareCardEntry) *float64, maxVal float64) (rows []shareCardLeaderboardRow, numColW, mainSize, subSize float32) {
	rows = make([]shareCardLeaderboardRow, len(entries))
	mainSamples, subSamples := make([]string, 0, len(entries)), make([]string, 0, len(entries))
	var maxMainW, maxSubW, unitPad float32
	if useSpeed {
		uw, _ := c.MeasureText(0, ui.Span{Text: "tok/s", Size: 11.5, Weight: 550})
		unitPad = uw + 4
	}
	for i, entry := range entries {
		v := valueOf(entry)
		var ratio float32
		if v != nil && *v > 0 && maxVal > 0 {
			ratio = float32(max(0.06, min(1, *v/maxVal)))
		}
		isLead := i == 0 || entry.Hero
		slot := pick(isLead, 0, pick(i <= 2, 1, 3))
		mainText, unitText := "—", ""
		if v != nil {
			mainText, unitText = pick(useSpeed, fmt.Sprintf("%.1f", *v), fmt.Sprintf("%.1f%%", *v)), pick(useSpeed, "tok/s", "")
		}
		var subParts []string
		if useSpeed && entry.Passed != nil && entry.Total != nil && *entry.Total > 0 {
			subParts = append(subParts, fmt.Sprintf("%d/%d", *entry.Passed, *entry.Total))
		} else if useSpeed && entry.ScorePct != nil {
			subParts = append(subParts, fmt.Sprintf("%.1f%%", *entry.ScorePct))
		}
		if entry.PeakMemGiB != nil {
			subParts = append(subParts, fmt.Sprintf("%.1f GiB", *entry.PeakMemGiB))
		}
		subRight := strings.Join(subParts, " · ")
		mw, _ := c.MeasureText(0, ui.Span{Text: mainText, Size: 16, Weight: 750, Features: "tnum"})
		maxMainW = max(maxMainW, mw+pick(unitText != "", unitPad, 0))
		if subRight != "" {
			sw, _ := c.MeasureText(0, ui.Span{Text: subRight, Size: 11, Features: "tnum"})
			maxSubW, subSamples = max(maxSubW, sw), append(subSamples, subRight)
		}
		mainSamples = append(mainSamples, mainText)
		rows[i] = shareCardLeaderboardRow{entry: entry, ratio: ratio, isLead: isLead, rightCol: pal.bars[slot][0], leftCol: pal.bars[slot][1], mainText: mainText, unitText: unitText, subText: subRight}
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
			barW := pick(twoUp, min(float32(62), max(float32(20), slotW)), min(float32(52), max(float32(16), slotW)))
			if barW > slotW && slotW > 4 {
				barW = slotW
			}
			startX := plotX + max(float32(0), (plotW-(barW*float32(n)+gap*float32(max(0, n-1))))/2)
			maxValW := max(float32(16), barW+gap-3)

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
				valSpan, vw, vh := fitCanvasBarValue(p, valSpan, val, true, maxValW)
				vx := max(plotX, min(plotX+plotW-vw, bx+(barW-vw)/2))
				if val <= 0 {
					p.Line(bx, baseY, bx+barW, baseY, 2, pal.rule)
					p.RichText(vx, baseY-vh-4, 0, valSpan)
					continue
				}
				hPx := max(float32(24), float32(math.Round(max(0, min(1, val/panel.Max))*float64(barAreaH))))
				barRect := ui.Rect{X: bx, Y: baseY - hPx, W: barW, H: hPx}
				topCol, botCol := qwenBarGradientForSlot(pal, i, twoUp)
				drawVerticalGradientBar(p, barRect, 6, topCol, botCol)
				medSize, medTop := pick(hPx < 42, float32(18), float32(22)), float32(7)
				if medSize > barW-4 {
					medSize = max(float32(10), barW-4)
				}
				if hPx < 42 {
					medTop = max(float32(2), (hPx-medSize)/2)
				}
				drawBrandMedallion(p, barRect.X+barRect.W/2, barRect.Y+medTop+medSize/2, medSize, 5, entry.BrandHint, pal)
				p.RichText(vx, barRect.Y-vh-4, 0, valSpan)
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
		barW := min(float32(76), max(float32(6), slotW*0.68))
		if len(bars) <= 12 && slotW > 18 {
			barW = min(float32(76), max(float32(12), slotW*0.58))
		}
		if barW > slotW-2 {
			barW = max(float32(4), slotW-2)
		}
		minTickW := pick(portrait, float32(36), float32(44))
		labelStep := 1
		for len(bars) > 12 && float32(labelStep)*slotW < minTickW && labelStep < len(bars) {
			labelStep++
		}
		lastValRight := plotX - 100
		for i, item := range bars {
			cx := plotX + (float32(i)+0.5)*slotW
			showTick := labelStep == 1 || i%labelStep == 0 || (i == len(bars)-1 && (len(bars)-1)%labelStep >= max(1, labelStep/2))
			if showTick {
				lblSpan := ui.Span{Text: item.Label, Size: pick(portrait, float32(10.5), float32(11.5)), Weight: 600, Color: pal.muted, Lang: loc}
				if hasDigit(item.Label) {
					lblSpan.Features = "tnum"
				}
				fitSpan, lw := fitCanvasMiddleLine(p, lblSpan, max(16, slotW*float32(labelStep)-4))
				lx := max(plotX, min(plotX+plotW-lw, cx-lw/2))
				p.RichText(lx, baseY+9, 0, fitSpan)
			}
			if !item.HasValue {
				if labelStep == 1 || i%labelStep == 0 {
					dash := ui.Span{Text: "—", Size: 12, Weight: 500, Color: pal.faint}
					dw, dh := p.MeasureText(0, dash)
					p.RichText(cx-dw/2, baseY-dh-6, 0, dash)
				}
				continue
			}
			valText := item.DisplayVal
			allowCompact := valText == ""
			if valText == "" && formatVal != nil {
				valText = formatVal(item.Value)
			}
			valSpan := ui.Span{Text: valText, Size: pick(portrait, float32(11.5), float32(13)), Weight: 750, Color: pal.ink, Features: "tnum"}
			valSpan, vw, vh := fitCanvasBarValue(p, valSpan, item.Value, allowCompact, max(14, slotW-2))
			vx := max(plotX, min(plotX+plotW-vw, cx-vw/2))
			if item.Value <= 0 {
				if vx >= lastValRight+3 {
					p.RichText(vx, baseY-vh-6, 0, valSpan)
					lastValRight = vx + vw
				}
				continue
			}
			hPx := max(float32(10), float32(math.Round(max(0, min(1, item.Value/maxVal))*float64(barAreaH))))
			barRect := ui.Rect{X: cx - barW/2, Y: baseY - hPx, W: barW, H: hPx}
			grad := pick(item.Secondary, pal.bars[1], pal.singleGrad)
			drawVerticalGradientBar(p, barRect, min(float32(8), barW/2), grad[0], grad[1])
			if vx >= lastValRight+3 {
				p.RichText(vx, barRect.Y-vh-6, 0, valSpan)
				lastValRight = vx + vw
			}
		}
	})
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

	vStack(c, 14, func() {
		for _, r := range rows {
			entry, ratio, isLead, leftCol, rightCol := r.entry, r.ratio, r.isLead, r.leftCol, r.rightCol
			identity := func() {
				hCenter(c, 10, func() {
					shareCardBrandBox(c, 28, 7, 5, entry.BrandHint, pal)
					ui.Column(c).MinWidth(0).Gap(1).Children(func() {
						ui.Text(c, entry.Name).FontWeight(pick(isLead, 750, 650)).FontSize(13.5).TextColor(pal.ink).SingleLine().TruncateMiddle()
						if entry.Subtitle != "" {
							ui.Text(c, entry.Subtitle).FontSize(11).FontFeatures("tnum").TextColor(pal.muted).SingleLine().TruncateMiddle()
						}
					})
				}).MinWidth(0)
			}
			barBox := func() {
				ui.Box(c).FillWidth().Height(26).Draw(func(p *ui.Painter, rect ui.Rect) {
					if ratio > 0 && rect.W > 0 {
						drawHorizontalGradientBar(p, ui.Rect{X: rect.X, Y: rect.Y, W: max(float32(10), rect.W*ratio), H: rect.H}, 6, leftCol, rightCol)
					}
				})
			}
			numCol := func() {
				ui.Column(c).AlignItems(ui.End).Gap(1).Shrink(0).Children(func() {
					ui.Row(c).AlignItems(ui.End).Gap(3).Children(func() {
						ui.Text(c, r.mainText).FontWeight(750).FontSize(mainSize).FontFeatures("tnum").TextColor(pick(isLead, pal.accent, pal.ink)).SingleLine()
						if r.unitText != "" {
							ui.Text(c, r.unitText).FontWeight(550).FontSize(11.5).TextColor(pal.muted).Padding(0, 0, 1, 0).Shrink(0).SingleLine()
						}
					})
					if r.subText != "" {
						ui.Text(c, r.subText).FontSize(subSize).FontFeatures("tnum").TextColor(pal.muted).SingleLine()
					}
				})
			}
			if portrait {
				vStack(c, 6, func() {
					ui.Row(c).FillWidth().AlignItems(ui.Center).Justify(ui.SpaceBetween).Gap(10).Children(func() {
						ui.Box(c).Grow(1).MinWidth(0).Children(identity)
						numCol()
					})
					barBox()
				})
			} else {
				hCenter(c, 16, func() {
					ui.Box(c).Width(250).Shrink(0).MinWidth(0).Children(identity)
					ui.Box(c).Grow(1).MinWidth(0).Children(barBox)
					ui.Box(c).Width(numColW).Shrink(0).AlignItems(ui.End).Children(numCol)
				}).FillWidth()
			}
		}
	})
}
