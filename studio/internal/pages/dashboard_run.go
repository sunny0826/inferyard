package pages

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/components"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/dots"
	"inferyard/studio/internal/icons/remixicon"
	"inferyard/studio/internal/inferyard"
	"inferyard/studio/internal/l10n"
)

func (w *viewState) engineChoices(c *ui.Context) ([]components.NativeSelectOption[string], bool, bool) {
	var eligible []string
	for _, e := range w.registry.Engines {
		el := w.eligibility(e.Name)
		if el.State == core.EngineCheckEligible || (!w.checks.Supported && el.State != core.EngineCheckIneligible) {
			eligible = append(eligible, e.Name)
		}
	}
	var options []components.NativeSelectOption[string]
	if w.engine == "" && len(eligible) > 0 {
		options = append(options, components.NativeSelectOption[string]{Value: "", Label: tr(c, "dashboard.candidate.select_engine"), Disabled: true})
	}
	listed := false
	for _, name := range eligible {
		options = append(options, components.NativeSelectOption[string]{
			Value: name, Label: computeBackendChoiceLabel(name, w.engineComputeBackendByName(name)),
		})
		listed = listed || name == w.engine
	}
	revoked := false
	if w.engine != "" && !listed {
		el := w.eligibility(w.engine)
		revoked = el.State == core.EngineCheckIneligible
		suffix := tr(c, pick(revoked, "dashboard.engine.ineligible_suffix", "dashboard.engine.checking_suffix"))
		options = append(options, components.NativeSelectOption[string]{
			Value: w.engine, Label: computeBackendChoiceLabel(w.engine, w.engineComputeBackendByName(w.engine)) + suffix, Disabled: true,
		})
	}
	return options, revoked, len(eligible) > 0
}

func (w *viewState) candidateFields(c *ui.Context) {
	w.verifyTaskEngines()
	w.reconcileCandidateSelection()
	if w.sweepModeSwitch(c) {
		return
	}

	t := tokens(c)
	engineOptions, revoked, hasEligible := w.engineChoices(c)
	engineHint := pick(!w.checks.Supported, tr(c, "common.cli_outdated_verify_hint"), "")
	var engineReady bool
	var compatModels []core.ModelAsset
	ui.Grid(c).FillWidth().Columns(pick(compactLayout(c), 1, 2)).Gap(t.Density.Stack).Children(func() {
		prevEngine := w.engine
		if len(engineOptions) == 0 {
			disabledSelectField(c, tr(c, "common.engine"), engineHint, tr(c, "dashboard.candidate.select_engine"))
		} else {
			w.engineSelectField(c, "candidate-engine-select", tr(c, "common.engine"), engineHint, &w.engine, engineOptions)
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
		prettyText(c, trf(c, "dashboard.candidate.verifying_engines", "count", w.checks.Checking)).FontSize(t.Type.Caption).TextColor(t.Color.FgSecondary)
	})

	meta := w.modelMetadata(w.model)
	summary := ""
	if w.speed == nil || (!w.speed.selected && !w.speed.sweep) {
		summary = launchSummaryLine(w)
	}
	hintStrip := func(key string, show bool, body func()) {
		collapseReveal(c, key, show, t.Density.Tight, func() {
			applyMaterial(c, ui.Row(c).FillWidth().Wrap().AlignItems(ui.Center).Gap(t.Density.Row).
				Padding(t.Density.Row, t.Density.Stack), materialSunken).Children(body)
		})
	}
	hintStrip("candidate-meta-strip", meta != "" || summary != "", func() {
		if w.model != "" {
			modelIconBox(c, w.modelIconHint(w.model), 28, t.Radius.SM)
		}
		if meta != "" {
			ui.Text(c, meta).FontSize(t.Type.Caption).FontFeatures("tnum").TextColor(t.Color.FgPrimary)
		}
		if summary != "" {
			if meta != "" {
				tertiaryCaption(c, "·").Shrink(0).SingleLine()
			}
			prettyText(c, summary).FontSize(t.Type.Caption).TextColor(t.Color.FgSecondary)
		}
	})

	if w.speedSelection(c) || w.sweepSelection(c) {
		return
	}
	w.bundleSelection(c)
	w.localSelectionView(c)
	handoffNotice := lmStudioHandoffNotice(w)
	compactNoticeReveal(c, "candidate-lmstudio-handoff", handoffNotice != "", t.Density.Tight, stateInfo, handoffNotice)
	createDisabled := w.environmentMissing() || !w.preflightReady() || w.busy || !engineReady || w.model == "" || len(compatModels) == 0 || revoked || !hasEligible || len(w.checkedBundles()) == 0 || w.engineState.State == "orphaned" || w.localSelectionError() != ""
	hintStrip("candidate-engine-revoked", revoked, func() {
		el := w.eligibility(w.engine)
		statusBadge(c, tr(c, "dashboard.candidate.revoked_badge"), stateColor(c, stateWarning))
		prettyText(c, trf(c, "dashboard.candidate.revoked_reason", "engine", w.engine, "reason", human(el.Reason))).Grow(1).MinWidth(160)
		outlineIconButton(c, remixicon.Cpu, tr(c, "dashboard.candidate.view_engines")).OnClick(func() { w.navigateTo("engines", "") })
	})
	hintStrip("candidate-no-eligible-engine", !revoked && !hasEligible && w.checks.Checking == 0 && !w.engineVerifyPending, func() {
		if badName, badEl, ok := w.firstIneligibleEngine(); ok {
			statusBadge(c, tr(c, "common.unavailable"), stateColor(c, stateWarning))
			prettyText(c, badName+" · "+human(badEl.Reason)).Grow(1).MinWidth(160)
			outlineIconButton(c, remixicon.Cpu, tr(c, "dashboard.candidate.view_engines")).OnClick(func() { w.navigateTo("engines", "") })
			return
		}
		components.Icon(c, remixicon.Cpu).Size(14, 14).TextColor(t.Color.FgSecondary)
		prettyText(c, tr(c, "dashboard.candidate.no_engines")).Grow(1).MinWidth(160)
		studioTooltipGroup(c, ui.Row(c).Shrink(0).AlignItems(ui.Center).Gap(t.Density.Row), func() {
			outlineIconButton(c, remixicon.Download, tr(c, "common.action.go_overview")).OnClick(func() { w.navigateTo("engines", "") })
			outlineIconButton(c, remixicon.Link, tr(c, "common.action.register_local_engine")).OnClick(func() { w.openLocalEngineWizard("") })
		})
	})
	hintStrip("candidate-no-compat-models", engineReady && len(compatModels) == 0, func() {
		components.Icon(c, remixicon.Box).Size(14, 14).TextColor(t.Color.FgSecondary)
		prettyText(c, tr(c, "dashboard.candidate.no_compatible_models_hint")).Grow(1).MinWidth(160)
		outlineIconButton(c, remixicon.Download, tr(c, "common.action.download_model")).OnClick(func() { w.navigateTo("models", "") })
	})
	collapseReveal(c, "candidate-orphan-actions", w.engineState.State == "orphaned", t.Density.Tight, func() { w.stopOrphanButton(c) })
	compactNoticeReveal(c, "candidate-battery-warning", macOSBatteryWarning(w.device.Snapshot), t.Density.Tight, stateWarning, tr(c, "dashboard.candidate.macos_battery_warning"))
	cardDivider(c)
	dialogActionsRow(c, func() {
		primaryButton(c, tr(c, "dashboard.candidate.start")).Disabled(createDisabled).OnClick(w.startBenchmark)
	})
}

func (w *viewState) runViewWithBar(c *ui.Context, embedBar bool) {
	t := tokens(c)
	collapseReveal(c, "run-step-failed", w.stepFailed() && w.running() == nil && !w.serviceCardVisible(), t.Density.Tight, func() {
		heading(c, tr(c, "dashboard.run.heading"), 3)
		failureView(c, tr(c, "common.state.run_incomplete"), w.activeTaskFailure(), tr(c, "dashboard.retry.completed_kept"))
	})
	if task := w.running(); task != nil {
		value := -1.0
		label := tr(c, "dashboard.run.waiting_progress")
		if task.PreparationStage != "" {
			label = taskLabelFor(contextLocale(c), *task)
		}
		p := w.runProgress
		if p != nil && p.Total != nil && *p.Total > 0 {
			if p.Done > 0 || p.CurrentCaseId != nil {
				value = progressValue(p.Done, p.Total)
			}
			label = trf(c, "dashboard.run.cases_progress", "done", p.Done, "total", *p.Total)
			if phase := emptyText(p.Phase); phase != "" && p.Done == 0 && p.CurrentCaseId == nil {
				label += " · " + stateLabelFor(contextLocale(c), phase)
			}
		}
		id := task.TaskId
		var cancelConfirmed bool
		hWrap(c, t.Density.Row, func() {
			ui.Row(c).Grow(1).MinWidth(180).Wrap().AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
				if w.model != "" {
					modelIconBox(c, w.modelIconHint(w.model), 30, t.Radius.SM)
				} else {
					components.Icon(c, remixicon.Play).Size(15, 15).TextColor(stateColor(c, stateActive))
				}
				if bundleName := emptyText(task.Bundle); bundleName != "" {
					truncText(c, bundleName, t.Type.Section, 700, t.Color.FgPrimary, false)
				} else {
					heading(c, tr(c, "dashboard.run.heading"), 3)
				}
				if w.model != "" {
					truncText(c, w.model, t.Type.Caption, 400, t.Color.FgSecondary, false)
				}
				if w.engine != "" {
					w.enginePill(c, w.engine)
				}
				computeBackendBadge(c, cmp.Or(task.Backend, w.engineComputeBackendByName(w.engine)))
				if thinkingLabel, thinkingKind, ok := taskThinkingBadge(c, *task); ok {
					smBadge(c, thinkingLabel, thinkingKind, badgeSoft)
				}
			})
			studioTooltipGroup(c, ui.Row(c).Shrink(0).AlignItems(ui.Center).Gap(t.Density.Row), func() {
				cancelConfirmed = w.cancelRunGate(c, id, task.State)
			})
		})
		if embedBar {
			progressBar(c, value, tr(c, "dashboard.run.progress_bar_label"))
		}
		collapseReveal(c, "run-cancelling-notice-"+id, task.State == "cancelling", t.Density.Tight, func() {
			prettyText(c, tr(c, "dashboard.run.cancelling_notice")).FontSize(t.Type.Caption).TextColor(stateColor(c, stateWarning))
		})
		liveRun := task.State != "cancelling" && !task.AwaitingService
		elapsed := ""
		if liveRun {
			elapsed = w.formatTaskElapsed(c, emptyText(task.StartedAt))
		}
		applyMaterial(c, ui.Row(c.Key("run-elapsed-"+id)).FillWidth().Wrap().AlignItems(ui.Center).Gap(t.Density.Row).
			Padding(t.Density.Row, t.Density.Stack), materialSunken).Children(func() {
			ui.Box(c).Size(14, 14).Shrink(0).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
				if liveRun {
					dotLoader(c, dots.PatternEqualizer, 14, t.Color.Active.Solid, "")
				} else {
					staticStatusDot(c, t.Color.Active.Solid)
				}
			})
			labelMinW := float32(0)
			if p != nil && p.Total != nil && *p.Total > 0 {
				labelMinW = tabularSampleWidth(c, trf(c, "dashboard.run.cases_progress", "done", *p.Total, "total", *p.Total), t.Type.Body, 400)
			}
			ui.Box(c).MinWidth(labelMinW).Children(func() { ui.Text(c, label).FontFeatures("tnum").SingleLine() })
			if elapsed != "" {
				elapsedMinW := elapsedPillMinWidth(c) + tabularSampleWidth(c, "· ", t.Type.Caption, 400)
				captionNum(c, "· "+elapsed).MinWidth(elapsedMinW).Shrink(0).SingleLine()
			}
			ui.Box(c).Grow(1)
			if p != nil && p.CurrentCaseId != nil && *p.CurrentCaseId != "" {
				smBadge(c, trf(c, "detail.current_case", "case_id", *p.CurrentCaseId), stateActive, badgeSoft)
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
	if slices.ContainsFunc(w.tasks, func(t core.RunTask) bool { return t.State == "failed" || t.State == "cancelled" }) {
		prettyText(c, tr(c, "dashboard.run.last_incomplete"))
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
	label := tr(c, pick(b.NextAction == "resume", "dashboard.run.resume_button", "dashboard.run.start_button"))
	cardDivider(c)
	dialogActionsRow(c, func() {
		primaryButton(c, label).Disabled(w.busy || !w.runServiceReady(*b)).OnClick(func() {
			if w.simulate(previewStartRun{bundle: b.Bundle}) {
				return
			}
			bundle, state, workspace := *b, w.engineState, w.progress.Workspace
			ctx, cancel := context.WithCancel(w.ctx)
			w.taskCancel = cancel
			w.guideWork(func() (string, *core.ApiError) {
				defer cancel()
				return l10n.TR("dashboard.toast.run_queued"), executeExistingBundle(ctx, bundle, workspace, state, w.service.WizardExecute)
			})
		})
	})
}

func (w *viewState) runServiceReady(b inferyard.BundleProgress) bool {
	return w.engineState.State == "running" || (b.NextAction == "run" && b.BoundPath != nil)
}

func (w *viewState) modelMetadata(name string) string {
	for _, m := range w.registry.Models {
		if m.Name != name {
			continue
		}
		var parts []string
		if m.Architecture != "" {
			parts = append(parts, l10n.TRf("dashboard.model_meta.arch", "arch", m.Architecture))
		}
		if m.SizeBytes != nil {
			parts = append(parts, l10n.TRf("dashboard.model_meta.size_gib", "gib", fmt.Sprintf("%.1f", float64(*m.SizeBytes)/(1<<30))))
		}
		return strings.Join(parts, " · ")
	}
	return ""
}

func bundleDescription(bundle inferyard.BundleProgress) string {
	if text := inferyard.ResolveLocalizedText(bundle.Description, l10n.CurrentLocale()); text != "" {
		return text
	}
	switch bundle.Bundle {
	case inferyard.DefaultBundleCore:
		return l10n.TR("dashboard.bundle.desc_core")
	case inferyard.DefaultBundlePelican:
		return l10n.TR("dashboard.bundle.desc_pelican")
	default:
		return ""
	}
}

func (s *viewState) renderBundlePicker(c *ui.Context, keyPrefix, requiredSlotKey string, bundles []inferyard.BundleProgress, showPhase bool, selectedCount int) {
	t := tokens(c)
	cols := pick(compactLayout(c), 1, min(2, max(1, len(bundles))))
	ui.Field(c, tr(c, "common.task_set"), func() {
		ui.Grid(c).FillWidth().Columns(cols).Gap(t.Density.Row).Children(func() {
			for _, bundle := range bundles {
				checked := s.selectedBundles[bundle.Bundle]
				tile := ui.Row(c.Key(keyPrefix + bundle.Bundle)).FillWidth().AlignItems(ui.Center).
					Gap(t.Density.Row).Padding(t.Density.Stack).Radius(t.Radius.Control)
				bg, border := t.Color.Sunken, t.Color.BorderSubtle
				if checked {
					bg = pick(c.Theme().Dark, t.Color.Elevated, t.Color.Surface)
					applyAccentBorderOverlay(tile, t.Color.Accent, t.Radius.Control)
				} else {
					if tile.Hovered() {
						bg, border = t.Color.SurfaceHover, t.Color.BorderStrong
					}
					tile.Border(1, border)
				}
				tile.Background(bg)
				var cbChanged bool
				tile.Children(func() {
					if components.Checkbox(c, &checked, bundle.Bundle).Changed() {
						cbChanged = true
						s.selectedBundles[bundle.Bundle] = checked
					}
					if desc := bundleDescription(bundle); desc != "" {
						secondaryCaption(c, "· "+desc).MinWidth(0).SingleLine()
					}
					if showPhase {
						ui.Box(c).Grow(1)
						smBadge(c, stateLabel(bundle.Phase), bundlePhaseKind(bundle.Phase), badgeSoft)
					}
				})
				if tile.Clicked() && !cbChanged {
					s.selectedBundles[bundle.Bundle] = !checked
				}
			}
		})
	})
	ui.Box(c.Key(requiredSlotKey)).FillWidth().MinHeight(captionLineHeight(c)).Children(func() {
		if selectedCount == 0 {
			ui.Text(c, tr(c, "dashboard.candidate.select_bundle_required")).FontSize(t.Type.Caption).TextColor(stateColor(c, stateWarning))
		}
	})
}

func (s *viewState) bundleSelection(c *ui.Context) {
	if checked := s.checkedBundles(); s.progress != nil {
		s.renderBundlePicker(c, "bundle-card-", "bundle-required-slot", s.progress.Bundles, true, len(checked))
	}
}

func bundleStatusBadgeMinWidth(c *ui.Context, bundle string) float32 {
	t := tokens(c)
	return dotBadgeMinWidth(c, t.Type.Caption, 6+t.Density.Tight,
		bundle+" · "+stateLabel("run_complete"), bundle+" · "+stateLabel("run_incomplete"),
		bundle+" · "+stateLabel("bound_missing"), bundle+" · "+stateLabel("running"),
		trf(c, "dashboard.bundle.failed_badge", "bundle", bundle))
}

func blockedPlan(b inferyard.BundleProgress) bool {
	args, e := inferyard.SplitCommand(emptyText(b.NextCommand))
	return e == nil && slices.Contains(args, "--plan")
}

func (s *viewState) verifyTaskEngines() {
	if s.service == nil || (s.win == nil && s.updateWindow == nil) || s.engineVerifyPending {
		return
	}
	unchecked := s.hasUncheckedRegistryEngine()
	if !unchecked && (s.win == nil || s.task.stage != "prepare_candidate" || s.busy || s.refreshing) {
		return
	}
	now := time.Now()
	if !unchecked && !s.task.lastVerify.IsZero() && now.Sub(s.task.lastVerify) < 5*time.Second {
		return
	}
	s.task.lastVerify, s.engineVerifyPending = now, true
	go func() {
		s.service.VerifyEngines()
		s.updateView(func() {
			s.engineVerifyPending = false
			if s.ctx == nil || s.ctx.Err() == nil {
				s.checks = s.service.EngineChecks()
			}
		})
	}()
}

func (s *viewState) checkWorkspaceDevice() {
	if s.progress == nil || s.progress.DevicePreflight.Status != "missing" || s.busy || s.ready.CLI.Status != "ok" || s.needsTaskAssets() {
		return
	}
	if s.simulate(previewCheckDevice) || s.service == nil {
		return
	}
	request, ok := s.takeWorkspaceDeviceRequest()
	if !ok {
		return
	}
	s.guideWork(func() (string, *core.ApiError) {
		r, e := s.service.WizardExecute(s.ctx, request)
		if e != nil {
			return "", e
		}
		if missingModelResult(r) {
			return "", nil
		}
		if r.ExitCode != 0 {
			return "", wizardFailure(r)
		}
		return l10n.TR("dashboard.toast.device_check_done"), nil
	})
}

func (s *viewState) taskBundles() []inferyard.BundleProgress {
	if s.progress == nil {
		return nil
	}
	if len(s.task.bundles) == 0 {
		return s.progress.Bundles
	}
	return selectedProgress(s.progress, s.task.bundles).Bundles
}

func (s *viewState) takeWorkspaceDeviceRequest() (core.WizardRequest, bool) {
	if s.progress == nil || s.progress.DevicePreflight.Status != "missing" || s.deviceChecked == s.progress.Workspace {
		return core.WizardRequest{}, false
	}
	s.deviceChecked = s.progress.Workspace
	return core.WizardRequest{Command: s.nextCommand()}, true
}
