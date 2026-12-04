package pages

import (
	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/theme"
	"inferyard/studio/internal/core"
)

func shareCardThemeFor(accent string, dark bool) *ui.Theme {
	ensureGeistFont()
	t := theme.Palette(dark)
	t.Dark = dark
	applyPalette(t, paletteForAccent(core.NormalizeAccent(accent), dark))
	t.Radius, t.Spacing = 8, 4
	t.Font = geistFontFamily
	t.FontSize = 13
	return t
}

// shareCardPalette holds publication-grade colors derived strictly from the
// user's selected Studio accent palette and light/dark appearance.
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
	bars       [4][2]ui.Color // top -> bottom vertical gradient stops
	swatches   [4]ui.Color    // legend swatch colors
	singleGrad [2]ui.Color    // single-model primary bar gradient
}

func deriveShareCardPalette(accent string, dark bool) shareCardPalette {
	p := paletteForAccent(core.NormalizeAccent(accent), dark)
	bg := p.surface
	if dark {
		bg = p.background
	}
	hero := p.accent
	if dark {
		hero = p.chart[0]
		if core.NormalizeAccent(accent) == core.AccentMono {
			hero = p.accent
		}
	}

	var bars [4][2]ui.Color
	if dark {
		bars = [4][2]ui.Color{
			{hero, hero.Mix(bg, 0.72)},
			{hero.Mix(bg, 0.34), hero.Mix(bg, 0.82)},
			{p.muted.Mix(bg, 0.25), p.muted.Mix(bg, 0.80)},
			{p.tertiary.Mix(bg, 0.10), p.tertiary.Mix(bg, 0.78)},
		}
	} else {
		bars = [4][2]ui.Color{
			{hero, hero.Mix(bg, 0.56)},
			{hero.Mix(bg, 0.44), hero.Mix(bg, 0.82)},
			{hero.Mix(bg, 0.68), hero.Mix(bg, 0.91)},
			{p.tertiary.Mix(p.muted, 0.28), p.tertiary.Mix(bg, 0.76)},
		}
	}

	grid := ui.RGBA(17, 24, 39, 0.06)
	logoBg := ui.Hex("#ffffff")
	if dark {
		grid = ui.RGBA(255, 255, 255, 0.07)
		logoBg = ui.Hex("#f8fafc")
	}

	return shareCardPalette{
		dark:       dark,
		bg:         bg,
		ink:        p.text,
		muted:      p.muted,
		faint:      p.tertiary,
		rule:       p.borderSubtle,
		grid:       grid,
		soft:       p.sunken,
		logoBg:     logoBg,
		accent:     hero,
		bars:       bars,
		swatches:   [4]ui.Color{bars[0][0], bars[1][0], bars[2][0], bars[3][0]},
		singleGrad: bars[0],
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
