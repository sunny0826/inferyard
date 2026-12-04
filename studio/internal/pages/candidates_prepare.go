package pages

import (
	"context"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/inferyard"
	"inferyard/studio/internal/l10n"
	"os"
	"path/filepath"
	"slices"
)

func (s *viewState) probeReusableStandaloneBeforeStart(svc core.EngineState, names []string) bool {
	modelName, engineName := s.model, s.engine
	openExternalDialog := func(probe core.ExternalConnProbe) {
		budget := s.checkMemoryBudget(modelName, "", svc.ContextSize, svc.GPULayers)
		s.extCheckDialog = extConnCheckDialogState{
			open:         true,
			autoStart:    true,
			serviceID:    svc.ServiceID,
			modelName:    modelName,
			engineName:   engineName,
			endpoint:     svc.Endpoint,
			contextSize:  svc.ContextSize,
			gpuLayers:    svc.GPULayers,
			probe:        probe,
			memoryBudget: budget,
			hasBudget:    budget.Known,
		}
	}
	if s.probeServiceConnFunc != nil {
		probe := s.probeServiceConnFunc(s.ctx, svc.ServiceID)
		if probe.Status == core.ExclusivityExternal {
			openExternalDialog(probe)
			return true
		}
		return false
	}
	if s.preview != nil {
		if pm, ok := s.preview.(previewExclusivityMode); ok {
			if probe := pm.probeServiceConnections(svc); probe.Status == core.ExclusivityExternal {
				openExternalDialog(probe)
				return true
			}
		}
		return false
	}
	if s.service == nil || svc.ServiceID == "" {
		return false
	}
	if s.win == nil {
		if probe := s.service.ProbeServiceConnections(s.ctx, svc.ServiceID); probe.Status == core.ExclusivityExternal {
			openExternalDialog(probe)
			return true
		}
		return false
	}
	s.probingReuse = true
	s.probeReuseSeq++
	seq := s.probeReuseSeq
	originNode := s.activeNodeID()
	s.task = benchmarkTask{stage: "prepare_candidate", bundles: slices.Clone(names)}
	go func() {
		probe := s.service.ProbeServiceConnections(s.ctx, svc.ServiceID)
		s.runOnUI(func() {
			if seq != s.probeReuseSeq || s.activeNodeID() != originNode {
				return
			}
			s.probingReuse = false
			if probe.Status == core.ExclusivityExternal {
				openExternalDialog(probe)
				return
			}
			s.pendingExclusivityMode = "reuse"
			s.pendingExclusivity = ""
			s.pendingExclusivityModel = modelName
			s.pendingExclusivityEngine = engineName
			s.startBenchmark()
		})
	}()
	return true
}

func (s *viewState) startBenchmark() {
	names := s.checkedBundles()
	if s.environmentMissing() || !s.preflightReady() || s.busy || s.probingReuse || len(names) == 0 || s.model == "" || !s.hasSelectedUsableEngine() || s.engineState.State == "orphaned" || s.localSelectionError() != "" {
		return
	}
	matchesPending := s.pendingExclusivityMatchesTarget()
	if !matchesPending && (s.pendingExclusivityMode != "" || s.pendingExclusivity != "") {
		s.clearPendingExclusivity()
	}
	skipStandaloneGuard := matchesPending && s.pendingExclusivityMode == "isolated"
	var reusedService *core.EngineState
	if !skipStandaloneGuard {
		if svc, ok := s.reusableStandaloneService(s.model, s.engine); ok {
			if matchesPending && s.pendingExclusivityMode == "reuse" {
				skipStandaloneGuard = true
				reusedService = &svc
			} else if s.probeReusableStandaloneBeforeStart(svc, names) {
				return
			} else {
				skipStandaloneGuard = true
				reusedService = &svc
			}
		}
	}
	if !skipStandaloneGuard {
		if !s.guardStandaloneForBenchmark(func() { s.startBenchmark() }) {
			return
		}
	}
	initialExclusivity := ""
	if matchesPending && s.pendingExclusivityMode == "reuse" {
		initialExclusivity = s.pendingExclusivity
	}
	s.clearPendingExclusivity()
	s.beginAttempt()
	if s.simulate(previewBenchmark{model: s.model, engine: s.engine, bundles: names, reusedService: reusedService}) {
		return
	}
	localRequest := s.localCandidateRequest(names, reusedService)
	if localRequest == nil {
		return
	}
	ctx, cancel := context.WithCancel(s.ctx)
	s.taskCancel = cancel
	s.task = benchmarkTask{
		stage:   "prepare_candidate",
		bundles: names,
		bindings: &benchmarkBindings{
			initialExclusivity: initialExclusivity,
			isolated:           skipStandaloneGuard && reusedService == nil,
			reuseMode:          reusedService != nil,
		},
	}
	s.guideWorkAs("prepare-benchmark", func() (string, *core.ApiError) {
		defer cancel()
		announce := func(stage string) { s.runOnUI(func() { s.task.stage = stage }) }
		result, e := prepareLocalCombination(ctx, s.service, *localRequest)
		if e == nil {
			s.runOnUI(func() { s.task.start = result })
			e = s.runBenchmark(ctx, result, names, announce)
		}
		s.runOnUI(func() {
			if s.service != nil {
				s.tasks = s.service.RunTasks()
			}
			s.task.failure = e
			if e != nil {
				s.failedBundle = s.task.bindings.failedBundle
			} else {
				s.resolveProgressToast("benchmark-report-toast", l10n.TR("models.benchmark.report_ready"), l10n.TR("models.benchmark.view_report"), func() {
					s.navigateTo("reports", "")
				})
			}
		})
		return "", e
	})
}

type benchmarkBindings struct {
	pid                int64
	startTicks         int64
	configs            map[string]string
	candidates         map[string]string
	localTasks         map[string]string
	completed          map[string]string
	failedBundle       string
	initialExclusivity string
	isolated           bool
	reuseMode          bool
}

type benchmarkBackend interface {
	StartEngine(string) (core.EngineState, *core.ApiError)
	Engine() core.EngineState
	Progress(context.Context) (core.ProgressResponse, *core.ApiError)
	WizardExecute(context.Context, core.WizardRequest) (core.WizardResult, *core.ApiError)
	StartRuns(core.StartRunsRequest) ([]core.RunTask, *core.ApiError)
	RunTasks() []core.RunTask
}

func (s *viewState) runBenchmark(ctx context.Context, result startChainResult, names []string, announce func(string)) *core.ApiError {
	return runBenchmarkFlow(ctx, s.service, result, names, s.task.bindings, announce,
		func([]string) {},
		func(paths []string, out string) {
			s.win.Update(func() { s.task.runs = paths; s.task.report = out; s.task.stage = "done" })
		})
}

func runBenchmarkFlow(ctx context.Context, backend benchmarkBackend, result startChainResult, names []string, bindings *benchmarkBindings, announce func(string), queued func([]string), report func([]string, string)) *core.ApiError {
	if ctx.Err() != nil {
		return core.Err("cancelled")
	}
	if bindings != nil {
		bindings.failedBundle = ""
	}
	return runLocalBenchmarkFlow(ctx, backend, result, names, bindings, announce, queued, report)
}

func isSealedRunDir(runPath string) bool {
	if runPath == "" {
		return false
	}
	info, err := os.Stat(filepath.Join(runPath, "manifest.json"))
	return err == nil && info.Mode().IsRegular()
}

func finishBenchmarkReport(ctx context.Context, backend benchmarkBackend, workspace, reportsRoot string, names, paths []string, announce func(string), report func([]string, string)) *core.ApiError {
	if len(paths) == 0 || len(paths) != len(names) {
		return core.Err("run_incomplete")
	}
	for _, path := range paths {
		if !isSealedRunDir(path) {
			return core.Err("run_incomplete")
		}
	}
	announce("report")
	var out string
	var e *core.ApiError
	if reportsRoot != "" {
		out, e = core.NextOutput(reportsRoot, "", "summary")
	} else {
		out, e = core.NextOutput(workspace, "reports", "summary")
	}
	if e != nil {
		return e
	}
	args := append([]string{"report", "--runs"}, paths...)
	args = append(args, "--out", out)
	r, e := backend.WizardExecute(ctx, core.WizardRequest{Command: commandOf(args)})
	if e != nil {
		return e
	}
	if r.ExitCode != 0 {
		return wizardFailure(r)
	}
	report(paths, out)
	return nil
}

func selectedProgress(p *inferyard.WorkspaceProgress, names []string) *inferyard.WorkspaceProgress {
	if p == nil {
		return nil
	}
	copy := *p
	copy.Bundles = nil
	for _, b := range p.Bundles {
		if slices.Contains(names, b.Bundle) {
			copy.Bundles = append(copy.Bundles, b)
		}
	}
	return &copy
}

func benchmarkBindCommand(workspace string, b inferyard.BundleProgress, state core.EngineState) (string, string, *core.ApiError) {
	if b.CandidatePath == nil || state.Pid <= 0 || state.Endpoint == "" {
		return "", "", core.Err("invalid_request")
	}
	out, e := core.NextOutput(workspace, "bound", b.Bundle)
	if e != nil {
		return "", "", e
	}
	args, e := core.BindArgs(*b.CandidatePath, out, state.Pid, state.Endpoint)
	if e != nil {
		return "", "", e
	}
	return commandOf(args), out, nil
}

func (s *viewState) beginRetry() bool {
	if s.busy || (s.task.stage != "bind" && len(s.task.start.localCandidates) == 0) || s.task.failure == nil {
		return false
	}
	s.beginAttempt()
	return true
}

func (s *viewState) retryBenchmark() {
	if s.busy || (s.task.stage != "bind" && len(s.task.start.localCandidates) == 0) || s.task.failure == nil {
		return
	}
	skipGuard := s.task.bindings != nil && s.task.bindings.isolated
	if !skipGuard && s.task.bindings != nil && s.task.bindings.reuseMode {
		if e := s.selectedEngineAsset(); e != nil && e.Family != "lmstudio" && s.task.start.localRequest != nil {
			if svc, ok := s.reusableStandaloneService(s.model, s.engine); ok {
				skipGuard = true
				s.task.start.localRequest.ServicePID = svc.Pid
				s.task.start.localRequest.Endpoint = svc.Endpoint
				s.task.start.existingService = &core.EngineState{State: "running", Pid: svc.Pid, Endpoint: svc.Endpoint}
			} else {
				s.task.start.localRequest.ServicePID = 0
				s.task.start.localRequest.Endpoint = ""
				s.task.start.existingService = nil
			}
		}
	}
	if !skipGuard && !s.guardStandaloneForBenchmark(func() { s.retryBenchmark() }) {
		return
	}
	if s.simulate(previewRetryBenchmark) {
		return
	}
	if !s.beginRetry() {
		return
	}
	ctx, cancel := context.WithCancel(s.ctx)
	s.taskCancel = cancel
	result, names := s.task.start, s.task.bundles
	s.guideWorkAs("prepare-benchmark", func() (string, *core.ApiError) {
		defer cancel()
		e := s.runBenchmark(ctx, result, names, func(stage string) { s.win.Update(func() { s.task.stage = stage }) })
		s.win.Update(func() {
			if s.service != nil {
				s.tasks = s.service.RunTasks()
			}
			s.task.failure = e
			if e != nil {
				s.failedBundle = s.task.bindings.failedBundle
			} else {
				s.resolveProgressToast("benchmark-report-toast", l10n.TR("models.benchmark.report_ready"), l10n.TR("models.benchmark.view_report"), func() {
					s.navigateTo("reports", "")
				})
			}
		})
		return "", e
	})
}
