package pages

import (
	"encoding/json"
	"path/filepath"

	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/components"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/l10n"
)

func (s *viewState) loadSettings(v core.SettingsResponse) {
	s.loadThemeSettings(v)
	s.loadLanguageSettings(v)
	s.loadReasoningSettings(v)
	s.loadTraySettings(v)
	s.loadWorkspaceSettings(v)
	s.loadDownloadSourceSettings(v)
	s.loadProxySettings(v)
}

func (s *viewState) loadWorkspaceSettings(v core.SettingsResponse) {
	s.workspace = savedWorkspaceField(v)
}

func savedWorkspaceField(v core.SettingsResponse) string {
	if ws := emptyText(v.Settings.WorkspaceRoot); ws != "" {
		return ws
	}
	return emptyText(v.Effective.WorkspaceRoot)
}

type settingDraft struct {
	workspace, downloadProxy string
}

func (s *viewState) settingsDraft() settingDraft {
	return settingDraft{
		workspace:     s.workspace,
		downloadProxy: s.downloadProxy,
	}
}

func (s *viewState) refreshBatchCurrent(epoch uint64) bool {
	return epoch == s.settingsSequence()
}

func (s *viewState) syncSavedGroups(patch map[string]json.RawMessage, submitted settingDraft, value core.SettingsResponse) {
	previousWorkspace := emptyText(s.settings.Effective.WorkspaceRoot)
	s.settings = value
	s.settingsEpochMu.Lock()
	s.settingsEpoch++
	s.settingsEpochMu.Unlock()
	if _, ok := patch["workspace_root"]; ok {
		if s.workspace == submitted.workspace {
			s.workspace = savedWorkspaceField(value)
		}
		if emptyText(value.Effective.WorkspaceRoot) != previousWorkspace {
			s.resetWorkspace()
		}
	}
	s.syncSavedProxy(patch, submitted, value)
}

func (s *viewState) applySavedGroups(patch map[string]json.RawMessage, submitted settingDraft, value core.SettingsResponse) {
	update := s.win.Update
	if s.updateWindow != nil {
		update = s.updateWindow
	}
	if s.win == nil && s.updateWindow == nil {
		s.syncSavedGroups(patch, submitted, value)
		return
	}
	update(func() { s.syncSavedGroups(patch, submitted, value) })
}

func (s *viewState) persistSettings(patch map[string]json.RawMessage, submitted settingDraft, message string) (string, *core.ApiError) {
	v, e := s.service.UpdateSettings(patch)
	if e == nil {
		s.applySavedGroups(patch, submitted, v)
	}
	return message, e
}

const (
	settingsTabGeneral = iota
	settingsTabAbout
)

func (s *viewState) settingsView(c *ui.Context) {
	if s.settingsTab < settingsTabGeneral || s.settingsTab > settingsTabAbout {
		s.settingsTab = settingsTabGeneral
	}
	ui.Column(c.Key("settings-tabs")).Gap(tokens(c).Density.Section).Children(func() {
		s.pageUnderlineTabs(c, &s.settingsTab, tr(c, "settings.tab.general"), tr(c, "settings.tab.about"))
		tabPanel(c, "settings", s.settingsTab, tokens(c).Density.Section, func() {
			if s.settingsTab == settingsTabAbout {
				s.aboutSettingsView(c)
				return
			}
			s.generalSettingsView(c)
		})
	})
}

func (s *viewState) generalSettingsView(c *ui.Context) {
	t := tokens(c)

	groupedSection(c, tr(c, "settings.group.display"), nil, func() {
		s.appearanceSettingRows(c)
		cardDivider(c)
		s.languageSettingRow(c)
		cardDivider(c)
		s.downloadSourceSettingRow(c)
		cardDivider(c)
		s.reasoningModeSettingRow(c)
	})

	groupedSection(c, tr(c, "settings.group.desktop"), nil, func() {
		s.traySettingRows(c)
		cardDivider(c)
		s.updateSettingRow(c)
	})

	groupedSection(c, tr(c, "settings.group.storage"), nil, func() {
		if s.service != nil && s.service.BoundPaths() != nil {
			p := s.service.BoundPaths()
			ui.Column(c).FillWidth().Gap(t.Density.Row).Children(func() {
				ui.Text(c, tr(c, "settings.dev_paths.title")).FontWeight(600).FontSize(t.Type.Body).TextColor(t.Color.FgPrimary)
				pathKeyValueRow(c, tr(c, "settings.dev_paths.source"), p.Source)
				pathKeyValueRow(c, "CLI", p.CLI)
				pathKeyValueRow(c, tr(c, "settings.dev_paths.workspace"), p.Workspace)
				pathKeyValueRow(c, tr(c, "settings.dev_paths.results"), p.Results)
				pathKeyValueRow(c, tr(c, "settings.dev_paths.models"), p.Models)
				pathKeyValueRow(c, tr(c, "settings.dev_paths.engines"), p.Engines)
			})
		} else {
			loc := contextLocale(c)
			dirState := directoryStateFor(loc, s.workspace, s.ready.Workspace, emptyText(s.settings.Effective.WorkspaceRoot))
			errMsg := s.browseError(browseWorkspace.key, settingsPathError(s.workspace, emptyText(s.settings.Effective.WorkspaceRoot)))
			wsLabel := tr(c, "settings.workspace.label")
			ui.Column(c).FillWidth().Gap(t.Density.Row).Children(func() {
				ui.Row(c).FillWidth().Wrap().AlignItems(ui.Center).Gap(t.Density.Row).MinHeight(badgeRowMinHeight(c)).Children(func() {
					ui.Text(c, tr(c, "settings.workspace.title")).FontWeight(600).FontSize(t.Type.Body).TextColor(t.Color.FgPrimary).Grow(1).MinWidth(0)
					if s.workspaceEdited() {
						badge(c, tr(c, "common.unsaved_changes"), stateWarning, badgeOptions{Style: badgeSoft, Size: sizeSM})
					} else if dirState != "" {
						ui.Text(c, dirState).FontSize(t.Type.Caption).TextColor(t.Color.FgTertiary).SingleLine()
					}
				})
				ui.Text(c, tr(c, "settings.workspace.description")).FontSize(t.Type.Caption).TextColor(t.Color.FgSecondary)
				ui.Row(c).FillWidth().Wrap().AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
					el := studioTextBox(c, &s.workspace).Grow(1).MinWidth(220).Label(wsLabel)
					if el.Submitted() {
						s.saveWorkspaceSettings(c)
					}
					button(c, tr(c, "browse.button")).Shrink(0).Label(trf(c, "browse.button_label", "label", wsLabel)).Disabled(s.busy || !s.canBrowse()).OnClick(func() {
						s.browsePath(&s.workspace, browseWorkspace)
					})
					if primaryActionButton(c, tr(c, "common.save"), s.actionBusy("save-workspace")).Shrink(0).Disabled(!s.canSaveWorkspace()).Clicked() {
						s.saveWorkspaceSettings(c)
					}
				})
				stableFieldMessageSlot(c, "", errMsg)
			})
		}
		cardDivider(c)
		s.proxySettingRows(c)
	})

	dangerSection(c, tr(c, "settings.group.danger"), func() {
		cardSettingRow(c, tr(c, "settings.workspace.cleanup.row_title"), tr(c, "settings.workspace.cleanup.row_desc"), func() {
			s.cleanWorkspaceArtifactsButton(c)
		})
		s.nodeCleanupDangerRows(c)
	})
}

func (s *viewState) saveWorkspaceSettings(c *ui.Context) {
	if !s.canSaveWorkspace() || !s.validateSettings() {
		return
	}
	patch := map[string]json.RawMessage{}
	if s.workspace != emptyText(s.settings.Settings.WorkspaceRoot) {
		patch["workspace_root"], _ = json.Marshal(s.workspace)
	}
	if s.simulate(previewSettings{patch: patch}) {
		return
	}
	submitted := s.settingsDraft()
	savedMsg := tr(c, "settings.workspace.saved")
	s.workAs("save-workspace", func() (string, *core.ApiError) { return s.persistSettings(patch, submitted, savedMsg) })
}

func (s *viewState) workspaceEdited() bool {
	return s.workspace != emptyText(s.settings.Effective.WorkspaceRoot)
}

func (s *viewState) canSaveWorkspace() bool {
	return s.settingsLoaded && !s.busy && (s.workspaceEdited() || s.settings.Settings.WorkspaceRoot == nil) && s.workspaceValid()
}

func (s *viewState) workspaceValid() bool {
	return settingsPathError(s.workspace, emptyText(s.settings.Effective.WorkspaceRoot)) == ""
}

func (s *viewState) settingsEdited() bool {
	return s.workspaceEdited() || s.proxyEdited()
}

func (s *viewState) settingsUnsaved() bool {
	if !s.settingsLoaded {
		return false
	}
	if s.service != nil && s.service.BoundPaths() != nil {
		return s.proxyEdited()
	}
	return s.settingsEdited()
}

func (s *viewState) settingsDiscardDialog(c *ui.Context) {
	c.Key("settings-discard-dialog")
	result := studioAlertDialog(c, &s.settingsLeaveConfirm, components.AlertDialogOptions{
		DialogOptions: components.DialogOptions{Label: tr(c, "settings.discard.label")},
		Title:         tr(c, "settings.discard.title"),
		Message:       tr(c, "settings.discard.message"),
		ConfirmLabel:  tr(c, "settings.discard.confirm"),
		CancelLabel:   tr(c, "settings.discard.cancel"),
	})
	switch result {
	case components.DialogConfirmed:
		s.loadSettings(s.settings)
		action := s.pendingNavAction
		s.pendingNavAction = nil
		if action != nil {
			action()
		}
	case components.DialogCancelled:
		s.pendingNavAction = nil
	}
}

func (s *viewState) applySettings(value core.SettingsResponse) {
	updateForm := !s.settingsLoaded || !s.settingsEdited()
	if emptyText(s.settings.Effective.WorkspaceRoot) != emptyText(value.Effective.WorkspaceRoot) {
		s.resetWorkspace()
	}
	s.settings = value
	if updateForm {
		s.loadSettings(value)
		s.settingsLoaded = true
	} else {
		s.loadThemeSettings(value)
		s.loadLanguageSettings(value)
		s.loadTraySettings(value)
		s.loadDownloadSourceSettings(value)
	}
}

func (s *viewState) workspaceField(c *ui.Context) {
	loc := contextLocale(c)
	desc := directoryStateFor(loc, s.workspace, s.ready.Workspace, emptyText(s.settings.Effective.WorkspaceRoot))
	errMsg := s.browseError(browseWorkspace.key, settingsPathError(s.workspace, emptyText(s.settings.Effective.WorkspaceRoot)))
	ui.Column(c).FillWidth().Gap(tokens(c).Density.Row).Children(func() {
		validatedPathField(c, s, tr(c, "settings.workspace.label"), desc, errMsg, &s.workspace, browseWorkspace, func() {
			s.saveWorkspaceSettings(c)
		})
	})
}

func directoryState(value string, readiness core.DirectoryReadiness, previous string) string {
	return directoryStateFor("", value, readiness, previous)
}

func directoryStateFor(locale, value string, readiness core.DirectoryReadiness, previous string) string {
	switch {
	case value == "" && previous == "":
		return l10n.T(locale, "settings.dir.unconfigured")
	case value == "":
		return l10n.T(locale, "settings.dir.empty_configured")
	}
	state := l10n.T(locale, "settings.workspace.modified_pending_save")
	if samePath(value, previous) {
		if readiness.Path == nil || !samePath(value, *readiness.Path) {
			return l10n.T(locale, "settings.workspace.pending_check")
		}
		state = l10n.T(locale, "settings.dir.not_exists")
		if readiness.Exists {
			state = l10n.T(locale, "settings.dir.exists")
			if readiness.Initialized {
				state = l10n.T(locale, "settings.dir.initialized")
			}
		}
	}
	return state
}

func samePath(value, previous string) bool {
	return previous != "" && filepath.Clean(value) == filepath.Clean(previous)
}
