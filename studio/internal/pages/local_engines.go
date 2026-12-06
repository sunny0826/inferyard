package pages

import (
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/components"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/icons/remixicon"
	"inferyard/studio/internal/l10n"
)

func (s *viewState) selectedEngineAsset() *core.EngineAsset {
	for i := range s.registry.Engines {
		e := &s.registry.Engines[i]
		if e.Name == s.engine {
			return e
		}
	}
	return nil
}

func (s *viewState) localEngine() *core.EngineAsset {
	if e := s.selectedEngineAsset(); e != nil && e.Kind == "local_installation" {
		return e
	}
	return nil
}

func (s *viewState) selectedEnginePath() string {
	if s.engine == "" {
		return ""
	}
	for _, eng := range s.registry.Engines {
		if eng.Name == s.engine {
			return cleanMatchPath(eng.Path)
		}
	}
	return ""
}

func (s *viewState) reconcileSelectedEngine(prevEnginePath string) bool {
	if s.engine == "" {
		return false
	}
	for _, eng := range s.registry.Engines {
		if eng.Name == s.engine {
			return false
		}
	}
	if prevEnginePath != "" {
		for _, eng := range s.registry.Engines {
			if cleanMatchPath(eng.Path) == prevEnginePath {
				s.engine = eng.Name
				return false
			}
		}
	}
	s.engine = ""
	s.model = ""
	return true
}

func (s *viewState) hasLocalEngine() bool {
	for _, e := range s.registry.Engines {
		if e.Kind == "local_installation" {
			return true
		}
	}
	return false
}

func (s *viewState) skipsLegacyDevicePreflight() bool {
	return s.hasLocalEngine() || (s.preview == nil && len(s.registry.Engines) > 0)
}

func (s *viewState) localCandidateRequest(bundles []string, reused *core.EngineState) *core.LocalCandidateRequest {
	e := s.selectedEngineAsset()
	if e == nil {
		return nil
	}
	request := &core.LocalCandidateRequest{ModelName: s.model, EngineName: s.engine, Bundles: bundles, ReasoningMode: s.effectiveReasoningMode()}
	if e.Family == "lmstudio" {
		request.ServicePID, _ = strconv.ParseInt(s.localPID, 10, 64)
		request.Endpoint = s.localEndpoint
	} else if reused != nil && reused.Pid > 0 && reused.Endpoint != "" {
		request.ServicePID = reused.Pid
		request.Endpoint = reused.Endpoint
	}
	return request
}

func (s *viewState) compatibleModel(model core.ModelAsset) bool {
	if eng, ok := s.findEngineAsset(s.engine); ok {
		return s.compatibleBenchmarkEngineForView(model, eng)
	}
	return compatibleBenchmarkEngine(model, core.EngineAsset{})
}

func modelLabel(model core.ModelAsset) string {
	switch model.Format {
	case "directory":
		return l10n.TRf("models.label.directory", "name", model.Name)
	case "gguf":
		return model.Name + " · GGUF"
	case "strata_pack":
		return model.Name + " · PolyStrata"
	}
	return model.Name
}

func (s *viewState) hasUncheckedRegistryEngine() bool {
	if !s.checks.Supported {
		return false
	}
	for _, e := range s.registry.Engines {
		if _, ok := s.checks.Engines[e.Name]; !ok {
			return true
		}
	}
	return false
}

func (s *viewState) firstIneligibleEngine() (string, core.EngineEligibility, bool) {
	for _, e := range s.registry.Engines {
		el := s.eligibility(e.Name)
		if el.State == core.EngineCheckIneligible {
			return e.Name, el, true
		}
	}
	return "", core.EngineEligibility{}, false
}

func (s *viewState) localSelectionError() string {
	if s.engine == "" {
		return ""
	}
	for _, model := range s.registry.Models {
		if model.Name == s.model && !s.compatibleModel(model) {
			return l10n.TR("engine.local.error.format_mismatch")
		}
	}
	if e := s.localEngine(); e != nil {
		if s.eligibility(e.Name).State != core.EngineCheckEligible {
			return l10n.TR("engine.local.error.wait_verification")
		}
		if e.Family == "lmstudio" {
			if pid, err := strconv.ParseInt(s.localPID, 10, 64); err != nil || pid <= 0 || urlError(s.localEndpoint) != "" || s.localEndpoint == "" {
				return l10n.TR("engine.local.error.lmstudio_required")
			}
		}
	}
	return ""
}

type localServiceChoice struct {
	pid      int64
	name     string
	endpoint string
	models   int
}

func (s *viewState) localExpectedEndpoint() string {
	if s.task.start.localRequest != nil && s.task.start.localRequest.Endpoint != "" {
		return s.task.start.localRequest.Endpoint
	}
	return s.startup.Endpoint
}

func (s *viewState) localServiceChoices() []localServiceChoice {
	choices := []localServiceChoice{}
	expected := ""
	if s.awaitingLocalService() {
		expected = s.localExpectedEndpoint()
	}
	for _, service := range s.discovery.Services {
		if service.PID <= 0 || s.localPIDUsed(service.PID) {
			continue
		}
		for _, endpoint := range service.Endpoints {
			if endpoint.Models == nil || endpoint.AmbiguousListener || endpoint.URL == "" {
				continue
			}
			if expected != "" && endpoint.URL != expected {
				continue
			}
			choices = append(choices, localServiceChoice{pid: service.PID, name: service.ProcessName, endpoint: endpoint.URL, models: len(endpoint.Models)})
		}
	}
	return choices
}

func (s *viewState) useDiscoveredService(choice localServiceChoice) {
	s.localPID, s.localEndpoint = strconv.FormatInt(choice.pid, 10), choice.endpoint
}

func (s *viewState) localPIDUsed(pid int64) bool {
	if s.localUsedPIDs[pid] {
		return true
	}
	for _, reserved := range s.localPendingPIDs {
		if reserved == pid {
			return true
		}
	}
	return s.initialPIDHeld(pid)
}

func (s *viewState) initialPIDHeld(pid int64) bool {
	request := s.task.start.localRequest
	if request == nil || request.ServicePID != pid || len(request.Bundles) == 0 {
		return false
	}
	task := s.currentRoundTask(request.Bundles[0])
	if task == nil || task.AwaitingService {
		return false
	}
	if task.ConfigPath != nil && *task.ConfigPath != "" {
		return true
	}
	return task.State != "failed" && task.State != "cancelled"
}

func (s *viewState) currentRoundTask(bundle string) *core.RunTask {
	var id string
	for taskID, name := range s.roundTaskIds() {
		if name == bundle {
			id = taskID
		}
	}
	if id == "" {
		return nil
	}
	return localPendingTask(s.tasks, id)
}

func (s *viewState) roundTaskIds() map[string]string {
	if s.task.bindings == nil || len(s.task.bindings.localTasks) == 0 {
		return nil
	}
	return s.task.bindings.localTasks
}

func (s *viewState) handoffDisabledReason(c *ui.Context, pid int64, reused bool) string {
	switch {
	case pid <= 0:
		return tr(c, "dashboard.handoff.select_pid")
	case reused:
		return human("local_engine_service_reused")
	case s.localExpectedEndpoint() != "" && s.localEndpoint != s.localExpectedEndpoint():
		return trf(c, "dashboard.handoff.match_endpoint", "endpoint", s.localExpectedEndpoint())
	case s.localEndpoint == "" || urlError(s.localEndpoint) != "":
		return tr(c, "common.validation.http_url")
	}
	return ""
}

func (s *viewState) localServicePicker(c *ui.Context, pidLabel, endpointLabel string) {
	t := tokens(c)
	choices := s.localServiceChoices()
	studioTooltipGroup(c, ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(t.Density.Row), func() {
		if len(choices) > 0 {
			ui.Text(c, tr(c, "engine.local.discovered_hint")).Grow(1).MinWidth(0).FontSize(t.Type.Caption).TextColor(t.Color.FgSecondary)
		} else {
			ui.Box(c).Grow(1)
		}
		refreshIconButton(c, tr(c, "engine.discovery.refresh"), s.discovering).Disabled(s.discovering).OnClick(s.refreshDiscovery)
	})
	collapseReveal(c, "local-service-choices", len(choices) > 0, t.Density.Row, func() {
		ui.Row(c).Wrap().AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
			for _, choice := range choices {
				pidStr := strconv.FormatInt(choice.pid, 10)
				label := trf(c, "engine.local.service_choice", "pid", pidStr, "endpoint", choice.endpoint, "count", choice.models)
				if name := displayName(choice.name); name != "" {
					label += " · " + name
				}
				matched := strings.TrimSpace(s.localPID) == pidStr && strings.TrimSpace(s.localEndpoint) == strings.TrimSpace(choice.endpoint)
				btnFn := outlineButton
				if matched {
					btnFn = primaryButton
				}
				btnFn(c, label).AccessSelected(matched).OnClick(func() { s.useDiscoveredService(choice) })
			}
		})
	})
	cols := 2
	if compactLayout(c) {
		cols = 1
	}
	ui.Grid(c).FillWidth().Columns(cols).Gap(t.Density.Stack).Children(func() {
		field(c, pidLabel, &s.localPID)
		field(c, endpointLabel, &s.localEndpoint).Description(tr(c, "engine.local.endpoint_example"))
	})
}

func (s *viewState) localSelectionView(c *ui.Context) {
	t := tokens(c)
	s.benchmarkReasoningView(c)
	e := s.localEngine()
	collapseReveal(c, "local-lmstudio-picker", e != nil && e.Family == "lmstudio", t.Density.Row, func() {
		ui.Text(c, tr(c, "engine.local.lmstudio_prompt"))
		s.localServicePicker(c, tr(c, "engine.local.lmstudio_pid"), tr(c, "engine.local.lmstudio_endpoint"))
	})
	reason := s.localSelectionError()
	collapseReveal(c, "local-selection-error", reason != "", t.Density.Tight, func() {
		noticeBanner(c, noticeBannerOptions{Kind: stateWarning, Size: bannerCompact, Message: reason})
	})
}

func (s *viewState) localEngineRegistrationView(c *ui.Context) {
	t := tokens(c)
	s.localEngineWizardView(c)
	componentFold(c, tr(c, "engine.local.import_fold"), func() {
		componentFold(c, tr(c, "engine.local.schema_fold"), func() {
			ui.Text(c, tr(c, "engine.local.schema_desc"))
		})
		validatedPathField(c, s, tr(c, "engine.local.json_path_label"), "", s.browseError(browseInstallation.key, pathError(s.installationPath)), &s.installationPath, browseInstallation, nil)
		ui.Row(c).FillWidth().Justify(ui.End).Wrap().AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
			if primaryActionButton(c, tr(c, "engine.local.import_register"), s.actionBusy("install-register")).Disabled(s.busy || s.installationPath == "" || pathError(s.installationPath) != "").Clicked() {
				s.changeInstallation("register", s.installationPath)
			}
		})
	})
	collapseReveal(c, "engine-installations-list", len(s.settings.Settings.EngineInstallations) > 0, t.Density.Tight, func() {
		list := applyMaterial(c, ui.Column(c.Key("engine-installations-box")).FillWidth().BorderWidth(1).BorderColor(t.Color.BorderSubtle).Padding(t.Density.Tight).Gap(t.Density.Tight), materialSunken)
		items := beginStaggerList(c, list, t.Density.Tight)
		list.Children(func() {
			for i, path := range s.settings.Settings.EngineInstallations {
				i, path := i, path
				items.item("inst-"+path, func() {
					if i > 0 {
						ui.Box(c).FillWidth().Height(1).Background(t.Color.BorderSubtle)
					}
					ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(t.Density.Row).Padding(t.Density.Tight).Children(func() {
						components.Icon(c, remixicon.FileText).Size(15, 15).TextColor(t.Color.FgSecondary).Shrink(0)
						pathText := ui.Text(c, path).Grow(1).MinWidth(0).SingleLine().TruncateMiddle().Selectable()
						studioTooltipIfTruncated(c, pathText, path, path, c.Theme().FontSize, false)
						if outlineIconButton(c, remixicon.Unlink, tr(c, "engine.local.remove_registration")).AlignSelf(ui.Center).Shrink(0).Disabled(s.busy).Clicked() {
							s.removeInstallationWithUndo(path)
						}
					})
				})
			}
		})
		items.end()
	})
}

func (s *viewState) removeInstallationWithUndo(path string) {
	if s.simulate(previewInstallation{action: "remove", path: path}) {
		if s.failure == nil {
			removedPath := path
			s.enqueueActionToast("undo-remove-installation", l10n.TR("engine.local.toast.removed"), l10n.TR("engine.local.toast.undo"), l10n.TR("engine.local.toast.restored"), 6*time.Second, func() {
				s.changeInstallation("register", removedPath)
			})
		}
		return
	}
	if s.service == nil {
		return
	}
	s.workAs("install-remove-"+path, func() (string, *core.ApiError) {
		_, err := s.service.RemoveEngineInstallation(path)
		if err == nil {
			removedPath := path
			s.enqueueActionToast("undo-remove-installation", l10n.TR("engine.local.toast.removed"), l10n.TR("engine.local.toast.undo"), l10n.TR("engine.local.toast.restored"), 6*time.Second, func() {
				s.changeInstallation("register", removedPath)
			})
		}
		return "", err
	})
}

func (s *viewState) changeInstallation(action, path string) {
	if s.simulate(previewInstallation{action: action, path: path}) {
		return
	}
	key := "install-" + action
	if action == "remove" {
		key = "install-remove-" + path
	}
	s.workAs(key, func() (string, *core.ApiError) {
		var err *core.ApiError
		message := l10n.TR("engine.local.toast.updated")
		switch action {
		case "register":
			_, err = s.service.RegisterEngineInstallation(s.ctx, path)
			message = l10n.TR("engine.local.toast.registered")
		case "remove":
			_, err = s.service.RemoveEngineInstallation(path)
			message = l10n.TR("engine.local.toast.removed")
		case "recheck":
			s.service.InvalidateEngineChecks()
			message = l10n.TR("engine.local.toast.recheck_started")
		default:
			err = core.Err("invalid_request")
		}
		return message, err
	})
}

func (s *viewState) awaitingLocalServiceView(c *ui.Context) {
	var awaiting []core.RunTask
	for _, task := range s.tasks {
		if task.AwaitingService && !terminal(task.State) {
			awaiting = append(awaiting, task)
		}
	}
	collapseReveal(c, "awaiting-local-service", len(awaiting) > 0, tokens(c).Density.CardGap, func() {
		for _, task := range awaiting {
			if s.localBindingTask != task.TaskId {
				s.localBindingTask, s.localPID, s.handoffFailure = task.TaskId, "", nil
			}
			card(c, tr(c, "engine.local.handoff.title"), func() {
				t := tokens(c)
				ui.Text(c, trf(c, "engine.local.handoff.prompt", "bundle", emptyText(task.Bundle)))
				collapseReveal(c, "handoff-failure-"+task.TaskId, s.handoffFailure != nil, t.Density.Tight, func() {
					failureView(c, tr(c, "engine.local.handoff.failed_title"), s.handoffFailure, tr(c, "engine.local.handoff.retry_hint"))
				})
				s.localServicePicker(c, tr(c, "engine.local.handoff.new_pid"), tr(c, "engine.local.handoff.endpoint"))
				pid, err := strconv.ParseInt(s.localPID, 10, 64)
				if err != nil {
					pid = 0
				}
				reused := pid > 0 && s.localPIDUsed(pid)
				reason := s.handoffDisabledReason(c, pid, reused)
				ui.Column(c.Key("handoff-status-" + task.TaskId)).FillWidth().MinHeight(38).
					Justify(ui.Center).Transition(sizeHeightTransition(c)).Children(func() {
					if reused {
						noticeBanner(c, noticeBannerOptions{Kind: stateWarning, Size: bannerCompact, Message: reason})
					} else if reason != "" {
						ui.Text(c, reason).FontSize(t.Type.Caption).TextColor(t.Color.FgSecondary)
					}
				})
				ui.Box(c).FillWidth().Height(1).Background(t.Color.BorderSubtle)
				ui.Row(c).FillWidth().Justify(ui.End).AlignItems(ui.Center).Children(func() {
					withDisabledTooltip(c, reason, func() ui.Element {
						return primaryButton(c, tr(c, "engine.local.handoff.connect_continue")).Disabled(reason != "").OnClick(func() {
							s.connectHandoffService(task.TaskId, pid)
						})
					})
				})
			})
			ui.Text(c, trf(c, "engine.local.handoff.waiting", "taskId", task.TaskId)).TextColor(c.Theme().TextMuted)
		}
	})
}

func (s *viewState) connectHandoffService(taskID string, pid int64) {
	if s.simulate(previewLocalBinding{taskID: taskID, pid: pid, endpoint: s.localEndpoint}) {
		return
	}
	if e := s.service.BindCandidateService(taskID, pid, s.localEndpoint); e != nil {
		s.handoffFailure = e
		s.failure = e
		return
	}
	s.handoffFailure = nil
	s.failure = nil
	s.reserveLocalPID(taskID, pid)
}

func (s *viewState) reserveLocalPID(taskID string, pid int64) {
	if taskID == "" || pid <= 0 {
		return
	}
	if s.localPendingPIDs == nil {
		s.localPendingPIDs = map[string]int64{}
	}
	s.localPendingPIDs[taskID] = pid
}

func (s *viewState) reconcileLocalPIDs(tasks []core.RunTask) {
	for taskID, pid := range s.localPendingPIDs {
		task := localPendingTask(tasks, taskID)
		if task == nil {
			delete(s.localPendingPIDs, taskID)
			continue
		}
		if task.ConfigPath != nil && *task.ConfigPath != "" {
			s.markServiceUsed(pid)
			delete(s.localPendingPIDs, taskID)
			continue
		}
		if task.Error != nil || (!task.AwaitingService && task.PreparationStage == "") {
			delete(s.localPendingPIDs, taskID)
		}
	}
}

func localPendingTask(tasks []core.RunTask, taskID string) *core.RunTask {
	for i := range tasks {
		if tasks[i].TaskId == taskID {
			return &tasks[i]
		}
	}
	return nil
}
