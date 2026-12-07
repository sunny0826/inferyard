package pages

import (
	"fmt"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/components"
	"inferyard/studio/internal/core"
	remixicon "inferyard/studio/internal/icons/kubai"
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
			inferyard.DefaultBundlePelican: false,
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
	w.current, w.opened, w.selected, w.sweep, w.typeTab, w.typeTabSeen = nil, nil, false, false, 0, 0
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
	s.task.failure, s.detailID, s.benchFlowOpen, s.benchmarksTab = nil, "", true, benchmarksTabTasks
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
			Icon: remixicon.Box, Title: tr(c, "dashboard.assets.missing_title"),
			Description: tr(c, "dashboard.assets.missing_body"), Surface: emptyCard,
			Action: func() {
				primaryButton(c, tr(c, "overview.action.view_recommendations")).OnClick(func() { s.navigateTo("overview", "") })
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
		unsupportedLocal := w.selected && eng.Kind == "local_installation"
		if unsupportedLocal {
			label += " · " + tr(c, "common.unavailable")
		}
		engineOpts = append(engineOpts, components.NativeSelectOption[string]{Value: eng.Name, Label: label, Disabled: unsupportedLocal})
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
		Key: "remote-benchmark-wizard-" + nodeID, ModeSwitch: func() { s.speedTypeSwitch(c) },
		Steps: steps, Current: 2, Failed: s.task.failure != nil, RowLabel: rowLabel, StepCount: stepCount, StepKind: stepKind,
		Body: func(_ bool) {
			if s.task.failure != nil && !w.sweep {
				errorView(c, s.task.failure)
			}
			if s.sweepModeSwitch(c) {
				return
			}
			s.modelSelectField(c, "remote-benchmark-model-select", tr(c, "common.model"), s.activeModelMetadata(s.model), &s.model, modelOpts)
			if len(engineOpts) == 0 {
				noticeBanner(c, noticeBannerOptions{Kind: stateWarning, Size: bannerCompact, Message: tr(c, "models.serve.drawer.no_engine")})
			} else {
				s.engineSelectField(c, "remote-benchmark-engine-select", tr(c, "common.engine"), "", &s.engine, engineOpts)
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
	intPart := int64(float64(bytes) / (1 << 30) * 10)
	frac := intPart % 10
	if frac < 0 {
		frac = -frac
	}
	return strings.TrimRight(strings.TrimRight(fmt.Sprintf("%d.%d", intPart/10, frac), "0"), ".")
}

func (s *viewState) renderRemoteStandardConfigBody(c *ui.Context, node core.NodeSnapshot, _ core.ModelAsset, hasModel bool) {
	selectedBundles := s.remoteSelectedBundleIDs()
	bundles := []inferyard.BundleProgress{{Bundle: inferyard.DefaultBundleCore}, {Bundle: inferyard.DefaultBundlePelican}}
	s.renderBundlePicker(c, "remote-bundle-", "remote-bundle-required-slot", bundles, false, len(selectedBundles))
	s.benchmarkReasoningView(c)
	canStart := node.Online && !s.busy && !remoteNodeHasActiveJob(node) && hasModel && s.engine != "" && len(selectedBundles) > 0
	cardDivider(c)
	dialogActionsRow(c, func() {
		primaryActionButton(c, tr(c, "dashboard.candidate.start"), s.actionBusy("start-remote-candidate")).
			Disabled(!canStart).OnClick(s.startRemoteCandidateBenchmark)
	})
}

func (s *viewState) remoteSpeedBlockReason(node core.NodeSnapshot, model core.ModelAsset, hasModel bool) string {
	switch {
	case !node.Online:
		return l10n.TR("nodes.remote.offline")
	case s.busy:
		return l10n.TR("speed.block.busy")
	case remoteNodeHasActiveJob(node):
		return l10n.TR("speed.block.running")
	case s.engine == "":
		return l10n.TR("speed.block.no_engine")
	}
	eng, ok := s.findEngineAsset(s.engine)
	switch {
	case !ok:
		return l10n.TR("speed.block.no_engine")
	case eng.Kind == "local_installation":
		return l10n.TR("speed.block.local_engine")
	case !hasModel || !model.Available:
		return l10n.TR("speed.error.model_missing")
	case model.ContextLength != nil && *model.ContextLength > 0 && int64(s.speed.context) > *model.ContextLength:
		return l10n.TR("core.context_speed.err.context_unsupported")
	}
	return ""
}

func (s *viewState) renderRemoteSpeedConfigBody(c *ui.Context, node core.NodeSnapshot, model core.ModelAsset, hasModel bool) {
	var maxCtx *int64
	if hasModel {
		maxCtx = model.ContextLength
	}
	s.renderSpeedConfigPanel(c, "remote-speed-block-reason", maxCtx, s.remoteSpeedBlockReason(node, model, hasModel), nil, s.actionBusy("start-remote-speed"), s.startRemoteContextSpeed)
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
		ModelName: s.model, EngineName: s.engine, Bundles: bundles,
		ReasoningMode: s.effectiveReasoningMode(), ReuseServiceID: reuseID, InitialExclusivity: s.pendingExclusivity,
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
		nodeSnap := s.captureNodeStateSnapshot(false)
		s.updateView(func() {
			s.applyNodeStateSnapshot(nodeSnap)
			if s.activeNodeID() != nodeID {
				return
			}
			s.task.failure, s.benchFlowOpen = nil, false
			if task.TaskId != "" {
				s.selectRemoteTask(task.TaskId)
			}
		})
		return l10n.TR("dashboard.toast.run_started"), nil
	})
}

func (s *viewState) startRemoteContextSpeed() {
	node, w := s.activeNode(), s.ensureSpeedWorkspace()
	nodeID := node.Record.NodeID
	if !node.Online || s.busy || nodeID == "" || s.model == "" || s.engine == "" {
		return
	}
	startFn := s.nodes.startContextSpeedFn
	if startFn == nil && s.service != nil {
		startFn = s.service.StartNodeContextSpeed
	}
	if startFn == nil {
		return
	}
	req := core.StartContextSpeedRequest{Model: s.model, Engine: s.engine, Context: w.context}
	s.performRemoteActionForNode("start-remote-speed", nodeID, func() (string, *core.ApiError) {
		task, err := startFn(s.nodeContext(), nodeID, req)
		if err != nil {
			return "", err
		}
		nodeSnap := s.captureNodeStateSnapshot(false)
		s.updateView(func() {
			s.applyNodeStateSnapshot(nodeSnap)
			if s.activeNodeID() != nodeID {
				return
			}
			cur := speedFromTask(task)
			cur.nodeID = nodeID
			w.current, w.opened, s.benchFlowOpen = cur, nil, true
		})
		return "", nil
	})
}

func (s *viewState) renderBenchmarkRecentSection(c *ui.Context, isRemote bool, tasks []core.RunTask, lookup sweepRunLookup) {
	t := tokens(c)
	var historyRuns []core.RunSummary
	if !isRemote {
		historyRuns = s.historyRuns()
	}
	vStack(c, t.Density.CardGap, func() {
		studioTooltipGroup(c, ui.Row(c).FillWidth().MinHeight(t.Control.MD).AlignItems(ui.Center).Gap(t.Density.Row), func() {
			heading(c, tr(c, "benchmarks.group.recent"), 3).Grow(1)
			if !isRemote && len(historyRuns) > 0 {
				outlineIconButton(c, remixicon.History, tr(c, "benchmarks.recent.view_all_history")).OnClick(func() {
					s.historyFromFlow, s.benchmarksTab = false, benchmarksTabHistory
				})
			}
		})
		found := false
		seenRuns := map[string]bool{}
		remoteReportByTask := map[string]string{}
		if isRemote {
			for _, job := range s.activeNode().Jobs {
				if job.Task.TaskId != "" && job.RemoteReportID != "" {
					remoteReportByTask[job.Task.TaskId] = job.RemoteReportID
				}
			}
		}
		nodeID := s.activeNodeID()
		for i, count := 0, 0; i < len(tasks) && count < 5; i++ {
			task := tasks[i]
			if !terminal(task.State) || lookup.sweepIDForTask(task) != "" {
				continue
			}
			found, count = true, count+1
			if p := cleanMatchPath(emptyText(task.RunPath)); p != "" {
				seenRuns[p] = true
			}
			if task.TaskId != "" {
				seenRuns[task.TaskId] = true
				if repID := remoteReportByTask[task.TaskId]; repID != "" {
					seenRuns[repID], seenRuns[core.RemoteReportReference(nodeID, repID)] = true, true
				}
			}
			if rid := emptyText(task.RunId); rid != "" {
				seenRuns[rid] = true
			}
			s.renderBenchmarkTaskRowWithLookup(c, task, lookup)
		}
		for i, count := 0, 0; i < len(s.sweeps) && count < 5; i++ {
			rec := s.sweeps[i]
			if (rec.State != core.SweepStateCompleted && rec.State != core.SweepStateCancelled) || !s.sweepOnActiveNode(rec) {
				continue
			}
			found, count = true, count+1
			s.renderSweepListRow(c, rec)
		}
		if !isRemote && s.speed != nil {
			for i, count := 0, 0; i < len(s.speed.history) && count < 5; i++ {
				r := s.speed.history[i]
				if r == nil || r.nodeID != "" || r.active() || seenRuns[r.id] {
					continue
				}
				found, count, seenRuns[r.id] = true, count+1, true
				s.renderBenchmarkTaskRowWithLookup(c, r.toRunTask(), lookup)
			}
		}
		if isRemote {
			ureps := s.reportSummaries()
			for i, count := 0, 0; i < len(ureps) && count < 5; i++ {
				urep := ureps[i]
				if urep.NodeID != nodeID || seenRuns[urep.ReportRef] || (urep.RemoteReportID != "" && seenRuns[urep.RemoteReportID]) || reportAlreadyListed(urep.ReportSummary, seenRuns) || lookup.sweepIDForUnifiedReport(urep) != "" {
					continue
				}
				found, count = true, count+1
				s.renderRecentUnifiedReportRow(c, urep)
			}
		} else {
			for i, count := 0, 0; i < len(s.reports) && count < 5; i++ {
				rep := s.reports[i]
				if reportAlreadyListed(rep, seenRuns) || lookup.sweepIDForReport(rep) != "" {
					continue
				}
				found, count = true, count+1
				for _, rid := range rep.RunIds {
					if rid != "" {
						seenRuns[rid] = true
					}
				}
				for _, rp := range rep.RunPaths {
					if p := cleanMatchPath(emptyText(rp)); p != "" {
						seenRuns[p] = true
					}
				}
				s.renderRecentReportRowWithLookup(c, rep, lookup)
			}
			for i, count := 0, 0; i < len(historyRuns) && count < 5; i++ {
				r := historyRuns[i]
				p := cleanMatchPath(r.Path)
				if (p != "" && seenRuns[p]) || (r.RunId != "" && seenRuns[r.RunId]) || lookup.sweepIDForRun(r) != "" {
					continue
				}
				found, count = true, count+1
				if p != "" {
					seenRuns[p] = true
				}
				if r.RunId != "" {
					seenRuns[r.RunId] = true
				}
				s.renderRecentHistoryRunRowWithLookup(c, r, lookup)
			}
		}
		if !found {
			secondaryCaption(c, tr(c, "benchmarks.group.recent_empty"))
		}
	})
}

func (s *viewState) renderRecentUnifiedReportRow(c *ui.Context, rep core.UnifiedReportSummary) {
	t := tokens(c)
	compactListRowCard(c, "bench-recent-urep-"+rep.ReportRef, func(iconR float32) listRowOptions {
		return listRowOptions{
			Leading: func() {
				ui.Box(c).Size(32, 32).Radius(iconR).Shrink(0).AlignSelf(ui.Center).
					Background(t.Color.Sunken).Border(1, t.Color.BorderSubtle).
					AlignItems(ui.Center).Justify(ui.Center).Children(func() {
					components.Icon(c, remixicon.FileText).Size(16, 16).TextColor(t.Color.FgSecondary)
				})
			},
			Title:    reportHeadingFor(c, rep.ReportSummary),
			Subtitle: reportSubheadingFor(c, rep.ReportSummary),
			Trailing: func() { smBadge(c, tr(c, "common.report"), stateSuccess, badgeSoft) },
			OnClick:  func() { s.openReport(rep.ReportRef) },
		}
	}, nil)
}
