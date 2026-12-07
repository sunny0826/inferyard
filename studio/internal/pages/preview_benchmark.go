//go:build ui_debug && !release

package pages

import (
	"fmt"
	"path/filepath"
	"slices"
	"time"

	"inferyard/studio/internal/core"
	"inferyard/studio/internal/inferyard"
	"inferyard/studio/internal/l10n"
)

func (p *previewSession) beginBenchmark(op previewBenchmark) {
	s := p.state
	if s.localEngine() != nil {
		p.beginLocalBenchmark(op, false)
		return
	}
	if s.busy || s.running() != nil || len(op.bundles) == 0 || op.model == "" || op.engine == "" || !s.preflightReady() {
		return
	}
	fail := p.takeFailure()
	op.bundles = slices.Clone(op.bundles)
	p.cancelEvents("task")
	s.model, s.engine = op.model, op.engine
	s.busy, s.busyAction, s.failure = true, "prepare-benchmark", nil
	s.bindFailure, s.failedBundle, s.handoffFailure = nil, "", nil
	s.task = benchmarkTask{stage: "prepare_candidate", bundles: slices.Clone(op.bundles)}
	s.progress.DefaultScopeComplete, s.progress.Report = false, inferyard.ProgressReport{}
	for i := range s.progress.Bundles {
		if b := &s.progress.Bundles[i]; slices.Contains(op.bundles, b.Bundle) {
			b.Phase, b.NextAction, b.Runs = "candidate_missing", "prepare_candidate", nil
		}
	}
	p.after("task", 400*time.Millisecond, func() {
		s.task.stage, s.progress.NextAction = "bind", "bind"
		s.candidate = filepath.Join(s.workspace, "candidates", p.nextID("candidate"))
		s.task.start = startChainResult{candidate: s.candidate, workspace: s.workspace}
		s.engineState = p.previewEngineMetadata("starting", 42, false, s.candidate)
		for i := range s.progress.Bundles {
			if b := &s.progress.Bundles[i]; slices.Contains(op.bundles, b.Bundle) {
				b.Phase, b.NextAction, b.CandidatePath = "bound_missing", "bind", previewValue(s.candidate)
			}
		}
		p.after("task", 800*time.Millisecond, func() {
			if fail {
				s.busy, s.busyAction = false, ""
				s.task.failure = core.Err("engine_start_failed")
				s.failure, s.engineState.Error, s.engineState.State = s.task.failure, s.task.failure, "failed"
				return
			}
			s.engineState.State = "running"
			p.startRun(0, op, p.queueRuns(op))
		})
	})
}

func (p *previewSession) queueRuns(op previewBenchmark) []string {
	ids := make([]string, 0, len(op.bundles))
	for _, bundle := range op.bundles {
		id := p.nextID("run")
		task := core.RunTask{TaskId: id, Kind: "run", State: "starting", Queued: true, ModelName: op.model, EngineName: op.engine, Bundle: previewValue(bundle), CreatedAt: p.timestamp()}
		if op.resumePath != "" {
			task.Kind, task.ResumeFrom = "resume", previewValue(op.resumePath)
		}
		p.state.tasks = append(p.state.tasks, task)
		p.details[id] = &core.RunTaskDetail{Task: task}
		ids = append(ids, id)
	}
	return ids
}

func (p *previewSession) startRun(bundleIndex int, op previewBenchmark, ids []string) {
	s := p.state
	if bundleIndex >= len(op.bundles) {
		p.finishBenchmark()
		return
	}
	bundle, id := op.bundles[bundleIndex], ids[bundleIndex]
	s.task.stage, s.progress.NextAction = "run", "run"
	runPath := filepath.Join(emptyText(s.settings.Effective.ResultsRoot), id)
	task := p.details[id].Task
	task.State, task.Queued, task.RunId, task.RunPath, task.StartedAt = "running", false, previewValue(id), previewValue(runPath), previewValue(p.timestamp())
	if idx := slices.IndexFunc(s.tasks, func(t core.RunTask) bool { return t.TaskId == id }); idx >= 0 {
		s.tasks[idx] = task
	}
	total := int64(120)
	if bundle == inferyard.DefaultBundlePelican {
		total = 1
	}
	s.runProgress = &core.RunProgress{Phase: previewValue("formal"), Total: previewValue(total), CurrentCaseId: previewValue(previewSimulatedCase(bundle, 1).CaseId)}
	p.details[id] = &core.RunTaskDetail{Task: task, Progress: s.runProgress}
	s.activeRunDetail = p.details[id]
	s.history.StandaloneRuns = append(s.history.StandaloneRuns, core.RunSummary{RunId: id, Path: runPath, ModelName: previewValue(op.model), Engine: previewValue(op.engine), Bundle: previewValue(bundle), Status: "partial", StartedAt: task.StartedAt})
	for i := range s.progress.Bundles {
		if b := &s.progress.Bundles[i]; b.Bundle == bundle {
			b.Phase, b.NextAction, b.BlockedReason, b.BoundPath = "run_incomplete", "run", previewValue("single_run_resume_not_supported"), previewValue(filepath.Join(s.workspace, "bound", id))
		}
	}
	p.tickRun(id, bundleIndex, op, ids)
}

func (p *previewSession) tickRun(id string, bundleIndex int, op previewBenchmark, ids []string) {
	delay := 500 * time.Millisecond
	if detail := p.details[id]; detail != nil && emptyText(detail.Task.Bundle) == inferyard.DefaultBundlePelican {
		delay = 3000 * time.Millisecond
	}
	p.after("task", delay, func() {
		s, detail := p.state, p.details[id]
		if detail == nil || detail.Task.State != "running" {
			return
		}
		if s.pendingDestructive.kind == string(destructiveCancelRun) && (s.pendingDestructive.id == id || slices.Contains(ids, s.pendingDestructive.id)) {
			p.tickRun(id, bundleIndex, op, ids)
			return
		}
		bundle, progress := emptyText(detail.Task.Bundle), detail.Progress
		end := min(progress.Done+4, *progress.Total)
		for i := progress.Done; i < end; i++ {
			progress.Cases = append(progress.Cases, previewSimulatedCase(bundle, i+1))
		}
		progress.Done, progress.LastSeq = end, end
		p.scoreHistoryRun(id)
		progress.CurrentCaseId = previewValue(previewSimulatedCase(bundle, min(end+1, *progress.Total)).CaseId)
		detail.Resources = append(detail.Resources, previewResourceSamples(int64(len(detail.Resources)+1), p.timestamp(), int64(10<<30)-end*(1<<20), int64(2<<30)+end*(1<<20), 120+float64(end%40))...)
		if end < *progress.Total {
			p.tickRun(id, bundleIndex, op, ids)
			return
		}
		p.terminalRun(id, "done")
		s.task.runs = append(s.task.runs, emptyText(detail.Task.RunPath))
		for i := range s.progress.Bundles {
			if b := &s.progress.Bundles[i]; b.Bundle == bundle {
				b.Phase, b.NextAction, b.BlockedReason = "run_complete", "none", nil
			}
		}
		if p.local != nil {
			p.advanceLocalRun(bundleIndex + 1)
		} else {
			p.startRun(bundleIndex+1, op, ids)
		}
	})
}

func (p *previewSession) terminalRun(id, state string) {
	for i := range p.state.tasks {
		task := &p.state.tasks[i]
		if task.TaskId != id {
			continue
		}
		task.AwaitingService, task.PreparationStage = false, ""
		task.State, task.FinishedAt, task.Queued = state, previewValue(p.timestamp()), false
		if detail := p.details[id]; detail != nil {
			detail.Task = *task
		}
		if run := p.historyRun(id); run != nil {
			run.FinishedAt, run.Status, run.Completeness = task.FinishedAt, state, previewValue("incomplete")
			if state == "done" {
				run.Status, run.Sealed, run.Completeness = "complete", true, previewValue("complete")
			} else if state == "cancelled" {
				run.StopReason = previewValue("user_cancelled")
			}
			p.scoreHistoryRun(id)
		}
		p.recordPreviewEvent("run.state", map[string]any{"task": *task})
	}
}

func (p *previewSession) historyRun(id string) *core.RunSummary {
	for i := range p.state.history.StandaloneRuns {
		if run := &p.state.history.StandaloneRuns[i]; run.RunId == id {
			return run
		}
	}
	return nil
}

func (p *previewSession) scoreHistoryRun(id string) {
	run, detail := p.historyRun(id), p.details[id]
	if run == nil || detail == nil || detail.Progress == nil {
		return
	}
	score := tallyPreviewCases(detail.Progress.Cases)
	if score.Valid == 0 {
		run.Score = nil
		return
	}
	if emptyText(run.Completeness) == "complete" {
		score.Rate = previewValue(float64(score.Passed) / float64(score.Valid))
	}
	run.Score = &score
}

func previewSimulatedCase(bundle string, seq int64) core.CaseProgress {
	if bundle == inferyard.DefaultBundlePelican {
		return core.CaseProgress{
			CaseId: fmt.Sprintf("svg-pelican-%02d", seq), State: "completed", Category: previewValue("svg"),
			QualityState: previewValue("not_applicable"), DurationMs: previewValue(1240.0),
			Prompt: previewValue("Generate an animated SVG of a pelican riding a bicycle"), Response: previewValue(previewPelicanSVG),
		}
	}
	return core.CaseProgress{
		CaseId: fmt.Sprintf("preview-case-%03d", seq), State: "completed", Category: previewValue(l10n.TR("preview.fixture.category")),
		QualityState: previewValue("pass"), DurationMs: previewValue(1240.0),
		Prompt: previewValue(fmt.Sprintf("Preview benchmark prompt #%d: compute 12 + %d.", seq, seq)), Response: previewValue(fmt.Sprintf("%d", 12+seq)),
	}
}

func tallyPreviewCases(cases []core.CaseProgress) core.RunScore {
	score := core.RunScore{}
	for _, c := range cases {
		if cat := emptyText(c.Category); (cat != "" && (cat == "svg" || cat == "performance")) || (cat == "" && emptyText(c.QualityState) == "not_applicable") {
			continue
		}
		switch c.State {
		case "failed":
			score.Valid++
			score.Failed++
		case "completed":
			score.Valid++
			if emptyText(c.QualityState) == "pass" {
				score.Passed++
			}
		}
	}
	return score
}

func (p *previewSession) finishBenchmark() {
	s := p.state
	s.task.stage, s.progress.NextAction = "report", "report"
	p.after("task", 600*time.Millisecond, func() {
		s.task.report = p.createReport(s.task.runs)
		s.task.stage, s.busy, s.busyAction = "done", false, ""
		s.progress.DefaultScopeComplete = !slices.ContainsFunc(s.progress.Bundles, func(b inferyard.BundleProgress) bool {
			return slices.Contains(inferyard.DefaultBundles, b.Bundle) && b.Phase != "run_complete"
		})
		if s.progress.DefaultScopeComplete {
			s.progress.NextAction = "done"
		}
		s.progress.Report = inferyard.ProgressReport{Status: "present", Path: previewValue(s.task.report), Runs: slices.Clone(s.task.runs)}
		p.recordPreviewEvent("report.created", map[string]any{"report": map[string]string{"report_id": s.task.report}})
	})
}

func (p *previewSession) cancelRun(id string) {
	for _, t := range p.state.tasks {
		if t.TaskId == id && !terminal(t.State) {
			p.resetTask(p.state.model, p.state.engine)
			return
		}
	}
}

func (p *previewSession) resetTask(model, engine string) {
	s := p.state
	if s.newTaskPending {
		return
	}
	if s.speed != nil && s.speed.current != nil && s.speed.current.active() {
		s.newTaskPending = true
		p.cancelSpeed(func() { s.newTaskPending = false; p.resetTask(model, engine) })
		return
	}
	for _, grp := range []string{"task", "service", "environment", "report"} {
		p.cancelEvents(grp)
	}
	pending, stopLocalService := s.running() != nil || s.busy, false
	for i := range s.tasks {
		if task := &s.tasks[i]; !terminal(task.State) {
			stopLocalService = stopLocalService || !task.Queued && task.EngineFamily != "" && task.EngineFamily != "lmstudio"
			task.State = "cancelling"
			if detail := p.details[task.TaskId]; detail != nil {
				detail.Task = *task
			}
		}
	}
	finish := func() {
		p.local = nil
		if s.speed != nil {
			s.speed.current, s.speed.opened, s.speed.selected, s.speed.sweep, s.speed.readError = nil, nil, false, false, ""
		}
		for _, task := range s.tasks {
			if task.State == "cancelling" {
				p.terminalRun(task.TaskId, "cancelled")
			}
		}
		s.clearBenchmark()
		s.failure, s.busy, s.busyAction, s.benchFlowOpen = nil, false, "", true
		s.selected, s.detailID, s.focusedRun = "benchmarks", "", ""
		s.detail, s.resumeSource, s.runProgress, s.activeRunDetail = nil, nil, nil, nil
		s.closeOpenedReport()
		s.model, s.engine = model, engine
		if stopLocalService || s.engineState.State == "starting" || s.engineState.State == "stopping" {
			s.engineState = core.EngineState{State: "stopped"}
		}
		if s.progress != nil {
			s.task.stage, s.progress.NextAction, s.progress.DefaultScopeComplete = "prepare_candidate", "prepare_candidate", false
			for i := range s.progress.Bundles {
				s.progress.Bundles[i].Phase, s.progress.Bundles[i].NextAction, s.progress.Bundles[i].Runs = "candidate_missing", "prepare_candidate", nil
			}
		}
	}
	if pending {
		s.newTaskPending = true
		p.after("task", 400*time.Millisecond, finish)
	} else {
		finish()
	}
}
