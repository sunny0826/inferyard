package core

import (
	"context"
	"os"
	"path/filepath"
	"time"

	"inferyard/internal/evidence"
	"inferyard/studio/internal/inferyard"
	"inferyard/studio/internal/l10n"
)

func (s *Service) resolveContextSpeedBackend(engine string) (string, *ApiError) {
	for _, entry := range s.registry().engines {
		if entry.engine.Name == engine {
			if entry.installation != "" {
				return "", Err("local_engine_context_speed_unsupported")
			}
			return NormalizeComputeBackend(entry.engine.Backend), nil
		}
	}
	return "", nil
}

func (s *Service) buildContextSpeedEntry(req StartContextSpeedRequest, speedBackend string) (*runEntry, *ApiError) {
	u := s.userSettings()
	w, results := workspaceRoot(u), s.resultsRoot(u)
	if w == nil || results == nil {
		return nil, Conflict("settings_incomplete")
	}
	p := s.probe(u)
	if p.Status != "ok" {
		return nil, cliProbeError(p)
	}
	id := uuid()
	ops, e := Resolve(*w, filepath.Join(*w, "context-speed-operations", id))
	if e != nil {
		return nil, Err("invalid_request")
	}
	batch, e := Resolve(*results, filepath.Join(*results, "context-speed-"+id))
	if e != nil {
		return nil, Conflict("output_root_outside_results")
	}
	recordRoot, e := Resolve(*w, filepath.Join(*w, "logs", "context-speed-tasks"))
	if e != nil {
		return nil, Err("invalid_request")
	}
	return &runEntry{
		Task: RunTask{
			TaskId: id, Kind: "context_speed", State: "starting", Backend: speedBackend, CreatedAt: now(),
			ContextSpeed: &ContextSpeedTask{Model: req.Model, Engine: req.Engine, Context: req.Context, Stage: "preparing", Operations: ops},
		},
		root: batch, binary: *p.Path, recordRoot: recordRoot,
	}, nil
}

func (s *Service) StartContextSpeed(req StartContextSpeedRequest) (RunTask, *ApiError) {
	if req.Model == "" || req.Engine == "" || !inferyard.ValidContextSpeedContext(req.Context) {
		return RunTask{}, Err("invalid_request")
	}
	speedBackend, apiErr := s.resolveContextSpeedBackend(req.Engine)
	if apiErr != nil {
		return RunTask{}, apiErr
	}
	s.settingsMu.Lock()
	defer s.settingsMu.Unlock()
	t, apiErr := s.buildContextSpeedEntry(req, speedBackend)
	if apiErr != nil {
		return RunTask{}, apiErr
	}
	ctx, cancel := context.WithCancel(s.ctx)
	t.cancel = cancel
	s.mu.Lock()
	defer s.mu.Unlock()
	if failure := s.admitContextSpeedLocked(t); failure != nil {
		cancel()
		return RunTask{}, failure
	}
	s.runs = append(s.runs, t)
	s.speedPreparing.Add(1)
	_ = s.Bus.Publish("run.state", map[string]any{"task": t.Task})
	go s.runContextSpeedPrepareAsync(ctx, cancel, t, req)
	return clone(t.Task), nil
}

func (s *Service) admitContextSpeedLocked(t *runEntry) *ApiError {
	if e := s.admitRunLocked(); e != nil {
		return e
	}
	if s.runsActiveLocked() {
		return Conflict("run_active")
	}
	if s.engine != nil && !terminalEngine(s.engine.state.State) {
		return Conflict("engine_active")
	}
	if err := saveSpeedTask(t.recordRoot, t.Task); err != nil {
		return Err("task_record_write_failed")
	}
	return nil
}

func (s *Service) runContextSpeedPrepareAsync(ctx context.Context, cancel context.CancelFunc, t *runEntry, req StartContextSpeedRequest) {
	defer s.speedPreparing.Done()
	defer cancel()
	failure := s.prepareContextSpeed(ctx, t, req)
	s.mu.Lock()
	defer s.mu.Unlock()
	if failure != nil || ctx.Err() != nil || s.closing {
		t.Task.State = "failed"
		if ctx.Err() != nil {
			t.Task.State = "cancelled"
		}
		t.Task.Error, t.Task.FinishedAt = failure, ptr(now())
	} else {
		t.Task.Queued, t.Task.ContextSpeed.Stage, t.cancel = true, "queued", nil
		s.signal()
	}
	s.state(t)
}

func terminalEngine(state string) bool { return state == "stopped" || state == "failed" }

func (s *Service) speedCommandResult(ctx context.Context, t *runEntry, args ...string) (inferyard.CommandResult, *ApiError) {
	if ctx.Err() != nil {
		return inferyard.CommandResult{}, Err("cancelled")
	}
	for i, arg := range args {
		if arg == "--out" && i+1 < len(args) {
			if e := s.validateSpeedOutPath(args[i+1]); e != nil {
				return inferyard.CommandResult{}, e
			}
		}
	}
	out, err := s.exec(ctx, t.binary, args...)
	if ctx.Err() != nil {
		return inferyard.CommandResult{}, Err("cancelled")
	}
	if err != nil {
		return inferyard.CommandResult{}, Err("cli_error")
	}
	if out.ExitCode != 0 {
		failure := exitError(out, nil)
		if failure == nil {
			failure = Err("cli_error")
		}
		return inferyard.CommandResult{}, applySpeedFailureMessage(failure)
	}
	parsed, err := inferyard.Parse(out.Stdout)
	if err != nil {
		return inferyard.CommandResult{}, Err("cli_error")
	}
	return parsed, nil
}

func (s *Service) speedCommand(ctx context.Context, t *runEntry, args ...string) *ApiError {
	_, err := s.speedCommandResult(ctx, t, args...)
	return err
}

func (s *Service) speedStage(t *runEntry, stage string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	t.Task.ContextSpeed.Stage = stage
	s.state(t)
}

func speedFailureMessage(reason string) string {
	switch reason {
	case "human_corpus_review_required":
		return l10n.TR("core.context_speed.err.corpus_review_required")
	case "context_unsupported", "model_context_unsupported":
		return l10n.TR("core.context_speed.err.context_unsupported")
	case "device_preflight_blocked", "insufficient_host_memory", "insufficient_device_memory":
		return l10n.TR("core.context_speed.err.resource_budget_blocked")
	}
	return ""
}

type speedExecOutcome struct {
	out            inferyard.Execution
	err            error
	ownershipError bool
}

func (s *Service) applySpeedLiveEvents(t *runEntry, inbox *liveEventInbox, streamed *bool) {
	for _, ev := range inbox.drain() {
		if ev.Kind != inferyard.LiveEventBatchTrialSealed || ev.Completed <= 0 {
			continue
		}
		*streamed = true
		s.mu.Lock()
		if ev.Completed > t.Task.ContextSpeed.Completed {
			t.Task.ContextSpeed.Completed = ev.Completed
			s.state(t)
		}
		s.mu.Unlock()
	}
}

func (s *Service) checkSpeedDiskRuns(t *runEntry, cancel context.CancelFunc) bool {
	if t.Task.ContextSpeed.Plan == nil {
		return false
	}
	runs, e := evidence.ContextSpeedRuns(t.root, t.Task.ContextSpeed.Plan.SHA256, t.Task.ContextSpeed.Plan.TrialIDs)
	if e != nil {
		cancel()
		return true
	}
	count := 0
	for _, r := range runs {
		if r.State == evidence.Sealed {
			count++
		}
	}
	s.mu.Lock()
	if t.Task.ContextSpeed.Completed != count {
		t.Task.ContextSpeed.Completed = count
		s.state(t)
	}
	s.mu.Unlock()
	return false
}

func (s *Service) runSpeedProcess(ctx context.Context, cancel context.CancelFunc, t *runEntry, exclusivity *runExclusivityTracker) speedExecOutcome {
	inbox := newLiveEventInbox()
	execCtx := inferyard.WithEventHandler(inferyard.WithDrainGrace(ctx, 10*time.Second), inbox.push)
	done := make(chan speedExecOutcome, 1)
	go func() {
		if e := s.speedExecutionBoundary(t); e != nil {
			done <- speedExecOutcome{out: inferyard.Execution{ExitCode: 4}, err: e}
			return
		}
		eng := s.Engine()
		out, err := s.exec(execCtx, t.binary, s.withDirtyRecoveryArgs(t.args, eng.Pid, eng.StartTicks)...)
		done <- speedExecOutcome{out: out, err: err}
	}()
	ticker := time.NewTicker(fallbackTailInterval)
	defer ticker.Stop()
	var completed speedExecOutcome
	var ownershipError, streamed bool
	for {
		select {
		case <-inbox.wake:
			s.applySpeedLiveEvents(t, inbox, &streamed)
		case completed = <-done:
			s.applySpeedLiveEvents(t, inbox, &streamed)
			if s.checkSpeedDiskRuns(t, cancel) {
				ownershipError = true
			}
			completed.ownershipError = ownershipError
			return completed
		case <-ticker.C:
			s.applySpeedLiveEvents(t, inbox, &streamed)
			exclusivity.poll(ctx, t)
			if !streamed && s.checkSpeedDiskRuns(t, cancel) {
				ownershipError = true
			}
		}
	}
}

func classifySpeedExecOutcome(ctx context.Context, outcome speedExecOutcome) (string, *ApiError) {
	switch {
	case outcome.ownershipError:
		return "failed", Err("run_identity_mismatch")
	case outcome.out.ExitCode == 130:
		return "cancelled", nil
	case outcome.out.ExitCode < 0:
		return "failed", Err("cli_forced_or_unfinished_exit")
	case outcome.err != nil && ctx.Err() == nil:
		return "failed", Err("cli_error")
	case outcome.out.ExitCode != 0 && outcome.out.ExitCode != 3:
		return "failed", exitError(outcome.out, nil)
	case ctx.Err() != nil:
		return "cancelled", nil
	default:
		return "done", nil
	}
}

func (s *Service) readAndApplySpeedResult(t *runEntry, state *string, failure **ApiError) {
	if _, e := os.Stat(filepath.Join(t.root, "batch.json")); e != nil {
		return
	}
	readCtx, stop := context.WithTimeout(context.WithoutCancel(s.ctx), 5*time.Second)
	s.mu.Lock()
	t.cancel, t.Task.ContextSpeed.Stage = stop, "reading"
	s.state(t)
	readingTask := clone(t.Task.ContextSpeed)
	s.mu.Unlock()
	result, e := s.readContextSpeed(readCtx, t.binary, readingTask)
	stop()
	s.mu.Lock()
	defer s.mu.Unlock()
	if e != nil {
		if *state == "done" {
			*state = "failed"
		}
		if *failure == nil {
			*failure = e
		}
		return
	}
	t.Task.ContextSpeed.DisplayModel = result.Metadata.Model.DisplayName
	t.Task.ContextSpeed.DisplayEngine = result.Metadata.Engine.Release
	t.Task.ContextSpeed.Completed = result.Execution.Counts.Completed
	t.Task.ContextSpeed.Batch.Runs = []inferyard.SpeedRunRef{}
	for _, sample := range result.Samples {
		if sample.Run != nil {
			t.Task.ContextSpeed.Batch.Runs = append(t.Task.ContextSpeed.Batch.Runs, *sample.Run)
		}
	}
}

func (s *Service) executeContextSpeed(t *runEntry) {
	ctx, cancel := context.WithCancel(s.ctx)
	defer cancel()
	s.mu.Lock()
	t.cancel = cancel
	if t.Task.State == "cancelling" {
		cancel()
	} else {
		t.Task.State = "running"
	}
	t.Task.ContextSpeed.Stage, t.commandActive = "measuring", true
	s.state(t)
	s.mu.Unlock()
	exclusivity := s.startRunExclusivity(ctx, t)
	outcome := s.runSpeedProcess(ctx, cancel, t, exclusivity)
	s.mu.Lock()
	t.commandActive = false
	t.Task.Exit = &RunExit{ExitCode: int64(outcome.out.ExitCode), Limitations: []string{}}
	if r, e := inferyard.Parse(outcome.out.Stdout); e == nil {
		t.Task.Exit.CliStatus, t.Task.Exit.Completeness, t.Task.Exit.Limitations = &r.Status, &r.Completeness, r.Limitations
	}
	s.mu.Unlock()
	state, failure := classifySpeedExecOutcome(ctx, outcome)
	s.readAndApplySpeedResult(t, &state, &failure)
	exclusivity.finish(t)
	s.mu.Lock()
	defer s.mu.Unlock()
	t.Task.State, t.Task.Error, t.Task.FinishedAt, t.Task.ContextSpeed.Stage = state, failure, ptr(now()), state
	s.state(t)
}
