package core

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"time"

	"inferyard/studio/internal/evidence"
	"inferyard/studio/internal/inferyard"
	"inferyard/studio/internal/l10n"
)

func (s *Service) StartContextSpeed(req StartContextSpeedRequest) (RunTask, *ApiError) {
	if req.Model == "" || req.Engine == "" || !inferyard.ValidContextSpeedContext(req.Context) {
		return RunTask{}, Err("invalid_request")
	}
	var speedBackend string
	for _, entry := range s.registry().engines {
		if entry.engine.Name == req.Engine {
			if entry.installation != "" {
				return RunTask{}, Err("local_engine_context_speed_unsupported")
			}
			speedBackend = NormalizeComputeBackend(entry.engine.Backend)
			break
		}
	}
	s.settingsMu.Lock()
	defer s.settingsMu.Unlock()
	u := s.userSettings()
	w, results := workspaceRoot(u), s.resultsRoot(u)
	if w == nil || results == nil {
		return RunTask{}, Conflict("settings_incomplete")
	}
	p := s.probe(u)
	if p.Status != "ok" {
		return RunTask{}, cliProbeError(p)
	}
	id := uuid()
	ops, e := Resolve(*w, filepath.Join(*w, "context-speed-operations", id))
	if e != nil {
		return RunTask{}, Err("invalid_request")
	}
	batch, e := Resolve(*results, filepath.Join(*results, "context-speed-"+id))
	if e != nil {
		return RunTask{}, Conflict("output_root_outside_results")
	}
	recordRoot, e := Resolve(*w, filepath.Join(*w, "logs", "context-speed-tasks"))
	if e != nil {
		return RunTask{}, Err("invalid_request")
	}
	t := &runEntry{
		Task:       RunTask{TaskId: id, Kind: "context_speed", State: "starting", Backend: speedBackend, CreatedAt: now(), ContextSpeed: &ContextSpeedTask{Model: req.Model, Engine: req.Engine, Context: req.Context, Stage: "preparing", Operations: ops}},
		root:       batch,
		binary:     *p.Path,
		recordRoot: recordRoot,
	}
	ctx, cancel := context.WithCancel(s.ctx)
	t.cancel = cancel
	s.mu.Lock()
	defer s.mu.Unlock()
	if e := s.admitRunLocked(); e != nil {
		cancel()
		return RunTask{}, e
	}
	if s.runsActiveLocked() {
		cancel()
		return RunTask{}, Conflict("run_active")
	}
	if s.engine != nil && !terminalEngine(s.engine.state.State) {
		cancel()
		return RunTask{}, Conflict("engine_active")
	}
	if err := saveSpeedTask(recordRoot, t.Task); err != nil {
		cancel()
		return RunTask{}, Err("task_record_write_failed")
	}
	s.runs = append(s.runs, t)
	s.speedPreparing.Add(1)
	_ = s.Bus.Publish("run.state", map[string]any{"task": t.Task})
	go func() {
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
	}()
	return clone(t.Task), nil
}

func terminalEngine(state string) bool { return state == "stopped" || state == "failed" }

func (s *Service) speedCommandResult(ctx context.Context, t *runEntry, args ...string) (inferyard.CommandResult, *ApiError) {
	if ctx.Err() != nil {
		return inferyard.CommandResult{}, Err("cancelled")
	}
	for i, arg := range args {
		if arg == "--out" && i+1 < len(args) {
			w := workspaceRoot(s.userSettings())
			if w == nil {
				return inferyard.CommandResult{}, Err("settings_incomplete")
			}
			if path, e := Resolve(*w, args[i+1]); e != nil || path != filepath.Clean(args[i+1]) {
				return inferyard.CommandResult{}, Err("output_root_outside_workspace")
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
		for _, reason := range failure.Limitations {
			if message := speedFailureMessage(reason); message != "" {
				failure.Message = message
				break
			}
		}
		return inferyard.CommandResult{}, failure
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

func (s *Service) prepareContextSpeed(ctx context.Context, t *runEntry, req StartContextSpeedRequest) (failure *ApiError) {
	ownedStarted := false
	defer func() {
		if failure != nil && ownedStarted {
			cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
			defer cancel()
			_ = s.stopEngineForHandoff(cleanup)
		}
	}()
	model, e := s.resourcePath(req.Model, false)
	if e != nil {
		return e
	}
	ops := t.Task.ContextSpeed.Operations
	if _, err := os.Lstat(ops); !os.IsNotExist(err) {
		return Conflict("output_exists")
	}
	candidate, bound := filepath.Join(ops, "candidates", "selected"), filepath.Join(ops, "bound", "selected")
	for _, dir := range []string{filepath.Dir(candidate), filepath.Dir(bound)} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			return Err("internal_error")
		}
	}
	args := []string{"config", "create", "--profile", "context-speed", "--context-size", strconv.Itoa(req.Context), "--model", model, "--bundle", inferyard.ContextSpeedBundleID, "--results", t.root, "--out", candidate}
	if args, e = s.candidateEngineArgs(args, req.Engine, runtime.GOOS); e != nil {
		return e
	}
	created, e := s.speedCommandResult(ctx, t, args...)
	if e != nil {
		return e
	}
	s.speedStage(t, "binding")
	var createDetails struct {
		Description json.RawMessage `json:"description"`
	}
	var startup Startup
	if json.Unmarshal(created.Details, &createDetails) == nil && len(createDetails.Description) > 0 {
		desc, descErr := inferyard.ParseCandidateDescriptionDetails(createDetails.Description)
		if descErr != nil {
			return Err("cli_error")
		}
		startup = startupFromDescription(desc)
	} else if startup, e = s.Startup(candidate); e != nil {
		return e
	}
	var engine EngineState
	exclude := map[int]bool{}
	for attempt := range 8 {
		if host, curPort, vErr := validateStartup(startup); vErr == nil && curPort > 0 {
			s.mu.Lock()
			for p := range s.occupiedPortsLocked() {
				exclude[p] = true
			}
			s.mu.Unlock()
			addProcessReservedPorts(exclude)
			if freePort, pErr := ChooseFreePortExcluding(host, curPort, exclude); pErr == nil && freePort > 0 && freePort != curPort {
				if rewritten, ok := rewriteStartupPort(startup, freePort); ok {
					startup = rewritten
				}
			}
		}
		engine, e = s.startFromStartup(startup, EngineOriginContextSpeed, candidate)
		if e == nil || e.Code != "engine_port_in_use" || attempt == 7 {
			break
		}
		if _, failedPort, vErr := validateStartup(startup); vErr == nil && failedPort > 0 {
			exclude[failedPort] = true
		}
	}
	if e != nil {
		return e
	}
	ownedStarted = true
	if engine, e = s.awaitSingleEngineReady(ctx, engine, false); e != nil {
		return e
	}
	bind, e := BindArgs(filepath.Join(candidate, "candidate.toml"), bound, engine.Pid, engine.Endpoint)
	if e != nil {
		return e
	}
	if e := s.speedCommand(ctx, t, bind...); e != nil {
		return e
	}
	s.speedStage(t, "planning")
	planRoot := filepath.Join(ops, "plans", "selected")
	if _, err := Resolve(ops, planRoot); err != nil {
		return Err("invalid_request")
	}
	if err := os.MkdirAll(filepath.Dir(planRoot), 0700); err != nil {
		return Err("internal_error")
	}
	if e := s.speedCommand(ctx, t, "plan", "--preset", "context-speed", "--config", filepath.Join(bound, "config.toml"), "--out", planRoot); e != nil {
		return e
	}
	plan, e := readSpeedPlan(filepath.Join(planRoot, "plan.json"))
	if e != nil {
		return e
	}
	if _, err := os.Lstat(t.root); !os.IsNotExist(err) {
		return Conflict("output_exists")
	}
	s.mu.Lock()
	t.probeEndpoint = engine.Endpoint
	if engine.Pid > 0 {
		t.probePID = int(engine.Pid)
	}
	t.Task.ContextSpeed.Plan = &plan
	t.Task.ContextSpeed.Batch = &SpeedBatchRef{Path: t.root, Runs: []inferyard.SpeedRunRef{}}
	t.args = []string{"run", "--plan", plan.Path, "--output-root", t.root}
	s.mu.Unlock()
	return nil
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
	inbox := newLiveEventInbox()
	execCtx := inferyard.WithEventHandler(inferyard.WithDrainGrace(ctx, 10*time.Second), inbox.push)
	type response struct {
		out inferyard.Execution
		err error
	}
	done := make(chan response, 1)
	go func() {
		if e := s.speedExecutionBoundary(t); e != nil {
			done <- response{inferyard.Execution{ExitCode: 4}, e}
			return
		}
		eng := s.Engine()
		out, err := s.exec(execCtx, t.binary, s.withDirtyRecoveryArgs(t.args, eng.Pid, eng.StartTicks)...)
		done <- response{out, err}
	}()
	ticker := time.NewTicker(fallbackTailInterval)
	defer ticker.Stop()
	var completed response
	var ownershipError, streamed bool
	applyLiveSealed := func() {
		for _, ev := range inbox.drain() {
			if ev.Kind != inferyard.LiveEventBatchTrialSealed || ev.Completed <= 0 {
				continue
			}
			streamed = true
			s.mu.Lock()
			if ev.Completed > t.Task.ContextSpeed.Completed {
				t.Task.ContextSpeed.Completed = ev.Completed
				s.state(t)
			}
			s.mu.Unlock()
		}
	}
	checkDiskRuns := func() {
		if t.Task.ContextSpeed.Plan == nil {
			return
		}
		runs, e := evidence.ContextSpeedRuns(t.root, t.Task.ContextSpeed.Plan.SHA256, t.Task.ContextSpeed.Plan.TrialIDs)
		if e != nil {
			ownershipError = true
			cancel()
			return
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
	}
waitLoop:
	for {
		select {
		case <-inbox.wake:
			applyLiveSealed()
		case completed = <-done:
			applyLiveSealed()
			checkDiskRuns()
			break waitLoop
		case <-ticker.C:
			applyLiveSealed()
			exclusivity.poll(ctx, t)
			if !streamed {
				checkDiskRuns()
			}
		}
	}
	out, err := completed.out, completed.err
	s.mu.Lock()
	t.commandActive = false
	s.mu.Unlock()
	var failure *ApiError
	state := "done"
	switch {
	case ownershipError:
		state, failure = "failed", Err("run_identity_mismatch")
	case out.ExitCode == 130:
		state = "cancelled"
	case out.ExitCode < 0:
		state, failure = "failed", Err("cli_forced_or_unfinished_exit")
	case err != nil && ctx.Err() == nil:
		state, failure = "failed", Err("cli_error")
	case out.ExitCode != 0 && out.ExitCode != 3:
		state, failure = "failed", exitError(out, nil)
	case ctx.Err() != nil:
		state = "cancelled"
	}
	s.mu.Lock()
	t.Task.Exit = &RunExit{ExitCode: int64(out.ExitCode), Limitations: []string{}}
	if r, e := inferyard.Parse(out.Stdout); e == nil {
		t.Task.Exit.CliStatus, t.Task.Exit.Completeness, t.Task.Exit.Limitations = &r.Status, &r.Completeness, r.Limitations
	}
	s.mu.Unlock()
	if _, e := os.Stat(filepath.Join(t.root, "batch.json")); e == nil {
		readCtx, stop := context.WithTimeout(context.WithoutCancel(s.ctx), 5*time.Second)
		s.mu.Lock()
		t.cancel, t.Task.ContextSpeed.Stage = stop, "reading"
		s.state(t)
		readingTask := clone(t.Task.ContextSpeed)
		s.mu.Unlock()
		result, e := s.readContextSpeed(readCtx, t.binary, readingTask)
		stop()
		s.mu.Lock()
		if e != nil {
			if state == "done" {
				state = "failed"
			}
			if failure == nil {
				failure = e
			}
		} else {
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
		s.mu.Unlock()
	}
	exclusivity.finish(t)
	s.mu.Lock()
	defer s.mu.Unlock()
	t.Task.State, t.Task.Error, t.Task.FinishedAt, t.Task.ContextSpeed.Stage = state, failure, ptr(now()), state
	s.state(t)
}
