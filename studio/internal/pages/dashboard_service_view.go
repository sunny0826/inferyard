package pages

import (
	"context"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/components"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/dots"
	"inferyard/studio/internal/icons/remixicon"
	"inferyard/studio/internal/inferyard"
	"inferyard/studio/internal/l10n"
)

var openLogPathFunc = core.OpenPathInOS

func (w *viewState) openEngineLogFile(logPath string) {
	if w.preview != nil {
		return
	}
	target := logPath
	if w.service != nil && !filepath.IsAbs(target) {
		if resolved, err := w.service.ResolveEngineLogPath(target); err == nil {
			target = resolved
		}
	}
	if err := openLogPathFunc(target); err != nil {
		w.failure = &core.ApiError{Code: "io_error", Message: l10n.TRf("common.open_log_failed", "error", err.Error())}
		w.failurePage = w.selected
	}
}

func (w *viewState) engineLogDiagnosticsView(c *ui.Context) {
	t := tokens(c)
	logPath := w.engineState.LogPath
	ui.Column(c.Key("engine-log-diagnostics")).FillWidth().Gap(t.Density.Tight).Children(func() {
		componentFoldKeyed(c, "engine-log-tail", tr(c, "dashboard.engine_log.tail_fold"), func() {
			if w.preview != nil {
				ui.Text(c, tr(c, "dashboard.engine_log.preview_none")).FontSize(t.Type.Caption).TextColor(t.Color.FgSecondary)
				return
			}
			var tail string
			var err error
			if w.service != nil {
				tail, err = w.service.EngineLogTail(logPath, 20)
			} else {
				tail, err = core.ReadLogTail(logPath, 20)
			}
			if err != nil {
				ui.Text(c, trf(c, "dashboard.engine_log.read_failed", "error", err.Error())).FontSize(t.Type.Caption).TextColor(stateColor(c, stateDanger))
				return
			}
			if tail == "" {
				ui.Text(c, tr(c, "dashboard.engine_log.empty")).FontSize(t.Type.Caption).TextColor(t.Color.FgSecondary)
				return
			}
			applyMaterial(c, ui.Scroll(c.Key("engine-log-tail-scroll")).FillWidth().MaxHeight(260), materialSunken).
				Label(tr(c, "dashboard.engine_log.tail_label")).Children(func() {
				ui.Column(c).FillWidth().Padding(t.Density.Inset).Children(func() {
					ui.Text(c, tail).FontSize(t.Type.Caption).TextColor(t.Color.FgPrimary).Selectable()
				})
			})
		})
	})
}

func (w *viewState) serviceView(c *ui.Context) {
	w.serviceViewWithBar(c, true)
}

func (w *viewState) serviceViewWithBar(c *ui.Context, embedBar bool) {
	t := tokens(c)
	showLogIcon := (w.stepFailed() || w.engineState.State == "failed") && w.engineState.LogPath != ""
	showStopIcon := w.engineState.State == "starting" || w.engineState.State == "running"
	studioTooltipGroup(c, ui.Row(c).FillWidth().Wrap().AlignItems(ui.Center).Gap(t.Density.Row), func() {
		heading(c, tr(c, "dashboard.service.heading"), 3)
		switch w.engineState.State {
		case "running":
			badge(c, trf(c, "dashboard.service.running_badge", "pid", w.engineState.Pid, "endpoint", w.engineState.Endpoint), stateSuccess, badgeOptions{Style: badgeDot})
		case "stopping":
			badge(c, tr(c, "dashboard.service.stopping_badge"), stateWarning, badgeOptions{Style: badgeDot, Live: true})
		}
		ui.Box(c).Grow(1)
		if showLogIcon {
			outlineIconButton(c, remixicon.FileText, tr(c, "common.action.open_log")).OnClick(func() {
				w.openEngineLogFile(w.engineState.LogPath)
			})
		}
		if showStopIcon {
			if w.stopEngineGate(c) {
				w.stopEngine()
			}
		}
	})
	compactNoticeReveal(c, "service-binding-stale", w.bindingStale, t.Density.Tight, stateDanger, tr(c, "dashboard.service.binding_stale"))
	collapseReveal(c, "service-step-failed", w.stepFailed(), t.Density.Tight, func() {
		title := tr(c, "dashboard.service.failed_title")
		if w.step() == 3 {
			title = tr(c, "dashboard.service.bind_failed_title")
		}
		failureView(c, title, w.activeTaskFailure(),
			tr(c, "dashboard.service.failed_hint"))
	})
	collapseReveal(c, "service-log-diag", showLogIcon, t.Density.Tight, func() {
		w.engineLogDiagnosticsView(c)
	})
	collapseReveal(c, "service-orphaned-block", w.engineState.State == "orphaned", t.Density.Tight, func() {
		compactNotice(c, stateWarning, tr(c, "dashboard.service.orphaned_notice"))
		errorView(c, w.engineState.Error)
		w.stopOrphanButton(c)
	})
	collapseReveal(c, "service-starting-block", w.engineState.State == "starting", t.Density.Tight, func() {
		host := ui.Column(c.Key("engine-starting")).FillWidth().Gap(t.Density.Tight)
		showBar, elapsed := delayedElapsed(c, host, "engine-starting", true)
		host.Children(func() {
			ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
				dotLoader(c, dots.PatternOrbit, 14, t.Color.Active.Solid, "")
				ui.Text(c, trf(c, "dashboard.service.starting", "pid", w.engineState.Pid)).FontFeatures("tnum")
			})
			collapseReveal(c, "service-starting-bar", showBar && embedBar, t.Density.Tight, func() {
				progressBar(c, -1, tr(c, "dashboard.service.starting_progress"))
			})
			collapseReveal(c, "service-starting-slow", showBar && elapsed >= loadingSlowThreshold, t.Density.Tight, func() {
				ui.Text(c, tr(c, "dashboard.service.starting_slow")).TextColor(t.Color.FgSecondary)
			})
		})
	})
	candidateReady := w.candidate != "" || w.task.start.candidate != ""
	collapseReveal(c, "service-need-candidate", !candidateReady, t.Density.Tight, func() {
		ui.Text(c, tr(c, "dashboard.service.need_candidate"))
	})
	collapseReveal(c, "service-locked-run", w.running() != nil, t.Density.Tight, func() {
		ui.Text(c, tr(c, "dashboard.service.locked_during_run"))
	})
	collapseReveal(c, "service-binding-bundle", w.binding, t.Density.Tight, func() {
		ui.Text(c, trf(c, "dashboard.service.binding_bundle", "bundle", displayName(w.bindingBundle)))
	})
	componentFoldKeyed(c, "bind-discovered-services", tr(c, "dashboard.service.connect_existing_fold"), func() { w.discoveryBody(c, true) })
	componentFold(c, tr(c, "dashboard.service.manual_fold"), func() {
		w.ensureManualProcesses()
		heading(c, tr(c, "dashboard.service.manual_heading"), 3)
		options := []string{}
		for _, p := range w.processes {
			options = append(options, fmt.Sprintf("%d · %s", p.PID, p.Name))
		}
		searchableSelectField(c, tr(c, "dashboard.service.manual_process"), "", tr(c, "dashboard.service.manual_process_placeholder"), tr(c, "dashboard.service.manual_process_empty"), &w.process, options)
		monoField(c, tr(c, "common.service_endpoint"), tr(c, "dashboard.service.manual_endpoint_desc"), "", urlError(w.bindEndpoint), &w.bindEndpoint)
		ui.Row(c).FillWidth().Justify(ui.End).AlignItems(ui.Center).Children(func() {
			if secondaryActionButton(c, tr(c, "dashboard.service.manual_connect_button"), w.binding).Disabled(w.busy || w.running() != nil || w.process == "" || w.bindEndpoint == "").Clicked() {
				if urlError(w.bindEndpoint) != "" {
					return
				}
				pid, _, _ := strings.Cut(w.process, " · ")
				target := w.bindTargetBundle()
				command, e := w.bindCommand(pid, w.bindEndpoint)
				w.executeBindingFor(target, command, e)
			}
		})
	})

	startable := w.engineState.State == "" || w.engineState.State == "stopped" || w.engineState.State == "failed"
	showRebind := w.engineState.State == "running" && w.failure != nil
	cardDivider(c)
	ui.Row(c).FillWidth().Wrap().Justify(ui.End).AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
		rebindLabel := tr(c, "dashboard.service.rebind_failed_button")
		if b := w.bindTarget(); b != nil && b.BoundPath != nil {
			rebindLabel = tr(c, "dashboard.service.rebind_button")
		}
		rebindVariant := components.ButtonOutline
		if showRebind {
			rebindVariant = components.ButtonPrimary
		}
		if morphingLabelButton(c, "service-rebind-btn", rebindVariant, sizeMD, rebindLabel).
			Disabled(!showRebind || w.busy || w.running() != nil).Clicked() && showRebind {
			if w.task.stage == "bind" {
				w.retryBenchmark()
			} else if w.bindingPhase() {
				w.bindDiscovered(w.engineState.Pid, w.engineState.Endpoint)
			} else {
				target := w.bindTargetBundle()
				command, e := w.managedBindCommand()
				w.executeBindingFor(target, command, e)
			}
		}
		startButton := button
		if startable {
			startButton = primaryButton
		}
		if startButton(c, tr(c, "common.action.start_service")).Disabled(w.busy || !candidateReady || !startable || w.running() != nil).Clicked() {
			w.startEngine()
		}
	})
}

type bindingJob struct{ bundle, candidate string }

func (s *viewState) bindingPhase() bool {
	if s.progress == nil || s.progress.DefaultScopeComplete || s.running() != nil {
		return false
	}
	if s.progress.NextAction != "bind" && s.progress.NextAction != "run" {
		return false
	}
	return len(bindingJobs(selectedProgressForTask(s))) > 0
}

func bindingJobs(p *inferyard.WorkspaceProgress) []bindingJob {
	var jobs []bindingJob
	if p != nil {
		for _, b := range p.Bundles {
			if b.Phase == "bound_missing" {
				jobs = append(jobs, bindingJob{b.Bundle, emptyText(b.CandidatePath)})
			}
		}
	}
	return jobs
}

func (s *viewState) bindDiscovered(pid int64, endpoint string) {
	if s.simulate(previewBind) || s.busy || !s.bindingPhase() || pid <= 0 || endpoint == "" {
		return
	}
	workspace, jobs := s.progress.Workspace, bindingJobs(selectedProgressForTask(s))
	s.binding = true
	s.stepConnection()
	ctx, cancel := context.WithCancel(s.ctx)
	s.taskCancel = cancel
	s.guideWork(func() (string, *core.ApiError) {
		defer cancel()
		failedBundle, e := runBindingChain(ctx, workspace, jobs, pid, endpoint, s.service.Progress, s.service.WizardExecute,
			func(bundle string) { s.updateView(func() { s.bindingBundle = bundle }) })
		s.updateView(func() {
			s.binding, s.bindingBundle = false, ""
			s.applyBinding(failedBundle, e, pid)
		})
		if e != nil {
			return "", e
		}
		return l10n.TR("dashboard.toast.all_bundles_bound"), nil
	})
}

func (s *viewState) applyBinding(failedBundle string, e *core.ApiError, pid int64) {
	s.bindingOutcome(failedBundle, e)
	if e == nil {
		s.markServiceUsed(pid)
	}
}

func (s *viewState) bindingOutcome(failedBundle string, e *core.ApiError) {
	if e != nil {
		s.failedBundle = failedBundle
		s.failBinding(e)
		return
	}
	s.failedBundle = ""
	s.clearRecoveredBinding()
}

func (s *viewState) markServiceUsed(pid int64) {
	if pid <= 0 {
		return
	}
	if s.localUsedPIDs == nil {
		s.localUsedPIDs = map[int64]bool{}
	}
	s.localUsedPIDs[pid] = true
}

func runBindingChain(ctx context.Context, workspace string, jobs []bindingJob, pid int64, endpoint string,
	progress func(context.Context) (core.ProgressResponse, *core.ApiError),
	execute func(context.Context, core.WizardRequest) (core.WizardResult, *core.ApiError),
	announce func(string),
) (string, *core.ApiError) {
	for _, job := range jobs {
		if ctx.Err() != nil {
			return "", core.Err("cancelled")
		}
		current, e := progress(ctx)
		if e != nil {
			return job.bundle, e
		}
		p := current.Progress
		if current.ExitCode != 0 || p == nil || p.Workspace != workspace ||
			(p.NextAction != "bind" && p.NextAction != "run") {
			return job.bundle, core.Err("binding_progress_changed")
		}
		var command string
		for _, b := range p.Bundles {
			if b.Bundle == job.bundle && b.Phase == "bound_missing" && b.NextAction == "bind" &&
				emptyText(b.CandidatePath) == job.candidate && job.candidate != "" {
				if _, err := inferyard.SplitCommand(emptyText(b.NextCommand)); err != nil {
					return job.bundle, core.Err("binding_progress_changed")
				}
				one := *p
				one.Bundles = []inferyard.BundleProgress{b}
				view := viewState{progress: &one, candidate: job.candidate}
				command, e = view.bindCommand(strconv.FormatInt(pid, 10), endpoint)
				if e != nil {
					return job.bundle, e
				}
				break
			}
		}
		if command == "" {
			return job.bundle, core.Err("binding_progress_changed")
		}
		announce(job.bundle)
		r, e := execute(ctx, core.WizardRequest{Command: command})
		if e != nil {
			return job.bundle, e
		}
		if r.ExitCode != 0 {
			return job.bundle, wizardFailure(r)
		}
	}
	return "", nil
}

func wizardFailure(r core.WizardResult) *core.ApiError {
	message := human(string(r.Status))
	if len(r.Limitations) > 0 {
		message = human(r.Limitations[0])
	}
	return &core.ApiError{Code: string(r.Status), Message: message, Limitations: r.Limitations}
}

func selectedProgressForTask(s *viewState) *inferyard.WorkspaceProgress {
	if len(s.task.bundles) > 0 {
		return selectedProgress(s.progress, s.task.bundles)
	}
	return s.progress
}
