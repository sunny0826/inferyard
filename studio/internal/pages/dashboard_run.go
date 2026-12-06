package pages

import (
	"context"
	"fmt"
	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/components"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/dots"
	"inferyard/studio/internal/icons/remixicon"
	"inferyard/studio/internal/inferyard"
	"inferyard/studio/internal/l10n"
)

func (w *viewState) engineChoices(c *ui.Context) ([]components.NativeSelectOption[string], bool, bool) {
	eligible := []string{}
	for _, e := range w.registry.Engines {
		el := w.eligibility(e.Name)
		if el.State == core.EngineCheckEligible || (!w.checks.Supported && el.State != core.EngineCheckIneligible) {
			eligible = append(eligible, e.Name)
		}
	}
	options := []components.NativeSelectOption[string]{}
	if w.engine == "" && len(eligible) > 0 {
		options = append(options, components.NativeSelectOption[string]{Value: "", Label: tr(c, "dashboard.candidate.select_engine"), Disabled: true})
	}
	listed := false
	for _, name := range eligible {
		options = append(options, components.NativeSelectOption[string]{
			Value: name,
			Label: computeBackendChoiceLabel(name, w.engineComputeBackendByName(name)),
		})
		if name == w.engine {
			listed = true
		}
	}
	revoked := false
	if w.engine != "" && !listed {
		el := w.eligibility(w.engine)
		suffix := tr(c, "dashboard.engine.checking_suffix")
		if el.State == core.EngineCheckIneligible {
			suffix = tr(c, "dashboard.engine.ineligible_suffix")
			revoked = true
		}
		options = append(options, components.NativeSelectOption[string]{
			Value:    w.engine,
			Label:    computeBackendChoiceLabel(w.engine, w.engineComputeBackendByName(w.engine)) + suffix,
			Disabled: true,
		})
	}
	return options, revoked, len(eligible) > 0
}

func (w *viewState) candidateView(c *ui.Context) {
	w.speedTypeSwitch(c)
	w.candidateFields(c)
}

func (w *viewState) candidateFields(c *ui.Context) {
	w.verifyTaskEngines()
	w.reconcileCandidateSelection()
	if w.sweepModeSwitch(c) {
		return
	}

	t := tokens(c)
	engineOptions, revoked, hasEligible := w.engineChoices(c)
	engineHint := ""
	if !w.checks.Supported {
		engineHint = tr(c, "dashboard.candidate.cli_outdated_hint")
	}
	cols := 2
	if compactLayout(c) {
		cols = 1
	}
	var engineReady bool
	var compatModels []core.ModelAsset
	ui.Grid(c).FillWidth().Columns(cols).Gap(t.Density.Stack).Children(func() {
		prevEngine := w.engine
		if len(engineOptions) == 0 {
			disabledSelectField(c, tr(c, "dashboard.candidate.engine"), engineHint, tr(c, "dashboard.candidate.select_engine"))
		} else {
			w.engineSelectField(c, "candidate-engine-select", tr(c, "dashboard.candidate.engine"), engineHint, &w.engine, engineOptions)
		}
		if w.engine != prevEngine {
			w.skipAutoModelAdopt = false
			w.reconcileModelOnEngineChange(prevEngine)
			engineOptions, revoked, hasEligible = w.engineChoices(c)
		}
		engineReady = w.hasSelectedUsableEngine()
		compatModels = w.compatibleModelsForSelectedEngine()
		switch {
		case !engineReady:
			disabledSelectField(c, tr(c, "dashboard.candidate.model"), "", tr(c, "dashboard.candidate.select_engine_first"))
		case len(compatModels) == 0:
			disabledSelectField(c, tr(c, "dashboard.candidate.model"), "", tr(c, "dashboard.candidate.no_compatible_models"))
		default:
			modelOptions := make([]components.NativeSelectOption[string], 0, len(compatModels)+1)
			if w.model == "" {
				modelOptions = append(modelOptions, components.NativeSelectOption[string]{Value: "", Label: tr(c, "dashboard.candidate.select_model"), Disabled: true})
			}
			for _, m := range compatModels {
				modelOptions = append(modelOptions, components.NativeSelectOption[string]{Value: m.Name, Label: modelLabel(m)})
			}
			w.modelSelectField(c, "candidate-model-select", tr(c, "dashboard.candidate.model"), "", &w.model, modelOptions)
		}
	})
	w.recordCandidateSelection()
	collapseReveal(c, "candidate-verifying-engines", w.checks.Checking > 0, t.Density.Tight, func() {
		prettyText(c, trf(c, "dashboard.candidate.verifying_engines", "count", w.checks.Checking)).
			FontSize(t.Type.Caption).TextColor(t.Color.FgSecondary)
	})

	meta := w.modelMetadata(w.model)
	speedSelected := w.speed != nil && (w.speed.selected || w.speed.sweep)
	summary := ""
	if !speedSelected {
		summary = launchSummaryLine(w)
	}
	collapseReveal(c, "candidate-meta-strip", meta != "" || summary != "", t.Density.Tight, func() {
		applyMaterial(c, ui.Row(c).FillWidth().Wrap().AlignItems(ui.Center).Gap(t.Density.Row).
			Padding(t.Density.Row, t.Density.Stack), materialSunken).Children(func() {
			if w.model != "" {
				modelIconBox(c, w.modelIconHint(w.model), 28, t.Radius.SM)
			}
			if meta != "" {
				ui.Text(c, meta).FontSize(t.Type.Caption).FontFeatures("tnum").TextColor(t.Color.FgPrimary)
			}
			if summary != "" {
				if meta != "" {
					ui.Text(c, "·").FontSize(t.Type.Caption).TextColor(t.Color.FgTertiary).Shrink(0).SingleLine()
				}
				prettyText(c, summary).FontSize(t.Type.Caption).TextColor(t.Color.FgSecondary)
			}
		})
	})

	if w.speedSelection(c) || w.sweepSelection(c) {
		return
	}
	w.bundleSelection(c)
	w.localSelectionView(c)
	handoffNotice := lmStudioHandoffNotice(w)
	collapseReveal(c, "candidate-lmstudio-handoff", handoffNotice != "", t.Density.Tight, func() {
		noticeBanner(c, noticeBannerOptions{
			Kind:    stateInfo,
			Size:    bannerCompact,
			Message: handoffNotice,
		})
	})
	createDisabled := w.environmentMissing() || !w.preflightReady() || w.busy || !engineReady || w.model == "" || len(compatModels) == 0 || revoked || !hasEligible || len(w.checkedBundles()) == 0 || w.engineState.State == "orphaned" || w.localSelectionError() != ""
	collapseReveal(c, "candidate-engine-revoked", revoked, t.Density.Tight, func() {
		el := w.eligibility(w.engine)
		applyMaterial(c, ui.Row(c).FillWidth().Wrap().AlignItems(ui.Center).Gap(t.Density.Row).
			Padding(t.Density.Row, t.Density.Stack), materialSunken).Children(func() {
			statusBadge(c, tr(c, "dashboard.candidate.revoked_badge"), stateColor(c, stateWarning))
			prettyText(c, trf(c, "dashboard.candidate.revoked_reason", "engine", w.engine, "reason", human(el.Reason))).Grow(1).MinWidth(160)
			outlineIconButton(c, remixicon.Cpu, tr(c, "dashboard.candidate.view_engines")).OnClick(func() {
				w.navigateTo("engines", "")
			})
		})
	})
	showNoEligible := !revoked && !hasEligible && w.checks.Checking == 0 && !w.engineVerifyPending
	collapseReveal(c, "candidate-no-eligible-engine", showNoEligible, t.Density.Tight, func() {
		if badName, badEl, ok := w.firstIneligibleEngine(); ok {
			applyMaterial(c, ui.Row(c).FillWidth().Wrap().AlignItems(ui.Center).Gap(t.Density.Row).
				Padding(t.Density.Row, t.Density.Stack), materialSunken).Children(func() {
				statusBadge(c, tr(c, "engine.badge.ineligible"), stateColor(c, stateWarning))
				prettyText(c, badName+" · "+human(badEl.Reason)).Grow(1).MinWidth(160)
				outlineIconButton(c, remixicon.Cpu, tr(c, "dashboard.candidate.view_engines")).OnClick(func() {
					w.navigateTo("engines", "")
				})
			})
		} else {
			applyMaterial(c, ui.Row(c).FillWidth().Wrap().AlignItems(ui.Center).Gap(t.Density.Row).
				Padding(t.Density.Row, t.Density.Stack), materialSunken).Children(func() {
				components.Icon(c, remixicon.Cpu).Size(14, 14).TextColor(t.Color.FgSecondary)
				prettyText(c, tr(c, "dashboard.candidate.no_engines")).Grow(1).MinWidth(160)
				studioTooltipGroup(c, ui.Row(c).Shrink(0).AlignItems(ui.Center).Gap(t.Density.Row), func() {
					outlineIconButton(c, remixicon.Download, tr(c, "onboarding.assets.go_downloads")).OnClick(func() {
						w.navigateTo("engines", "")
					})
					outlineIconButton(c, remixicon.Link, tr(c, "dashboard.candidate.register_engine")).OnClick(func() {
						w.openLocalEngineWizard("")
					})
				})
			})
		}
	})
	collapseReveal(c, "candidate-no-compat-models", engineReady && len(compatModels) == 0, t.Density.Tight, func() {
		applyMaterial(c, ui.Row(c).FillWidth().Wrap().AlignItems(ui.Center).Gap(t.Density.Row).
			Padding(t.Density.Row, t.Density.Stack), materialSunken).Children(func() {
			components.Icon(c, remixicon.Box).Size(14, 14).TextColor(t.Color.FgSecondary)
			prettyText(c, tr(c, "dashboard.candidate.no_compatible_models_hint")).Grow(1).MinWidth(160)
			outlineIconButton(c, remixicon.Download, tr(c, "dashboard.candidate.download_model")).OnClick(func() {
				w.navigateTo("models", "")
			})
		})
	})
	collapseReveal(c, "candidate-orphan-actions", w.engineState.State == "orphaned", t.Density.Tight, func() {
		w.stopOrphanButton(c)
	})
	collapseReveal(c, "candidate-battery-warning", macOSBatteryWarning(w.device.Snapshot), t.Density.Tight, func() {
		noticeBanner(c, noticeBannerOptions{
			Kind:    stateWarning,
			Size:    bannerCompact,
			Message: tr(c, "dashboard.candidate.macos_battery_warning"),
		})
	})
	ui.Box(c).FillWidth().Height(1).Background(t.Color.BorderSubtle)
	ui.Row(c).FillWidth().Justify(ui.End).AlignItems(ui.Center).Children(func() {
		if primaryButton(c, tr(c, "dashboard.candidate.start")).Disabled(createDisabled).Clicked() {
			w.startBenchmark()
		}
	})
}

func (w *viewState) runView(c *ui.Context) {
	w.runViewWithBar(c, true)
}

func (w *viewState) runViewWithBar(c *ui.Context, embedBar bool) {
	t := tokens(c)
	collapseReveal(c, "run-step-failed", w.stepFailed() && w.running() == nil && !w.serviceCardVisible(), t.Density.Tight, func() {
		heading(c, tr(c, "dashboard.run.heading"), 3)
		failureView(c, tr(c, "dashboard.run.incomplete_title"), w.activeTaskFailure(), tr(c, "dashboard.retry.completed_kept"))
	})
	if task := w.running(); task != nil {
		value := -1.0
		label := tr(c, "dashboard.run.waiting_progress")
		if task.PreparationStage != "" {
			label = taskLabelFor(contextLocale(c), *task)
		}
		var total int64
		p := w.runProgress
		if p != nil && p.Total != nil && *p.Total > 0 {
			total = *p.Total
			if p.Done > 0 || p.CurrentCaseId != nil {
				value = progressValue(p.Done, p.Total)
			}
			label = trf(c, "dashboard.run.cases_progress", "done", p.Done, "total", total)
			if phase := emptyText(p.Phase); phase != "" && p.Done == 0 && p.CurrentCaseId == nil {
				label += " · " + stateLabelFor(contextLocale(c), phase)
			}
		}
		id := task.TaskId
		var cancelConfirmed bool
		ui.Row(c).FillWidth().Wrap().AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
			ui.Row(c).Grow(1).MinWidth(180).Wrap().AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
				if w.model != "" {
					modelIconBox(c, w.modelIconHint(w.model), 30, t.Radius.SM)
				} else {
					components.Icon(c, remixicon.Play).Size(15, 15).TextColor(stateColor(c, stateActive))
				}
				if bundleName := emptyText(task.Bundle); bundleName != "" {
					bundleEl := ui.Text(c, bundleName).Bold().FontSize(t.Type.Section).TextColor(t.Color.FgPrimary).MinWidth(0).SingleLine()
					studioTooltipIfTruncated(c, bundleEl, bundleName, bundleName, t.Type.Section, true)
				} else {
					heading(c, tr(c, "dashboard.run.heading"), 3)
				}
				if w.model != "" {
					modelEl := ui.Text(c, w.model).FontSize(t.Type.Caption).TextColor(t.Color.FgSecondary).MinWidth(0).SingleLine()
					studioTooltipIfTruncated(c, modelEl, w.model, w.model, t.Type.Caption, false)
				}
				if w.engine != "" {
					w.enginePill(c, w.engine)
				}
				runBackend := task.Backend
				if runBackend == "" {
					runBackend = w.engineComputeBackendByName(w.engine)
				}
				computeBackendBadge(c, runBackend)
				if thinkingLabel, thinkingKind, ok := taskThinkingBadge(c, *task); ok {
					inlineBadge(c, thinkingLabel, thinkingKind, badgeOptions{Size: sizeSM, Style: badgeSoft})
				}
			})
			studioTooltipGroup(c, ui.Row(c).Shrink(0).AlignItems(ui.Center).Gap(t.Density.Row), func() {
				cancelConfirmed = w.cancelRunGate(c, id, task.State)
			})
		})
		if embedBar {
			progressBar(c, value, tr(c, "dashboard.run.progress_bar_label"))
		}
		collapseReveal(c, "run-cancelling-notice-"+task.TaskId, task.State == "cancelling", t.Density.Tight, func() {
			prettyText(c, tr(c, "dashboard.run.cancelling_notice")).FontSize(t.Type.Caption).TextColor(stateColor(c, stateWarning))
		})
		elapsed := ""
		if task.State != "cancelling" && !task.AwaitingService {
			elapsed = w.formatTaskElapsed(c, emptyText(task.StartedAt))
		}
		applyMaterial(c, ui.Row(c.Key("run-elapsed-"+task.TaskId)).FillWidth().Wrap().AlignItems(ui.Center).Gap(t.Density.Row).
			Padding(t.Density.Row, t.Density.Stack), materialSunken).Children(func() {
			ui.Box(c).Size(14, 14).Shrink(0).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
				if task.State != "cancelling" && !task.AwaitingService {
					dotLoader(c, dots.PatternEqualizer, 14, t.Color.Active.Solid, "")
				} else {
					staticStatusDot(c, t.Color.Active.Solid)
				}
			})
			labelMinW := float32(0)
			if p != nil && p.Total != nil && *p.Total > 0 {
				sample := trf(c, "dashboard.run.cases_progress", "done", *p.Total, "total", *p.Total)
				labelMinW = tabularSampleWidth(c, sample, t.Type.Body, 400)
			}
			ui.Box(c).MinWidth(labelMinW).Children(func() {
				ui.Text(c, label).FontFeatures("tnum").SingleLine()
			})
			if elapsed != "" {
				elapsedMinW := elapsedPillMinWidth(c) + tabularSampleWidth(c, "· ", t.Type.Caption, 400)
				ui.Text(c, "· "+elapsed).FontSize(t.Type.Caption).FontFeatures("tnum").TextColor(t.Color.FgSecondary).MinWidth(elapsedMinW).Shrink(0).SingleLine()
			}
			ui.Box(c).Grow(1)
			if p != nil && p.CurrentCaseId != nil && *p.CurrentCaseId != "" {
				inlineBadge(c, trf(c, "detail.current_case", "case_id", *p.CurrentCaseId), stateActive, badgeOptions{Size: sizeSM, Style: badgeSoft})
			}
			if embedBar {
				ui.Row(c).MinWidth(tabularSampleWidth(c, "100%", t.Type.Section, 700)).Shrink(0).Justify(ui.End).Children(func() {
					if value >= 0 {
						ui.Text(c, fmt.Sprintf("%.0f%%", value*100)).Bold().FontSize(t.Type.Section).FontFeatures("tnum").TextColor(stateColor(c, stateActive)).SingleLine()
					}
				})
			}
		})
		if cancelConfirmed {
			if w.task.stage != "" {
				w.newBenchmarkWithSelection(w.engine, w.model)
				return
			}
			if w.simulate(previewCancelRun{id: id}) {
				return
			}
			w.guideWork(func() (string, *core.ApiError) {
				_, e := w.cancelRunTask(id)
				return l10n.TR("dashboard.toast.cancel_requested"), e
			})
		}
		return
	}
	if !(w.stepFailed() && !w.serviceCardVisible()) {
		heading(c, tr(c, "dashboard.run.heading"), 3)
	}
	for _, task := range w.tasks {
		if task.State == "failed" || task.State == "cancelled" {
			prettyText(c, tr(c, "dashboard.run.last_incomplete"))
			break
		}
	}
	b := w.active()
	if b == nil || b.NextAction == "none" {
		return
	}
	if b.BlockedReason != nil {
		prettyText(c, human(*b.BlockedReason))
	}
	if blockedPlan(*b) {
		return
	}
	label := tr(c, "dashboard.run.start_button")
	if b.NextAction == "resume" {
		label = tr(c, "dashboard.run.resume_button")
	}
	ui.Box(c).FillWidth().Height(1).Background(t.Color.BorderSubtle)
	ui.Row(c).FillWidth().Justify(ui.End).AlignItems(ui.Center).Children(func() {
		if primaryButton(c, label).Disabled(w.busy || !w.runServiceReady(*b)).Clicked() {
			if w.simulate(previewStartRun{bundle: b.Bundle}) {
				return
			}
			bundle := *b
			ctx, cancel := context.WithCancel(w.ctx)
			w.taskCancel = cancel
			state, workspace := w.engineState, w.progress.Workspace
			w.guideWork(func() (string, *core.ApiError) {
				defer cancel()
				e := executeExistingBundle(ctx, bundle, workspace, state, w.service.WizardExecute)
				return l10n.TR("dashboard.toast.run_queued"), e
			})
		}
	})
}

func (w *viewState) runServiceReady(b inferyard.BundleProgress) bool {
	if w.engineState.State == "running" {
		return true
	}
	return b.NextAction == "run" && b.BoundPath != nil
}
