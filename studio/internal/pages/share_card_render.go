package pages

import (
	"bytes"
	"cmp"
	"errors"
	"fmt"
	"image"
	"image/png"
	"math"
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
