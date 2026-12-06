package pages

import (
	"strings"
	"sync"

	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/components"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/l10n"
)

const (
	mainFontSizeFactor = float32(0.96)
	fontSizeStepScale  = (14.0/(13.0*mainFontSizeFactor) - 1.0) / 2.0
)

type studioFontSizeSpec struct {
	id       string
	labelKey string
	scale    float32
}

var (
	studioFontSizeSpecs = []studioFontSizeSpec{
		{id: core.FontSizeSmaller, labelKey: "settings.appearance.font_size.smaller", scale: 1 - 2*fontSizeStepScale},
		{id: core.FontSizeSmall, labelKey: "settings.appearance.font_size.small", scale: 1 - fontSizeStepScale},
		{id: core.FontSizeDefault, labelKey: "common.default", scale: 1},
		{id: core.FontSizeLarge, labelKey: "settings.appearance.font_size.large", scale: 1 + fontSizeStepScale},
		{id: core.FontSizeLarger, labelKey: "settings.appearance.font_size.larger", scale: 1 + 2*fontSizeStepScale},
	}

	activeFontSizeMu sync.RWMutex
	activeFontSizeID = core.FontSizeDefault

	languageOptions = []struct{ value, labelKey string }{
		{core.LanguageSystem, "common.follow_system"},
		{core.LanguageEn, "settings.language.en"},
		{core.LanguageZhHans, "settings.language.zh_hans"},
	}

	downloadSourceOptions = []struct{ value, label string }{
		{core.DownloadSourceModelScope, "ModelScope"},
		{core.DownloadSourceHuggingFace, "Hugging Face"},
	}
)

func setActiveFontSize(size string) {
	normalized := core.NormalizeFontSize(size)
	activeFontSizeMu.Lock()
	activeFontSizeID = normalized
	activeFontSizeMu.Unlock()
}

func activeFontSize() string {
	activeFontSizeMu.RLock()
	id := activeFontSizeID
	activeFontSizeMu.RUnlock()
	return core.NormalizeFontSize(id)
}

func studioFontSizeSpecFor(id string) studioFontSizeSpec {
	normalized := core.NormalizeFontSize(id)
	for _, spec := range studioFontSizeSpecs {
		if spec.id == normalized {
			return spec
		}
	}
	return studioFontSizeSpecs[2]
}

func applyStudioFontSize(paletteFontSize float32) float32 {
	return paletteFontSize * mainFontSizeFactor * studioFontSizeSpecFor(activeFontSize()).scale
}

func fontSizeFromSettings(v core.SettingsResponse) string {
	return effectiveSettingValue(v.Effective.FontSize, v.Settings.FontSize, core.NormalizeFontSize)
}

func (s *viewState) loadFontSizeSettings(v core.SettingsResponse) {
	if s.fontSizePersist.saving {
		return
	}
	s.fontSizeMode = fontSizeFromSettings(v)
	setActiveFontSize(s.fontSizeMode)
}

func (s *viewState) fontSizeRow(c *ui.Context) {
	t := tokens(c)
	selected := core.NormalizeFontSize(s.fontSizeMode)
	chosen := selected
	fieldLabel := tr(c, "settings.appearance.font_size_label")
	options := make([]components.NativeSelectOption[string], len(studioFontSizeSpecs))
	for i, spec := range studioFontSizeSpecs {
		options[i] = components.NativeSelectOption[string]{Value: spec.id, Label: tr(c, spec.labelKey)}
	}
	ui.Row(c).FillWidth().AlignItems(ui.Center).Wrap().Gap(t.Density.Row).Padding(t.Density.Tight, 0, 0, 0).Children(func() {
		ui.Text(c, fieldLabel).FontSize(t.Type.Body).TextColor(t.Color.FgPrimary).Grow(1).MinWidth(120).SingleLine()
		segmentedControl(c, fieldLabel, &chosen, options)
		if chosen != selected {
			s.changeFontSizeMode(chosen)
		}
	})
}

func (s *viewState) changeFontSizeMode(size string) {
	next := core.NormalizeFontSize(size)
	if next == core.NormalizeFontSize(s.fontSizeMode) {
		return
	}
	s.fontSizeMode = next
	setActiveFontSize(next)
	if s.win != nil {
		s.win.Invalidate()
	}
	s.fontSizePersist.persist(s, settingPersistSpec[string]{
		key:           "font_size",
		value:         next,
		clearSettings: true,
		commit: func(saved core.SettingsResponse) {
			s.settings.Settings.FontSize = saved.Settings.FontSize
			s.settings.Effective.FontSize = fontSizeFromSettings(saved)
		},
		apply: func(resp core.SettingsResponse) {
			s.fontSizeMode = fontSizeFromSettings(resp)
			setActiveFontSize(s.fontSizeMode)
		},
		rollback: func(*core.SettingsResponse, string) {
			s.fontSizeMode = fontSizeFromSettings(s.settings)
			setActiveFontSize(s.fontSizeMode)
		},
	})
}

func normalizeLanguageMode(mode string) string { return core.NormalizeLanguage(mode) }

func languageFromSettings(v core.SettingsResponse) string {
	return effectiveSettingValue(v.Effective.Language, v.Settings.Language, normalizeLanguageMode)
}

func (s *viewState) syncNativeLocaleIfNeeded() {
	mode := normalizeLanguageMode(s.languageMode)
	if s.appliedLanguageMode == mode {
		return
	}
	if s.applyNativeLocale != nil {
		s.appliedLanguageMode = mode
		s.applyNativeLocale(mode)
		return
	}
	if s.win == nil {
		return
	}
	s.appliedLanguageMode = mode
	syncNativeLocale(mode)
}

func (s *viewState) loadLanguageSettings(v core.SettingsResponse) {
	if s.languagePersist.saving {
		return
	}
	s.languageMode = languageFromSettings(v)
	s.syncNativeLocaleIfNeeded()
}

func (s *viewState) languageSettingRow(c *ui.Context) {
	selected := normalizeLanguageMode(s.languageMode)
	idx := 0
	options := make([]components.NativeSelectOption[int], len(languageOptions))
	for i, opt := range languageOptions {
		if opt.value == selected {
			idx = i
		}
		options[i] = components.NativeSelectOption[int]{Label: tr(c, opt.labelKey), Value: i}
	}
	desc := ""
	if selected == core.LanguageSystem {
		desc = trf(c, "settings.language.current", "language", l10n.ResolvedLanguageName(contextLocale(c)))
	}
	prev := idx
	t := tokens(c)
	ui.Row(c).FillWidth().Wrap().AlignItems(ui.Center).Gap(t.Density.Section).Children(func() {
		ui.Column(c).Grow(1).MinWidth(180).Gap(t.Density.Hairline).Children(func() {
			balancedText(c, tr(c, "settings.language.heading")).FontWeight(600).FontSize(t.Type.Body).TextColor(t.Color.FgPrimary)
			ui.Box(c).FillWidth().MinHeight(captionLineHeight(c)).Children(func() {
				if desc != "" {
					prettyText(c, desc).FontSize(t.Type.Caption).TextColor(t.Color.FgSecondary)
				}
			})
		})
		ui.Row(c).Shrink(0).AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
			segmentedControl(c, tr(c, "settings.language.label"), &idx, options)
		})
	})
	if idx != prev && idx >= 0 && idx < len(languageOptions) {
		s.changeLanguageMode(languageOptions[idx].value)
	}
}

func (s *viewState) changeLanguageMode(mode string) {
	next := normalizeLanguageMode(mode)
	if next == normalizeLanguageMode(s.languageMode) {
		return
	}
	s.languageMode = next
	s.syncNativeLocaleIfNeeded()
	s.languagePersist.persist(s, settingPersistSpec[string]{
		key:           "language",
		value:         next,
		clearSettings: true,
		commit: func(saved core.SettingsResponse) {
			s.settings.Settings.Language = saved.Settings.Language
			s.settings.Effective.Language = languageFromSettings(saved)
		},
		apply: func(resp core.SettingsResponse) {
			s.languageMode = languageFromSettings(resp)
			s.syncNativeLocaleIfNeeded()
		},
		rollback: func(*core.SettingsResponse, string) {
			s.languageMode = languageFromSettings(s.settings)
			s.syncNativeLocaleIfNeeded()
		},
	})
}

func downloadSourceFromSettings(v core.SettingsResponse) string {
	return effectiveSettingValue(v.Effective.DownloadSource, v.Settings.DownloadSource, core.NormalizeDownloadSource)
}

func (s *viewState) effectiveDownloadSource() string {
	if strings.TrimSpace(s.downloadSource) != "" {
		return core.NormalizeDownloadSource(s.downloadSource)
	}
	return downloadSourceFromSettings(s.settings)
}

func (s *viewState) syncDefaultDownloadSource(source string) {
	s.downloadSource = source
	if s.downloadsUI != nil && !s.downloadsUI.sourceCustomized {
		s.downloadsUI.applyDefaultModelSource(source)
	}
}

func (s *viewState) loadDownloadSourceSettings(v core.SettingsResponse) {
	if s.downloadSourcePersist.saving {
		return
	}
	s.syncDefaultDownloadSource(downloadSourceFromSettings(v))
}

func (s *viewState) downloadSourceSettingRow(c *ui.Context) {
	selected := s.effectiveDownloadSource()
	idx := 0
	options := make([]components.NativeSelectOption[int], len(downloadSourceOptions))
	for i, opt := range downloadSourceOptions {
		if opt.value == selected {
			idx = i
		}
		options[i] = components.NativeSelectOption[int]{Label: opt.label, Value: i}
	}
	prev := idx
	cardSettingRow(c, tr(c, "settings.download_source.heading"), tr(c, "settings.download_source.description"), func() {
		segmentedControl(c, tr(c, "settings.download_source.label"), &idx, options)
	})
	if idx != prev && idx >= 0 && idx < len(downloadSourceOptions) {
		s.changeDownloadSource(downloadSourceOptions[idx].value)
	}
}

func (s *viewState) changeDownloadSource(source string) {
	next := core.NormalizeDownloadSource(source)
	if next == s.effectiveDownloadSource() {
		return
	}
	s.downloadSource = next
	if s.downloadsUI != nil {
		s.downloadsUI.applyDefaultModelSource(next)
	}
	s.downloadSourcePersist.persist(s, settingPersistSpec[string]{
		key:           "download_source",
		value:         next,
		clearSettings: true,
		commit: func(saved core.SettingsResponse) {
			s.settings.Settings.DownloadSource = saved.Settings.DownloadSource
			s.settings.Effective.DownloadSource = downloadSourceFromSettings(saved)
		},
		apply: func(resp core.SettingsResponse) {
			s.syncDefaultDownloadSource(downloadSourceFromSettings(resp))
		},
		rollback: func(*core.SettingsResponse, string) {
			s.syncDefaultDownloadSource(downloadSourceFromSettings(s.settings))
		},
	})
}
