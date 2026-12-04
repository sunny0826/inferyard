package pages

import (
	"cmp"
	"fmt"
	"math"
	"slices"

	"github.com/egoist/mygo/ui"
	"inferyard/studio/internal/l10n"
)

type paretoPoint struct {
	entry  shareCardEntry
	speed  float64
	score  float64
	pareto bool
}

func computeParetoPoints(entries []shareCardEntry) []paretoPoint {
	metric := shareCardBatchSpeedMetric(entries)
	if metric == "" {
		return nil
	}
	pts := make([]paretoPoint, 0, len(entries))
	for _, e := range entries {
		sp := e.speedForMetric(metric)
		if e.ScorePct == nil || sp == nil || *sp <= 0 {
			continue
		}
		pts = append(pts, paretoPoint{entry: e, speed: *sp, score: *e.ScorePct})
	}
	// Mark upper-right Pareto frontier: no other point is strictly better in both or equal-and-better.
	for i := range pts {
		dominated := false
		for j := range pts {
			if i == j {
				continue
			}
			if pts[j].speed >= pts[i].speed && pts[j].score >= pts[i].score &&
				(pts[j].speed > pts[i].speed || pts[j].score > pts[i].score) {
				dominated = true
				break
			}
		}
		pts[i].pareto = !dominated
	}
	return pts
}

func drawParetoScatterChart(c *ui.Context, pal shareCardPalette, entries []shareCardEntry, loc string, portrait bool) {
	pts := computeParetoPoints(entries)
	if len(pts) < 2 {
		return
	}
	minScore, maxScore := pts[0].score, pts[0].score
	maxSpeed := pts[0].speed
	for _, pt := range pts[1:] {
		minScore = min(minScore, pt.score)
		maxScore = max(maxScore, pt.score)
		maxSpeed = max(maxSpeed, pt.speed)
	}
	yMin := math.Max(0, math.Floor((minScore-3)/2)*2)
	yMax := math.Min(100, math.Ceil((maxScore+3)/2)*2)
	if yMax-yMin < 10 {
		yMin = math.Max(0, yMax-10)
	}
	xMax, _ := niceAxisScale(maxSpeed, 10)

	chartH := float32(430)
	if portrait {
		chartH = 380
	}
	ui.Box(c).FillWidth().Height(chartH).Draw(func(p *ui.Painter, r ui.Rect) {
		const (
			padL float32 = 52
			padR float32 = 34
			padT float32 = 30
			padB float32 = 46
		)
		plotW := r.W - padL - padR
		plotH := r.H - padT - padB
		if plotW <= 80 || plotH <= 80 {
			return
		}
		sx := func(v float64) float32 {
			return r.X + padL + float32(max(0, min(1, v/xMax)))*plotW
		}
		sy := func(v float64) float32 {
			return r.Y + padT + float32(max(0, min(1, (yMax-v)/(yMax-yMin))))*plotH
		}

		// Horizontal & vertical reference lines.
		const ySteps = 5
		for i := 0; i <= ySteps; i++ {
			v := yMin + (yMax-yMin)*float64(i)/float64(ySteps)
			y := sy(v)
			p.Line(r.X+padL, y, r.X+padL+plotW, y, 1, pal.grid)
			lbl := ui.Span{Text: fmt.Sprintf("%.0f%%", v), Size: 11, Weight: 500, Color: pal.faint, Features: "tnum"}
			lw, lh := p.MeasureText(0, lbl)
			p.RichText(r.X+padL-lw-10, y-lh/2, 0, lbl)
		}
		const xSteps = 5
		for i := 0; i <= xSteps; i++ {
			v := xMax * float64(i) / float64(xSteps)
			x := sx(v)
			dashLine := (&ui.Path{}).MoveTo(x, r.Y+padT).LineTo(x, r.Y+padT+plotH).Dash(0, 3, 4)
			p.StrokePath(dashLine, 1, pal.grid)
			lbl := ui.Span{Text: formatAxisTick(v), Size: 11, Weight: 500, Color: pal.faint, Features: "tnum"}
			lw, _ := p.MeasureText(0, lbl)
			p.RichText(x-lw/2, r.Y+padT+plotH+10, 0, lbl)
		}

		// Axis titles.
		yAxisCap := ui.Span{Text: l10n.T(loc, "share_card.axis.score"), Size: 11.5, Weight: 600, Color: pal.muted}
		p.RichText(r.X+padL+4, r.Y+4, 0, yAxisCap)
		xAxisCap := ui.Span{Text: l10n.T(loc, "share_card.axis.speed"), Size: 11.5, Weight: 600, Color: pal.muted}
		xw, _ := p.MeasureText(0, xAxisCap)
		p.RichText(r.X+padL+(plotW-xw)/2, r.Y+r.H-16, 0, xAxisCap)

		// Pareto frontier line + subtle vertical gradient fill under it.
		var frontier []paretoPoint
		for _, pt := range pts {
			if pt.pareto {
				frontier = append(frontier, pt)
			}
		}
		slices.SortFunc(frontier, func(a, b paretoPoint) int { return cmp.Compare(a.speed, b.speed) })
		if len(frontier) >= 2 {
			linePath := &ui.Path{}
			areaPath := &ui.Path{}
			for i, pt := range frontier {
				x, y := sx(pt.speed), sy(pt.score)
				if i == 0 {
					linePath.MoveTo(x, y)
					areaPath.MoveTo(x, y)
				} else {
					linePath.LineTo(x, y)
					areaPath.LineTo(x, y)
				}
			}
			areaPath.LineTo(sx(frontier[len(frontier)-1].speed), sy(yMin))
			areaPath.LineTo(sx(frontier[0].speed), sy(yMin))
			areaPath.Close()
			p.FillPathGradient(areaPath, ui.LinearGradient{
				From:  pal.accent.Alpha(0.14),
				To:    pal.accent.Alpha(0),
				Angle: 180,
			})
			p.StrokePath(linePath.Dash(0, 6, 5), 2, pal.accent.Alpha(0.85))
			midA, midB := frontier[len(frontier)/2-1], frontier[len(frontier)/2]
			fx := (sx(midA.speed) + sx(midB.speed)) / 2
			fy := min(sy(midA.score), sy(midB.score)) - 22
			tag := ui.Span{Text: l10n.T(loc, "share_card.pareto.frontier"), Size: 11, Weight: 700, Color: pal.accent}
			tw, _ := p.MeasureText(0, tag)
			p.RichText(fx-tw/2, max(r.Y+padT+4, fy), 0, tag)
		}

		// Draw nodes and greedy non-overlapping labels.
		var placed []ui.Rect
		overlaps := func(cand ui.Rect) bool {
			for _, other := range placed {
				if cand.X < other.X+other.W && cand.X+cand.W > other.X &&
					cand.Y < other.Y+other.H && cand.Y+cand.H > other.Y {
					return true
				}
			}
			return false
		}
		for _, pt := range pts {
			cx, cy := sx(pt.speed), sy(pt.score)
			rad := float32(14)
			ringCol, ringW := pal.faint, float32(1.3)
			if pt.entry.Hero {
				rad, ringCol, ringW = 17, pal.accent, 2.5
			} else if pt.pareto {
				rad, ringCol, ringW = 15.5, pal.accent, 1.8
			}
			circle := ui.Rect{X: cx - rad, Y: cy - rad, W: rad * 2, H: rad * 2}
			p.Fill(circle, pal.logoBg, rad)
			p.Stroke(circle, ringCol, rad, ringW)
			iconSz := rad * 1.1
			iconRect := ui.Rect{X: cx - iconSz/2, Y: cy - iconSz/2, W: iconSz, H: iconSz}
			if svg, mono := resolveBrandModelIcon(pt.entry.BrandHint); svg != nil {
				if mono {
					p.Icon(svg, iconRect, ui.Hex("#18181b"))
				} else {
					p.Image(svg, iconRect, ui.Contain)
				}
			}
			placed = append(placed, ui.Rect{X: cx - rad - 3, Y: cy - rad - 3, W: rad*2 + 6, H: rad*2 + 6})
		}

		// Draw labels after nodes so text always sits cleanly above dots.
		for _, pt := range pts {
			cx, cy := sx(pt.speed), sy(pt.score)
			rad := float32(15)
			if pt.entry.Hero {
				rad = 18
			}
			nameW := 550
			nameCol := pal.muted
			if pt.entry.Hero {
				nameW, nameCol = 750, pal.ink
			} else if pt.pareto {
				nameW, nameCol = 700, pal.ink
			}
			subText := fmt.Sprintf("%.1f%% · %.1f tok/s", pt.score, pt.speed)
			if pt.entry.PeakMemGiB != nil {
				subText += fmt.Sprintf(" · %.1f GiB", *pt.entry.PeakMemGiB)
			}
			nameSpan := ui.Span{Text: pt.entry.Name, Size: 11.5, Weight: nameW, Color: nameCol}
			subSpan := ui.Span{Text: subText, Size: 10, Weight: 500, Color: pal.faint, Features: "tnum"}
			nw, nh := p.MeasureText(180, nameSpan)
			sw, sh := p.MeasureText(180, subSpan)
			lw := max(nw, sw)
			lh := nh + sh + 2

			offsets := [][2]float32{
				{rad + 8, -lh / 2},
				{-rad - 8 - lw, -lh / 2},
				{-lw / 2, -rad - lh - 6},
				{-lw / 2, rad + 6},
				{rad + 8, -rad - lh},
				{-rad - 8 - lw, rad + 4},
			}
			chosen := ui.Rect{X: cx + offsets[0][0], Y: cy + offsets[0][1], W: lw, H: lh}
			for _, off := range offsets {
				cand := ui.Rect{X: cx + off[0], Y: cy + off[1], W: lw, H: lh}
				if cand.X < r.X+padL+2 || cand.X+cand.W > r.X+r.W-4 || cand.Y < r.Y+padT || cand.Y+cand.H > r.Y+padT+plotH {
					continue
				}
				if !overlaps(cand) {
					chosen = cand
					break
				}
			}
			chosen.X = max(r.X+padL+2, min(r.X+r.W-chosen.W-4, chosen.X))
			chosen.Y = max(r.Y+padT, min(r.Y+padT+plotH-chosen.H, chosen.Y))
			placed = append(placed, ui.Rect{X: chosen.X - 3, Y: chosen.Y - 2, W: chosen.W + 6, H: chosen.H + 4})

			// Clean subtle canvas halo behind label so dashed lines never obscure letters.
			p.Fill(ui.Rect{X: chosen.X - 3, Y: chosen.Y - 2, W: chosen.W + 6, H: chosen.H + 4}, pal.bg.Alpha(0.86), 4)
			p.RichText(chosen.X, chosen.Y, 180, nameSpan)
			p.RichText(chosen.X, chosen.Y+nh+1, 180, subSpan)
		}
	})
}
