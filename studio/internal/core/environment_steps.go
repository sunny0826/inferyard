package core

import (
	"cmp"
	"context"
	"inferyard/studio/internal/inferyard"
	"os"
	"path/filepath"
	"strings"
	"time"
)

func (s *Service) waitExistingEnvRun(ctx context.Context, waitedRunID uint64, done <-chan struct{}) (EnvironmentState, *ApiError) {
	if done != nil {
		select {
		case <-done:
		case <-ctx.Done():
			return s.EnvironmentStatus(), Err("cancelled")
		}
	}
	s.envMu.Lock()
	curRunID, st := s.envRunID, cloneEnvState(s.envState)
	s.envMu.Unlock()
	if curRunID != waitedRunID || st.Phase == EnvPhaseRunning || st.Phase == EnvPhaseCancelled {
		return st, Err("cancelled")
	}
	if st.Phase == EnvPhaseReady {
		return st, nil
	}
	if st.Error != nil {
		return st, st.Error
	}
	return st, Err("internal_error")
}

func (s *Service) runEnvironmentSetup(ctx context.Context, trigger string, retryDelays []time.Duration, cancelExisting bool) (EnvironmentState, *ApiError) {
	if ctx == nil {
		ctx = cmp.Or[context.Context](s.ctx, context.Background())
	}
	if s.ctx != nil && s.ctx.Err() != nil {
		return s.EnvironmentStatus(), Err("service_closing")
	}
	if !cancelExisting {
		s.envMu.Lock()
		if s.envState.Phase == EnvPhaseRunning {
			waitedRunID, done, hook := s.envRunID, s.envDone, s.envWaitHook
			if hook != nil {
				hook(waitedRunID)
			}
			s.envMu.Unlock()
			return s.waitExistingEnvRun(ctx, waitedRunID, done)
		}
		s.envMu.Unlock()
	}
	r := s.Readiness()
	s.envMu.Lock()
	if s.ctx != nil && s.ctx.Err() != nil {
		st := cloneEnvState(s.envState)
		s.envMu.Unlock()
		return st, Err("service_closing")
	}
	if !cancelExisting && s.envState.Phase == EnvPhaseRunning {
		waitedRunID, done, hook := s.envRunID, s.envDone, s.envWaitHook
		if hook != nil {
			hook(waitedRunID)
		}
		s.envMu.Unlock()
		return s.waitExistingEnvRun(ctx, waitedRunID, done)
	}
	prevCancel := s.envCancel
	runCtx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	s.envRunID++
	runID := s.envRunID
	s.envCancel = cancel
	s.envDone = done
	s.envState = EnvironmentState{
		Seq:           s.envState.Seq,
		Phase:         EnvPhaseRunning,
		Trigger:       trigger,
		TargetVersion: envTargetVersion(),
		Steps:         defaultSetupSteps(r, false),
		Cancelable:    true,
	}
	s.publishEnvironmentLocked()
	s.envMu.Unlock()

	defer func() {
		s.envMu.Lock()
		if s.envDone == done {
			s.envDone = nil
		}
		s.envMu.Unlock()
		close(done)
	}()

	if prevCancel != nil {
		prevCancel()
	}

	s.cliInstallMu.Lock()
	defer func() {
		s.cliInstallMu.Unlock()
		cancel()
	}()

	if !s.isCurrentEnvRun(runID) || runCtx.Err() != nil {
		return s.markEnvCancelledIfCurrent(runID), Err("cancelled")
	}

	if apiErr := s.envStepDirectories(runID, runCtx); apiErr != nil {
		return s.failEnvStep(runID, StepDirectories, EnvPhaseFailed, apiErr)
	}

	if phase, apiErr := s.envStepCLI(runID, runCtx, retryDelays); apiErr != nil {
		if phase == EnvPhaseCancelled {
			return s.markEnvCancelledIfCurrent(runID), apiErr
		}
		return s.failEnvStep(runID, StepCLI, phase, apiErr)
	}

	if apiErr := s.envStepWorkspace(runID, runCtx); apiErr != nil {
		if runCtx.Err() != nil || apiErr.Code == "cancelled" {
			return s.markEnvCancelledIfCurrent(runID), Err("cancelled")
		}
		return s.failEnvStep(runID, StepWorkspace, EnvPhaseFailed, apiErr)
	}

	s.envStepDeviceScan(runID, runCtx)

	if !s.isCurrentEnvRun(runID) || runCtx.Err() != nil {
		return s.markEnvCancelledIfCurrent(runID), Err("cancelled")
	}

	s.envMu.Lock()
	ok := s.finishEnvironmentLocked(runID, EnvPhaseReady, nil)
	out := cloneEnvState(s.envState)
	s.envMu.Unlock()
	if ok && s.Bus != nil {
		_ = s.Bus.Publish("sync.reset", map[string]string{"reason": "environment_ready"})
	}
	return out, nil
}

func (s *Service) isCurrentEnvRun(runID uint64) bool {
	s.envMu.Lock()
	defer s.envMu.Unlock()
	return s.envRunID == runID
}

func (s *Service) markEnvCancelledIfCurrent(runID uint64) EnvironmentState {
	s.envMu.Lock()
	defer s.envMu.Unlock()
	if s.envRunID == runID && s.envState.Phase == EnvPhaseRunning {
		for i := range s.envState.Steps {
			if s.envState.Steps[i].Status == StepRunning {
				s.envState.Steps[i].Status = StepPending
				s.envState.Steps[i].Detail = ""
				s.envState.Steps[i].Progress = nil
			}
		}
		s.finishEnvironmentLocked(runID, EnvPhaseCancelled, nil)
	}
	return cloneEnvState(s.envState)
}

func (s *Service) failEnvStep(runID uint64, id SetupStepID, phase EnvironmentPhase, apiErr *ApiError) (EnvironmentState, *ApiError) {
	s.envMu.Lock()
	defer s.envMu.Unlock()
	if s.envRunID == runID {
		for i := range s.envState.Steps {
			if s.envState.Steps[i].ID == id {
				s.envState.Steps[i].Status = StepFailed
				s.envState.Steps[i].Progress = nil
				s.envState.Steps[i].Error = clone(apiErr)
				break
			}
		}
		s.finishEnvironmentLocked(runID, phase, apiErr)
	}
	return cloneEnvState(s.envState), apiErr
}

func (s *Service) envStepDirectories(runID uint64, ctx context.Context) *ApiError {
	if ctx.Err() != nil {
		return Err("cancelled")
	}
	r := s.Readiness()
	ws := strings.TrimSpace(str(r.Workspace.Path))
	if r.Results.Exists && r.Models.Exists && r.Workspace.Configured {
		s.updateEnvironmentStep(runID, StepDirectories, func(st *SetupStep) {
			st.Status, st.Summary, st.Detail, st.Error = StepDone, ws, "", nil
		})
		return nil
	}
	s.updateEnvironmentStep(runID, StepDirectories, func(st *SetupStep) {
		st.Status, st.Summary, st.Error = StepRunning, ws, nil
	})
	if ws != "" && !filepath.IsAbs(ws) {
		return Err("invalid_request")
	}
	if !r.Workspace.Initialized && ws != "" && !canInitWorkspaceDir(ws) {
		return Conflict("output_exists")
	}
	resp, apiErr := s.Provision()
	if apiErr != nil {
		return apiErr
	}
	ws = strings.TrimSpace(str(resp.Effective.WorkspaceRoot))
	s.updateEnvironmentStep(runID, StepDirectories, func(st *SetupStep) {
		st.Status, st.Summary, st.Detail, st.Error = StepDone, ws, "", nil
	})
	return nil
}

func (s *Service) envStepCLI(runID uint64, ctx context.Context, retryDelays []time.Duration) (EnvironmentPhase, *ApiError) {
	if ctx.Err() != nil {
		return EnvPhaseCancelled, Err("cancelled")
	}
	s.clearProbeCache()
	u := s.userSettings()
	p := s.probe(u)
	if p.Status == "ok" && p.Path != nil {
		s.recoverAfterCLICompatible(u)
		ver := strings.TrimPrefix(strings.TrimSpace(str(p.Version)), "v")
		summary := ""
		if ver != "" {
			summary = "v" + ver
		}
		s.updateEnvironmentStep(runID, StepCLI, func(st *SetupStep) {
			st.Status, st.Summary, st.Detail, st.Progress, st.Error = StepDone, summary, "", nil, nil
		})
		return EnvPhaseRunning, nil
	}
	if s.paths != nil {
		return EnvPhaseBoundBlocked, cliProbeError(p)
	}

	s.updateEnvironmentStep(runID, StepCLI, func(st *SetupStep) {
		st.Status, st.Error = StepRunning, nil
	})

	report := func(prog installProgress) {
		s.updateEnvironmentStep(runID, StepCLI, func(st *SetupStep) {
			st.Status = StepRunning
			if prog.Message != "" {
				st.Detail = prog.Message
			}
			st.Progress = clone(prog.Progress)
		})
	}

	var apiErr *ApiError
	for attempt := 0; ; attempt++ {
		if _, apiErr = s.installCLILocked(ctx, report); apiErr == nil {
			break
		}
		if ctx.Err() != nil || apiErr.Code == "cancelled" {
			return EnvPhaseCancelled, Err("cancelled")
		}
		if cur := s.userSettings(); s.probe(cur).Status == "ok" {
			s.recoverAfterCLICompatible(cur)
			apiErr = nil
			break
		}
		if attempt >= len(retryDelays) || !isRetryableEnvError(apiErr) {
			return EnvPhaseFailed, apiErr
		}
		if !sleepContext(ctx, retryDelays[attempt]) {
			return EnvPhaseCancelled, Err("cancelled")
		}
		if cur := s.userSettings(); s.probe(cur).Status == "ok" {
			s.recoverAfterCLICompatible(cur)
			apiErr = nil
			break
		}
	}
	s.finishDirectCLIInstall(ctx)
	curProbe := s.probe(s.userSettings())
	ver := strings.TrimPrefix(strings.TrimSpace(str(curProbe.Version)), "v")
	summary := ""
	if ver != "" {
		summary = "v" + ver
	}
	s.updateEnvironmentStep(runID, StepCLI, func(st *SetupStep) {
		st.Status, st.Summary, st.Detail, st.Progress, st.Error = StepDone, summary, "", nil, nil
	})
	return EnvPhaseRunning, nil
}

func (s *Service) envStepWorkspace(runID uint64, ctx context.Context) *ApiError {
	if ctx.Err() != nil {
		return Err("cancelled")
	}
	r := s.Readiness()
	if r.Workspace.Initialized {
		s.updateEnvironmentStep(runID, StepWorkspace, func(st *SetupStep) {
			st.Status, st.Detail, st.Error = StepDone, "", nil
		})
		return nil
	}
	out := strings.TrimSpace(str(r.Workspace.Path))
	if out == "" || !filepath.IsAbs(out) {
		return Err("invalid_request")
	}
	s.updateEnvironmentStep(runID, StepWorkspace, func(st *SetupStep) {
		st.Status, st.Error = StepRunning, nil
	})
	if !canInitWorkspaceDir(out) {
		return Conflict("output_exists")
	}
	if os.MkdirAll(filepath.Dir(out), 0o700) != nil {
		return Err("internal_error")
	}
	p := s.probe(s.userSettings())
	if p.Status != "ok" || p.Path == nil {
		return cliProbeError(p)
	}
	execOut, err := s.exec(ctx, *p.Path, "init", "--out", out)
	if err != nil {
		if ctx.Err() != nil {
			return Err("cancelled")
		}
		return Err("internal_error")
	}
	if execOut.ExitCode != 0 {
		var limitations []string
		if parsed, parseErr := inferyard.Parse(execOut.Stdout); parseErr == nil {
			for _, reason := range parsed.Limitations {
				if fixedReason.MatchString(reason) {
					limitations = append(limitations, reason)
				}
			}
		}
		return &ApiError{Code: "cli_error", Message: Err("cli_error").Message, Limitations: limitations}
	}
	if !s.Readiness().Workspace.Initialized {
		return Err("settings_incomplete")
	}
	s.updateEnvironmentStep(runID, StepWorkspace, func(st *SetupStep) {
		st.Status, st.Detail, st.Error = StepDone, "", nil
	})
	return nil
}

func (s *Service) envStepDeviceScan(runID uint64, ctx context.Context) {
	if ctx.Err() != nil {
		return
	}
	s.updateEnvironmentStep(runID, StepDeviceScan, func(st *SetupStep) {
		st.Status, st.Error = StepRunning, nil
	})
	_ = s.RefreshAssets()
	_ = s.RefreshDevice()
	deadline := time.NewTimer(envDeviceWaitLimit)
	defer deadline.Stop()
	ticker := time.NewTicker(80 * time.Millisecond)
	defer ticker.Stop()
	for {
		s.mu.Lock()
		refreshing := s.device.Refreshing
		captured := s.device.CapturedAt != nil
		lastErr := s.device.LastError
		s.mu.Unlock()
		if !refreshing && (captured || lastErr != nil) {
			status := StepDone
			if lastErr != nil {
				status = StepSkipped
			}
			s.updateEnvironmentStep(runID, StepDeviceScan, func(st *SetupStep) {
				st.Status, st.Detail, st.Error = status, "", nil
			})
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-deadline.C:
			s.updateEnvironmentStep(runID, StepDeviceScan, func(st *SetupStep) {
				st.Status, st.Detail, st.Error = StepSkipped, "", nil
			})
			return
		case <-ticker.C:
		}
	}
}
