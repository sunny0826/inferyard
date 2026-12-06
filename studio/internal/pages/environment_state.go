package pages

import (
	"encoding/json"
	"strings"

	"inferyard/studio/internal/core"
	"inferyard/studio/internal/l10n"
)

type cliRecoverySnapshot struct {
	valid          bool
	epoch          uint64
	cliGen         uint64
	ready          core.Readiness
	envState       core.EnvironmentState
	checks         core.EngineCheckOverview
	serveSupported bool
}

func eventsMayRecoverCLI(events []core.Event, reset bool) bool {
	if reset {
		return true
	}
	for _, ev := range events {
		switch ev.Type {
		case "sync.reset":
			return true
		case "env.state":
			var payload struct {
				Environment core.EnvironmentState `json:"environment"`
			}
			if json.Unmarshal(ev.Data, &payload) == nil && payload.Environment.Phase == core.EnvPhaseReady {
				return true
			}
		}
	}
	return false
}

func (s *viewState) captureCLIRecoverySnapshot() cliRecoverySnapshot {
	if s == nil || s.preview != nil || s.service == nil || (s.ctx != nil && s.ctx.Err() != nil) {
		return cliRecoverySnapshot{}
	}
	epoch, cliGen, ready := s.settingsSequence(), s.service.CLIGeneration(), s.service.Readiness()
	if ready.CLI.Status != "ok" {
		return cliRecoverySnapshot{}
	}
	return cliRecoverySnapshot{
		valid: true, epoch: epoch, cliGen: cliGen, ready: ready,
		envState: s.service.EnvironmentStatus(), checks: s.service.EngineChecks(),
		serveSupported: s.service.ServeSupported(s.nodeContext()),
	}
}

func clearOutdatedErr(err **core.ApiError) {
	if *err != nil && ((*err).Code == "cli_outdated" || (*err).Code == "cli_unavailable") {
		*err = nil
	}
}

func (s *viewState) applyCLIRecoverySnapshot(snap cliRecoverySnapshot) {
	if !snap.valid || (s.ctx != nil && s.ctx.Err() != nil) {
		return
	}
	s.appliedCLIGen = max(s.appliedCLIGen, snap.cliGen)
	wasNotOK := s.ready.CLI.Status != "ok"
	if s.refreshBatchCurrent(snap.epoch) {
		s.ready = snap.ready
	} else {
		s.ready.CLI = snap.ready.CLI
	}
	clearOutdatedErr(&s.device.LastError)
	clearOutdatedErr(&s.registry.ModelError)
	for i := range s.nodes.snapshots {
		if s.nodes.snapshots[i].Record.NodeID != core.LocalNodeID {
			continue
		}
		clearOutdatedErr(&s.nodes.snapshots[i].DeviceSnapshot.LastError)
		clearOutdatedErr(&s.nodes.snapshots[i].AssetsSnapshot.AssetsError)
		if ver := strings.TrimPrefix(strings.TrimSpace(emptyText(snap.ready.CLI.Version)), "v"); ver != "" {
			s.nodes.snapshots[i].Record.CLIVersion = ver
		}
		break
	}
	if wasNotOK || !s.checks.Supported {
		s.checks = snap.checks
	}
	s.serveSupported, s.serveProbing = snap.serveSupported, false
	s.applyEnvironmentState(snap.envState)
	if wasNotOK {
		if s.failure != nil && (s.failure.Code == "cli_outdated" || s.failure.Code == "cli_unavailable") {
			s.failure, s.failurePage = nil, ""
		}
		if s.win != nil && s.progress == nil && s.benchFlowOpen {
			s.hydrating = true
		}
		cliKey := emptyText(snap.ready.CLI.Path) + "|" + emptyText(snap.ready.CLI.Version) + "|" + snap.ready.CLI.Status
		if cliKey != s.discoveryCLI {
			s.discoveryCLI, s.discoveryLoaded = cliKey, false
		}
	}
}

func (s *viewState) applyEnvironmentState(next core.EnvironmentState) {
	if next.Phase == "" {
		return
	}
	if s.envState.Phase != "" && next.Seq != 0 && next.Seq < s.envState.Seq {
		return
	}
	prevPhase := s.envState.Phase
	s.envState = next
	if next.Phase == core.EnvPhaseRunning {
		s.envEverRunning = true
	}
	if next.Phase == core.EnvPhaseReady {
		s.envConfigOpen = false
		if s.envEverRunning && prevPhase != core.EnvPhaseReady && next.Seq != s.envReadyToastSeq {
			s.envReadyToastSeq = next.Seq
			s.enqueueStatusToast(l10n.TR("env.toast.ready"))
		}
	}
}

func (s *viewState) localCLIAvailable() bool {
	return s.ready.CLI.Status == "ok"
}

func (s *viewState) localEnvReady() bool {
	return s.ready.CLI.Status == "ok" && s.ready.Workspace.Initialized && s.ready.Results.Exists && s.ready.Models.Exists
}

func (s *viewState) environmentMissing() bool {
	return !s.localEnvReady()
}

func (s *viewState) effectiveEnvState() core.EnvironmentState {
	if s.envState.Phase != "" {
		return s.envState
	}
	r := s.ready
	dirsDone := r.Results.Exists && r.Models.Exists
	wsPath := strings.TrimSpace(emptyText(r.Workspace.Path))
	cliVer := strings.TrimPrefix(strings.TrimSpace(emptyText(r.CLI.Version)), "v")
	cliSummary := ""
	if cliVer != "" {
		cliSummary = "v" + cliVer
	}
	stepStatus := func(done bool) core.SetupStepStatus {
		return pick(done, core.StepDone, core.StepPending)
	}
	steps := []core.SetupStep{
		{ID: core.StepDirectories, Status: stepStatus(dirsDone), Summary: wsPath},
		{ID: core.StepCLI, Status: stepStatus(r.CLI.Status == "ok"), Summary: cliSummary},
		{ID: core.StepWorkspace, Status: stepStatus(r.Workspace.Initialized)},
		{ID: core.StepDeviceScan, Status: stepStatus(s.device.CapturedAt != nil && r.CLI.Status == "ok")},
	}
	if s.localEnvReady() {
		return core.EnvironmentState{Phase: core.EnvPhaseReady, Steps: steps}
	}
	if s.service != nil && s.service.BoundPaths() != nil && r.CLI.Status != "ok" {
		return core.EnvironmentState{Phase: core.EnvPhaseBoundBlocked, Steps: steps}
	}
	return core.EnvironmentState{Phase: core.EnvPhaseIdle, Steps: steps}
}

func (s *viewState) envStripVisible() bool {
	if !s.loaded || s.remoteView() {
		return false
	}
	st := s.effectiveEnvState()
	if st.Phase == core.EnvPhaseReady && s.localEnvReady() {
		return false
	}
	return st.Phase != core.EnvPhaseReady || !s.localEnvReady()
}

func (s *viewState) suppressOutdatedCLIError(e *core.ApiError) bool {
	if e == nil || (e.Code != "cli_outdated" && e.Code != "cli_unavailable") {
		return false
	}
	return s.envStripVisible()
}

func (s *viewState) startEnvironmentSetup() {
	if s.simulate(previewPrepareEnvironment) || s.service == nil {
		return
	}
	s.service.StartEnvironmentSetup()
}

func (s *viewState) cancelEnvironmentSetup() {
	if s.simulate(previewCancelEnvironment) || s.service == nil {
		return
	}
	st := s.service.CancelEnvironmentSetup()
	s.applyEnvironmentState(st)
}

func (s *viewState) envErrorForAnnouncement() *core.ApiError {
	st := s.effectiveEnvState()
	if st.Phase == core.EnvPhaseFailed || st.Phase == core.EnvPhaseBoundBlocked {
		return st.Error
	}
	return nil
}
