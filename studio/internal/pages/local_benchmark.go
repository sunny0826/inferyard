package pages

import (
	"cmp"
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/components"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/inferyard"
	"inferyard/studio/internal/l10n"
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
		localCandidates: candidates, localRequest: &request,
		workspace: emptyText(settings.Effective.WorkspaceRoot), reportsRoot: emptyText(settings.Effective.ReportsRoot),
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
	var candidates []core.CandidateRun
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
			if candidates, failure = local.PrepareLocalCandidates(ctx, request); failure != nil {
				return failure
			}
		} else {
			initial = nil
		}
	}
	if len(candidates) > 0 {
		announce("run")
		tasks, failure := local.StartCandidateRuns(core.CandidateRunsRequest{
			Candidates: candidates, AllowSingleBundle: len(candidates) == 1,
			ExistingService: initial, InitialExclusivity: bindings.initialExclusivity,
		})
		if failure != nil {
			return failure
		}
		bindings.localTasks = map[string]string{}
		ids := make([]string, 0, len(tasks))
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
			remaining, stopped, stoppedBundle, stoppedOrder := len(bindings.localTasks), (*core.ApiError)(nil), "", 0
			for _, task := range backend.RunTasks() {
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
				rank, best := causeRank(e), causeRank(stopped)
				if stopped == nil || rank > best || (rank == best && order[bundle] < stoppedOrder) {
					stopped, stoppedBundle, stoppedOrder = e, bundle, order[bundle]
				}
			}
			if max(remaining, 0) == 0 {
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
	paths := make([]string, 0, len(names))
	for _, name := range names {
		p := bindings.completed[name]
		if p == "" {
			return core.Err("run_incomplete")
		}
		paths = append(paths, p)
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
	if e == nil {
		return 0
	}
	return pick(e.Code == "previous_scope_incomplete", 1, 2)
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
	floor := pick(inferyard.IsStrataServerFamily(family), polystrataMinReusableContextSize, defaultBenchmarkContextSize)
	return s.benchmarkDefaultContext(modelAsset, hasModel, floor)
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
	modelMatch := (st.ModelName != "" && st.ModelName == modelName) || displayName(st.Model) == modelName || (hasModel && standaloneServiceMatchesModel(st, modelAsset))
	stFamily := cmp.Or(st.Family, "llama-cpp")
	exeMatch := eng.Kind == "local_installation" || eng.Path == "" || st.Executable == "" || filepath.Base(eng.Path) == filepath.Base(st.Executable)
	if !modelMatch || (st.EngineName != engineName && (st.EngineName != "" || stFamily != family || !exeMatch)) {
		return core.EngineState{}, false
	}
	minCtx := s.minReusableStandaloneContext(family, modelAsset, hasModel)
	effectiveCtx := st.ContextSize
	if inferyard.IsStrataServerFamily(family) && effectiveCtx <= 0 {
		effectiveCtx = polystrataMinReusableContextSize
	}
	if effectiveCtx < minCtx {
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
	reused.Port, reused.Endpoint = port, fmt.Sprintf("http://127.0.0.1:%d", port)
	return reused, true
}

func (s *viewState) standaloneRunningForBenchmarkConflict() bool {
	return len(s.activeStandaloneServices()) > 0
}

func (s *viewState) guardStandaloneForBenchmark(action func()) bool {
	if !s.standaloneRunningForBenchmarkConflict() {
		return true
	}
	s.standalone.benchmarkConfirm, s.standalone.benchmarkAction = true, action
	return false
}

type localEngineWizardState struct {
	family, executable, workingDir, modelsRoot, dataDir string
	runtimeRoots                                        []string
	candidateFamily, candidateExec                      string
	detecting, detectedLoaded                           bool
	detectError                                         *core.ApiError
	candidates                                          []inferyard.DetectedEngine
}

var localEngineFamilyOptions = []components.NativeSelectOption[string]{
	{Value: "strata", Label: "Strata"}, {Value: "polystrata", Label: "PolyStrata"},
	{Value: "llama-cpp", Label: "llama.cpp"}, {Value: "mlx-lm", Label: "mlx-lm"},
	{Value: "vllm", Label: "vLLM"}, {Value: "lmstudio", Label: "LM Studio"},
}

func (s *viewState) localEngineWizardView(c *ui.Context) {
	t := tokens(c)
	container := ui.Column(c.Key("local-engine-wizard")).FillWidth().Gap(t.Density.CardGap)
	w := ui.Local(container, "wizard-state", func() localEngineWizardState { return localEngineWizardState{family: "llama-cpp"} })
	if s.wizardPresetFamily != "" {
		if hasSelectOption(localEngineFamilyOptions, s.wizardPresetFamily) {
			w.family = s.wizardPresetFamily
		}
		s.wizardPresetFamily = ""
	}
	w.family = cmp.Or(w.family, "llama-cpp")
	container.Children(func() {
		ui.Row(c).FillWidth().Wrap().AlignItems(ui.End).Gap(t.Density.Row).Children(func() {
			ui.Box(c).Grow(1).MinWidth(220).Children(func() {
				selectField(c, tr(c, "engine.wizard.family_label"), "", &w.family, localEngineFamilyOptions)
			})
			secondaryActionButton(c, tr(c, "engine.wizard.detect_button"), w.detecting).Disabled(s.busy || w.detecting).OnClick(func() { s.detectWizardEngines(w) })
		})
		collapseReveal(c, "wizard-detect-error", w.detectError != nil, t.Density.Tight, func() { errorView(c, w.detectError) })
		collapseReveal(c, "wizard-detect-empty", w.detectError == nil && w.detectedLoaded && len(w.candidates) == 0, t.Density.Tight, func() {
			secondaryCaption(c, tr(c, "engine.wizard.detect_empty"))
		})
		collapseReveal(c, "wizard-detect-found", len(w.candidates) > 0, t.Density.Row, func() {
			secondaryCaption(c, tr(c, "engine.wizard.detect_found"))
			hWrapCenter(c, t.Density.Row, func() {
				for _, cand := range w.candidates {
					selected := w.family == cand.Family && strings.TrimSpace(w.executable) == cand.Executable
					pick(selected, primaryButton, outlineButton)(c, cand.Label).AccessSelected(selected).Disabled(s.busy).OnClick(func() { applyDetectedEngine(w, cand) })
				}
			})
		})
		submitWizard := func() {
			if !s.busy && wizardCanSubmit(w) {
				s.initAndRegisterWizardEngine(w)
			}
		}
		execLabel, execDesc := wizardExecutableLabels(w.family)
		validatedPathField(c, s, execLabel, execDesc, s.browseError(browseExecutable.key, pathError(w.executable)), &w.executable, browseExecutable, submitWizard)
		collapseReveal(c, "wizard-lmstudio-models-root", w.family == "lmstudio", t.Density.Tight, func() {
			validatedPathField(c, s, tr(c, "engine.wizard.lmstudio_models_root"), "", s.browseError(browseModelsRootDir.key, pathError(w.modelsRoot)), &w.modelsRoot, browseModelsRootDir, submitWizard)
		})
		collapseReveal(c, "wizard-polystrata-data-dir", inferyard.IsStrataServerFamily(w.family), t.Density.Tight, func() {
			monoFieldWithSubmit(c, tr(c, "engine.wizard.polystrata_data_dir"), tr(c, "engine.wizard.polystrata_data_dir_desc"), "", pathError(w.dataDir), &w.dataDir, submitWizard)
		})
		monoFieldWithSubmit(c, tr(c, "engine.wizard.working_dir"), tr(c, "engine.wizard.working_dir_desc"), "", pathError(w.workingDir), &w.workingDir, submitWizard)
		hWrapCenter(c, t.Density.Row, func() {
			secondaryActionButton(c, tr(c, "engine.wizard.recheck"), s.actionBusy("install-recheck")).Disabled(s.busy).OnClick(func() { s.changeInstallation("recheck", "") })
			ui.Box(c).Grow(1)
			busyHoldButton(c, components.ButtonPrimary, tr(c, "engine.wizard.submit_visible"), s.actionBusy("install-init")).
				Label(tr(c, "engine.wizard.submit_accessible")).Disabled(s.busy || !wizardCanSubmit(w)).
				OnClick(func() { s.initAndRegisterWizardEngine(w) })
		}).FillWidth()
	})
}

func wizardExecutableLabels(family string) (string, string) {
	switch family {
	case "polystrata":
		return l10n.TR("engine.wizard.exec.polystrata_label"), l10n.TR("engine.wizard.exec.polystrata_desc")
	case "mlx-lm", "vllm":
		return l10n.TR("engine.wizard.exec.venv_label"), l10n.TR("engine.wizard.exec.venv_desc")
	case "lmstudio":
		return l10n.TR("engine.wizard.exec.lmstudio_label"), ""
	default:
		return l10n.TR("engine.wizard.exec.default_label"), l10n.TR("engine.wizard.exec.default_desc")
	}
}

func wizardCanSubmit(w *localEngineWizardState) bool {
	if exe := strings.TrimSpace(w.executable); exe == "" || pathError(exe) != "" {
		return false
	}
	if wd := strings.TrimSpace(w.workingDir); wd != "" && pathError(wd) != "" {
		return false
	}
	if inferyard.IsStrataServerFamily(w.family) {
		if dd := strings.TrimSpace(w.dataDir); dd != "" && pathError(dd) != "" {
			return false
		}
	}
	if w.family == "lmstudio" {
		if mr := strings.TrimSpace(w.modelsRoot); mr == "" || pathError(mr) != "" {
			return false
		}
	}
	return true
}

func applyDetectedEngine(w *localEngineWizardState, cand inferyard.DetectedEngine) {
	w.family, w.executable, w.workingDir = cand.Family, cand.Executable, cand.WorkingDirectory
	w.runtimeRoots, w.candidateFamily, w.candidateExec = slices.Clone(cand.RuntimeRoots), cand.Family, cand.Executable
	w.modelsRoot, w.dataDir = emptyText(cand.ModelsRoot), emptyText(cand.DataDir)
}

func (s *viewState) detectWizardEngines(w *localEngineWizardState) {
	if s.preview != nil {
		w.candidates, w.detectedLoaded, w.detectError, w.detecting = s.preview.detectedEngines(), true, nil, false
		s.enqueueStatusToast(l10n.TR("engine.wizard.toast.detect_preview"))
		return
	}
	if s.service == nil || w.detecting {
		return
	}
	w.detecting, w.detectError = true, nil
	ctx := s.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	run := func() {
		res, err := s.service.DetectLocalEngines(ctx)
		if ctx.Err() != nil {
			return
		}
		s.runOnUI(func() {
			w.detecting, w.detectedLoaded, w.detectError = false, true, err
			w.candidates = pick(err == nil, res.Candidates, nil)
		})
	}
	if s.updateWindow == nil && s.win == nil {
		run()
		return
	}
	go run()
}

func (s *viewState) initAndRegisterWizardEngine(w *localEngineWizardState) {
	if !wizardCanSubmit(w) {
		return
	}
	if s.preview != nil {
		slug := strings.TrimSpace(filepath.Base(strings.TrimSpace(w.executable)))
		if slug == "" || slug == "." || slug == string(filepath.Separator) {
			slug = "wizard"
		}
		if s.simulate(previewInstallation{action: "register", path: "/preview/" + w.family + "-" + slug + ".json"}) && s.failure == nil {
			s.enqueueStatusToast(l10n.TR("engine.wizard.toast.registered_preview"))
		}
		return
	}
	if s.service == nil {
		return
	}
	req := core.InitLocalEngineRequest{Family: w.family, Executable: strings.TrimSpace(w.executable), WorkingDirectory: strings.TrimSpace(w.workingDir)}
	if w.family == "lmstudio" {
		req.ModelsRoot = strings.TrimSpace(w.modelsRoot)
	}
	if inferyard.IsStrataServerFamily(w.family) {
		req.DataDir = strings.TrimSpace(w.dataDir)
	}
	if w.family == w.candidateFamily && strings.TrimSpace(w.executable) == w.candidateExec {
		req.RuntimeRoots = slices.Clone(w.runtimeRoots)
	}
	s.workAs("install-init", func() (string, *core.ApiError) {
		_, err := s.service.InitAndRegisterLocalEngine(s.ctx, req)
		return l10n.TR("engine.wizard.toast.registered"), err
	})
}
