package pages

import (
	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/components"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/icons/remixicon"
)

type appearanceOption struct {
	value    string
	labelKey string
	icon     func() *ui.SVG
}

var appearanceOptions = []appearanceOption{
	{value: core.ThemeSystem, labelKey: "common.follow_system", icon: remixicon.Monitor},
	{value: core.ThemeLight, labelKey: "common.theme.light", icon: remixicon.Sun},
	{value: core.ThemeDark, labelKey: "common.theme.dark", icon: remixicon.Moon},
}

func themeFromSettings(v core.SettingsResponse) string {
	return effectiveSettingValue(v.Effective.Theme, v.Settings.Theme, normalizeThemeMode)
}

func accentFromSettings(v core.SettingsResponse) string {
	return effectiveSettingValue(v.Effective.Accent, v.Settings.Accent, core.NormalizeAccent)
}

func (s *viewState) syncNativeThemeIfNeeded() {
	mode := normalizeThemeMode(s.themeMode)
	if s.appliedThemeMode == mode {
		return
	}
	if s.applyNativeTheme != nil {
		s.appliedThemeMode = mode
		s.applyNativeTheme(mode)
		return
	}
	if s.win == nil {
		return
	}
	s.appliedThemeMode = mode
	syncNativeTheme(mode)
}

func (s *viewState) themeFor(c *ui.Context) *ui.Theme {
	setActiveAccent(s.accentMode)
	setActiveFontSize(s.fontSizeMode)
	s.syncNativeThemeIfNeeded()
	return resolveStudioTheme(c, s.themeMode)
}

func (s *viewState) loadThemeSettings(v core.SettingsResponse) {
	s.loadAccentSettings(v)
	s.loadFontSizeSettings(v)
	if s.themePersist.saving {
		return
	}
	s.themeMode = themeFromSettings(v)
	s.syncNativeThemeIfNeeded()
}

func (s *viewState) loadAccentSettings(v core.SettingsResponse) {
	if s.accentPersist.saving {
		return
	}
	s.accentMode = accentFromSettings(v)
	setActiveAccent(s.accentMode)
}

func (s *viewState) appearanceSettingRows(c *ui.Context) {
	t := tokens(c)
	selected := normalizeThemeMode(s.themeMode)
	idx := 0
	for i, opt := range appearanceOptions {
		if opt.value == selected {
			idx = i
			break
		}
	}

	ui.Column(c).FillWidth().MinWidth(0).Gap(t.Density.CardGap).Children(func() {
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
			ui.Text(c, tr(c, "common.appearance")).FontWeight(600).FontSize(t.Type.Body).TextColor(t.Color.FgPrimary).Grow(1).MinWidth(0).SingleLine()
			if selected == core.ThemeSystem {
				current := tr(c, "settings.appearance.current_light")
				if c.Theme().Dark {
					current = tr(c, "settings.appearance.current_dark")
				}
				ui.Text(c, current).FontSize(t.Type.Caption).TextColor(t.Color.FgSecondary).SingleLine()
			}
		})

		seg := ui.SegmentedBase(c, &idx, len(appearanceOptions))
		seg.Track.FillWidth().Gap(t.Density.CardGap).AlignItems(ui.Stretch).Label(tr(c, "settings.appearance.mode_label")).
			Children(func() {
				for i, opt := range appearanceOptions {
					s.appearanceOptionTile(c, seg.Segment(i), opt, i == idx)
				}
			}).
			FillEqually()
		if seg.Track.Changed() && idx >= 0 && idx < len(appearanceOptions) {
			s.changeThemeMode(appearanceOptions[idx].value)
		}

		cardDivider(c)
		s.accentColorRow(c)
		cardDivider(c)
		s.fontSizeRow(c)
	})
}

func (s *viewState) appearanceOptionTile(c *ui.Context, item ui.Element, opt appearanceOption, active bool) {
	t := tokens(c)
	optLabel := tr(c, opt.labelKey)
	bg := t.Color.Sunken
	border := t.Color.BorderSubtle
	if c.Preferences().HighContrast {
		border = t.Color.BorderDefault
	}
	if active {
		bg = t.Color.Surface
		if c.Theme().Dark {
			bg = t.Color.Elevated
		}
		border = t.Color.Accent
	} else if item.Hovered() {
		bg = t.Color.SurfaceHover
		border = t.Color.BorderStrong
	}

	item.MinWidth(0).Padding(t.Density.Row).Radius(t.Radius.Floating).
		Background(bg).Label(optLabel)
	if active {
		applyAccentBorderOverlay(item, t.Color.Accent, t.Radius.Floating)
		applyShadow(item, t.Elevation.XS)
	} else {
		item.Border(1, border)
	}

	iconColor := t.Color.FgSecondary
	if active {
		iconColor = t.Color.FgPrimary
	}

	item.Children(func() {
		ui.Column(c).FillWidth().Gap(t.Density.Row).Children(func() {
			appearancePreviewThumb(c, opt.value, t.Color.BorderDefault)
			ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(6).Padding(0, 2).Children(func() {
				components.Icon(c, opt.icon).Size(14, 14).TextColor(iconColor)
				label := ui.Text(c, optLabel).SingleLine()
				if active {
					label.Bold().TextColor(t.Color.FgPrimary)
				} else {
					label.TextColor(t.Color.FgSecondary)
				}
				ui.Spacer(c)
				checkCircle := ui.Box(c).Size(16, 16).Radius(t.Radius.Full).
					AlignItems(ui.Center).Justify(ui.Center)
				if active {
					checkCircle.Background(t.Color.Accent).Children(func() {
						components.Icon(c, remixicon.Check).Size(10, 10).TextColor(t.Color.FgOnAccent)
					})
				} else {
					checkCircle.Border(1.5, t.Color.BorderStrong)
				}
			})
		})
	})
}

func appearancePreviewThumb(c *ui.Context, mode string, frameBorder ui.Color) {
	ui.Box(c).FillWidth().Height(72).Radius(6).Draw(func(p *ui.Painter, r ui.Rect) {
		drawThemePreview(p, r, mode, frameBorder)
	})
}

func drawThemePreview(p *ui.Painter, r ui.Rect, mode string, frameBorder ui.Color) {
	if r.W <= 2 || r.H <= 2 {
		return
	}
	const thumbRadius float32 = 6
	inner := ui.Rect{X: r.X + 1, Y: r.Y + 1, W: r.W - 2, H: r.H - 2}
	innerRadius := max(1, thumbRadius-1)

	lightPal := paletteForAccent(activeAccent(), false)
	darkPal := paletteForAccent(activeAccent(), true)
	switch normalizeThemeMode(mode) {
	case core.ThemeLight:
		p.Clip(inner, innerRadius, func() { drawStudioMockup(p, r, lightPal) })
		p.Stroke(r, lightPal.border, thumbRadius, 1)
	case core.ThemeDark:
		p.Clip(inner, innerRadius, func() { drawStudioMockup(p, r, darkPal) })
		p.Stroke(r, darkPal.border, thumbRadius, 1)
	default:
		mid := r.W / 2
		leftClip := ui.Rect{X: inner.X, Y: inner.Y, W: mid - 1, H: inner.H}
		rightClip := ui.Rect{X: r.X + mid, Y: inner.Y, W: r.W - mid - 1, H: inner.H}
		p.Clip(inner, innerRadius, func() {
			p.Clip(leftClip, 0, func() { drawStudioMockup(p, r, lightPal) })
			p.Clip(rightClip, 0, func() { drawStudioMockup(p, r, darkPal) })
			p.Fill(ui.Rect{X: r.X + mid - 0.5, Y: inner.Y, W: 1, H: inner.H}, frameBorder, 0)
		})
		p.Stroke(r, frameBorder, thumbRadius, 1)
	}
}

func drawStudioMockup(p *ui.Painter, r ui.Rect, pal paletteColors) {
	p.Fill(r, pal.background, 0)

	sideW := max(28, r.W*0.24)
	p.Fill(ui.Rect{X: r.X, Y: r.Y, W: sideW, H: r.H}, pal.sunken, 0)
	p.Fill(ui.Rect{X: r.X + sideW, Y: r.Y, W: 1, H: r.H}, pal.border, 0)

	for i := range 3 {
		p.Fill(ui.Rect{X: r.X + 7 + float32(i)*6, Y: r.Y + 7, W: 3.5, H: 3.5}, pal.borderStrong, 1.75)
	}

	navY := r.Y + 17
	p.Fill(ui.Rect{X: r.X + 6, Y: navY, W: sideW - 12, H: 8}, pal.accent, 3)
	p.Fill(ui.Rect{X: r.X + 6, Y: navY + 13, W: (sideW - 14) * 0.85, H: 4}, pal.borderStrong, 2)
	p.Fill(ui.Rect{X: r.X + 6, Y: navY + 21, W: (sideW - 14) * 0.70, H: 4}, pal.borderStrong, 2)

	contentX := r.X + sideW + 1
	contentW := r.W - sideW - 1
	const pad float32 = 8
	cx := contentX + pad
	cw := contentW - 2*pad
	if cw <= 16 {
		return
	}

	p.Fill(ui.Rect{X: cx, Y: r.Y + 7, W: min(44, cw*0.32), H: 4.5}, pal.text.Alpha(.82), 2)

	cardY := r.Y + 16
	const cardH float32 = 24
	cardRect := ui.Rect{X: cx, Y: cardY, W: cw, H: cardH}
	p.Fill(cardRect, pal.surface, 5)
	p.Stroke(cardRect, pal.border, 5, 1)
	p.Fill(ui.Rect{X: cx + 7, Y: cardY + 6, W: cw * 0.42, H: 4}, pal.text.Alpha(.75), 2)
	p.Fill(ui.Rect{X: cx + 7, Y: cardY + 14, W: cw * 0.56, H: 3}, pal.muted.Alpha(.55), 1.5)
	p.Fill(ui.Rect{X: cx + cw - 24, Y: cardY + 7, W: 17, H: 10}, pal.accent, 4)

	kpiY := cardY + cardH + 5
	kpiH := r.Y + r.H - pad - kpiY
	kpiW := (cw - 6) / 2
	if kpiH < 12 || kpiW <= 10 {
		return
	}
	for i, dotColor := range [2]ui.Color{pal.info, pal.success} {
		kx := cx + float32(i)*(kpiW+6)
		kpiRect := ui.Rect{X: kx, Y: kpiY, W: kpiW, H: kpiH}
		p.Fill(kpiRect, pal.surface, 4)
		p.Stroke(kpiRect, pal.border, 4, 1)
		p.Fill(ui.Rect{X: kx + 6, Y: kpiY + 5, W: 4, H: 4}, dotColor, 2)
		p.Fill(ui.Rect{X: kx + 13, Y: kpiY + 5.5, W: max(8, kpiW*0.38), H: 3}, pal.muted.Alpha(.55), 1.5)
		p.Fill(ui.Rect{X: kx + 6, Y: kpiY + 12, W: max(12, kpiW*0.52), H: 4}, pal.text.Alpha(.75), 2)
	}
}

func (s *viewState) accentColorRow(c *ui.Context) {
	t := tokens(c)
	selected := core.NormalizeAccent(s.accentMode)
	spec := studioAccentSpecFor(selected)
	dark := c.Theme().Dark
	rimAlpha := float32(.12)
	if dark {
		rimAlpha = .20
	}
	rim := t.Color.FgPrimary.Alpha(rimAlpha)

	ui.Row(c).FillWidth().AlignItems(ui.Center).Wrap().Gap(t.Density.Row).Padding(t.Density.Tight, 0, 0, 0).Children(func() {
		ui.Column(c).Grow(1).MinWidth(140).Gap(2).Children(func() {
			ui.Text(c, tr(c, "settings.appearance.accent_label")).FontSize(t.Type.Body).TextColor(t.Color.FgPrimary)
			ui.Text(c, tr(c, spec.labelKey)).FontSize(t.Type.Caption).TextColor(t.Color.FgSecondary)
		})

		chosen := selected
		studioTooltipGroup(c, ui.Box(c), func() {
			ui.RadioGroup(c, func() {
				for _, candidate := range studioAccentSpecs {
					candidate := candidate
					active := candidate.id == chosen
					swatchColor := candidate.light.accent
					if dark {
						swatchColor = candidate.dark.accent
					}
					label := tr(c, candidate.labelKey)

					ring := ui.RadioBase(c.Key("accent-"+candidate.id), &chosen, candidate.id).Size(30, 30).Radius(t.Radius.Full).
						AlignItems(ui.Center).Justify(ui.Center).Label(label)
					switch {
					case active:
						ring.Border(2, swatchColor).Background(t.Color.Surface)
					case ring.Hovered():
						ring.Border(2, t.Color.BorderStrong)
					default:
						ring.Border(2, ui.Color{})
					}
					ring.Children(func() {
						ui.Box(c).Size(22, 22).Radius(t.Radius.Full).Background(swatchColor).Border(1, rim)
					})
					studioTooltip(c, ring, label)
				}
			}).Row().AlignItems(ui.Center).Gap(6).Label(tr(c, "settings.appearance.accent_label"))
		})
		if chosen != selected {
			s.changeAccentMode(chosen)
		}
	})
}

func (s *viewState) changeThemeMode(mode string) {
	next := normalizeThemeMode(mode)
	if next == normalizeThemeMode(s.themeMode) {
		return
	}
	s.themeMode = next
	s.syncNativeThemeIfNeeded()
	s.themePersist.persist(s, settingPersistSpec[string]{
		key:           "theme",
		value:         next,
		clearSettings: true,
		commit: func(saved core.SettingsResponse) {
			s.settings.Settings.Theme = saved.Settings.Theme
			s.settings.Effective.Theme = themeFromSettings(saved)
		},
		apply: func(resp core.SettingsResponse) {
			s.themeMode = themeFromSettings(resp)
			s.syncNativeThemeIfNeeded()
		},
		rollback: func(*core.SettingsResponse, string) {
			s.themeMode = themeFromSettings(s.settings)
			s.syncNativeThemeIfNeeded()
		},
	})
}

func (s *viewState) changeAccentMode(accent string) {
	next := core.NormalizeAccent(accent)
	if next == core.NormalizeAccent(s.accentMode) {
		return
	}
	s.accentMode = next
	setActiveAccent(next)
	s.accentPersist.persist(s, settingPersistSpec[string]{
		key:           "accent",
		value:         next,
		clearSettings: true,
		commit: func(saved core.SettingsResponse) {
			s.settings.Settings.Accent = saved.Settings.Accent
			s.settings.Effective.Accent = accentFromSettings(saved)
		},
		apply: func(resp core.SettingsResponse) {
			s.accentMode = accentFromSettings(resp)
			setActiveAccent(s.accentMode)
		},
		rollback: func(*core.SettingsResponse, string) {
			s.accentMode = accentFromSettings(s.settings)
			setActiveAccent(s.accentMode)
		},
	})
}
