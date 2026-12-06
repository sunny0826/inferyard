package core

import (
	"encoding/json"
	"path/filepath"
	"strings"

	"inferyard/studio/internal/l10n"
)

func (s *Service) allModelsRoots(u UserSettings) []string {
	return activeModelRoots(u, s.paths)
}

func modelsRootCLIArgs(roots []string) []string {
	args := make([]string, 0, len(roots)*2)
	for _, root := range roots {
		args = append(args, "--models-root", root)
	}
	return args
}

func normalizeExtraModelsRoots(primary *string, raw []string) ([]string, *ApiError) {
	if raw == nil {
		return nil, Err("invalid_request")
	}
	primaryKey := cleanOrCanonical(str(primary))
	seen := map[string]bool{}
	out := make([]string, 0, len(raw))
	for _, item := range raw {
		trimmed := strings.TrimSpace(item)
		if trimmed == "" || !filepath.IsAbs(trimmed) || strings.ContainsRune(trimmed, 0) {
			return nil, Err("invalid_request")
		}
		clean := filepath.Clean(trimmed)
		key := cleanOrCanonical(clean)
		if key == primaryKey || seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, clean)
	}
	if len(out) == 0 {
		return nil, nil
	}
	return out, nil
}

func parseThemeSetting(raw string) (string, bool) {
	switch strings.TrimSpace(raw) {
	case "", ThemeSystem:
		return ThemeSystem, true
	case ThemeLight, ThemeDark:
		return strings.TrimSpace(raw), true
	default:
		return "", false
	}
}

func NormalizeTheme(mode string) string {
	if normalized, ok := parseThemeSetting(mode); ok {
		return normalized
	}
	return ThemeSystem
}

func (s *Service) Theme() string { return NormalizeTheme(s.userSettings().Theme) }

func parseAccentSetting(raw string) (string, bool) {
	switch strings.TrimSpace(raw) {
	case "", AccentCobalt:
		return AccentCobalt, true
	case AccentIndigo, AccentTeal, AccentTerracotta, AccentMono:
		return strings.TrimSpace(raw), true
	default:
		return "", false
	}
}

func NormalizeAccent(accent string) string {
	if normalized, ok := parseAccentSetting(accent); ok {
		return normalized
	}
	return AccentCobalt
}

func (s *Service) Accent() string { return NormalizeAccent(s.userSettings().Accent) }

func ParseFontSize(raw string) (string, bool) {
	switch strings.TrimSpace(raw) {
	case "", FontSizeDefault:
		return FontSizeDefault, true
	case FontSizeSmaller, FontSizeSmall, FontSizeLarge, FontSizeLarger:
		return strings.TrimSpace(raw), true
	default:
		return "", false
	}
}

func NormalizeFontSize(raw string) string {
	if normalized, ok := ParseFontSize(raw); ok {
		return normalized
	}
	return FontSizeDefault
}

func (s *Service) FontSize() string { return NormalizeFontSize(s.userSettings().FontSize) }

func isAllowedSettingKey(k string, pathsBound bool) bool {
	switch k {
	case "download_source", "download_proxy", "theme", "accent", "font_size", "language", "reasoning_mode", "minimize_to_tray", "keep_services_on_quit":
		return true
	case "inferyard_path", "workspace_root", "extra_models_roots":
		return !pathsBound
	default:
		return false
	}
}

func NormalizeLanguage(mode string) string { return l10n.NormalizeLanguage(mode) }
func (s *Service) Language() string        { return NormalizeLanguage(s.userSettings().Language) }

func ParseReasoningMode(raw string) (string, bool) {
	switch strings.TrimSpace(raw) {
	case "", ReasoningModeOff:
		return ReasoningModeOff, true
	case ReasoningModeOn:
		return ReasoningModeOn, true
	default:
		return "", false
	}
}

func NormalizeReasoningMode(raw string) string {
	if normalized, ok := ParseReasoningMode(raw); ok {
		return normalized
	}
	return ReasoningModeOff
}

func (s *Service) ReasoningMode() string { return NormalizeReasoningMode(s.userSettings().ReasoningMode) }

func ParseDownloadSource(raw string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", DownloadSourceModelScope:
		return DownloadSourceModelScope, true
	case DownloadSourceHuggingFace:
		return DownloadSourceHuggingFace, true
	default:
		return "", false
	}
}

func NormalizeDownloadSource(raw string) string {
	if normalized, ok := ParseDownloadSource(raw); ok {
		return normalized
	}
	return DownloadSourceModelScope
}

func (s *Service) DownloadSource() string { return NormalizeDownloadSource(s.userSettings().DownloadSource) }
func (s *Service) MinimizeToTray() bool   { return s.userSettings().MinimizeToTray }

func EffectiveKeepServicesOnQuitValue(u UserSettings) bool {
	return u.KeepServicesOnQuit == nil || *u.KeepServicesOnQuit
}

func (s *Service) EffectiveKeepServicesOnQuit() bool {
	return EffectiveKeepServicesOnQuitValue(s.userSettings())
}

func patchStringEnum(raw json.RawMessage, dst *string, def string, parse func(string) (string, bool)) *ApiError {
	var val *string
	if json.Unmarshal(raw, &val) != nil {
		return Err("invalid_request")
	}
	if val == nil {
		*dst = def
		return nil
	}
	normalized, ok := parse(*val)
	if !ok {
		return Err("invalid_request")
	}
	*dst = normalized
	return nil
}

func (s *Service) applySettingsPatchExtra(u *UserSettings, key string, raw json.RawMessage) (bool, *ApiError) {
	switch key {
	case "download_source":
		return true, patchStringEnum(raw, &u.DownloadSource, DownloadSourceModelScope, ParseDownloadSource)
	case "theme":
		return true, patchStringEnum(raw, &u.Theme, ThemeSystem, parseThemeSetting)
	case "accent":
		return true, patchStringEnum(raw, &u.Accent, AccentCobalt, parseAccentSetting)
	case "font_size":
		return true, patchStringEnum(raw, &u.FontSize, FontSizeDefault, ParseFontSize)
	case "language":
		return true, patchStringEnum(raw, &u.Language, LanguageSystem, l10n.ParseLanguageSetting)
	case "reasoning_mode":
		return true, patchStringEnum(raw, &u.ReasoningMode, ReasoningModeOff, ParseReasoningMode)
	case "download_proxy":
		var proxy *string
		if json.Unmarshal(raw, &proxy) != nil {
			return true, Err("invalid_request")
		}
		if proxy == nil || strings.TrimSpace(*proxy) == "" {
			u.DownloadProxy = nil
			return true, nil
		}
		trimmed := strings.TrimRight(strings.TrimSpace(*proxy), "/")
		if !ValidateDownloadProxy(trimmed) {
			return true, Err("invalid_request")
		}
		u.DownloadProxy = &trimmed
		return true, nil
	case "minimize_to_tray":
		var enabled *bool
		if json.Unmarshal(raw, &enabled) != nil {
			return true, Err("invalid_request")
		}
		u.MinimizeToTray = enabled != nil && *enabled
		return true, nil
	case "keep_services_on_quit":
		var enabled *bool
		if json.Unmarshal(raw, &enabled) != nil {
			return true, Err("invalid_request")
		}
		u.KeepServicesOnQuit = enabled
		return true, nil
	case "extra_models_roots":
		var roots []string
		if json.Unmarshal(raw, &roots) != nil || roots == nil {
			return true, Err("invalid_request")
		}
		normalized, err := normalizeExtraModelsRoots(s.modelsRoot(*u), roots)
		if err != nil {
			return true, err
		}
		u.ExtraModelsRoots = normalized
		return true, nil
	default:
		return false, nil
	}
}

func (s *Service) AddExtraModelsRoot(dir string) (SettingsResponse, *ApiError) {
	trimmed := strings.TrimSpace(dir)
	if trimmed == "" || !filepath.IsAbs(trimmed) || strings.ContainsRune(trimmed, 0) {
		return SettingsResponse{}, Err("invalid_request")
	}
	s.settingsMu.Lock()
	defer s.settingsMu.Unlock()
	if s.paths != nil {
		return SettingsResponse{}, Conflict("paths_bound")
	}
	u := s.userSettings()
	combined := append(append([]string(nil), u.ExtraModelsRoots...), trimmed)
	normalized, err := normalizeExtraModelsRoots(s.modelsRoot(u), combined)
	if err != nil {
		return SettingsResponse{}, err
	}
	u.ExtraModelsRoots = normalized
	return s.saveSettings(u)
}

func (s *Service) RemoveExtraModelsRoot(dir string) (SettingsResponse, *ApiError) {
	trimmed := strings.TrimSpace(dir)
	if trimmed == "" || strings.ContainsRune(trimmed, 0) {
		return SettingsResponse{}, Err("invalid_request")
	}
	targetKey := cleanOrCanonical(trimmed)
	s.settingsMu.Lock()
	defer s.settingsMu.Unlock()
	if s.paths != nil {
		return SettingsResponse{}, Conflict("paths_bound")
	}
	u := s.userSettings()
	kept := make([]string, 0, len(u.ExtraModelsRoots))
	for _, root := range u.ExtraModelsRoots {
		if cleanOrCanonical(root) != targetKey {
			kept = append(kept, root)
		}
	}
	if len(kept) == 0 {
		u.ExtraModelsRoots = nil
	} else {
		u.ExtraModelsRoots = kept
	}
	return s.saveSettings(u)
}
