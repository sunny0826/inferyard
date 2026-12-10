package pages

import (
	"cmp"

	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/components"
	"inferyard/studio/internal/core"
	remixicon "inferyard/studio/internal/icons/kubai"
)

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
		staggerColumn(c, "benchmarks-recent-list", t.Density.CardGap, func(items *staggerList) {
			s.renderBenchmarkRecentItems(c, items, isRemote, tasks, historyRuns, lookup)
		})
	})
}

func (s *viewState) renderBenchmarkRecentItems(c *ui.Context, items *staggerList, isRemote bool, tasks []core.RunTask, historyRuns []core.RunSummary, lookup sweepRunLookup) {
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
		taskCopy := task
		items.item("recent-task-"+taskCopy.TaskId, func() { s.renderBenchmarkTaskRowWithLookup(c, taskCopy, lookup) })
	}
	for i, count := 0, 0; i < len(s.sweeps) && count < 5; i++ {
		rec := s.sweeps[i]
		if (rec.State != core.SweepStateCompleted && rec.State != core.SweepStateCancelled) || !s.sweepOnActiveNode(rec) {
			continue
		}
		found, count = true, count+1
		recCopy := rec
		items.item("recent-sweep-"+recCopy.ID, func() { s.renderSweepListRow(c, recCopy) })
	}
	if !isRemote && s.speed != nil {
		for i, count := 0, 0; i < len(s.speed.history) && count < 5; i++ {
			r := s.speed.history[i]
			if r == nil || r.nodeID != "" || r.active() || seenRuns[r.id] {
				continue
			}
			found, count, seenRuns[r.id] = true, count+1, true
			speedTask := r.toRunTask()
			items.item("recent-speed-"+r.id, func() { s.renderBenchmarkTaskRowWithLookup(c, speedTask, lookup) })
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
			urepCopy := urep
			items.item("recent-urep-"+urepCopy.ReportRef, func() { s.renderRecentUnifiedReportRow(c, urepCopy) })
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
			repCopy := rep
			items.item("recent-rep-"+cmp.Or(repCopy.ReportId, repCopy.Path), func() { s.renderRecentReportRowWithLookup(c, repCopy, lookup) })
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
			runCopy := r
			items.item("recent-hist-"+cmp.Or(runCopy.RunId, p), func() { s.renderRecentHistoryRunRowWithLookup(c, runCopy, lookup) })
		}
	}
	if !found {
		items.item("recent-empty", func() { secondaryCaption(c, tr(c, "benchmarks.group.recent_empty")) })
	}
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
