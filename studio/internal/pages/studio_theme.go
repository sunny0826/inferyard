package pages

import (
	_ "embed"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/theme"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/l10n"
	"os"
	"strings"
	"sync"
)

type buttonPalette struct {
	secondaryBg, secondaryHover, secondaryPressed, secondaryBorder, secondaryBorderHover ui.Color
	dangerBg, dangerHover, dangerPressed, dangerBorder, dangerFg                         ui.Color
	dangerSolid, dangerSolidHover, dangerSolidPressed                                    ui.Color
	engineRunning, engineRunningPressed                                                  ui.Color
	selectionBg, focusRing                                                               ui.Color
}

type paletteColors struct {
	background, sunken, surface, surfaceHover, surfacePressed, elevated ui.Color
	borderSubtle, border, borderStrong                                  ui.Color
	text, muted, tertiary                                               ui.Color
	accent, accentHover, accentPressed, accentText                      ui.Color
	info, success, warning, danger                                      ui.Color
	chart                                                               [6]ui.Color
	buttons                                                             buttonPalette
}

type stateColorScale struct {
	Solid    ui.Color
	Fg       ui.Color
	SubtleBg ui.Color
	Border   ui.Color
}

type colorTokens struct {
	Canvas, Sunken, Surface, SurfaceHover, SurfacePressed, Elevated, Backdrop ui.Color
	BorderSubtle, BorderDefault, BorderStrong, BorderFocus                    ui.Color
	FgPrimary, FgSecondary, FgTertiary, FgDisabled, FgOnAccent                ui.Color
	Accent, AccentHover, AccentPressed, AccentSubtleBg, AccentSelection       ui.Color
	Neutral, Active, Info, Success, Warning, Danger                           stateColorScale
	Chart                                                                     [6]ui.Color
}

func paletteFor(dark bool) paletteColors { return paletteForAccent(activeAccent(), dark) }

func studioThemeFor(c *ui.Context, dark bool) *ui.Theme {
	ensureGeistFont()
	t := theme.Palette(dark)
	t.Dark = dark
	applyPalette(t, paletteFor(dark))
	t.Radius, t.Spacing = 8, 4
	t.Font = geistFontFamily
	t.FontSize = applyStudioFontSize(t.FontSize)
	t.TooltipDelay = labelOpenDelay
	applyThemePreferences(t, c)
	return t
}

func studioTheme(c *ui.Context) *ui.Theme  { return studioThemeFor(c, c.Theme().Dark) }
func normalizeThemeMode(mode string) string { return core.NormalizeTheme(mode) }

func resolveStudioTheme(c *ui.Context, mode string) *ui.Theme {
	switch normalizeThemeMode(mode) {
	case core.ThemeLight:
		return studioThemeFor(c, false)
	case core.ThemeDark:
		return studioThemeFor(c, true)
	default:
		return studioTheme(c)
	}
}

func nativeThemeSource(mode string) mygo.ThemeSource {
	switch normalizeThemeMode(mode) {
	case core.ThemeLight:
		return mygo.ThemeLight
	case core.ThemeDark:
		return mygo.ThemeDark
	default:
		return mygo.ThemeSystem
	}
}

func syncNativeTheme(mode string) { mygo.Theme.SetSource(nativeThemeSource(mode)) }

func applyPalette(t *ui.Theme, p paletteColors) {
	t.Background, t.Surface = p.background, p.surface
	t.SurfaceHover, t.SurfacePressed = p.surfaceHover, p.surfacePressed
	t.Border, t.Text, t.TextMuted = p.border, p.text, p.muted
	t.Accent, t.AccentText = p.accent, p.accentText
	t.AccentHover, t.AccentPressed = p.accentHover, p.accentPressed
	if t.Dark {
		t.Selection, t.Focus = p.accent.Alpha(.14), p.accent.Alpha(.75)
		t.Scrollbar = p.text.Alpha(.24)
	} else {
		t.Selection, t.Focus = p.accent.Alpha(.08), p.accent.Alpha(.65)
		t.Scrollbar = p.text.Alpha(.20)
	}
	if p.buttons.selectionBg.A > 0 {
		t.Selection = p.buttons.selectionBg
	}
	if p.buttons.focusRing.A > 0 {
		t.Focus = p.buttons.focusRing
	}
	t.Success, t.Warning, t.Danger = p.success, p.warning, p.danger
}

func applyThemePreferences(t *ui.Theme, c *ui.Context) {
	p := c.Preferences()
	if p.HighContrast {
		t.Border = t.Border.Mix(t.Text, .45)
		t.TextMuted = t.TextMuted.Mix(t.Text, .4)
		t.Focus.A = 255
		t.Scrollbar = t.Scrollbar.Alpha(1.6)
	}
	if s := p.TextScale; s > 0 && s != 1 {
		t.FontSize *= s
	}
}

func stateScaleFor(surface, text, solid ui.Color, dark, highContrast bool) stateColorScale {
	if highContrast {
		return stateColorScale{
			Solid:    solid,
			Fg:       text,
			SubtleBg: surface,
			Border:   solid,
		}
	}
	bgMix, fgMix, borderAlpha := float32(.07), float32(.18), float32(.30)
	if dark {
		bgMix, fgMix, borderAlpha = .12, .10, .42
	}
	return stateColorScale{
		Solid:    solid,
		Fg:       solid.Mix(text, fgMix),
		SubtleBg: surface.Mix(solid, bgMix),
		Border:   solid.Alpha(borderAlpha),
	}
}

func colorTokensFor(t *ui.Theme, highContrast bool) colorTokens {
	p := paletteFor(t.Dark)
	borderSubtle := p.borderSubtle
	borderDefault := t.Border
	borderStrong := p.borderStrong
	fgTertiary := p.tertiary
	subtleBgAlpha := float32(.05)
	backdrop := ui.RGBA(0, 0, 0, .24)
	if t.Dark {
		subtleBgAlpha = .09
		backdrop = ui.RGBA(0, 0, 0, .45)
	}
	accentSubtleBg := p.accent.Alpha(subtleBgAlpha)
	if highContrast {
		borderSubtle = borderDefault
		borderStrong = t.Text
		fgTertiary = fgTertiary.Mix(t.Text, .25)
		backdrop = ui.RGBA(0, 0, 0, .68)
		accentSubtleBg = t.Surface
	}
	infoScale := stateScaleFor(t.Surface, t.Text, p.info, t.Dark, highContrast)
	return colorTokens{
		Canvas:          t.Background,
		Sunken:          p.sunken,
		Surface:         t.Surface,
		SurfaceHover:    t.SurfaceHover,
		SurfacePressed:  t.SurfacePressed,
		Elevated:        p.elevated,
		Backdrop:        backdrop,
		BorderSubtle:    borderSubtle,
		BorderDefault:   borderDefault,
		BorderStrong:    borderStrong,
		BorderFocus:     t.Focus,
		FgPrimary:       t.Text,
		FgSecondary:     t.TextMuted,
		FgTertiary:      fgTertiary,
		FgDisabled:      t.Text.Alpha(.38),
		FgOnAccent:      t.AccentText,
		Accent:          t.Accent,
		AccentHover:     t.AccentHover,
		AccentPressed:   t.AccentPressed,
		AccentSubtleBg:  accentSubtleBg,
		AccentSelection: t.Selection,
		Neutral:         stateScaleFor(t.Surface, t.Text, t.TextMuted, t.Dark, highContrast),
		Active:          infoScale,
		Info:            infoScale,
		Success:         stateScaleFor(t.Surface, t.Text, t.Success, t.Dark, highContrast),
		Warning:         stateScaleFor(t.Surface, t.Text, t.Warning, t.Dark, highContrast),
		Danger:          stateScaleFor(t.Surface, t.Text, t.Danger, t.Dark, highContrast),
		Chart:           p.chart,
	}
}

const geistFontFamily = "Geist"

//go:embed fonts/Geist-Regular.ttf
var geistRegularTTF []byte

//go:embed fonts/Geist-Medium.ttf
var geistMediumTTF []byte

//go:embed fonts/Geist-SemiBold.ttf
var geistSemiBoldTTF []byte

//go:embed fonts/Geist-Bold.ttf
var geistBoldTTF []byte

var geistFontOnce sync.Once

func ensureGeistFont() {
	geistFontOnce.Do(func() {
		for _, data := range [][]byte{
			geistRegularTTF,
			geistMediumTTF,
			geistSemiBoldTTF,
			geistBoldTTF,
		} {
			_ = ui.RegisterFont(data, geistFontFamily)
		}
	})
}

func contextLocale(c *ui.Context) string {
	if c != nil {
		if loc := c.Locale(); loc != "" {
			return loc
		}
	}
	return l10n.CurrentLocale()
}

func tr(c *ui.Context, key string) string             { return l10n.T(contextLocale(c), key) }
func trf(c *ui.Context, key string, kv ...any) string { return l10n.Tf(contextLocale(c), key, kv...) }
func syncNativeLocale(setting string)                 { mygo.App.SetLocale(l10n.LocaleForSetting(setting)) }
func syncStartupNativeLocale(setting string) {
	syncStartupNativeLocaleWith(setting, os.Getenv, syncNativeLocale)
}

func syncStartupNativeLocaleWith(setting string, getenv func(string) string, apply func(string)) {
	if getenv != nil && strings.TrimSpace(getenv("MYGO_LOCALE")) != "" {
		return
	}
	if apply != nil {
		apply(setting)
	}
}

type studioAccentSpec struct {
	id, labelKey, descKey string
	light, dark           paletteColors
}

type rawPalette struct {
	s                               [9]string
	c                               [11]string
	ch                              [6]string
	sb                              [5]string
	db                              [9]string
	dngBdrA                         float32
	selHex                          string
	selA                            float32
	focHex                          string
	focA                            float32
}

func (r rawPalette) build() paletteColors {
	var ch [6]ui.Color
	for i, h := range r.ch {
		ch[i] = ui.Hex(h)
	}
	dng := ui.Hex(r.c[10])
	return paletteColors{
		background: ui.Hex(r.s[0]), sunken: ui.Hex(r.s[1]), surface: ui.Hex(r.s[2]),
		surfaceHover: ui.Hex(r.s[3]), surfacePressed: ui.Hex(r.s[4]), elevated: ui.Hex(r.s[5]),
		borderSubtle: ui.Hex(r.s[6]), border: ui.Hex(r.s[7]), borderStrong: ui.Hex(r.s[8]),
		text: ui.Hex(r.c[0]), muted: ui.Hex(r.c[1]), tertiary: ui.Hex(r.c[2]),
		accent: ui.Hex(r.c[3]), accentHover: ui.Hex(r.c[4]), accentPressed: ui.Hex(r.c[5]), accentText: ui.Hex(r.c[6]),
		info: ui.Hex(r.c[7]), success: ui.Hex(r.c[8]), warning: ui.Hex(r.c[9]), danger: dng,
		chart: ch,
		buttons: buttonPalette{
			secondaryBg: ui.Hex(r.sb[0]), secondaryHover: ui.Hex(r.sb[1]), secondaryPressed: ui.Hex(r.sb[2]),
			secondaryBorder: ui.Hex(r.sb[3]), secondaryBorderHover: ui.Hex(r.sb[4]),
			dangerBg: ui.Hex(r.db[0]), dangerHover: ui.Hex(r.db[1]), dangerPressed: ui.Hex(r.db[2]),
			dangerBorder: dng.Alpha(r.dngBdrA), dangerFg: ui.Hex(r.db[3]),
			dangerSolid: ui.Hex(r.db[4]), dangerSolidHover: ui.Hex(r.db[5]), dangerSolidPressed: ui.Hex(r.db[6]),
			engineRunning: ui.Hex(r.db[7]), engineRunningPressed: ui.Hex(r.db[8]),
			selectionBg: ui.Hex(r.selHex).Alpha(r.selA), focusRing: ui.Hex(r.focHex).Alpha(r.focA),
		},
	}
}

func makeAccentSpec(id string, light, dark rawPalette) studioAccentSpec {
	return studioAccentSpec{
		id: id, labelKey: "settings.appearance.accent." + id, descKey: "settings.appearance.accent." + id + "_desc",
		light: light.build(), dark: dark.build(),
	}
}

var (
	studioAccentSpecs = []studioAccentSpec{
		makeAccentSpec(core.AccentCobalt,
			rawPalette{
				[9]string{"#f5f7fa", "#edf0f5", "#ffffff", "#f1f4f9", "#e5eaf2", "#ffffff", "#eaedf3", "#dce1ea", "#bfc8d8"},
				[11]string{"#111827", "#505e73", "#828fa3", "#1d5bbf", "#174da6", "#123f8a", "#ffffff", "#1d5bbf", "#157a4c", "#9a5b08", "#c42336"},
				[6]string{"#1d5bbf", "#157a4c", "#c26d0a", "#6d4cd1", "#c42336", "#64748b"},
				[5]string{"#ffffff", "#f8fafc", "#f1f4f9", "#dadfe8", "#c2cad8"},
				[9]string{"#fff6f7", "#fee9ec", "#fdd8de", "#b41f31", "#c42336", "#a81c2d", "#8e1624", "#157a4c", "#0f5c39"},
				.34, "#1d5bbf", .10, "#1d5bbf", .70,
			},
			rawPalette{
				[9]string{"#15181e", "#0f1217", "#1d2129", "#262b36", "#2f3643", "#242934", "#272c37", "#343b49", "#4b5568"},
				[11]string{"#f1f5f9", "#9ca7b8", "#6c7789", "#2563eb", "#2f6ef0", "#1d4ed8", "#ffffff", "#60a5fa", "#4ade80", "#fbbf24", "#f87171"},
				[6]string{"#60a5fa", "#4ade80", "#fbbf24", "#a78bfa", "#f87171", "#94a3b8"},
				[5]string{"#262b35", "#303643", "#3a4252", "#3e4656", "#535e73"},
				[9]string{"#371f24", "#47252b", "#582c34", "#fda4af", "#c22b3d", "#d13648", "#a62131", "#1c8050", "#15663f"},
				.48, "#3b82f6", .18, "#60a5fa", .82,
			},
		),
		makeAccentSpec(core.AccentIndigo,
			rawPalette{
				[9]string{"#f7f7fb", "#eeeef6", "#ffffff", "#f3f3fa", "#e8e8f4", "#ffffff", "#ececf4", "#dedfe9", "#c3c5d9"},
				[11]string{"#141521", "#555870", "#878ba3", "#4338ca", "#3730a3", "#2e278c", "#ffffff", "#2563a8", "#147a52", "#9a5b08", "#c4233a"},
				[6]string{"#4338ca", "#147a52", "#2563a8", "#c26d0a", "#c4233a", "#6e7187"},
				[5]string{"#ffffff", "#f8f8fc", "#f1f1f8", "#dcdde8", "#c4c6da"},
				[9]string{"#fff6f7", "#fee9ec", "#fdd8de", "#b41f35", "#c4233a", "#a81c30", "#8d1627", "#147a52", "#0e5c3d"},
				.34, "#4338ca", .10, "#4338ca", .70,
			},
			rawPalette{
				[9]string{"#12131a", "#0c0d12", "#1b1c26", "#242634", "#2d3042", "#222432", "#262838", "#33364a", "#4a4f6b"},
				[11]string{"#f2f3fa", "#a0a4bd", "#6f738f", "#4f46e5", "#5b54ee", "#4338ca", "#ffffff", "#60a5fa", "#34d399", "#fbbf24", "#fb7185"},
				[6]string{"#818cf8", "#34d399", "#60a5fa", "#fbbf24", "#fb7185", "#9498b3"},
				[5]string{"#242634", "#2e3142", "#393d52", "#3e4259", "#555a78"},
				[9]string{"#371e26", "#47242f", "#582c39", "#fda4af", "#c22943", "#d1344e", "#a61f36", "#198057", "#136645"},
				.48, "#6366f1", .20, "#818cf8", .82,
			},
		),
		makeAccentSpec(core.AccentTeal,
			rawPalette{
				[9]string{"#f5f8f8", "#ebf0f0", "#ffffff", "#f0f5f5", "#e3ebeb", "#ffffff", "#e7eeee", "#d7e1e1", "#b8c8c8"},
				[11]string{"#121b1b", "#4e6060", "#7f9292", "#0f766e", "#0c625b", "#094f4a", "#ffffff", "#1f639c", "#16794b", "#9a5b08", "#c02636"},
				[6]string{"#0f766e", "#1f639c", "#c26d0a", "#704cc7", "#c02636", "#657878"},
				[5]string{"#ffffff", "#f6fafa", "#eef4f4", "#d5e0e0", "#bccdcd"},
				[9]string{"#fff6f7", "#fee9ec", "#fdd8dd", "#ad2030", "#c02636", "#a51e2c", "#8b1724", "#15784d", "#0e5b3a"},
				.34, "#0f766e", .11, "#0f766e", .70,
			},
			rawPalette{
				[9]string{"#141819", "#0e1112", "#1d2224", "#262c2f", "#30383b", "#242a2c", "#262d30", "#343e42", "#4b595e"},
				[11]string{"#eef4f4", "#99abab", "#697c7c", "#14b8a6", "#2dd4bf", "#0d9488", "#071a18", "#60a5fa", "#4ade80", "#fbbf24", "#f87171"},
				[6]string{"#2dd4bf", "#60a5fa", "#fbbf24", "#a78bfa", "#f87171", "#8fa3a3"},
				[5]string{"#252c2e", "#2f383b", "#3a4448", "#3e4a4e", "#536368"},
				[9]string{"#372024", "#47262b", "#582d34", "#fda4af", "#c22b3d", "#d13648", "#a62131", "#1b8052", "#146641"},
				.48, "#14b8a6", .17, "#2dd4bf", .82,
			},
		),
		makeAccentSpec(core.AccentTerracotta,
			rawPalette{
				[9]string{"#f8f6f2", "#eeeae2", "#fdfcfa", "#f3efe8", "#e8e3d9", "#ffffff", "#ece7de", "#dfd9ce", "#c7bfb1"},
				[11]string{"#24211d", "#635c52", "#91897d", "#b8441e", "#a13a18", "#882f12", "#ffffff", "#2b5e8f", "#1c7852", "#9d5b10", "#b42d38"},
				[6]string{"#b8441e", "#1c7852", "#2b5e8f", "#b57416", "#7b5399", "#7d7569"},
				[5]string{"#fdfcfa", "#f8f5f0", "#f0ebe2", "#ded8cd", "#c7bfb1"},
				[9]string{"#fff6f6", "#fce8e9", "#f8d5d7", "#9f232e", "#b42d38", "#99242e", "#7f1d25", "#1c7852", "#145b3e"},
				.34, "#b8441e", .10, "#b8441e", .70,
			},
			rawPalette{
				[9]string{"#1b1917", "#131210", "#24211e", "#2e2a26", "#38332e", "#2c2824", "#302c27", "#403b34", "#595248"},
				[11]string{"#f2eee7", "#b3aba0", "#7d756a", "#e07b4f", "#ea8e66", "#cd693e", "#1c120d", "#79addc", "#69c69d", "#e6b25c", "#e88088"},
				[6]string{"#e07b4f", "#69c69d", "#79addc", "#e6b25c", "#bc9be0", "#a69e92"},
				[5]string{"#2d2925", "#37322d", "#423c36", "#49433b", "#61594e"},
				[9]string{"#392223", "#48292a", "#573132", "#f4a4aa", "#bc303c", "#ca3a46", "#a12530", "#217e58", "#196446"},
				.48, "#e07b4f", .17, "#e07b4f", .82,
			},
		),
		makeAccentSpec(core.AccentMono,
			rawPalette{
				[9]string{"#f6f6f7", "#ededf0", "#ffffff", "#f2f2f5", "#e7e7ec", "#ffffff", "#ececef", "#dedee3", "#c4c4cc"},
				[11]string{"#141518", "#595c66", "#8b8f9b", "#1f2228", "#323640", "#111317", "#ffffff", "#235ea6", "#16794b", "#94590a", "#be2436"},
				[6]string{"#235ea6", "#16794b", "#c26d0a", "#6d4aa6", "#be2436", "#6b7280"},
				[5]string{"#ffffff", "#f7f7f9", "#efeff3", "#dcdde4", "#c4c6d0"},
				[9]string{"#fff6f7", "#fee9ec", "#fdd8dd", "#ae1f30", "#be2436", "#a31c2c", "#891624", "#16794b", "#0f5434"},
				.36, "#141518", .08, "#2563eb", .72,
			},
			rawPalette{
				[9]string{"#17181b", "#101114", "#202227", "#292c33", "#333740", "#272a30", "#2a2d34", "#393d46", "#525763"},
				[11]string{"#f2f3f5", "#a3a7b0", "#717682", "#e4e7ec", "#f3f4f7", "#cfd4dd", "#14161a", "#70aef2", "#56cf96", "#edb84d", "#f78c94"},
				[6]string{"#70aef2", "#56cf96", "#edb84d", "#b59be8", "#f78c94", "#9aa0ab"},
				[5]string{"#2a2d34", "#343841", "#3f444f", "#434854", "#596070"},
				[9]string{"#392125", "#49272d", "#592e36", "#fba4ab", "#c22b3d", "#d13648", "#a62131", "#1e8253", "#176842"},
				.48, "#e4e7ec", .13, "#60a5fa", .82,
			},
		),
	}

	activeAccentMu sync.RWMutex
	activeAccentID = core.AccentCobalt
)

func setActiveAccent(accent string) {
	normalized := core.NormalizeAccent(accent)
	activeAccentMu.Lock()
	activeAccentID = normalized
	activeAccentMu.Unlock()
}

func activeAccent() string {
	activeAccentMu.RLock()
	id := activeAccentID
	activeAccentMu.RUnlock()
	return core.NormalizeAccent(id)
}

func studioAccentSpecFor(id string) studioAccentSpec {
	normalized := core.NormalizeAccent(id)
	for _, spec := range studioAccentSpecs {
		if spec.id == normalized {
			return spec
		}
	}
	return studioAccentSpecs[0]
}

func paletteForAccent(accent string, dark bool) paletteColors {
	spec := studioAccentSpecFor(accent)
	if dark {
		return spec.dark
	}
	return spec.light
}
