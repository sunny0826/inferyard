package pages

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/components"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/dots"
	"inferyard/studio/internal/icons/remixicon"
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
		w.failure = &core.ApiError{Code: "io_error", Message: l10n.TRf("dashboard.engine_log.open_failed", "error", err.Error())}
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
			outlineIconButton(c, remixicon.FileText, tr(c, "dashboard.engine_log.open_button")).OnClick(func() {
				w.openEngineLogFile(w.engineState.LogPath)
			})
		}
		if showStopIcon {
			if w.stopEngineGate(c) {
				w.stopEngine()
			}
		}
	})
	collapseReveal(c, "service-binding-stale", w.bindingStale, t.Density.Tight, func() {
		noticeBanner(c, noticeBannerOptions{Kind: stateDanger, Size: bannerCompact, Message: tr(c, "dashboard.service.binding_stale")})
	})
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
		noticeBanner(c, noticeBannerOptions{Kind: stateWarning, Size: bannerCompact, Message: tr(c, "dashboard.service.orphaned_notice")})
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
		monoField(c, tr(c, "dashboard.service.manual_endpoint"), tr(c, "dashboard.service.manual_endpoint_desc"), "", urlError(w.bindEndpoint), &w.bindEndpoint)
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
	ui.Box(c).FillWidth().Height(1).Background(t.Color.BorderSubtle)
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
		if startButton(c, tr(c, "dashboard.service.start_button")).Disabled(w.busy || !candidateReady || !startable || w.running() != nil).Clicked() {
			w.startEngine()
		}
	})
}
