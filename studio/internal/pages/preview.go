//go:build ui_debug && !release

package pages

import (
	"context"
	"os"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/components"
	"github.com/oneo-me/onevra/source/shells/sidebar"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/design"
	"inferyard/studio/internal/l10n"
)

type previewSession struct {
	ctx                 context.Context
	state               *viewState
	win                 *mygo.Window
	shell               *sidebar.Shell
	scene               int
	accentMode          string
	fontSizeMode        string
	themeMode           int
	appliedThemeMode    int
	languageMode        int
	appliedLanguageMode int
	lastLocale          string
	generation          int
	noticeKey           string
	failNext            bool
	serial              int
	clock               time.Duration
	lastTick            time.Time
	jobs                []previewEvent
	details             map[string]*core.RunTaskDetail
	indexes             map[string]*core.ReportIndex
	reportReadFailed    bool
	speedFailureStage   string
	speedFailure        *core.ApiError
	speedMissingTiming  bool
	local               *previewLocalTask
	polystrataReqs      map[string]core.PolystrataSetupRequest
	polystrataModelReqs map[string]core.PolystrataModelRequest
	dsInput             string
	dsSwitch            bool
	dsCheck             bool
	chat                *previewChatState
}

func NewPreview(ctx context.Context) {
	ctx, cancel := context.WithCancel(ctx)
	p := newPreviewSession(ctx)
	shell := sidebar.NewShell(p.shellOptions())
	p.shell, p.win, p.state.shell, p.state.win = shell, shell.Window(), shell, shell.Window()
	offHide := p.win.OnHide(func() {
		if p.state != nil && p.state.openedReport != nil {
			p.state.openedReport.releaseSVGStage()
		}
	})
	offShow := p.win.OnShow(func() {
		if p.state != nil && p.state.selected == "reports" && p.state.openedReport != nil {
			p.win.Invalidate()
		}
	})
	offClose := p.win.OnClose(func(e *mygo.CloseEvent) {
		if p.state != nil {
			p.state.handleWindowClose(e)
		}
	})
	p.win.OnClosed(func() {
		offHide()
		offShow()
		offClose()
		setActiveAccent(core.AccentCobalt)
		setActiveFontSize(core.FontSizeDefault)
		if p.state != nil {
			p.state.closeOpenedReport()
		}
		cancel()
	})
	go p.runClock()
}

func newPreviewSession(ctx context.Context) *previewSession {
	p := &previewSession{ctx: ctx, accentMode: core.AccentCobalt, fontSizeMode: core.FontSizeDefault, dsInput: "http://127.0.0.1:48857", dsSwitch: true, dsCheck: true}
	if want := os.Getenv("INFERYARD_DEBUG_SCENE"); want != "" {
		for i, scene := range previewScenes {
			if scene.labelKey == want || scene.labelKey == "preview.scene."+want {
				p.loadScene(i)
				return p
			}
		}
	}
	p.loadScene(0)
	return p
}

var (
	previewThemes    = [3]string{core.ThemeSystem, core.ThemeLight, core.ThemeDark}
	previewLanguages = [3]string{core.LanguageSystem, core.LanguageEn, core.LanguageZhHans}
)

func previewThemeModeString(mode int) string {
	if mode == 1 || mode == 2 {
		return previewThemes[mode]
	}
	return core.ThemeSystem
}

func previewThemeModeIndex(mode string) int {
	switch normalizeThemeMode(mode) {
	case core.ThemeLight:
		return 1
	case core.ThemeDark:
		return 2
	default:
		return 0
	}
}

func previewLanguageModeString(mode int) string {
	if mode == 1 || mode == 2 {
		return previewLanguages[mode]
	}
	return core.LanguageSystem
}

func previewLanguageModeIndex(mode string) int {
	switch normalizeLanguageMode(mode) {
	case core.LanguageEn:
		return 1
	case core.LanguageZhHans:
		return 2
	default:
		return 0
	}
}

func previewThemeOptions(c *ui.Context) []components.NativeSelectOption[int] {
	return []components.NativeSelectOption[int]{
		{Label: tr(c, "preview.theme.system"), Value: 0},
		{Label: tr(c, "common.theme.light"), Value: 1},
		{Label: tr(c, "common.theme.dark"), Value: 2},
	}
}

func (p *previewSession) syncStateTheme() {
	if p.state == nil {
		return
	}
	mode := previewThemeModeString(p.themeMode)
	p.state.themeMode, p.state.appliedThemeMode, p.state.settings.Settings.Theme, p.state.settings.Effective.Theme = mode, mode, mode, mode
}

func (p *previewSession) syncNativeTheme() {
	if p.win != nil && p.appliedThemeMode != p.themeMode {
		p.appliedThemeMode = p.themeMode
		syncNativeTheme(previewThemeModeString(p.themeMode))
	}
}

func (p *previewSession) syncStateLanguage() {
	if p.state == nil {
		return
	}
	mode := previewLanguageModeString(p.languageMode)
	p.state.languageMode, p.state.appliedLanguageMode, p.state.settings.Settings.Language, p.state.settings.Effective.Language = mode, mode, mode, mode
}

func (p *previewSession) syncNativeLanguage() {
	if p.win != nil && p.appliedLanguageMode != p.languageMode {
		p.appliedLanguageMode = p.languageMode
		syncNativeLocale(previewLanguageModeString(p.languageMode))
	}
}

func (p *previewSession) syncStateAccent() {
	accent := core.NormalizeAccent(p.accentMode)
	p.accentMode = accent
	setActiveAccent(accent)
	if p.state != nil {
		p.state.accentMode, p.state.settings.Settings.Accent, p.state.settings.Effective.Accent = accent, accent, accent
	}
}

func (p *previewSession) selectAccent(accent string) {
	p.accentMode = core.NormalizeAccent(accent)
	p.syncStateAccent()
}

func (p *previewSession) syncStateFontSize() {
	size := core.NormalizeFontSize(p.fontSizeMode)
	p.fontSizeMode = size
	setActiveFontSize(size)
	if p.state != nil {
		p.state.fontSizeMode, p.state.settings.Settings.FontSize, p.state.settings.Effective.FontSize = size, size, size
	}
}

func (p *previewSession) themeFor(c *ui.Context) *ui.Theme {
	p.syncStateAccent()
	p.syncStateFontSize()
	design.SetWindowAccent(c, p.accentMode)
	design.SetWindowFontSize(c, p.fontSizeMode)
	p.syncStateTheme()
	p.syncNativeTheme()
	p.syncStateLanguage()
	p.syncNativeLanguage()
	if loc := contextLocale(c); loc != "" && loc != p.lastLocale {
		p.lastLocale = loc
		p.reapplyPreviewLocale(loc)
	}
	return resolveStudioTheme(c, previewThemeModeString(p.themeMode))
}

func (p *previewSession) shellOptions() sidebar.ShellOptions {
	options := pageShellOptions(l10n.TR("app.title.preview"), "", p.left, p.content)
	options.Theme = p.themeFor
	options.LeftHeader = func(c *ui.Context) { p.state.shellLeftHeader(c) }
	options.ContentTitle = func(c *ui.Context) {
		previewTag := func(c *ui.Context) {
			ui.Text(c, tr(c, "preview.content_title")).FontSize(tokens(c).Type.Caption).SingleLine().TextColor(stateColor(c, stateWarning))
		}
		if p.state != nil && p.state.selected == "design_system" {
			p.state.renderShellContentTitle(c, pageHeaderSpec{title: tr(c, "preview.ds.title")}, previewTag)
			return
		}
		if p.previewChatSelected() {
			p.state.renderShellContentTitle(c, p.chatHeaderSpec(c), previewTag)
			return
		}
		p.state.shellContentTitle(c, previewTag)
	}
	return options
}

func (p *previewSession) loadScene(index int) {
	if p.state != nil {
		p.state.closeOpenedReport()
	}
	p.scene, p.noticeKey, p.lastLocale = index, "", ""
	p.generation++
	p.jobs, p.clock, p.lastTick = nil, 0, time.Now()
	p.failNext, p.reportReadFailed, p.serial, p.speedMissingTiming = false, false, 0, false
	p.speedFailureStage, p.speedFailure, p.local = "", nil, nil
	p.details, p.indexes = map[string]*core.RunTaskDetail{}, map[string]*core.ReportIndex{}
	p.polystrataReqs, p.polystrataModelReqs = nil, nil
	p.chat = nil
	s := previewBase(p.ctx)
	s.preview, s.shell, s.win, s.shareCardSink = p, p.shell, p.win, previewNoopShareCardSink{}
	p.state = s
	previewScenes[index].apply(s)
	p.initChatForScene(previewScenes[index].labelKey)
	p.seedNodeActions()
	p.syncStateAccent()
	p.syncStateFontSize()
	p.syncStateTheme()
	p.syncStateLanguage()
	p.activateScene()
}

func previewSelectField[T comparable](c *ui.Context, fieldLabel, listAria string, maxH float32, selected *T, currentLabel string, items []components.NativeSelectOption[T]) bool {
	changed := false
	ui.Field(c, fieldLabel, func() {
		choice := studioSelect(c, selected)
		choice.Trigger.FillWidth().MinWidth(0).Label(fieldLabel).Value(currentLabel).Children(func() { ui.Text(c, currentLabel).MinWidth(0).SingleLine() })
		choice.Popup(func(ui.Element) {
			render := func() {
				for _, item := range items {
					choice.Item(item.Value).Label(item.Label).Children(func() { ui.Text(c, item.Label).SingleLine() })
				}
			}
			if listAria != "" {
				components.ScrollView(c, components.ScrollViewOptions{}).Label(listAria).MaxHeight(maxH).Children(render)
			} else {
				render()
			}
		})
		changed = choice.Trigger.Changed()
	})
	return changed
}

func (p *previewSession) left(c *ui.Context) {
	t := tokens(c)
	ui.Column(c.Key(p.generation)).Lang(uiLang(c)).Fill().MinWidth(0).Children(func() {
		ui.Column(c).FillWidth().Shrink(0).Children(func() { p.state.renderLeftNav(c, false) })
		ui.Box(c).FillWidth().Height(1).Shrink(0).Background(t.Color.BorderSubtle)
		ui.Column(c).FillWidth().Shrink(0).Padding(t.Density.Row, t.Density.Stack, t.Density.Tight, t.Density.Stack).Gap(t.Density.Tight).Children(func() {
			ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
				heading(c, tr(c, "preview.sidebar.heading"), 2).Grow(1)
				inlineButton(c, components.ButtonSecondary, tr(c, "preview.scene.reset")).OnClick(func() { p.loadScene(p.scene) })
			})
			sceneOpts := make([]components.NativeSelectOption[int], len(previewScenes))
			for i, sc := range previewScenes {
				sceneOpts[i] = components.NativeSelectOption[int]{Value: i, Label: tr(c, sc.labelKey)}
			}
			if previewSelectField(c, tr(c, "preview.scene.label"), tr(c, "preview.scene.list_aria"), 280, &p.scene, tr(c, previewScenes[p.scene].labelKey), sceneOpts) {
				p.loadScene(p.scene)
			}
		})
		ui.Scroll(c).Grow(1).MinHeight(0).FillWidth().Children(func() {
			ui.Column(c).FillWidth().Padding(t.Density.Tight, t.Density.Stack, t.Density.Stack, t.Density.Stack).Gap(t.Density.Row).Children(func() {
				components.Checkbox(c, &p.failNext, tr(c, "preview.toggle.fail_next"))
				if p.state.speed != nil && (p.state.speed.selected || p.state.speed.current != nil) {
					components.Checkbox(c, &p.speedMissingTiming, tr(c, "preview.toggle.speed_missing_timing"))
				}
				accentIdx := 0
				accSpecs := studioAccentSpecs()
				accentOpts := make([]components.NativeSelectOption[int], len(accSpecs))
				for i, spec := range accSpecs {
					accentOpts[i] = components.NativeSelectOption[int]{Value: i, Label: tr(c, spec.LabelKey)}
					if spec.ID == core.NormalizeAccent(p.accentMode) {
						accentIdx = i
					}
				}
				if previewSelectField(c, tr(c, "settings.appearance.accent_label"), tr(c, "preview.palette.list_aria"), 220, &accentIdx, accentOpts[accentIdx].Label, accentOpts) && accentIdx >= 0 && accentIdx < len(accSpecs) {
					p.selectAccent(accSpecs[accentIdx].ID)
				}
				if button(c, tr(c, "preview.ds.open_button")).Clicked() {
					p.openDesignSystemScene()
				}
				prevTheme := p.themeMode
				previewCompactSegmentedField(c, tr(c, "preview.theme.label"), &p.themeMode, previewThemeOptions(c))
				if p.themeMode != prevTheme {
					p.syncStateTheme()
					p.syncNativeTheme()
				}
				chosenFont := core.NormalizeFontSize(p.fontSizeMode)
				fontSpecs := studioFontSizeSpecs()
				fontOpts := make([]components.NativeSelectOption[string], len(fontSpecs))
				for i, spec := range fontSpecs {
					fontOpts[i] = components.NativeSelectOption[string]{Value: spec.ID, Label: tr(c, spec.LabelKey)}
				}
				if previewSelectField(c, tr(c, "settings.appearance.font_size_label"), "", 0, &chosenFont, tr(c, studioFontSizeSpecFor(chosenFont).LabelKey), fontOpts) && chosenFont != p.fontSizeMode {
					p.fontSizeMode = chosenFont
					p.syncStateFontSize()
					if p.win != nil {
						p.win.Invalidate()
					}
				}
				prevLang := p.languageMode
				previewCompactSegmentedField(c, tr(c, "preview.language.label"), &p.languageMode, []components.NativeSelectOption[int]{
					{Label: tr(c, "preview.theme.system"), Value: 0},
					{Label: tr(c, "settings.language.en"), Value: 1},
					{Label: tr(c, "settings.language.zh_hans"), Value: 2},
				})
				if p.languageMode != prevLang {
					p.syncStateLanguage()
					p.syncNativeLanguage()
					p.reapplyPreviewLocale(l10n.LocaleForSetting(previewLanguageModeString(p.languageMode)))
				}
				prettyText(c, tr(c, "preview.mode_caption")).TextColor(c.Theme().TextMuted)
				if p.noticeKey != "" {
					prettyText(c, tr(c, p.noticeKey)).Role(ui.RoleStatus).TextColor(stateColor(c, stateWarning))
				}
			})
		})
	})
}

func (p *previewSession) content(c *ui.Context) {
	if p.state != nil && p.state.selected == "design_system" {
		ui.Column(c.Key(p.generation)).Lang(uiLang(c)).Fill().Children(func() { p.designSystemView(c) })
		return
	}
	if p.previewChatSelected() {
		ui.Column(c.Key(p.generation)).Lang(uiLang(c)).Fill().Children(func() { p.chatView(c) })
		return
	}
	ui.Column(c.Key(p.generation)).Lang(uiLang(c)).Fill().Children(func() { p.state.contentView(c) })
}

func (p *previewSession) showNotice() {
	p.noticeKey = "preview.notice.unsupported"
	p.state.failure = &core.ApiError{Code: "preview_unsupported", Message: l10n.TR("preview.notice.unsupported")}
}

func previewCompactSegmentedField[T comparable](c *ui.Context, name string, selected *T, options []components.NativeSelectOption[T]) {
	if len(options) == 0 {
		return
	}
	t, idx := tokens(c), 0
	for i, option := range options {
		if option.Value == *selected {
			idx = i
			break
		}
	}
	ui.Field(c, name, func() {
		seg := ui.SegmentedBase(c, &idx, len(options))
		trackR, trackPad := t.Radius.Floating, t.Density.Tight
		itemR := concentricRadius(trackR, trackPad)
		seg.Track.FillWidth().AlignItems(ui.Center).Gap(2).Padding(trackPad).Radius(trackR).Background(t.Color.Sunken).Border(1, t.Color.BorderSubtle).Label(name).Children(func() {
			for i, option := range options {
				active := i == idx
				item := seg.Segment(i).Grow(1).MinWidth(0).AlignItems(ui.Center).Justify(ui.Center).Padding(t.Density.Tight, t.Density.Tight).Radius(itemR).Label(option.Label).Disabled(option.Disabled)
				if active {
					border := t.Color.BorderSubtle
					if c.Preferences().HighContrast {
						border = t.Color.Accent
					}
					applyShadow(item.Background(t.Color.Surface).Border(1, border), t.Elevation.XS)
				} else if item.Hovered() && !option.Disabled {
					item.Background(t.Color.Surface.Alpha(.6))
				}
				item.Children(func() {
					label := ui.Text(c, option.Label).FontSize(t.Type.Caption).SingleLine()
					if active {
						label.Bold().TextColor(t.Color.FgPrimary)
					} else {
						label.TextColor(t.Color.FgSecondary)
					}
				})
			}
		})
		if seg.Track.Changed() && idx >= 0 && idx < len(options) && !options[idx].Disabled {
			*selected = options[idx].Value
		}
	})
}
