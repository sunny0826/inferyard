package pages

import (
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/components"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/icons/remixicon"
	"inferyard/studio/internal/inferyard"
	"inferyard/studio/internal/l10n"
)

func (s *viewState) activeBenchmarkTasks() []core.RunTask {
	if !s.remoteView() {
		return s.tasks
	}
	node := s.activeNode()
	if len(node.Jobs) == 0 {
		return nil
	}
	out := make([]core.RunTask, len(node.Jobs))
	for i, job := range node.Jobs {
		out[i] = job.Task
	}
	return out
}

func (s *viewState) activeTaskProgress(task core.RunTask) *core.RunProgress {
	if !s.remoteView() {
		if active := s.running(); active != nil && active.TaskId == task.TaskId {
			return s.runProgress
		}
		return nil
	}
	for _, job := range s.activeNode().Jobs {
		if job.Task.TaskId == task.TaskId {
			return job.Progress
		}
	}
	return nil
}

func (s *viewState) ensureSpeedWorkspace() *speedWorkspace {
	if s.speed == nil {
		s.speed = &speedWorkspace{context: inferyard.ContextSpeed64K}
	}
	if s.speed.context == 0 {
		s.speed.context = inferyard.ContextSpeed64K
	}
	return s.speed
}

func (s *viewState) ensureRemoteDefaultBundles() {
	if s.selectedBundles == nil {
		s.selectedBundles = map[string]bool{
			inferyard.DefaultBundleCore:    true,
			inferyard.DefaultBundlePelican: true,
		}
	}
}

func (s *viewState) remoteSelectedBundleIDs() []string {
	s.ensureRemoteDefaultBundles()
	var out []string
	for _, bid := range []string{inferyard.DefaultBundleCore, inferyard.DefaultBundlePelican} {
		if s.selectedBundles[bid] {
			out = append(out, bid)
		}
	}
	return out
}

func (s *viewState) openRemoteNewBenchmark() {
	w := s.ensureSpeedWorkspace()
	w.current, w.opened = nil, nil
	w.selected, w.sweep = false, false
	w.typeTab, w.typeTabSeen = 0, 0
	s.ensureRemoteDefaultBundles()
	reg := s.activeRegistry()
	if m, ok := s.findModelAsset(s.model); !ok || !m.Available {
		s.model = ""
		for _, cand := range reg.Models {
			if cand.Available {
				s.model = cand.Name
				break
			}
		}
	}
	if _, ok := s.findEngineAsset(s.engine); !ok {
		s.engine = ""
	}
	if s.model != "" {
		if eng := s.resolveCompatibleEngineForModel(s.model); eng != "" {
			s.engine = eng
		}
	}
	if s.engine == "" && len(reg.Engines) > 0 {
		s.engine = reg.Engines[0].Name
	}
	s.task.failure = nil
	s.detailID = ""
	s.benchFlowOpen = true
	s.benchmarksTab = benchmarksTabTasks
}

func (s *viewState) remoteBenchmarkFlowView(c *ui.Context) {
	node := s.activeNode()
	nodeID := node.Record.NodeID
	w := s.ensureSpeedWorkspace()
	s.ensureRemoteDefaultBundles()

	collapseReveal(c, "remote-bench-offline-"+nodeID, !node.Online, 0, func() {
		s.libraryRemoteOfflineStrip(c, node)
	})

	if w.current != nil && w.current.nodeID == nodeID {
		s.syncRemoteSpeedCurrent(node)
		s.speedTaskView(c)
		return
	}

	reg := s.activeRegistry()
	var modelOpts []components.NativeSelectOption[string]
	for _, m := range reg.Models {
		if m.Available {
			modelOpts = append(modelOpts, components.NativeSelectOption[string]{Value: m.Name, Label: modelLabel(m)})
		}
	}
	if len(modelOpts) == 0 || len(reg.Engines) == 0 {
		emptyGuideCard(c, emptyGuideOptions{
			Icon:        remixicon.Box,
			Title:       tr(c, "dashboard.assets.missing_title"),
			Description: tr(c, "dashboard.assets.missing_body"),
			Surface:     emptyCard,
			Action: func() {
				if primaryButton(c, tr(c, "overview.action.view_recommendations")).Clicked() {
					s.navigateTo("overview", "")
				}
			},
		})
		return
	}

	if !hasSelectOption(modelOpts, s.model) {
		s.model = modelOpts[0].Value
	}
	selectedModel, hasModel := s.findModelAsset(s.model)

	var engineOpts []components.NativeSelectOption[string]
	for _, eng := range reg.Engines {
		if hasModel && !s.compatibleBenchmarkEngineForView(selectedModel, eng) {
			continue
		}
		label := computeBackendChoiceLabel(eng.Name, s.engineComputeBackend(eng))
		if w.selected && eng.Kind == "local_installation" {
			label = label + " (" + tr(c, "speed.block.local_engine") + ")"
		}
		engineOpts = append(engineOpts, components.NativeSelectOption[string]{Value: eng.Name, Label: label})
	}
	if len(engineOpts) > 0 && !hasSelectOption(engineOpts, s.engine) {
		s.engine = engineOpts[0].Value
		for _, eng := range reg.Engines {
			if w.selected && eng.Kind != "local_installation" && (!hasModel || s.compatibleBenchmarkEngineForView(selectedModel, eng)) {
				s.engine = eng.Name
				break
			}
		}
	} else if len(engineOpts) == 0 {
		s.engine = ""
	}

	var steps []workflowStepItem
	var stepCount string
	var stepKind stateKind
	rowLabel := tr(c, "dashboard.progress.row_label")
	switch {
	case w.sweep:
		rowLabel = tr(c, "sweep.tab")
	case w.selected:
		steps, stepCount, stepKind = speedWorkflowSteps(c, 0, false, nil)
		rowLabel = tr(c, "speed.task.progress_card")
	default:
		steps, _, _, stepCount, stepKind = s.benchmarkWorkflowSteps(c)
	}

	pipelineCard(c, pipelineCardOptions{
		Key:        "remote-benchmark-wizard-" + nodeID,
		ModeSwitch: func() { s.speedTypeSwitch(c) },
		Steps:      steps,
		Current:    2,
		Failed:     s.task.failure != nil,
		RowLabel:   rowLabel,
		StepCount:  stepCount,
		StepKind:   stepKind,
		Body: func(_ bool) {
			if s.task.failure != nil && !w.sweep {
				errorView(c, s.task.failure)
			}
			if s.sweepModeSwitch(c) {
				return
			}
			s.modelSelectField(c, "remote-benchmark-model-select", tr(c, "services.params.model_label"), s.activeModelMetadata(s.model), &s.model, modelOpts)
			if len(engineOpts) == 0 {
				noticeBanner(c, noticeBannerOptions{Kind: stateWarning, Size: bannerCompact, Message: tr(c, "models.serve.drawer.no_engine")})
			} else {
				s.engineSelectField(c, "remote-benchmark-engine-select", tr(c, "services.params.engine_label"), "", &s.engine, engineOpts)
			}
			if s.sweepSelection(c) {
				return
			}
			if w.selected {
				s.renderRemoteSpeedConfigBody(c, node, selectedModel, hasModel)
			} else {
				s.renderRemoteStandardConfigBody(c, node, selectedModel, hasModel)
			}
		},
	})
}

func (s *viewState) activeModelMetadata(name string) string {
	for _, m := range s.activeRegistry().Models {
		if m.Name == name {
			return s.formatModelMetaAsset(m)
		}
	}
	return ""
}

func (s *viewState) formatModelMetaAsset(m core.ModelAsset) string {
	var parts []string
	if m.Architecture != "" {
		parts = append(parts, l10n.TRf("dashboard.model_meta.arch", "arch", m.Architecture))
	}
	if m.SizeBytes != nil {
		parts = append(parts, l10n.TRf("dashboard.model_meta.size_gib", "gib", formatGiB(*m.SizeBytes)))
	}
	return strings.Join(parts, " · ")
}

func formatGiB(bytes int64) string {
	val := float64(bytes) / (1 << 30)
	return strings.TrimRight(strings.TrimRight(coreFormatOneDecimal(val), "0"), ".")
}

func coreFormatOneDecimal(val float64) string {
	intPart := int64(val * 10)
	whole := intPart / 10
	frac := intPart % 10
	if frac < 0 {
		frac = -frac
	}
	return strconvI64(whole) + "." + strconvI64(frac)
}

func strconvI64(v int64) string {
	if v == 0 {
		return "0"
	}
	neg := v < 0
	if neg {
		v = -v
	}
	var buf [20]byte
	i := len(buf)
	for v > 0 {
		i--
		buf[i] = byte('0' + v%10)
		v /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}

func (s *viewState) renderRemoteStandardConfigBody(c *ui.Context, node core.NodeSnapshot, model core.ModelAsset, hasModel bool) {
	t := tokens(c)
	bundles := []inferyard.BundleProgress{
		{Bundle: inferyard.DefaultBundleCore},
		{Bundle: inferyard.DefaultBundlePelican},
	}
	cols := 2
	if compactLayout(c) {
		cols = 1
	}
	ui.Field(c, tr(c, "dashboard.candidate.bundle"), func() {
		ui.Grid(c).FillWidth().Columns(cols).Gap(t.Density.Row).Children(func() {
			for _, b := range bundles {
				bundle := b
				checked := s.selectedBundles[bundle.Bundle]
				tile := ui.Row(c.Key("remote-bundle-" + bundle.Bundle)).FillWidth().AlignItems(ui.Center).
					Gap(t.Density.Row).Padding(t.Density.Stack).Radius(t.Radius.Control)
				bg, border := t.Color.Sunken, t.Color.BorderSubtle
				if checked {
					bg = t.Color.Surface
					if c.Theme().Dark {
						bg = t.Color.Elevated
					}
					applyAccentBorderOverlay(tile, t.Color.Accent, t.Radius.Control)
				} else {
					tile.Border(1, border)
				}
				tile.Background(bg)
				var cbChanged bool
				tile.Children(func() {
					cb := components.Checkbox(c, &checked, bundle.Bundle)
					if cb.Changed() {
						cbChanged = true
						s.selectedBundles[bundle.Bundle] = checked
					}
					if desc := bundleDescription(bundle); desc != "" {
						ui.Text(c, "· "+desc).FontSize(t.Type.Caption).TextColor(t.Color.FgSecondary).MinWidth(0).SingleLine()
					}
				})
				if tile.Clicked() && !cbChanged {
					s.selectedBundles[bundle.Bundle] = !checked
				}
			}
		})
	})

	s.benchmarkReasoningView(c)

	selectedBundles := s.remoteSelectedBundleIDs()
	ui.Box(c.Key("remote-bundle-required-slot")).FillWidth().MinHeight(captionLineHeight(c)).Children(func() {
		if len(selectedBundles) == 0 {
			ui.Text(c, tr(c, "dashboard.candidate.select_bundle_required")).FontSize(t.Type.Caption).TextColor(stateColor(c, stateWarning))
		}
	})
	canStart := node.Online && !s.busy && !remoteNodeHasActiveJob(node) && hasModel && s.engine != "" && len(selectedBundles) > 0
	ui.Box(c).FillWidth().Height(1).Background(t.Color.BorderSubtle)
	ui.Row(c).FillWidth().Justify(ui.End).AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
		if primaryActionButton(c, tr(c, "dashboard.candidate.start"), s.actionBusy("start-remote-candidate")).
			Disabled(!canStart).Clicked() {
			s.startRemoteCandidateBenchmark()
		}
	})
}

func (s *viewState) remoteSpeedBlockReason(node core.NodeSnapshot, model core.ModelAsset, hasModel bool) string {
	if !node.Online {
		return l10n.TR("nodes.remote.offline")
	}
	if s.busy {
		return l10n.TR("speed.block.busy")
	}
	if remoteNodeHasActiveJob(node) {
		return l10n.TR("speed.block.running")
	}
	if s.engine == "" {
		return l10n.TR("speed.block.no_engine")
	}
	eng, ok := s.findEngineAsset(s.engine)
	if !ok {
		return l10n.TR("speed.block.no_engine")
	}
	if eng.Kind == "local_installation" {
		return l10n.TR("speed.block.local_engine")
	}
	if !hasModel || !model.Available {
		return l10n.TR("speed.error.model_missing")
	}
	if model.ContextLength != nil && *model.ContextLength > 0 && int64(s.speed.context) > *model.ContextLength {
		return l10n.TR("core.context_speed.err.context_unsupported")
	}
	return ""
}

func (s *viewState) renderRemoteSpeedConfigBody(c *ui.Context, node core.NodeSnapshot, model core.ModelAsset, hasModel bool) {
	t := tokens(c)
	w := s.ensureSpeedWorkspace()
	segmentedField(c, tr(c, "speed.select.context_tier"), "", &w.context, []components.NativeSelectOption[int]{
		{Value: inferyard.ContextSpeed64K, Label: "64K"},
		{Value: inferyard.ContextSpeed128K, Label: "128K"},
		{Value: inferyard.ContextSpeed256K, Label: "256K"},
	})
	applyMaterial(c, ui.Row(c).FillWidth().Wrap().AlignItems(ui.Center).Gap(t.Density.Row).
		Padding(t.Density.Row, t.Density.Stack), materialSunken).Children(func() {
		components.Icon(c, remixicon.Gauge).Size(14, 14).TextColor(t.Color.FgSecondary)
		ui.Text(c, trf(c, "speed.select.spec_summary", "bundle", inferyard.ContextSpeedBundleID, "samples", inferyard.ContextSpeedSamples)).
			FontSize(t.Type.Caption).FontFeatures("tnum").TextColor(t.Color.FgPrimary)
	})
	reason := s.remoteSpeedBlockReason(node, model, hasModel)
	collapseReveal(c, "remote-speed-block-reason", reason != "", 0, func() {
		noticeBanner(c, noticeBannerOptions{Kind: stateWarning, Size: bannerCompact, Message: reason})
	})
	ui.Box(c).FillWidth().Height(1).Background(t.Color.BorderSubtle)
	ui.Row(c).FillWidth().Justify(ui.End).AlignItems(ui.Center).Children(func() {
		if primaryActionButton(c, tr(c, "speed.action.start"), s.actionBusy("start-remote-speed")).
			Disabled(reason != "").Clicked() {
			s.startRemoteContextSpeed()
		}
	})
}

func (s *viewState) startRemoteCandidateBenchmark() {
	node := s.activeNode()
	nodeID := node.Record.NodeID
	bundles := s.remoteSelectedBundleIDs()
	if !node.Online || s.busy || nodeID == "" || s.model == "" || s.engine == "" || len(bundles) == 0 {
		return
	}
	reuseID := ""
	if existing, ok := s.findRunningServiceByModelEngine(s.model, s.engine); ok && existing.State == "running" {
		reuseID = existing.ServiceID
	}
	req := core.RemoteCandidateBenchmarkRequest{
		ModelName:          s.model,
		EngineName:         s.engine,
		Bundles:            bundles,
		ReasoningMode:      s.effectiveReasoningMode(),
		ReuseServiceID:     reuseID,
		InitialExclusivity: s.pendingExclusivity,
	}
	s.clearPendingExclusivity()
	startFn := s.nodes.startCandidateBenchmarkFn
	if startFn == nil && s.service != nil {
		startFn = s.service.StartNodeCandidateBenchmark
	}
	if startFn == nil {
		return
	}
	s.performRemoteActionForNode("start-remote-candidate", nodeID, func() (string, *core.ApiError) {
		task, err := startFn(s.nodeContext(), nodeID, req)
		if err != nil {
			s.updateView(func() {
				if s.activeNodeID() == nodeID {
					s.task.failure = err
				}
			})
			return "", err
		}
		s.updateView(func() {
			s.syncNodeState()
			if s.activeNodeID() != nodeID {
				return
			}
			s.task.failure = nil
			s.benchFlowOpen = false
			if task.TaskId != "" {
				s.selectRemoteTask(task.TaskId)
			}
		})
		return l10n.TR("dashboard.toast.run_started"), nil
	})
}

func (s *viewState) startRemoteContextSpeed() {
	node := s.activeNode()
	nodeID := node.Record.NodeID
	w := s.ensureSpeedWorkspace()
	if !node.Online || s.busy || nodeID == "" || s.model == "" || s.engine == "" {
		return
	}
	req := core.StartContextSpeedRequest{Model: s.model, Engine: s.engine, Context: w.context}
	startFn := s.nodes.startContextSpeedFn
	if startFn == nil && s.service != nil {
		startFn = s.service.StartNodeContextSpeed
	}
	if startFn == nil {
		return
	}
	s.performRemoteActionForNode("start-remote-speed", nodeID, func() (string, *core.ApiError) {
		task, err := startFn(s.nodeContext(), nodeID, req)
		if err != nil {
			return "", err
		}
		s.updateView(func() {
			s.syncNodeState()
			if s.activeNodeID() != nodeID {
				return
			}
			cur := speedFromTask(task)
			cur.nodeID = nodeID
			w.current = cur
			w.opened = nil
			s.benchFlowOpen = true
		})
		return "", nil
	})
}
