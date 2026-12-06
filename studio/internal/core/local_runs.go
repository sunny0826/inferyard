package core

import (
	"cmp"
	"context"
	"inferyard/studio/internal/inferyard"
	"os"
	"path/filepath"
	"time"
)

type CandidateRunsRequest struct {
	Candidates         []CandidateRun
	AllowSingleBundle  bool
	ExistingService    *EngineState
	SweepID            string `json:"-"`
	InitialExclusivity string `json:"initial_exclusivity,omitempty"`
}

type candidateRunState struct {
	candidate, family, group string
	attach                   chan EngineState
	initial, reused, bound   *EngineState
	description              inferyard.CandidateDescription
	size, modTime            int64
	fingerprinted            bool
}

func (s *Service) StartCandidateRuns(req CandidateRunsRequest) ([]RunTask, *ApiError) {
	s.settingsMu.Lock()
	defer s.settingsMu.Unlock()
	if len(req.Candidates) < 1 || (len(req.Candidates) == 1 && !req.AllowSingleBundle) {
		return nil, Err("invalid_request")
	}
	u := s.userSettings()
	results := s.resultsRoot(u)
	if results == nil {
		return nil, Conflict("settings_incomplete")
	}
	probe := s.probe(u)
	if probe.Status != "ok" {
		return nil, cliProbeError(probe)
	}
	group := uuid()
	entries := make([]*runEntry, 0, len(req.Candidates))
	seen := map[string]bool{}
	family, model := "", ""
	for i, candidate := range req.Candidates {
		path, failure := s.candidateFile(candidate.CandidatePath)
		if failure != nil {
			return nil, failure
		}
		var size, modTime int64
		var fingerprinted bool
		if st, err := os.Stat(path); err == nil {
			size, modTime, fingerprinted = st.Size(), st.ModTime().UnixNano(), true
		}
		var desc inferyard.CandidateDescription
		if candidate.Description != nil {
			desc = *candidate.Description
		} else if desc, failure = s.describeCandidateCached(s.ctx, path); failure != nil {
			return nil, failure
		}
		if desc.Definition != "local-engine-description.v2" || desc.Family != candidate.Family {
			return nil, Err("candidate_mismatch")
		}
		if i == 0 {
			family, model = desc.Family, desc.Assets.Model.Path
		}
		if desc.Family != family || desc.Assets.Model.Path != model {
			return nil, Err("candidate_mismatch")
		}
		_, root, bundle, err := readConfig(path)
		if err != nil || bundle != candidate.Bundle || seen[bundle] {
			return nil, Err("invalid_request")
		}
		if root, err = Resolve(*results, root); err != nil {
			return nil, Conflict("output_root_outside_results")
		}
		seen[bundle] = true
		local := &candidateRunState{
			candidate: path, family: desc.Family, group: group, attach: make(chan EngineState, 1),
			description: desc, size: size, modTime: modTime, fingerprinted: fingerprinted,
		}
		if req.ExistingService != nil {
			if req.ExistingService.Pid <= 0 || req.ExistingService.Endpoint != desc.Endpoint.URL || !validBindingEndpoint(req.ExistingService.Endpoint) {
				return nil, Err("invalid_request")
			}
			svcCopy := *req.ExistingService
			if desc.Family == "lmstudio" {
				if i == 0 {
					local.initial = &svcCopy
				}
			} else {
				local.reused = &svcCopy
			}
		}
		backend := BackendFromConfigTOML(path)
		if backend == "" {
			var execPath string
			if len(desc.Launch.Argv) > 0 {
				execPath = desc.Launch.Argv[0]
			}
			backend = DetectEngineBackend(desc.Family, execPath, desc.Adapter, "", "", "", true)
		}
		var modelName, engineName string
		if req.ExistingService != nil {
			modelName, engineName = req.ExistingService.ModelName, req.ExistingService.EngineName
		}
		if modelName == "" {
			if desc.Launch.ServedModel != "" {
				modelName = desc.Launch.ServedModel
			} else if desc.Assets.Model.Path != "" {
				modelName = filepath.Base(desc.Assets.Model.Path)
			}
		}
		engineName = cmp.Or(engineName, desc.Adapter)
		task := RunTask{
			TaskId: uuid(), Kind: "run", State: "starting", Queued: true, Bundle: &bundle, CreatedAt: now(),
			CandidatePath: &path, ModelName: modelName, EngineName: engineName, EngineFamily: desc.Family,
			Backend: backend, ReasoningMode: desc.Generation.ReasoningMode,
		}
		entries = append(entries, &runEntry{
			Task: task, root: root, binary: *probe.Path, Resources: []ResourceSample{}, local: local,
			initialExclusivity: normalizeInitialExclusivity(req.InitialExclusivity),
		})
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if failure := s.admitRunForLocked(req.SweepID); failure != nil {
		return nil, failure
	}
	if s.runsActiveLocked() {
		return nil, Err("run_active")
	}
	return s.enqueueRunsLocked(entries), nil
}

func (s *Service) BindCandidateService(taskID string, pid int64, endpoint string) *ApiError {
	if pid <= 0 || !validBindingEndpoint(endpoint) {
		return Err("invalid_request")
	}
	ticks, err := s.processTicks(pid)
	if err != nil || ticks <= 0 {
		return Err("service_identity_unavailable")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closing {
		return Err("service_closing")
	}
	for _, entry := range s.runs {
		if entry.local != nil && entry.local.bound != nil && entry.local.family == "lmstudio" && entry.local.bound.Pid == pid && entry.local.bound.StartTicks == ticks {
			return Err("local_engine_service_reused")
		}
	}
	for _, entry := range s.runs {
		if entry.Task.TaskId != taskID {
			continue
		}
		if entry.local == nil || entry.local.family != "lmstudio" || !entry.Task.AwaitingService || terminal(entry.Task.State) || entry.Task.State == "cancelling" {
			return Conflict("invalid_state")
		}
		select {
		case entry.local.attach <- EngineState{State: "running", Pid: pid, Endpoint: endpoint, Local: true}:
			entry.Task.AwaitingService = false
			s.state(entry)
			return nil
		default:
			return Conflict("invalid_state")
		}
	}
	return Err("not_found")
}

func (s *Service) candidateStage(t *runEntry, stage string, awaiting bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	t.Task.PreparationStage, t.Task.AwaitingService = stage, awaiting
	s.state(t)
}

func (s *Service) reusableGroupEngine(t *runEntry, desc inferyard.CandidateDescription) (EngineState, bool) {
	s.mu.Lock()
	if s.closing || s.orphan != nil || s.engine == nil || s.engine.state.State != "running" {
		s.mu.Unlock()
		return EngineState{}, false
	}
	var matched *runEntry
	for _, prev := range s.runs {
		if prev == t {
			break
		}
		if prev.local != nil && prev.local.group == t.local.group && prev.local.bound != nil {
			matched = prev
		}
	}
	if matched == nil {
		s.mu.Unlock()
		return EngineState{}, false
	}
	state, bound, prevDesc := clone(s.engine.state), matched.local.bound, matched.local.description
	s.mu.Unlock()
	if state.Pid <= 0 || state.Pid != bound.Pid || state.StartTicks <= 0 || state.StartTicks != bound.StartTicks ||
		state.Endpoint != desc.Endpoint.URL || prevDesc.Family != desc.Family ||
		prevDesc.Assets.Model.Path != desc.Assets.Model.Path || prevDesc.Conditions.ContextSize != desc.Conditions.ContextSize {
		return EngineState{}, false
	}
	if ticks, err := s.processTicks(state.Pid); err != nil || ticks != state.StartTicks {
		return EngineState{}, false
	}
	return state, true
}

func (s *Service) validateAttachedCandidateState(state *EngineState, endpointURL string) *ApiError {
	if state.Endpoint != endpointURL {
		return Err("candidate_endpoint_mismatch")
	}
	state.StartTicks, _ = s.processTicks(state.Pid)
	if state.StartTicks <= 0 {
		return Err("service_identity_unavailable")
	}
	return nil
}

func (s *Service) prepareCandidateRun(ctx context.Context, t *runEntry) (failure *ApiError) {
	ownedStarted := false
	defer func() {
		if failure != nil && ownedStarted {
			cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
			defer cancel()
			if cleanupFailure := s.stopEngineForHandoff(cleanup); cleanupFailure != nil {
				cloned := clone(*failure)
				if cloned.Details == nil {
					cloned.Details = map[string]any{}
				}
				cloned.Details["cleanup_warning"] = cleanupFailure.Code
				failure = &cloned
			}
		}
	}()
	if ctx.Err() != nil {
		return Err("cancelled")
	}
	s.mu.Lock()
	blocked := false
	for _, prev := range s.runs {
		if prev == t {
			break
		}
		if prev.local != nil && prev.local.group == t.local.group &&
			(prev.Task.State != "done" || prev.Task.Exit == nil || prev.Task.Exit.ExitCode != 0 || str(prev.Task.Exit.Completeness) != "complete") {
			blocked = true
		}
	}
	s.mu.Unlock()
	if blocked {
		return Err("previous_scope_incomplete")
	}
	desc := t.local.description
	if st, statErr := os.Stat(t.local.candidate); !t.local.fingerprinted || statErr != nil || st.Size() != t.local.size || st.ModTime().UnixNano() != t.local.modTime {
		if desc, failure = s.DescribeCandidate(ctx, t.local.candidate); failure != nil {
			return failure
		}
	}
	var state EngineState
	switch {
	case t.local.family == "lmstudio":
		if t.local.initial != nil {
			state = *t.local.initial
		} else {
			s.candidateStage(t, "awaiting_service", true)
			select {
			case <-ctx.Done():
				return Err("cancelled")
			case state = <-t.local.attach:
			}
		}
		if apiErr := s.validateAttachedCandidateState(&state, desc.Endpoint.URL); apiErr != nil {
			return apiErr
		}
		s.mu.Lock()
		reused := false
		for _, prev := range s.runs {
			if prev.local != nil && prev.local.bound != nil && prev.local.family == "lmstudio" && prev != t &&
				prev.local.bound.Pid == state.Pid && prev.local.bound.StartTicks == state.StartTicks {
				reused = true
			}
		}
		s.mu.Unlock()
		if reused {
			return Err("local_engine_service_reused")
		}
	case t.local.reused != nil:
		state = *t.local.reused
		if apiErr := s.validateAttachedCandidateState(&state, desc.Endpoint.URL); apiErr != nil {
			return apiErr
		}
	default:
		if groupState, ok := s.reusableGroupEngine(t, desc); ok {
			state, ownedStarted = groupState, true
		} else {
			s.candidateStage(t, "switching_service", false)
			if failure := s.stopEngineForHandoff(ctx); failure != nil {
				return failure
			}
			if ctx.Err() != nil {
				return Err("cancelled")
			}
			s.candidateStage(t, "starting_engine", false)
			if state, failure = s.StartEngine(t.local.candidate); failure != nil {
				return failure
			}
			ownedStarted = true
			if state, failure = s.awaitSingleEngineReady(ctx, state, true); failure != nil {
				return failure
			}
		}
	}
	if ctx.Err() != nil {
		return Err("cancelled")
	}
	s.candidateStage(t, "binding", false)
	workspace := workspaceRoot(s.userSettings())
	if workspace == nil {
		return Conflict("settings_incomplete")
	}
	output, failure := NextOutput(*workspace, "bound", str(t.Task.Bundle))
	if failure != nil {
		return failure
	}
	args, failure := BindArgs(t.local.candidate, output, state.Pid, state.Endpoint)
	if failure != nil {
		return failure
	}
	out, err := s.exec(ctx, t.binary, args...)
	if ctx.Err() != nil {
		return Err("cancelled")
	}
	if failure := exitError(out, err); failure != nil {
		return failure
	}
	if out.ExitCode != 0 {
		return Err("cli_error")
	}
	if ticks, identityErr := s.processTicks(state.Pid); identityErr != nil || ticks != state.StartTicks {
		return Err("candidate_binding_invalid")
	}
	config := filepath.Join(output, "config.toml")
	if _, root, bundle, err := readConfig(config); err != nil || bundle != str(t.Task.Bundle) || root != t.root {
		return Err("candidate_binding_invalid")
	}
	s.mu.Lock()
	t.local.bound, t.Task.ConfigPath, t.Task.PreparationStage, t.Task.AwaitingService = &state, &config, "", false
	t.args = []string{"run", "--config", config}
	s.state(t)
	s.mu.Unlock()
	return nil
}

func (s *Service) finishCandidatePreparation(t *runEntry, ctx context.Context, failure *ApiError) {
	s.mu.Lock()
	defer s.mu.Unlock()
	t.Task.State, t.Task.Error, t.Task.FinishedAt, t.Task.AwaitingService = "failed", failure, ptr(now()), false
	if ctx.Err() != nil || failure.Code == "cancelled" {
		t.Task.State = "cancelled"
	}
	s.state(t)
}

func (s *Service) awaitSingleEngineReady(ctx context.Context, state EngineState, waitStopping bool) (EngineState, *ApiError) {
	waiting := func(st string) bool { return st == "starting" || (waitStopping && st == "stopping") }
	if waiting(state.State) {
		wake, unsub := s.subscribeBusWake()
		defer unsub()
		for waiting(state.State) {
			if !waitEngineEventOrTick(ctx, wake, 100*time.Millisecond) {
				return state, Err("cancelled")
			}
			state = s.Engine()
		}
	}
	if state.State != "running" {
		if state.Error != nil {
			return state, state.Error
		}
		return state, Err("engine_start_failed")
	}
	return state, nil
}

func waitEngineEventOrTick(ctx context.Context, wake <-chan struct{}, fallback time.Duration) bool {
	timer := time.NewTimer(fallback)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-wake:
		return true
	case <-timer.C:
		return true
	}
}

func (s *Service) cleanupCancelledCandidate(ctx context.Context, t *runEntry) {
	if ctx.Err() == nil || t.local.family == "lmstudio" || t.local.reused != nil {
		return
	}
	cleanup, stop := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer stop()
	if failure := s.stopEngineForHandoff(cleanup); failure != nil {
		s.mu.Lock()
		t.Task.Error = failure
		s.state(t)
		s.mu.Unlock()
	}
}
