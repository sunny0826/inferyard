package core

import (
	"cmp"
	"context"
	"inferyard/studio/internal/core/version"
	"strings"
	"time"
)

type EnvironmentPhase string

const (
	EnvPhaseIdle      EnvironmentPhase = "idle"
	EnvPhaseRunning   EnvironmentPhase = "running"
	EnvPhaseReady     EnvironmentPhase = "ready"
	EnvPhaseCancelled EnvironmentPhase = "cancelled"
	EnvPhaseFailed    EnvironmentPhase = "failed"
)

type SetupStepID string

const (
	StepDirectories SetupStepID = "directories"
	StepWorkspace   SetupStepID = "workspace"
	StepDeviceScan  SetupStepID = "device_scan"
)

type SetupStepStatus string

const (
	StepPending SetupStepStatus = "pending"
	StepRunning SetupStepStatus = "running"
	StepDone    SetupStepStatus = "done"
	StepFailed  SetupStepStatus = "failed"
	StepSkipped SetupStepStatus = "skipped"
)

type SetupStep struct {
	ID       SetupStepID     `json:"id"`
	Status   SetupStepStatus `json:"status"`
	Summary  string          `json:"summary,omitempty"`
	Detail   string          `json:"detail,omitempty"`
	Progress *float64        `json:"progress,omitempty"`
	Error    *ApiError       `json:"error,omitempty"`
}

type EnvironmentState struct {
	Seq           uint64           `json:"seq"`
	Phase         EnvironmentPhase `json:"phase"`
	Trigger       string           `json:"trigger,omitempty"`
	TargetVersion string           `json:"target_version,omitempty"`
	Steps         []SetupStep      `json:"steps"`
	Cancelable    bool             `json:"cancelable"`
	Error         *ApiError        `json:"error,omitempty"`
}

var envDeviceWaitLimit = 8 * time.Second

func envTargetVersion() string {
	v := strings.TrimPrefix(strings.TrimSpace(Version), "v")
	if _, ok := version.ParseSemver(v); ok {
		return v
	}
	return ""
}

func isReadinessComplete(r Readiness) bool {
	return r.CLI.Status == "ok" && r.Workspace.Initialized && r.Results.Exists && r.Models.Exists
}

func defaultSetupSteps(r Readiness, hasDevice bool) []SetupStep {
	dirsDone := r.Results.Exists && r.Models.Exists && r.Workspace.Configured
	wsPath := strings.TrimSpace(str(r.Workspace.Path))
	return []SetupStep{
		{ID: StepDirectories, Status: pickStepStatus(dirsDone), Summary: wsPath},
		{ID: StepWorkspace, Status: pickStepStatus(r.Workspace.Initialized)},
		{ID: StepDeviceScan, Status: pickStepStatus(hasDevice)},
	}
}

func pickStepStatus(done bool) SetupStepStatus {
	if done {
		return StepDone
	}
	return StepPending
}

func cloneEnvState(st EnvironmentState) EnvironmentState {
	out := clone(st)
	if out.Phase == "" {
		out.Phase = EnvPhaseIdle
	}
	if len(out.Steps) == 0 {
		out.Steps = []SetupStep{
			{ID: StepDirectories, Status: StepPending},
			{ID: StepWorkspace, Status: StepPending},
			{ID: StepDeviceScan, Status: StepPending},
		}
	}
	return out
}

func (s *Service) EnvironmentStatus() EnvironmentState {
	if s == nil {
		return cloneEnvState(EnvironmentState{Phase: EnvPhaseIdle})
	}
	s.envMu.Lock()
	initialized := s.envState.Phase != ""
	cur := cloneEnvState(s.envState)
	s.envMu.Unlock()
	if initialized {
		return cur
	}
	return s.snapshotEnvironmentFromReadiness(s.Readiness())
}

func (s *Service) snapshotEnvironmentFromReadiness(r Readiness) EnvironmentState {
	s.mu.Lock()
	hasDevice := s.device.CapturedAt != nil && s.device.LastError == nil
	s.mu.Unlock()
	phase := EnvPhaseIdle
	if isReadinessComplete(r) {
		phase = EnvPhaseReady
	}
	return EnvironmentState{
		Phase:         phase,
		TargetVersion: envTargetVersion(),
		Steps:         defaultSetupSteps(r, hasDevice),
	}
}

func (s *Service) publishEnvironmentLocked() {
	s.envState.Seq++
	if s.Bus != nil {
		_ = s.Bus.Publish("env.state", map[string]any{"environment": cloneEnvState(s.envState)})
	}
}

func (s *Service) updateEnvironmentStep(runID uint64, id SetupStepID, fn func(*SetupStep)) {
	s.envMu.Lock()
	defer s.envMu.Unlock()
	if s.envRunID != runID {
		return
	}
	for i := range s.envState.Steps {
		if s.envState.Steps[i].ID == id {
			fn(&s.envState.Steps[i])
			break
		}
	}
	s.publishEnvironmentLocked()
}

func (s *Service) finishEnvironmentLocked(runID uint64, phase EnvironmentPhase, apiErr *ApiError) bool {
	if s.envRunID != runID {
		return false
	}
	s.envCancel = nil
	s.envState.Phase = phase
	s.envState.Cancelable = false
	s.envState.Error = clone(apiErr)
	s.publishEnvironmentLocked()
	return true
}

func (s *Service) StartAutoEnvironmentSetup() {
	if s == nil {
		return
	}
	s.envAutoOnce.Do(func() {
		s.envMu.Lock()
		s.envAutoEnabled = true
		s.envMu.Unlock()
		go func() {
			if s.ctx != nil && s.ctx.Err() != nil {
				return
			}
			r := s.Readiness()
			if s.ctx != nil && s.ctx.Err() != nil {
				return
			}
			if isReadinessComplete(r) {
				s.markReadyFromReadiness(r)
				return
			}
			_, _ = s.runEnvironmentSetup(s.ctx, "auto", false)
		}()
	})
}

func (s *Service) markReadyFromReadiness(r Readiness) {
	s.mu.Lock()
	hasDevice := s.device.CapturedAt != nil && s.device.LastError == nil
	s.mu.Unlock()
	s.envMu.Lock()
	if s.envState.Phase == EnvPhaseRunning {
		s.envMu.Unlock()
		return
	}
	s.envRunID++
	s.envState = EnvironmentState{
		Seq:           s.envState.Seq,
		Phase:         EnvPhaseReady,
		TargetVersion: envTargetVersion(),
		Steps:         defaultSetupSteps(r, hasDevice),
		Cancelable:    false,
	}
	s.publishEnvironmentLocked()
	s.envMu.Unlock()
}

func (s *Service) StartEnvironmentSetup() {
	if s == nil {
		return
	}
	s.envMu.Lock()
	if s.envState.Phase == EnvPhaseRunning {
		s.envMu.Unlock()
		return
	}
	s.envMu.Unlock()
	go func() {
		_, _ = s.runEnvironmentSetup(s.ctx, "manual", false)
	}()
}

func (s *Service) EnsureEnvironment(ctx context.Context) (EnvironmentState, *ApiError) {
	if s == nil {
		return cloneEnvState(EnvironmentState{Phase: EnvPhaseIdle}), Err("internal_error")
	}
	if ctx == nil {
		ctx = cmp.Or[context.Context](s.ctx, context.Background())
	}
	return s.runEnvironmentSetup(ctx, "manual", false)
}

func (s *Service) CancelEnvironmentSetup() EnvironmentState {
	if s == nil {
		return cloneEnvState(EnvironmentState{Phase: EnvPhaseIdle})
	}
	s.envMu.Lock()
	cancel := s.envCancel
	s.envCancel = nil
	if s.envState.Phase == EnvPhaseRunning {
		s.envRunID++
		s.envState.Phase = EnvPhaseCancelled
		s.envState.Cancelable = false
		s.envState.Error = nil
		for i := range s.envState.Steps {
			if s.envState.Steps[i].Status == StepRunning {
				s.envState.Steps[i].Status = StepPending
				s.envState.Steps[i].Detail = ""
				s.envState.Steps[i].Progress = nil
			}
		}
		s.publishEnvironmentLocked()
	}
	out := cloneEnvState(s.envState)
	s.envMu.Unlock()
	if cancel != nil {
		cancel()
	}
	return out
}

func (s *Service) waitEnvironmentDone() {
	if s == nil {
		return
	}
	s.envMu.Lock()
	done := s.envDone
	s.envMu.Unlock()
	if done != nil {
		<-done
	}
}

func shouldRestartEnvSetup(phase EnvironmentPhase, workspaceChanged bool) bool {
	switch phase {
	case EnvPhaseRunning, EnvPhaseFailed, EnvPhaseCancelled, EnvPhaseIdle:
		return true
	case EnvPhaseReady:
		return workspaceChanged
	default:
		return false
	}
}

func (s *Service) onEnvironmentSettingsChanged(workspaceChanged, networkChanged bool) {
	if s == nil || (!workspaceChanged && !networkChanged) {
		return
	}
	s.envMu.Lock()
	autoEnabled := s.envAutoEnabled
	phase := s.envState.Phase
	s.envMu.Unlock()
	if !autoEnabled && phase == "" {
		return
	}
	r := s.Readiness()
	if isReadinessComplete(r) {
		if phase != EnvPhaseReady {
			s.CancelEnvironmentSetup()
			s.markReadyFromReadiness(r)
		} else if workspaceChanged {
			s.markReadyFromReadiness(r)
		}
		return
	}
	if !shouldRestartEnvSetup(phase, workspaceChanged) {
		return
	}
	go func() {
		_, _ = s.runEnvironmentSetup(s.ctx, "manual", true)
	}()
}
