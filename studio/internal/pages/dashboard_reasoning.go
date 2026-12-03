package pages

import (
	"encoding/json"
	"strings"

	"github.com/egoist/mygo/ui"
	"inferyard/studio/internal/core"
)

func reasoningModeFromSettings(v core.SettingsResponse) string {
	if strings.TrimSpace(v.Effective.ReasoningMode) != "" {
		return core.NormalizeReasoningMode(v.Effective.ReasoningMode)
	}
	return core.NormalizeReasoningMode(v.Settings.ReasoningMode)
}

func (s *viewState) effectiveReasoningMode() string {
	if strings.TrimSpace(s.reasoningMode) != "" {
		return core.NormalizeReasoningMode(s.reasoningMode)
	}
	return reasoningModeFromSettings(s.settings)
}

func (s *viewState) loadReasoningSettings(v core.SettingsResponse) {
	if !s.reasoningModeSaving {
		s.reasoningMode = reasoningModeFromSettings(v)
	}
}

func reasoningModeSummaryLabelFor(c *ui.Context, mode string) string {
	if core.NormalizeReasoningMode(mode) == core.ReasoningModeOn {
		return tr(c, "dashboard.exec.thinking_on")
	}
	return tr(c, "dashboard.exec.thinking_none")
}

func reasoningModeSummaryLabel(mode string) string {
	return reasoningModeSummaryLabelFor(nil, mode)
}

func taskThinkingBadge(c *ui.Context, task core.RunTask) (string, stateKind, bool) {
	if strings.TrimSpace(task.ReasoningMode) != "" {
		mode := core.NormalizeReasoningMode(task.ReasoningMode)
		kind := stateNeutral
		if mode == core.ReasoningModeOn {
			kind = stateInfo
		}
		return trf(c, "dashboard.exec.thinking_badge", "state", reasoningModeSummaryLabelFor(c, mode)), kind, true
	}
	return "", stateNeutral, false
}

func (s *viewState) benchmarkReasoningView(c *ui.Context) {
	collapseReveal(c, "benchmark-reasoning-mode", s.engine != "", tokens(c).Density.Tight, func() {
		s.reasoningModeView(c)
	})
}

func (s *viewState) reasoningModeView(c *ui.Context) {
	prev := s.effectiveReasoningMode()
	enabled := prev == core.ReasoningModeOn
	labeledSwitchRow(
		c,
		tr(c, "dashboard.candidate.reasoning_mode"),
		tr(c, "dashboard.candidate.reasoning_mode_hint"),
		tr(c, "dashboard.candidate.reasoning_mode_switch"),
		&enabled,
	)
	next := core.ReasoningModeOff
	if enabled {
		next = core.ReasoningModeOn
	}
	if next != prev {
		s.changeReasoningMode(next)
	}
}

func (s *viewState) changeReasoningMode(mode string) {
	next := core.NormalizeReasoningMode(mode)
	if next == s.effectiveReasoningMode() {
		return
	}
	s.reasoningMode = next
	s.settings.Settings.ReasoningMode = next
	s.settings.Effective.ReasoningMode = next
	raw, _ := json.Marshal(next)
	patch := map[string]json.RawMessage{"reasoning_mode": raw}
	if s.simulate(previewSettings{patch: patch}) {
		return
	}
	if s.service == nil {
		return
	}
	s.reasoningModeSaving = true
	s.bumpSettingsEpoch()

	s.reasoningModeMu.Lock()
	s.reasoningModeWantedSeq++
	s.reasoningModeWanted = next
	startWorker := !s.reasoningModeWorkerRunning
	s.reasoningModeWorkerRunning = true
	s.reasoningModeMu.Unlock()

	originPage := s.selected
	if startWorker {
		go s.runReasoningModePersistWorker(originPage)
	}
}

func (s *viewState) runReasoningModePersistWorker(originPage string) {
	for {
		s.reasoningModeMu.Lock()
		mode := s.reasoningModeWanted
		seq := s.reasoningModeWantedSeq
		s.reasoningModeMu.Unlock()

		if s.ctx != nil && s.ctx.Err() != nil {
			s.reasoningModeMu.Lock()
			s.reasoningModeWorkerRunning = false
			s.reasoningModeMu.Unlock()
			return
		}

		raw, _ := json.Marshal(mode)
		value, apiErr := s.service.UpdateSettings(map[string]json.RawMessage{"reasoning_mode": raw})

		s.reasoningModeMu.Lock()
		latest := seq == s.reasoningModeWantedSeq
		if latest {
			s.reasoningModeWorkerRunning = false
		}
		s.reasoningModeMu.Unlock()

		if latest {
			s.runOnUI(func() {
				s.reasoningModeSaving = false
				if apiErr != nil {
					s.failure = apiErr
					s.failurePage = originPage
					return
				}
				resolved := reasoningModeFromSettings(value)
				s.reasoningMode = resolved
				s.settings.Settings.ReasoningMode = value.Settings.ReasoningMode
				s.settings.Effective.ReasoningMode = resolved
				s.bumpSettingsEpoch()
			})
			return
		}
	}
}
