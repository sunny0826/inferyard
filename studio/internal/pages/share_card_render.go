package pages

import (
	"bytes"
	"cmp"
	"errors"
	"fmt"
	"image"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"slices"

	"github.com/egoist/mygo"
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
	dark       bool
	bg         ui.Color
	ink        ui.Color
	muted      ui.Color
	faint      ui.Color
	rule       ui.Color
	grid       ui.Color
	soft       ui.Color
	logoBg     ui.Color
	accent     ui.Color
	bars       [4][2]ui.Color
	swatches   [4]ui.Color
	singleGrad [2]ui.Color
}

func deriveShareCardPalette(accent string, dark bool) shareCardPalette {
	norm := core.NormalizeAccent(accent)
	p := paletteForAccent(norm, dark)
	bg, hero, grid, logoBg := p.surface, p.accent, ui.RGBA(17, 24, 39, 0.06), ui.Hex("#ffffff")
	bars := [4][2]ui.Color{
		{hero, hero.Mix(bg, 0.56)},
		{hero.Mix(bg, 0.44), hero.Mix(bg, 0.82)},
		{hero.Mix(bg, 0.68), hero.Mix(bg, 0.91)},
		{p.tertiary.Mix(p.muted, 0.28), p.tertiary.Mix(bg, 0.76)},
	}
	if dark {
		bg, grid, logoBg = p.background, ui.RGBA(255, 255, 255, 0.07), ui.Hex("#f8fafc")
		if norm != core.AccentMono {
			hero = p.chart[0]
		}
		bars = [4][2]ui.Color{
			{hero, hero.Mix(bg, 0.72)},
			{hero.Mix(bg, 0.34), hero.Mix(bg, 0.82)},
			{p.muted.Mix(bg, 0.25), p.muted.Mix(bg, 0.80)},
			{p.tertiary.Mix(bg, 0.10), p.tertiary.Mix(bg, 0.78)},
		}
	}
	return shareCardPalette{
		dark: dark, bg: bg, ink: p.text, muted: p.muted, faint: p.tertiary,
		rule: p.borderSubtle, grid: grid, soft: p.sunken, logoBg: logoBg, accent: hero,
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

const (
	shareCardRenderScale  float32 = 2
	shareCardProbeHeight  int     = 2400
	shareCardMinHeight    int     = 240
	shareCardMaxHeight    int     = 3600
	shareCardDefaultRatio         = shareRatioLandscape
)

type shareCardSink interface {
	CopyPNG(pngBytes []byte) error
	SavePNG(win *mygo.Window, title, defaultName string, pngBytes []byte) (savedPath string, cancelled bool, err error)
}

type osShareCardSink struct{}

func (osShareCardSink) CopyPNG(pngBytes []byte) error {
	if len(pngBytes) == 0 {
		return errors.New("empty image")
	}
	return mygo.Clipboard.WriteImage(pngBytes)
}

func (osShareCardSink) SavePNG(win *mygo.Window, title, defaultName string, pngBytes []byte) (string, bool, error) {
	if len(pngBytes) == 0 {
		return "", false, errors.New("empty image")
	}
	dest, err := mygo.Dialog.Save(mygo.SaveDialogOptions{
		Parent:      win,
		Title:       title,
		DefaultPath: defaultName,
		Filters: []mygo.FileFilter{
			{Name: "PNG", Extensions: []string{"png"}},
		},
	})
	if err != nil {
		return "", false, err
	}
	if dest == "" {
		return "", true, nil
	}
	if filepath.Ext(dest) == "" {
		dest += ".png"
	}
	if err := writeFileAtomic(dest, pngBytes, 0o644); err != nil {
		return "", false, err
	}
	return dest, false, nil
}

func writeFileAtomic(dest string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(dest)
	tmp, err := os.CreateTemp(dir, ".inferyard-card-*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Chmod(perm); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, dest); err != nil {
		return err
	}
	cleanup = false
	return nil
}

func renderShareCardPNG(spec shareCardSpec, opts shareCardOptions) ([]byte, *image.RGBA, error) {
	if len(spec.Entries) == 0 {
		return nil, nil, errors.New("share card has no entries")
	}
	width := shareCardCanvasWidth(opts.Ratio)
	dark := resolveShareCardDark(opts.ThemeMode, opts.StudioDark)

	var measuredH float32
	view := func(c *ui.Context) {
		renderShareCardView(c, spec, opts, func(h float32) {
			if h > measuredH {
				measuredH = h
			}
		})
	}
	tt := ui.NewTesterWith(view, width, shareCardProbeHeight, ui.TesterOptions{
		Dark:        dark,
		Preferences: ui.Preferences{ReduceMotion: true},
	})
	finalH := int(math.Ceil(float64(measuredH)))
	if finalH < shareCardMinHeight {
		finalH = shareCardMinHeight
	}
	if finalH > shareCardMaxHeight {
		finalH = shareCardMaxHeight
	}
	tt.SetSize(width, finalH)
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
		sp := e.speedForMetric(metric)
		if e.ScorePct == nil || sp == nil || *sp <= 0 {
			continue
		}
		pts = append(pts, paretoPoint{entry: e, speed: *sp, score: *e.ScorePct})
	}
	for i := range pts {
		dominated := false
		for j := range pts {
			if i != j && pts[j].speed >= pts[i].speed && pts[j].score >= pts[i].score &&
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
	minScore, maxScore, maxSpeed := pts[0].score, pts[0].score, pts[0].speed
	for _, pt := range pts[1:] {
		minScore, maxScore, maxSpeed = min(minScore, pt.score), max(maxScore, pt.score), max(maxSpeed, pt.speed)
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
		const padL, padR, padT, padB float32 = 52, 34, 30, 46
		plotW, plotH := r.W-padL-padR, r.H-padT-padB
		if plotW <= 80 || plotH <= 80 {
			return
		}
		sx := func(v float64) float32 { return r.X + padL + float32(max(0, min(1, v/xMax)))*plotW }
		sy := func(v float64) float32 {
			return r.Y + padT + float32(max(0, min(1, (yMax-v)/(yMax-yMin))))*plotH
		}

		for i := 0; i <= 5; i++ {
			v := yMin + (yMax-yMin)*float64(i)/5
			y := sy(v)
			p.Line(r.X+padL, y, r.X+padL+plotW, y, 1, pal.grid)
			lbl := ui.Span{Text: fmt.Sprintf("%.0f%%", v), Size: 11, Weight: 500, Color: pal.faint, Features: "tnum"}
			lw, lh := p.MeasureText(0, lbl)
			p.RichText(r.X+padL-lw-10, y-lh/2, 0, lbl)

			xv := xMax * float64(i) / 5
			x := sx(xv)
			p.StrokePath((&ui.Path{}).MoveTo(x, r.Y+padT).LineTo(x, r.Y+padT+plotH).Dash(0, 3, 4), 1, pal.grid)
			xlbl := ui.Span{Text: formatAxisTick(xv), Size: 11, Weight: 500, Color: pal.faint, Features: "tnum"}
			xlw, _ := p.MeasureText(0, xlbl)
			p.RichText(x-xlw/2, r.Y+padT+plotH+10, 0, xlbl)
		}

		p.RichText(r.X+padL+4, r.Y+4, 0, ui.Span{Text: l10n.T(loc, "share_card.axis.score"), Size: 11.5, Weight: 600, Color: pal.muted, Lang: loc})
		xAxisCap := ui.Span{Text: l10n.T(loc, "share_card.axis.speed"), Size: 11.5, Weight: 600, Color: pal.muted, Lang: loc}
		xw, _ := p.MeasureText(0, xAxisCap)
		p.RichText(r.X+padL+(plotW-xw)/2, r.Y+r.H-16, 0, xAxisCap)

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
			fx := (sx(midA.speed) + sx(midB.speed)) / 2
			fy := min(sy(midA.score), sy(midB.score)) - 22
			tag := ui.Span{Text: l10n.T(loc, "share_card.template.pareto"), Size: 11, Weight: 700, Color: pal.accent, Lang: loc}
			tw, _ := p.MeasureText(0, tag)
			tagX := max(r.X+padL+4, min(r.X+padL+plotW-tw-4, fx-tw/2))
			p.RichText(tagX, max(r.Y+padT+4, fy), 0, tag)
		}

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
			rad, ringCol, ringW := float32(14), pal.faint, float32(1.3)
			if pt.entry.Hero {
				rad, ringCol, ringW = 17, pal.accent, 2.5
			} else if pt.pareto {
				rad, ringCol, ringW = 15.5, pal.accent, 1.8
			}
			circle := ui.Rect{X: cx - rad, Y: cy - rad, W: rad * 2, H: rad * 2}
			p.Fill(circle, pal.logoBg, rad)
			p.Stroke(circle, ringCol, rad, ringW)
			iconSz := rad * 1.1
			drawShareCardBrandIcon(p, ui.Rect{X: cx - iconSz/2, Y: cy - iconSz/2, W: iconSz, H: iconSz}, pt.entry.BrandHint, ui.Hex("#18181b"))
			placed = append(placed, ui.Rect{X: cx - rad - 3, Y: cy - rad - 3, W: rad*2 + 6, H: rad*2 + 6})
		}

		for _, pt := range pts {
			cx, cy := sx(pt.speed), sy(pt.score)
			rad := float32(15)
			if pt.entry.Hero {
				rad = 18
			}
			nameW, nameCol := 550, pal.muted
			if pt.entry.Hero {
				nameW, nameCol = 750, pal.ink
			} else if pt.pareto {
				nameW, nameCol = 700, pal.ink
			}
			subText := fmt.Sprintf("%.1f%% · %.1f\u00a0tok/s", pt.score, pt.speed)
			if pt.entry.PeakMemGiB != nil {
				subText += fmt.Sprintf(" · %.1f\u00a0GiB", *pt.entry.PeakMemGiB)
			}
			nameSpan := ui.Span{Text: pt.entry.Name, Size: 11.5, Weight: nameW, Color: nameCol, Lang: loc}
			subSpan := ui.Span{Text: subText, Size: 10, Weight: 500, Color: pal.faint, Features: "tnum", Lang: loc}
			nw, nh := p.MeasureText(180, nameSpan)
			sw, sh := p.MeasureText(180, subSpan)
			lw, lh := max(nw, sw), nh+sh+2

			offsets := [][2]float32{
				{rad + 8, -lh / 2}, {-rad - 8 - lw, -lh / 2}, {-lw / 2, -rad - lh - 6},
				{-lw / 2, rad + 6}, {rad + 8, -rad - lh}, {-rad - 8 - lw, rad + 4},
			}
			chosen := ui.Rect{X: cx + offsets[0][0], Y: cy + offsets[0][1], W: lw, H: lh}
			for _, off := range offsets {
				cand := ui.Rect{X: cx + off[0], Y: cy + off[1], W: lw, H: lh}
				if cand.X >= r.X+padL+2 && cand.X+cand.W <= r.X+r.W-4 && cand.Y >= r.Y+padT && cand.Y+cand.H <= r.Y+padT+plotH && !overlaps(cand) {
					chosen = cand
					break
				}
			}
			chosen.X = max(r.X+padL+2, min(r.X+r.W-chosen.W-4, chosen.X))
			chosen.Y = max(r.Y+padT, min(r.Y+padT+plotH-chosen.H, chosen.Y))
			bgRect := ui.Rect{X: chosen.X - 3, Y: chosen.Y - 2, W: chosen.W + 6, H: chosen.H + 4}
			placed = append(placed, bgRect)
			p.Fill(bgRect, pal.bg.Alpha(0.86), 4)
			p.RichText(chosen.X, chosen.Y, 180, nameSpan)
			p.RichText(chosen.X, chosen.Y+nh+1, 180, subSpan)
		}
	})
}
