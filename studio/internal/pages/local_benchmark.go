package pages

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"inferyard/studio/internal/core"
	"inferyard/studio/internal/inferyard"
)

type startChainResult struct {
	candidate, workspace, reportsRoot string
	localCandidates                   []core.CandidateRun
	existingService                   *core.EngineState
	localRequest                      *core.LocalCandidateRequest
}

type localBenchmarkBackend interface {
	PrepareLocalCandidates(context.Context, core.LocalCandidateRequest) ([]core.CandidateRun, *core.ApiError)
	StartCandidateRuns(core.CandidateRunsRequest) ([]core.RunTask, *core.ApiError)
}

func prepareLocalCombination(ctx context.Context, service *core.Service, request core.LocalCandidateRequest) (startChainResult, *core.ApiError) {
	candidates, failure := service.PrepareLocalCandidates(ctx, request)
	if failure != nil {
		return startChainResult{}, failure
	}
	settings := service.Settings()
	result := startChainResult{
		localCandidates: candidates,
		localRequest:    &request,
		workspace:       emptyText(settings.Effective.WorkspaceRoot),
		reportsRoot:     emptyText(settings.Effective.ReportsRoot),
	}
	if len(candidates) == 0 {
		return result, core.Err("candidate_mismatch")
	}
	result.candidate = candidates[0].CandidatePath
	if request.ServicePID > 0 {
		result.existingService = &core.EngineState{State: "running", Pid: request.ServicePID, Endpoint: request.Endpoint}
	}
	return result, nil
}

func runLocalBenchmarkFlow(ctx context.Context, backend benchmarkBackend, result startChainResult, names []string, bindings *benchmarkBindings, announce func(string), queued func([]string), report func([]string, string)) *core.ApiError {
	local, ok := backend.(localBenchmarkBackend)
	if !ok || bindings == nil {
		return core.Err("invalid_request")
	}
	if bindings.completed == nil {
		bindings.completed = map[string]string{}
	}
	candidates := []core.CandidateRun{}
	for _, candidate := range result.localCandidates {
		if bindings.completed[candidate.Bundle] == "" {
			candidates = append(candidates, candidate)
		}
	}
	initial := result.existingService
	if bindings.localTasks != nil && len(candidates) > 0 {
		if result.localRequest == nil {
			return core.Err("candidate_mismatch")
		}
		request := *result.localRequest
		request.Bundles = nil
		for _, candidate := range candidates {
			request.Bundles = append(request.Bundles, candidate.Bundle)
		}
		if candidates[0].Family != "lmstudio" {
			var failure *core.ApiError
			candidates, failure = local.PrepareLocalCandidates(ctx, request)
			if failure != nil {
				return failure
			}
		} else {
			initial = nil
		}
	}
	if len(candidates) > 0 {
		announce("run")
		tasks, failure := local.StartCandidateRuns(core.CandidateRunsRequest{
			Candidates:         candidates,
			AllowSingleBundle:  len(candidates) == 1,
			ExistingService:    initial,
			InitialExclusivity: bindings.initialExclusivity,
		})
		if failure != nil {
			return failure
		}
		bindings.localTasks = map[string]string{}
		ids := []string{}
		for _, task := range tasks {
			bindings.localTasks[task.TaskId] = emptyText(task.Bundle)
			ids = append(ids, task.TaskId)
		}
		queued(ids)
		order := make(map[string]int, len(names))
		for i, name := range names {
			order[name] = i
		}
		var wake <-chan struct{}
		if svc, ok := backend.(*core.Service); ok && svc != nil && svc.Bus != nil {
			var unsub func()
			wake, unsub, _ = svc.Bus.Subscribe()
			defer unsub()
		}
		for {
			tasks := backend.RunTasks()
			remaining := len(bindings.localTasks)
			stopped, stoppedBundle, stoppedOrder := (*core.ApiError)(nil), "", 0
			for _, task := range tasks {
				bundle, found := bindings.localTasks[task.TaskId]
				if !found || !terminal(task.State) {
					continue
				}
				remaining--
				if task.State == "done" && task.Error == nil && task.Exit != nil && task.Exit.ExitCode == 0 && emptyText(task.Exit.Completeness) == "complete" && emptyText(task.RunPath) != "" {
					bindings.completed[bundle] = *task.RunPath
					continue
				}
				e := task.Error
				if e == nil {
					e = core.Err("run_incomplete")
				}
				rank, best := causeRank(e), 0
				if stopped != nil {
					best = causeRank(stopped)
				}
				if stopped == nil || rank > best || (rank == best && order[bundle] < stoppedOrder) {
					stopped, stoppedBundle, stoppedOrder = e, bundle, order[bundle]
				}
			}
			remaining = max(remaining, 0)
			if remaining == 0 {
				if stopped != nil {
					bindings.failedBundle = stoppedBundle
					return stopped
				}
				break
			}
			if !waitRunEventOrTick(ctx, wake) {
				return core.Err("cancelled")
			}
		}
	}
	paths := []string{}
	for _, name := range names {
		path := bindings.completed[name]
		if path == "" {
			return core.Err("run_incomplete")
		}
		paths = append(paths, path)
	}
	return finishBenchmarkReport(ctx, backend, result.workspace, result.reportsRoot, names, paths, announce, report)
}

func waitRunEventOrTick(ctx context.Context, wake <-chan struct{}) bool {
	if wake == nil {
		return taskWait(ctx)
	}
	timer := time.NewTimer(100 * time.Millisecond)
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

func causeRank(e *core.ApiError) int {
	switch {
	case e == nil:
		return 0
	case e.Code == "previous_scope_incomplete":
		return 1
	default:
		return 2
	}
}

const (
	defaultBenchmarkContextSize      int64 = 8192
	reasoningSVGDefaultContextSize   int64 = 32768
	polystrataMinReusableContextSize int64 = 4096
)

func (s *viewState) svgBundleSelected() bool {
	return s != nil && slices.Contains(s.checkedBundles(), inferyard.DefaultBundlePelican)
}

func (s *viewState) reasoningSVGBundleSelected() bool {
	return s.svgBundleSelected() && s.effectiveReasoningMode() == core.ReasoningModeOn
}

func (s *viewState) benchmarkDefaultContext(modelAsset core.ModelAsset, hasModel bool, floor int64) int64 {
	var target int64
	switch {
	case s.reasoningSVGBundleSelected():
		target = reasoningSVGDefaultContextSize
	case s.svgBundleSelected():
		target = defaultBenchmarkContextSize
	default:
		return floor
	}
	if target <= floor {
		return floor
	}
	if hasModel && modelAsset.Format != "strata_pack" && modelAsset.ContextLength != nil && *modelAsset.ContextLength > 0 && *modelAsset.ContextLength < target {
		return max(floor, *modelAsset.ContextLength)
	}
	return target
}

func (s *viewState) minReusableStandaloneContext(family string, modelAsset core.ModelAsset, hasModel bool) int64 {
	if inferyard.IsStrataServerFamily(family) {
		return s.benchmarkDefaultContext(modelAsset, hasModel, polystrataMinReusableContextSize)
	}
	return s.benchmarkDefaultContext(modelAsset, hasModel, defaultBenchmarkContextSize)
}

func (s *viewState) reusableStandaloneService(modelName, engineName string) (core.EngineState, bool) {
	if s == nil || modelName == "" || engineName == "" {
		return core.EngineState{}, false
	}
	eng, hasEng := s.findEngineAsset(engineName)
	if !hasEng {
		return core.EngineState{}, false
	}
	family := eng.Family
	if family == "" && eng.Kind != "local_installation" {
		family = "llama-cpp"
	}
	if family == "lmstudio" || family == "mlx-lm" || family == "ninfer" {
		return core.EngineState{}, false
	}
	active := s.activeStandaloneServices()
	if len(active) != 1 {
		return core.EngineState{}, false
	}
	modelAsset, hasModel := s.findModelAsset(modelName)
	st := active[0]
	if st.State != "running" || st.Pid <= 0 || st.LANAccess || core.HasForbiddenStandaloneExtraArgs(st.ExtraArgs) {
		return core.EngineState{}, false
	}
	modelMatch := (st.ModelName != "" && st.ModelName == modelName) ||
		displayName(st.Model) == modelName ||
		(hasModel && standaloneServiceMatchesModel(st, modelAsset))
	stFamily := st.Family
	if stFamily == "" {
		stFamily = "llama-cpp"
	}
	exeMatch := eng.Kind == "local_installation" || eng.Path == "" || st.Executable == "" ||
		filepath.Base(eng.Path) == filepath.Base(st.Executable)
	engineMatch := st.EngineName == engineName || (st.EngineName == "" && stFamily == family && exeMatch)
	if !modelMatch || !engineMatch {
		return core.EngineState{}, false
	}
	minCtx := s.minReusableStandaloneContext(family, modelAsset, hasModel)
	if inferyard.IsStrataServerFamily(family) {
		effectiveCtx := st.ContextSize
		if effectiveCtx <= 0 {
			effectiveCtx = polystrataMinReusableContextSize
		}
		if effectiveCtx < minCtx {
			return core.EngineState{}, false
		}
	} else if st.ContextSize < minCtx {
		return core.EngineState{}, false
	}
	port := st.Port
	if port <= 0 {
		if localURL, ok := serviceLocalURL(st); ok {
			if idx := strings.LastIndex(localURL, ":"); idx >= 0 {
				port, _ = strconv.Atoi(localURL[idx+1:])
			}
		}
	}
	if port <= 0 {
		return core.EngineState{}, false
	}
	reused := st
	reused.Port = port
	reused.Endpoint = fmt.Sprintf("http://127.0.0.1:%d", port)
	return reused, true
}

func (s *viewState) standaloneRunningForBenchmarkConflict() bool {
	return len(s.activeStandaloneServices()) > 0
}

func (s *viewState) guardStandaloneForBenchmark(action func()) bool {
	if !s.standaloneRunningForBenchmarkConflict() {
		return true
	}
	s.standalone.benchmarkConfirm = true
	s.standalone.benchmarkAction = action
	return false
}
