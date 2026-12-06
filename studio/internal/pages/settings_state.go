package pages

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"sync/atomic"

	"inferyard/studio/internal/core"
)

type settingPersistSpec[T any] struct {
	key           string
	value         T
	fallback      T
	flushOnCancel bool
	commit        func(saved core.SettingsResponse)
	apply         func(resp core.SettingsResponse)
	rollback      func(lastSaved *core.SettingsResponse, fallback T)
	clearSettings bool
}

type settingPersister[T any] struct {
	mu            sync.Mutex
	wanted        T
	baseVal       T
	wantedSeq     uint64
	workerRunning bool
	workerDone    chan struct{}
	saving        bool
	persistFn     func(map[string]json.RawMessage) (core.SettingsResponse, *core.ApiError)
}

func (p *settingPersister[T]) currentSeq() uint64 {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.wantedSeq
}

func (p *settingPersister[T]) wait() {
	p.mu.Lock()
	done := p.workerDone
	p.mu.Unlock()
	if done != nil {
		<-done
	}
}

func (p *settingPersister[T]) persist(s *viewState, spec settingPersistSpec[T]) {
	raw, _ := json.Marshal(spec.value)
	patch := map[string]json.RawMessage{spec.key: raw}
	if s.simulate(previewSettings{patch: patch}) {
		return
	}
	update := p.persistFn
	if update == nil && s.service != nil {
		update = s.service.UpdateSettings
	}
	if update == nil {
		return
	}
	p.saving = true
	s.bumpSettingsEpoch()

	p.mu.Lock()
	p.wantedSeq++
	p.wanted = spec.value
	startWorker := !p.workerRunning
	if startWorker {
		p.workerRunning = true
		p.workerDone = make(chan struct{})
		p.baseVal = spec.fallback
	}
	p.mu.Unlock()

	if startWorker {
		go p.runWorker(s, update, s.selected, spec)
	}
}

func (p *settingPersister[T]) runWorker(s *viewState, update func(map[string]json.RawMessage) (core.SettingsResponse, *core.ApiError), originPage string, spec settingPersistSpec[T]) {
	var lastSaved *core.SettingsResponse
	for {
		p.mu.Lock()
		val := p.wanted
		seq := p.wantedSeq
		fallback := p.baseVal
		p.mu.Unlock()

		if !spec.flushOnCancel && s.ctx != nil && s.ctx.Err() != nil {
			p.mu.Lock()
			p.workerRunning = false
			done := p.workerDone
			p.workerDone = nil
			p.mu.Unlock()
			if done != nil {
				close(done)
			}
			return
		}

		raw, _ := json.Marshal(val)
		resp, apiErr := update(map[string]json.RawMessage{spec.key: raw})
		if apiErr == nil {
			v := resp
			lastSaved = &v
		}

		p.mu.Lock()
		latest := seq == p.wantedSeq
		if latest {
			p.workerRunning = false
			done := p.workerDone
			p.workerDone = nil
			p.mu.Unlock()
			if !spec.flushOnCancel || s.ctx == nil || s.ctx.Err() == nil {
				s.runOnUI(func() {
					if lastSaved != nil && spec.commit != nil {
						spec.commit(*lastSaved)
						s.bumpSettingsEpoch()
					}
					if seq != p.currentSeq() {
						return
					}
					p.saving = false
					if apiErr != nil {
						if spec.rollback != nil {
							spec.rollback(lastSaved, fallback)
						}
						s.failure = apiErr
						s.failurePage = originPage
						return
					}
					if spec.apply != nil {
						spec.apply(resp)
					}
					if spec.clearSettings && s.failurePage == "settings" {
						s.failure = nil
						s.failurePage = ""
					}
				})
			}
			if done != nil {
				close(done)
			}
			return
		}
		p.mu.Unlock()
	}
}

func effectiveSettingValue(effective, configured string, normalize func(string) string) string {
	if strings.TrimSpace(effective) != "" {
		return normalize(effective)
	}
	return normalize(configured)
}

type settingsViewState struct {
	cleanArtifactsConfirm                 bool
	cleanArtifactsSeq                     atomic.Uint64
	cleanWorkspaceArtifactsFn             func() (core.WorkspaceCleanupResult, *core.ApiError)
	settingsLeaveConfirm                  bool
	settingsTab                           int
	buildInfo                             func() core.BuildInfo
	tokenEnv, downloadProxy               string
	downloadSource                        string
	downloadSourcePersist                 settingPersister[string]
	settingsEpochMu                       sync.Mutex
	settingsEpoch                         uint64
	themeMode, appliedThemeMode           string
	themePersist                          settingPersister[string]
	applyNativeTheme                      func(string)
	accentMode                            string
	accentPersist                         settingPersister[string]
	fontSizeMode                          string
	fontSizePersist                       settingPersister[string]
	languageMode, appliedLanguageMode     string
	languagePersist                       settingPersister[string]
	applyNativeLocale                     func(string)
	reasoningMode                         string
	reasoningModePersist                  settingPersister[string]
	minimizeToTray, appliedMinimizeToTray bool
	trayUnavailable                       bool
	minimizeToTrayPersist                 settingPersister[bool]
	applyMinimizeToTray                   func(bool) error
	minimizeToTrayNow                     func() error
	restoreFromTray                       func()
	keepServicesPersist                   settingPersister[bool]
	updateState                           core.UpdateState
	cliUpgrade                            core.CLIUpgradeState
	cliUpgradeDismissedSeq                uint64
	updateDialogOpen                      bool
	updateRPCBusy                         bool
	updateReadyPromptDismissedVersion     string
	updateCheckFn                         func(context.Context) (core.UpdateState, error)
	updateStartFn                         func()
	updateCancelFn                        func() core.UpdateState
	updateApplyFn                         func(context.Context, bool) (core.UpdateState, error)
}

func (s *viewState) bumpSettingsEpoch() {
	s.settingsEpochMu.Lock()
	s.settingsEpoch++
	s.settingsEpochMu.Unlock()
}

func (s *viewState) settingsSequence() uint64 {
	s.settingsEpochMu.Lock()
	defer s.settingsEpochMu.Unlock()
	return s.settingsEpoch
}

func (s *viewState) runOnUI(fn func()) { s.updateView(fn) }

func (s *viewState) applySettingsPatch(actionKey string, patch map[string]json.RawMessage, savedMsg string) {
	if s.simulate(previewSettings{patch: patch}) {
		return
	}
	submitted := s.settingsDraft()
	s.workAs(actionKey, func() (string, *core.ApiError) {
		return s.persistSettings(patch, submitted, savedMsg)
	})
}
