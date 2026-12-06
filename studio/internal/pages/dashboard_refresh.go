package pages

import (
	"encoding/json"
	"github.com/egoist/mygo/ui"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/inferyard"
	"net"
	"path/filepath"
	"strings"
	"time"
)

type dashboardSnapshot struct {
	candidate string
	stale     bool
	unknown   bool
	startup   core.Startup
	failure   *core.ApiError
}

func (s *viewState) readDashboard(p *inferyard.WorkspaceProgress) dashboardSnapshot {
	var result dashboardSnapshot
	if p == nil {
		return result
	}
	for _, b := range p.Bundles {
		if b.Phase == "run_complete" {
			continue
		}
		result.candidate = emptyText(b.CandidatePath)
		if result.candidate == "" && b.BoundPath != nil {
			result.candidate = filepath.Join(*b.BoundPath, "config.toml")
		}
		if result.candidate == "" {
			break
		}
		result.startup, result.failure = s.service.StartupCached(result.candidate)
		if b.BoundPath != nil && result.failure == nil {
			alive, e := s.service.BindingAlive(*b.BoundPath)
			result.stale, result.unknown, result.failure = !alive && e == nil, e != nil, e
		}
		break
	}
	return result
}

func (s *viewState) ensureManualProcesses() {
	if s.preview != nil || s.service == nil || s.processesLoading {
		return
	}
	if !s.processesLoadedAt.IsZero() && time.Since(s.processesLoadedAt) < 3*time.Second {
		return
	}
	if s.win == nil && s.updateWindow == nil {
		if procs, err := s.service.Processes(s.ctx); err == nil {
			s.processes = procs
			s.processesLoadedAt = time.Now()
		}
		return
	}
	s.processesLoading = true
	svc, ctx := s.service, s.ctx
	go func() {
		procs, err := svc.Processes(ctx)
		s.updateView(func() {
			s.processesLoading = false
			s.processesLoadedAt = time.Now()
			if err == nil {
				s.processes = procs
			}
		})
	}()
}

func (s *viewState) applyDashboard(v dashboardSnapshot, e *core.ApiError) {
	s.refreshFailure, s.refreshFailureCode = "", ""
	if e == nil {
		e = v.failure
	}
	if e != nil {
		s.refreshFailure = human(e.Code)
		s.refreshFailureCode = e.Code
	}
	if s.initDir == "" {
		s.initDir = emptyText(s.ready.Workspace.Path)
	}
	if v.candidate != s.candidate {
		s.process = ""
		s.processesLoadedAt = time.Time{}
		s.candidate = v.candidate
		s.bindEndpoint = ""
		host, port := "", ""
		for i, a := range v.startup.Args {
			if i+1 >= len(v.startup.Args) {
				continue
			}
			if a == "--host" {
				host = v.startup.Args[i+1]
			}
			if a == "--port" {
				port = v.startup.Args[i+1]
			}
		}
		if host != "" && port != "" {
			s.bindEndpoint = "http://" + net.JoinHostPort(host, port)
		}
	}
	s.startup, s.bindingStale = v.startup, v.stale
}

type refreshMask uint16

const (
	refreshNone refreshMask = 0
	refreshCore refreshMask = 1 << iota
	refreshProgress
	refreshHistory
	refreshReports
	refreshRegistry
	refreshEngineVfy

	refreshAll = refreshCore | refreshProgress | refreshHistory | refreshReports | refreshRegistry | refreshEngineVfy
)

func refreshMaskFor(events []core.Event, reset bool) refreshMask {
	if reset {
		return refreshAll
	}
	var mask refreshMask
	for _, event := range events {
		switch event.Type {
		case "sync.reset":
			return refreshAll
		case "update.state", "cli.upgrade", "services.memory", "engine.updates", "run.progress", "run.resources", "download.progress", "engine.check":
			continue
		case "services.state", "engine.state", "service.exited", "service.exit_notice_cleared":
			mask |= refreshCore
		case "device.updated", "assets.updated":
			mask |= refreshCore | refreshRegistry | refreshEngineVfy
		case "download.state":
			var payload struct {
				Task struct {
					State string `json:"state"`
				} `json:"task"`
			}
			if json.Unmarshal(event.Data, &payload) == nil && payload.Task.State == "done" {
				mask |= refreshCore | refreshRegistry | refreshEngineVfy
			}
		case "report.created":
			mask |= refreshCore | refreshReports | refreshProgress
		case "sweep.updated":
			mask |= refreshCore | refreshHistory | refreshReports
		case "run.state":
			var payload struct {
				Task struct {
					State string `json:"state"`
				} `json:"task"`
			}
			if json.Unmarshal(event.Data, &payload) == nil && payload.Task.State != "" && !terminal(payload.Task.State) {
				mask |= refreshCore
			} else {
				mask |= refreshCore | refreshHistory | refreshProgress
			}
		default:
			mask |= refreshCore | refreshProgress
		}
	}
	return mask
}

func reasoningModeFromSettings(v core.SettingsResponse) string {
	return effectiveSettingValue(v.Effective.ReasoningMode, v.Settings.ReasoningMode, core.NormalizeReasoningMode)
}

func (s *viewState) effectiveReasoningMode() string {
	if strings.TrimSpace(s.reasoningMode) != "" {
		return core.NormalizeReasoningMode(s.reasoningMode)
	}
	return reasoningModeFromSettings(s.settings)
}

func (s *viewState) loadReasoningSettings(v core.SettingsResponse) {
	if !s.reasoningModePersist.saving {
		s.reasoningMode = reasoningModeFromSettings(v)
	}
}

func reasoningModeSummaryLabelFor(c *ui.Context, mode string) string {
	if core.NormalizeReasoningMode(mode) == core.ReasoningModeOn {
		return tr(c, "dashboard.exec.thinking_on")
	}
	return tr(c, "dashboard.exec.thinking_none")
}

func reasoningModeSummaryLabel(mode string) string { return reasoningModeSummaryLabelFor(nil, mode) }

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
	labeledCheckboxRow(c, tr(c, "dashboard.candidate.reasoning_mode_switch"), tr(c, "dashboard.candidate.reasoning_mode_hint"), &enabled)
	next := core.ReasoningModeOff
	if enabled {
		next = core.ReasoningModeOn
	}
	if next != prev {
		s.reasoningMode = next
	}
}

func (s *viewState) reasoningModeSettingRow(c *ui.Context) {
	prev := reasoningModeFromSettings(s.settings)
	enabled := prev == core.ReasoningModeOn
	labeledSwitchRow(c, tr(c, "dashboard.candidate.reasoning_mode"), tr(c, "dashboard.candidate.reasoning_mode_hint"), tr(c, "dashboard.candidate.reasoning_mode_switch"), &enabled)
	next := core.ReasoningModeOff
	if enabled {
		next = core.ReasoningModeOn
	}
	if next != prev {
		s.changeReasoningMode(next)
	}
}

func (s *viewState) changeReasoningMode(mode string) {
	prev := s.effectiveReasoningMode()
	next := core.NormalizeReasoningMode(mode)
	if next == prev {
		return
	}
	s.reasoningMode = next
	s.settings.Settings.ReasoningMode = next
	s.settings.Effective.ReasoningMode = next
	s.reasoningModePersist.persist(s, settingPersistSpec[string]{
		key:      "reasoning_mode",
		value:    next,
		fallback: prev,
		apply: func(resp core.SettingsResponse) {
			resolved := reasoningModeFromSettings(resp)
			s.reasoningMode = resolved
			s.settings.Settings.ReasoningMode = resp.Settings.ReasoningMode
			s.settings.Effective.ReasoningMode = resolved
			s.bumpSettingsEpoch()
		},
		rollback: func(lastSaved *core.SettingsResponse, fallback string) {
			confirmed := fallback
			if lastSaved != nil {
				confirmed = reasoningModeFromSettings(*lastSaved)
			}
			s.reasoningMode = confirmed
			s.settings.Settings.ReasoningMode = confirmed
			s.settings.Effective.ReasoningMode = confirmed
			s.bumpSettingsEpoch()
		},
	})
}
