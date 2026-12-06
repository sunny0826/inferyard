//go:build ui_debug && !release

package pages

import (
	"encoding/json"
	"path/filepath"
	"slices"
	"time"

	"inferyard/studio/internal/core"
	"inferyard/studio/internal/l10n"
)

func (p *previewSession) prepareEnvironment() {
	s := p.state
	if s.busy {
		return
	}
	fail, wasOutdated := p.takeFailure(), s.ready.CLI.Status == "outdated"
	s.busy, s.cliInstallStatus, s.busyAction = true, l10n.TR("preview.status.preparing_env"), "prepare-env"
	if wasOutdated {
		s.busyAction = "upgrade-cli"
	}
	p.after("environment", 600*time.Millisecond, func() {
		s.busy, s.busyAction, s.cliInstallStatus = false, "", ""
		if fail {
			s.failure = core.Err("install_failed")
			if wasOutdated {
				s.cliUpgrade = core.CLIUpgradeState{Seq: s.cliUpgrade.Seq + 1, State: core.CLIUpgradeFailed, TargetVersion: previewAppVersion, Error: s.failure}
			}
			return
		}
		s.ready.CLI.Status, s.ready.CLI.Version, s.serveSupported = "ok", previewValue(previewAppVersion), true
		s.cliUpgrade = core.CLIUpgradeState{State: core.CLIUpgradeIdle}
		s.ready.Workspace.Exists, s.ready.Workspace.Initialized = true, true
		s.ready.Results.Exists, s.ready.Models.Exists = true, true
		s.progress = previewBase(p.ctx).progress
		s.progress.Workspace = s.workspace
		s.progress.NextAction, s.progress.DevicePreflight.Status, s.task.stage = "device_check", "missing", "prepare_candidate"
		p.checkDevice()
	})
}

func (p *previewSession) checkDevice() {
	s := p.state
	if s.busy || s.progress == nil || s.progress.DevicePreflight.Status != "missing" || s.needsTaskAssets() {
		return
	}
	fail := p.takeFailure()
	s.busy = true
	p.after("environment", 600*time.Millisecond, func() {
		s.busy = false
		if fail {
			s.failure, s.progress.DevicePreflight.Status = core.Err("device_preflight_blocked"), "blocked"
			return
		}
		s.progress.NextAction, s.progress.DevicePreflight.Status = "prepare_candidate", "ok"
		s.progress.DevicePreflight.Path, p.noticeKey = previewValue(filepath.Join(s.workspace, "preflight")), "preview.notice.env_device_checked"
	})
}

func browseChoice(root, key, current string) string {
	if current != "" {
		return filepath.Join(filepath.Dir(current), "selected", filepath.Base(current))
	}
	if key == "installation" {
		return filepath.Join(root, "engines", "installation.json")
	}
	return filepath.Join(root, key)
}

func (p *previewSession) browse(key string) {
	s := p.state
	root := emptyText(s.settings.Effective.WorkspaceRoot)
	if root == "" {
		root = emptyText(s.settings.Settings.WorkspaceRoot)
	}
	switch key {
	case browseInstallation.key:
		s.installationPath = browseChoice(root, key, s.installationPath)
	case browseWorkspace.key:
		s.workspace = browseChoice(root, key, s.workspace)
	default:
		s.failure = &core.ApiError{Code: "preview_unsupported", Message: l10n.TR("preview.notice.unsupported")}
	}
}

func (p *previewSession) saveSettings(patch map[string]json.RawMessage) {
	s := p.state
	data, _ := json.Marshal(s.settings.Settings)
	var fields map[string]json.RawMessage
	_ = json.Unmarshal(data, &fields)
	for k, v := range patch {
		fields[k] = v
	}
	data, _ = json.Marshal(fields)
	var value core.UserSettings
	_ = json.Unmarshal(data, &value)
	workspaceChanged := emptyText(value.WorkspaceRoot) != emptyText(s.settings.Settings.WorkspaceRoot)
	if workspaceChanged && (s.running() != nil || engineLocked(s.engineState.State) || s.engineState.State == "orphaned") {
		s.failure = core.Err("workspace_busy")
		return
	}
	has := func(k string) bool { _, ok := patch[k]; return ok }
	if p.takeFailure() {
		if has("theme") {
			s.themeMode = previewThemeModeString(p.themeMode)
			s.syncNativeThemeIfNeeded()
		}
		if has("accent") {
			s.accentMode = core.NormalizeAccent(p.accentMode)
			setActiveAccent(s.accentMode)
		}
		if has("font_size") {
			s.fontSizeMode = core.NormalizeFontSize(p.fontSizeMode)
			setActiveFontSize(s.fontSizeMode)
		}
		if has("language") {
			s.languageMode = previewLanguageModeString(p.languageMode)
			s.syncNativeLocaleIfNeeded()
		}
		if has("minimize_to_tray") {
			s.minimizeToTray = s.settings.Settings.MinimizeToTray
			_ = s.syncMinimizeToTrayIfNeeded()
		}
		if has("keep_services_on_quit") {
			s.keepServicesOnQuit = s.settings.Effective.KeepServicesOnQuit
		}
		if has("download_source") {
			s.downloadSource = downloadSourceFromSettings(s.settings)
			if s.downloadsUI != nil && !s.downloadsUI.sourceCustomized {
				s.downloadsUI.applyDefaultModelSource(s.downloadSource)
			}
		}
		for _, k := range []string{"theme", "accent", "font_size", "language", "minimize_to_tray", "keep_services_on_quit", "download_source"} {
			if has(k) {
				s.failurePage = s.selected
				break
			}
		}
		s.failure = &core.ApiError{Code: "preview_save_failed", Message: l10n.TR("preview.error.save_failed")}
		return
	}
	value.DownloadSource, value.Theme = core.NormalizeDownloadSource(value.DownloadSource), core.NormalizeTheme(value.Theme)
	value.Accent, value.FontSize = core.NormalizeAccent(value.Accent), core.NormalizeFontSize(value.FontSize)
	value.Language, value.ReasoningMode = core.NormalizeLanguage(value.Language), core.NormalizeReasoningMode(value.ReasoningMode)
	var resultsRoot, modelsRoot, reportsRoot *string
	if ws := emptyText(value.WorkspaceRoot); ws != "" {
		resultsRoot, modelsRoot, reportsRoot = previewValue(filepath.Join(ws, "results")), previewValue(filepath.Join(ws, "models")), previewValue(filepath.Join(ws, "reports"))
	}
	s.settings.Settings = value
	s.settings.Effective = core.EffectiveSettings{
		WorkspaceRoot: value.WorkspaceRoot, ResultsRoot: resultsRoot, ModelsRoot: modelsRoot, ReportsRoot: reportsRoot,
		InferyardPath: value.InferyardPath, ExtraModelsRoots: slices.Clone(value.ExtraModelsRoots),
		DownloadSource: value.DownloadSource, DownloadProxy: value.DownloadProxy, Theme: value.Theme,
		Accent: value.Accent, FontSize: value.FontSize, Language: value.Language, ReasoningMode: value.ReasoningMode,
		MinimizeToTray: value.MinimizeToTray, KeepServicesOnQuit: core.EffectiveKeepServicesOnQuitValue(value),
	}
	s.syncSavedGroups(patch, s.settingsDraft(), s.settings)
	if has("download_source") {
		s.downloadSource = value.DownloadSource
		if s.downloadsUI != nil {
			s.downloadsUI.applyDefaultModelSource(value.DownloadSource)
		}
	}
	if has("reasoning_mode") {
		s.reasoningMode = value.ReasoningMode
	}
	if has("theme") {
		p.themeMode, s.themeMode, s.appliedThemeMode = previewThemeModeIndex(value.Theme), value.Theme, value.Theme
		p.syncNativeTheme()
	}
	if has("accent") {
		p.accentMode, s.accentMode = value.Accent, value.Accent
		setActiveAccent(value.Accent)
	}
	if has("font_size") {
		p.fontSizeMode, s.fontSizeMode = value.FontSize, value.FontSize
		setActiveFontSize(value.FontSize)
	}
	if has("language") {
		p.languageMode, s.languageMode, s.appliedLanguageMode = previewLanguageModeIndex(value.Language), value.Language, value.Language
		p.syncNativeLanguage()
		p.reapplyPreviewLocale(l10n.LocaleForSetting(value.Language))
	}
	if has("minimize_to_tray") {
		s.minimizeToTray = value.MinimizeToTray
		_ = s.syncMinimizeToTrayIfNeeded()
	}
	if has("keep_services_on_quit") {
		s.keepServicesOnQuit = s.settings.Effective.KeepServicesOnQuit
	}
	s.ready.Workspace.Path, s.ready.Results.Path, s.ready.Models.Path = value.WorkspaceRoot, resultsRoot, modelsRoot
	if workspaceChanged {
		p.cancelEvents("environment")
		p.resetTask("", "")
		s.progress, s.task.stage, s.ready.Workspace.Initialized = nil, "", false
		var roots []string
		if modelsRoot != nil {
			roots = append(roots, *modelsRoot)
		}
		s.registry.ModelRoots = append(roots, value.ExtraModelsRoots...)
		s.registry.Models, s.registry.Engines, s.registry.DefaultEngine, s.registry.TotalModelBytes = nil, nil, "", 0
		s.checks.Engines = nil
		s.history = core.RunHistoryResponse{ResultsRoot: resultsRoot, Batches: []core.BatchSummary{}, StandaloneRuns: []core.RunSummary{}}
		s.reports, s.nodes.unifiedReports, s.nodes.reportsLoaded, s.reportsTab = nil, nil, false, reportsTabList
		s.resetReportCompare()
		s.closeOpenedReport()
	}
	p.noticeKey = "preview.notice.settings_saved"
}
