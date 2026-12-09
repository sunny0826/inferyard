package pages

import (
	"bytes"
	"cmp"
	"errors"
	"fmt"
	"image"
	"image/png"
	"math"
	"slices"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/theme"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/l10n"
)

func shareCardThemeFor(accent string, dark bool) *ui.Theme {
	ensureGeistFont()
	t := theme.Palette(dark)
	t.Dark = dark
	applyPalette(t, paletteForAccent(core.NormalizeAccent(accent), dark))
	t.Radius, t.Spacing, t.Font, t.FontSize = 8, 4, geistFontFamily, 13
	return t
}

type shareCardPalette struct {
	dark                                            bool
	bg, ink, muted, faint, rule, grid, soft, logoBg ui.Color
	accent                                          ui.Color
	bars                                            [4][2]ui.Color
	swatches                                        [4]ui.Color
	singleGrad                                      [2]ui.Color
}

func deriveShareCardPalette(accent string, dark bool) shareCardPalette {
	norm := core.NormalizeAccent(accent)
	p := paletteForAccent(norm, dark)
	bg, hero, grid, logoBg := p.Surface, p.Accent, ui.RGBA(17, 24, 39, 0.06), ui.Hex("#ffffff")
	bars := [4][2]ui.Color{
		{hero, hero.Mix(bg, 0.56)}, {hero.Mix(bg, 0.44), hero.Mix(bg, 0.82)},
		{hero.Mix(bg, 0.68), hero.Mix(bg, 0.91)}, {p.Tertiary.Mix(p.Muted, 0.28), p.Tertiary.Mix(bg, 0.76)},
	}
	if dark {
		bg, grid, logoBg = p.Background, ui.RGBA(255, 255, 255, 0.07), ui.Hex("#f8fafc")
		if norm != core.AccentMono {
			hero = p.Chart[0]
		}
		bars = [4][2]ui.Color{
			{hero, hero.Mix(bg, 0.72)}, {hero.Mix(bg, 0.34), hero.Mix(bg, 0.82)},
			{p.Muted.Mix(bg, 0.25), p.Muted.Mix(bg, 0.80)}, {p.Tertiary.Mix(bg, 0.10), p.Tertiary.Mix(bg, 0.78)},
		}
	}
	return shareCardPalette{
		dark: dark, bg: bg, ink: p.Text, muted: p.Muted, faint: p.Tertiary,
		rule: p.BorderSubtle, grid: grid, soft: p.Sunken, logoBg: logoBg, accent: hero,
		bars: bars, swatches: [4]ui.Color{bars[0][0], bars[1][0], bars[2][0], bars[3][0]}, singleGrad: bars[0],
	}
}

func resolveShareCardDark(themeMode string, studioDark bool) bool {
	switch core.NormalizeTheme(themeMode) {
	case core.ThemeLight:
		return false
	case core.ThemeDark:
		return true
	default:
		return studioDark
	}
}

func shareCardCanvasWidth(ratio shareCardRatio) int {
	return pick(ratio == shareRatioPortrait, 580, 1120)
}

func shareCardShownCount(spec shareCardSpec, opts shareCardOptions) (shown, total int) {
	total = len(spec.Entries)
	switch opts.Template {
	case shareTemplateQwenGrid:
		return min(4, total), total
	case shareTemplateLeaderboard:
		return min(8, total), total
	default:
		return total, total
	}
}

func shareCardHardwareText(spec shareCardSpec, opts shareCardOptions, loc string) string {
	if opts.HideHardware {
		return l10n.T(loc, "share_card.hardware.hidden")
	}
	return strings.TrimSpace(spec.Hardware)
}

func fmtShareFloat(v *float64, verb string) string {
	if v == nil {
		return "—"
	}
	return fmt.Sprintf(verb, *v)
}

func cmpDescFloatPtr(a, b *float64) int {
	if a != nil && b != nil {
		return cmp.Compare(*b, *a)
	}
	if a != nil {
		return -1
	}
	if b != nil {
		return 1
	}
	return 0
}

const (
	shareCardRenderScale  float32 = 2
	shareCardProbeHeight  int     = 2400
	shareCardMinHeight    int     = 240
	shareCardMaxHeight    int     = 3600
	shareCardDefaultRatio         = shareRatioLandscape
)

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

func renderShareCardPNG(spec shareCardSpec, opts shareCardOptions) ([]byte, *image.RGBA, error) {
	if len(spec.Entries) == 0 {
		return nil, nil, errors.New("share card has no entries")
	}
	width, dark := shareCardCanvasWidth(opts.Ratio), resolveShareCardDark(opts.ThemeMode, opts.StudioDark)
	var measuredH float32
	tt := ui.NewTesterWith(func(c *ui.Context) {
		renderShareCardView(c, spec, opts, func(h float32) { measuredH = max(measuredH, h) })
	}, width, shareCardProbeHeight, ui.TesterOptions{Dark: dark, Preferences: ui.Preferences{ReduceMotion: true}})
	tt.SetSize(width, min(shareCardMaxHeight, max(shareCardMinHeight, int(math.Ceil(float64(measuredH))))))
	tt.SetScale(shareCardRenderScale)
	img := tt.Image()
	if img == nil || img.Bounds().Empty() {
		return nil, nil, errors.New("offscreen render produced empty image")
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return nil, nil, err
	}
	return buf.Bytes(), img, nil
}

type paretoPoint struct {
	entry        shareCardEntry
	speed, score float64
	pareto       bool
}

func computeParetoPoints(entries []shareCardEntry) []paretoPoint {
	metric := shareCardBatchSpeedMetric(entries)
	if metric == "" {
		return nil
	}
	pts := make([]paretoPoint, 0, len(entries))
	for _, e := range entries {
		if sp := e.speedForMetric(metric); e.ScorePct != nil && sp != nil && *sp > 0 {
			pts = append(pts, paretoPoint{entry: e, speed: *sp, score: *e.ScorePct})
		}
	}
	for i := range pts {
		pts[i].pareto = !slices.ContainsFunc(pts, func(other paretoPoint) bool {
			return other.speed >= pts[i].speed && other.score >= pts[i].score && (other.speed > pts[i].speed || other.score > pts[i].score)
		})
	}
	return pts
}

func drawParetoScatterChart(c *ui.Context, pal shareCardPalette, entries []shareCardEntry, loc string, portrait bool) {
	pts := computeParetoPoints(entries)
	if len(pts) < 2 {
		return
	}
	minScore, maxScore, maxSpeed := pts[0].score, pts[0].score, pts[0].speed
	for _, pt := range pts[1:] {
		minScore, maxScore, maxSpeed = min(minScore, pt.score), max(maxScore, pt.score), max(maxSpeed, pt.speed)
	}
	yMin, yMax := math.Max(0, math.Floor((minScore-3)/2)*2), math.Min(100, math.Ceil((maxScore+3)/2)*2)
	if yMax-yMin < 10 {
		yMin = math.Max(0, yMax-10)
	}
	xMax, _ := niceAxisScale(maxSpeed, 10)

	ui.Box(c).FillWidth().Height(pick(portrait, float32(380), float32(430))).Draw(func(p *ui.Painter, r ui.Rect) {
		const padL, padR, padT, padB float32 = 52, 34, 30, 46
		plotW, plotH := r.W-padL-padR, r.H-padT-padB
		if plotW <= 80 || plotH <= 80 {
			return
		}
		sx := func(v float64) float32 { return r.X + padL + float32(max(0, min(1, v/xMax)))*plotW }
		sy := func(v float64) float32 { return r.Y + padT + float32(max(0, min(1, (yMax-v)/(yMax-yMin))))*plotH }

		for i := range 6 {
			v, xv := yMin+(yMax-yMin)*float64(i)/5, xMax*float64(i)/5
			y, x := sy(v), sx(xv)
			p.Line(r.X+padL, y, r.X+padL+plotW, y, 1, pal.grid)
			lbl := ui.Span{Text: fmt.Sprintf("%.0f%%", v), Size: 11, Weight: 500, Color: pal.faint, Features: "tnum"}
			lw, lh := p.MeasureText(0, lbl)
			p.RichText(r.X+padL-lw-10, y-lh/2, 0, lbl)
			p.StrokePath((&ui.Path{}).MoveTo(x, r.Y+padT).LineTo(x, r.Y+padT+plotH).Dash(0, 3, 4), 1, pal.grid)
			xlbl := ui.Span{Text: formatAxisTick(xv), Size: 11, Weight: 500, Color: pal.faint, Features: "tnum"}
			xlw, _ := p.MeasureText(0, xlbl)
			p.RichText(x-xlw/2, r.Y+padT+plotH+10, 0, xlbl)
		}
		p.RichText(r.X+padL+4, r.Y+4, 0, ui.Span{Text: l10n.T(loc, "share_card.axis.score"), Size: 11.5, Weight: 600, Color: pal.muted, Lang: loc})
		xAxisCap := ui.Span{Text: l10n.T(loc, "share_card.axis.speed"), Size: 11.5, Weight: 600, Color: pal.muted, Lang: loc}
		xw, _ := p.MeasureText(0, xAxisCap)
		p.RichText(r.X+padL+(plotW-xw)/2, r.Y+r.H-16, 0, xAxisCap)

		var placed []ui.Rect
		overlapArea := func(cand ui.Rect) float32 {
			var area float32
			for _, o := range placed {
				ox := min(cand.X+cand.W, o.X+o.W) - max(cand.X, o.X)
				oy := min(cand.Y+cand.H, o.Y+o.H) - max(cand.Y, o.Y)
				if ox > 0 && oy > 0 {
					area += ox * oy
				}
			}
			return area
		}
		inPlot := func(cand ui.Rect) bool {
			return cand.X >= r.X+padL+2 && cand.X+cand.W <= r.X+r.W-4 && cand.Y >= r.Y+padT && cand.Y+cand.H <= r.Y+padT+plotH
		}
		for _, pt := range pts {
			cx, cy := sx(pt.speed), sy(pt.score)
			rad := pick(pt.entry.Hero, float32(17), pick(pt.pareto, float32(15.5), float32(14)))
			placed = append(placed, ui.Rect{X: cx - rad - 3, Y: cy - rad - 3, W: rad*2 + 6, H: rad*2 + 6})
		}

		var frontier []paretoPoint
		for _, pt := range pts {
			if pt.pareto {
				frontier = append(frontier, pt)
			}
		}
		slices.SortFunc(frontier, func(a, b paretoPoint) int { return cmp.Compare(a.speed, b.speed) })
		if len(frontier) >= 2 {
			linePath, areaPath := &ui.Path{}, &ui.Path{}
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
			p.FillPathGradient(areaPath, ui.LinearGradient{From: pal.accent.Alpha(0.14), To: pal.accent.Alpha(0), Angle: 180})
			p.StrokePath(linePath.Dash(0, 6, 5), 2, pal.accent.Alpha(0.85))
			midA, midB := frontier[len(frontier)/2-1], frontier[len(frontier)/2]
			tag := ui.Span{Text: l10n.T(loc, "share_card.template.pareto"), Size: 11, Weight: 700, Color: pal.accent, Lang: loc}
			tw, th := p.MeasureText(0, tag)
			baseTX := max(r.X+padL+4, min(r.X+padL+plotW-tw-4, (sx(midA.speed)+sx(midB.speed))/2-tw/2))
			baseTY := max(r.Y+padT+4, min(sy(midA.score), sy(midB.score))-22)
			tagRect := ui.Rect{X: baseTX, Y: baseTY, W: tw, H: th}
			for _, dy := range []float32{0, -18, 18, -34, 34} {
				cand := ui.Rect{X: baseTX, Y: max(r.Y+padT+2, min(r.Y+padT+plotH-th-2, baseTY+dy)), W: tw, H: th}
				if overlapArea(ui.Rect{X: cand.X - 4, Y: cand.Y - 2, W: cand.W + 8, H: cand.H + 4}) == 0 {
					tagRect = cand
					break
				}
			}
			placed = append(placed, ui.Rect{X: tagRect.X - 4, Y: tagRect.Y - 2, W: tagRect.W + 8, H: tagRect.H + 4})
			p.RichText(tagRect.X, tagRect.Y, 0, tag)
		}

		for _, pt := range pts {
			cx, cy := sx(pt.speed), sy(pt.score)
			rad := pick(pt.entry.Hero, float32(17), pick(pt.pareto, float32(15.5), float32(14)))
			ringCol := pick(pt.entry.Hero || pt.pareto, pal.accent, pal.faint)
			ringW := pick(pt.entry.Hero, float32(2.5), pick(pt.pareto, float32(1.8), float32(1.3)))
			circle := ui.Rect{X: cx - rad, Y: cy - rad, W: rad * 2, H: rad * 2}
			p.Fill(circle, pal.logoBg, rad)
			p.Stroke(circle, ringCol, rad, ringW)
			iconSz := rad * 1.1
			drawShareCardBrandIcon(p, ui.Rect{X: cx - iconSz/2, Y: cy - iconSz/2, W: iconSz, H: iconSz}, pt.entry.BrandHint, ui.Hex("#18181b"))
		}
		maxLblW := min(float32(180), max(float32(120), plotW*0.46))
		for _, pt := range pts {
			cx, cy, rad := sx(pt.speed), sy(pt.score), pick(pt.entry.Hero, float32(18), float32(15))
			nameW := pick(pt.entry.Hero, 750, pick(pt.pareto, 700, 550))
			nameCol := pick(pt.entry.Hero || pt.pareto, pal.ink, pal.muted)
			subText := fmt.Sprintf("%.1f%% · %.1f\u00a0tok/s", pt.score, pt.speed)
			if pt.entry.PeakMemGiB != nil {
				subText += fmt.Sprintf(" · %.1f\u00a0GiB", *pt.entry.PeakMemGiB)
			}
			nameSpan := ui.Span{Text: pt.entry.Name, Size: 11.5, Weight: nameW, Color: nameCol, Lang: loc}
			subSpan := ui.Span{Text: subText, Size: 10, Weight: 500, Color: pal.faint, Features: "tnum", Lang: loc}
			nw, nh := p.MeasureText(maxLblW, nameSpan)
			sw, sh := p.MeasureText(maxLblW, subSpan)
			lw, lh := max(nw, sw), nh+sh+2
			var candidates []ui.Rect
			for _, step := range []float32{0, 18, 36} {
				g := rad + 8 + step
				v := rad + 6 + step
				for _, off := range [][2]float32{
					{g, -lh / 2}, {-g - lw, -lh / 2}, {-lw / 2, -v - lh}, {-lw / 2, v},
					{g - 2, -v - lh}, {-g + 2 - lw, -v - lh}, {g - 2, v}, {-g + 2 - lw, v},
				} {
					candidates = append(candidates, ui.Rect{X: cx + off[0], Y: cy + off[1], W: lw, H: lh})
				}
			}
			chosen := ui.Rect{
				X: max(r.X+padL+2, min(r.X+r.W-lw-4, cx+rad+8)),
				Y: max(r.Y+padT, min(r.Y+padT+plotH-lh, cy-lh/2)),
				W: lw, H: lh,
			}
			bestArea := float32(math.MaxFloat32)
			for _, cand := range candidates {
				if !inPlot(cand) {
					continue
				}
				padCand := ui.Rect{X: cand.X - 3, Y: cand.Y - 2, W: cand.W + 6, H: cand.H + 4}
				area := overlapArea(padCand)
				if area == 0 {
					chosen, bestArea = cand, 0
					break
				}
				if area < bestArea {
					chosen, bestArea = cand, area
				}
			}
			bgRect := ui.Rect{X: chosen.X - 3, Y: chosen.Y - 2, W: chosen.W + 6, H: chosen.H + 4}
			nearX := max(bgRect.X, min(cx, bgRect.X+bgRect.W))
			nearY := max(bgRect.Y, min(cy, bgRect.Y+bgRect.H))
			dx, dy := nearX-cx, nearY-cy
			if dist := float32(math.Hypot(float64(dx), float64(dy))); dist > rad+12 {
				p.Line(cx+dx/dist*(rad+2), cy+dy/dist*(rad+2), nearX, nearY, 1, pal.faint.Alpha(0.65))
			}
			placed = append(placed, bgRect)
			p.Fill(bgRect, pal.bg.Alpha(0.86), 4)
			p.RichText(chosen.X, chosen.Y, maxLblW, nameSpan)
			p.RichText(chosen.X, chosen.Y+nh+1, maxLblW, subSpan)
		}
	})
}
