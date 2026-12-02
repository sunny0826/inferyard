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

func (s *viewState) renderBenchmarkRecentSection(c *ui.Context, isRemote bool, tasks []core.RunTask, lookup sweepRunLookup) {
	t := tokens(c)
	var historyRuns []core.RunSummary
	if !isRemote {
		historyRuns = s.historyRuns()
	}
	ui.Column(c).FillWidth().Gap(t.Density.CardGap).Children(func() {
		studioTooltipGroup(c, ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(t.Density.Row), func() {
			heading(c, tr(c, "benchmarks.group.recent"), 3).Grow(1)
			if !isRemote && len(historyRuns) > 0 {
				if outlineIconButton(c, remixicon.History, tr(c, "benchmarks.recent.view_all_history")).Clicked() {
					s.historyFromFlow = false
					s.benchmarksTab = benchmarksTabHistory
				}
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
		taskCount := 0
		for _, task := range tasks {
			if taskCount >= 5 {
				break
			}
			if !terminal(task.State) {
				continue
			}
			if lookup.sweepIDForTask(task) != "" {
				continue
			}
			found = true
			taskCount++
			if p := cleanMatchPath(emptyText(task.RunPath)); p != "" {
				seenRuns[p] = true
			}
			if task.TaskId != "" {
				seenRuns[task.TaskId] = true
				if repID := remoteReportByTask[task.TaskId]; repID != "" {
					seenRuns[repID] = true
					seenRuns[core.RemoteReportReference(nodeID, repID)] = true
				}
			}
			if rid := emptyText(task.RunId); rid != "" {
				seenRuns[rid] = true
			}
			s.renderBenchmarkTaskRowWithLookup(c, task, lookup)
		}
		{
			sweepCount := 0
			for _, rec := range s.sweeps {
				if sweepCount >= 5 {
					break
				}
				if (rec.State != core.SweepStateCompleted && rec.State != core.SweepStateCancelled) || !s.sweepOnActiveNode(rec) {
					continue
				}
				found = true
				sweepCount++
				s.renderSweepListRow(c, rec)
			}
		}
		if !isRemote && s.speed != nil {
			speedCount := 0
			for _, r := range s.speed.history {
				if speedCount >= 5 {
					break
				}
				if r == nil || r.nodeID != "" || r.active() || seenRuns[r.id] {
					continue
				}
				found = true
				speedCount++
				seenRuns[r.id] = true
				s.renderBenchmarkTaskRowWithLookup(c, r.toRunTask(), lookup)
			}
		}
		if isRemote {
			reportCount := 0
			for _, urep := range s.reportSummaries() {
				if reportCount >= 5 {
					break
				}
				if urep.NodeID != nodeID {
					continue
				}
				if seenRuns[urep.ReportRef] || (urep.RemoteReportID != "" && seenRuns[urep.RemoteReportID]) || reportAlreadyListed(urep.ReportSummary, seenRuns) {
					continue
				}
				if lookup.sweepIDForUnifiedReport(urep) != "" {
					continue
				}
				found = true
				reportCount++
				s.renderRecentUnifiedReportRow(c, urep)
			}
		} else {
			reportCount := 0
			for _, rep := range s.reports {
				if reportCount >= 5 {
					break
				}
				if reportAlreadyListed(rep, seenRuns) || lookup.sweepIDForReport(rep) != "" {
					continue
				}
				found = true
				reportCount++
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
			historyCount := 0
			for _, r := range historyRuns {
				if historyCount >= 5 {
					break
				}
				p := cleanMatchPath(r.Path)
				if (p != "" && seenRuns[p]) || (r.RunId != "" && seenRuns[r.RunId]) || lookup.sweepIDForRun(r) != "" {
					continue
				}
				found = true
				historyCount++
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
			ui.Text(c, tr(c, "benchmarks.group.recent_empty")).FontSize(t.Type.Caption).TextColor(t.Color.FgSecondary)
		}
	})
}

func (s *viewState) renderRecentUnifiedReportRow(c *ui.Context, rep core.UnifiedReportSummary) {
	t := tokens(c)
	repCopy := rep
	cardEl, rowR := compactCard(c, ui.Column(c.Key("bench-recent-urep-"+rep.ReportRef)).FillWidth(), t.Density.Tight)
	iconR := concentricRadius(rowR, t.Density.Row)
	cardEl.Children(func() {
		listRow(c, listRowOptions{
			Radius:    rowR,
			BoldTitle: true,
			Leading: func() {
				ui.Box(c).Size(32, 32).Radius(iconR).Shrink(0).AlignSelf(ui.Center).
					Background(t.Color.Sunken).Border(1, t.Color.BorderSubtle).
					AlignItems(ui.Center).Justify(ui.Center).Children(func() {
					components.Icon(c, remixicon.FileText).Size(16, 16).TextColor(t.Color.FgSecondary)
				})
			},
			Title:    reportHeadingFor(c, repCopy.ReportSummary),
			Subtitle: reportSubheadingFor(c, repCopy.ReportSummary),
			Trailing: func() {
				inlineBadge(c, tr(c, "benchmarks.badge.report"), stateSuccess, badgeOptions{Size: sizeSM})
			},
			OnClick: func() { s.openReport(repCopy.ReportRef) },
		})
	})
}

func (s *viewState) syncRemoteSpeedCurrent(node core.NodeSnapshot) {
	w := s.speed
	if w == nil || w.current == nil || w.current.nodeID != node.Record.NodeID {
		return
	}
	for _, job := range node.Jobs {
		if job.Task.TaskId == w.current.id && job.Task.ContextSpeed != nil {
			updated := speedFromTask(job.Task)
			updated.nodeID = node.Record.NodeID
			if w.current.result != nil {
				updated.result = w.current.result
				updated.samples = w.current.samples
				updated.summary = w.current.summary
			}
			w.current = updated
			return
		}
	}
}

func (s *viewState) syncRemoteSpeedHistory() {
	w := s.ensureSpeedWorkspace()
	var localOnly []*speedTask
	for _, item := range w.history {
		if item != nil && item.nodeID == "" {
			localOnly = append(localOnly, item)
		}
	}
	var remoteItems []*speedTask
	for _, snap := range s.nodes.snapshots {
		if snap.Record.NodeID == "" || snap.Record.NodeID == core.LocalNodeID {
			continue
		}
		for _, job := range snap.Jobs {
			if job.Task.Kind != "context_speed" || job.Task.ContextSpeed == nil {
				continue
			}
			r := speedFromTask(job.Task)
			r.nodeID = snap.Record.NodeID
			if w.current != nil && w.current.nodeID == snap.Record.NodeID && w.current.id == r.id {
				if w.current.result != nil {
					r.result = w.current.result
					r.samples = w.current.samples
					r.summary = w.current.summary
				}
				w.current = r
			}
			remoteItems = append(remoteItems, r)
		}
	}
	w.history = append(localOnly, remoteItems...)
}

func (s *viewState) cancelRemoteSpeed(nodeID, id string) {
	cancelFn := s.nodes.cancelBenchmarkFn
	if cancelFn == nil && s.service != nil {
		cancelFn = s.service.CancelNodeBenchmark
	}
	if cancelFn == nil {
		return
	}
	s.performRemoteAction("cancel-remote-speed", func() (string, *core.ApiError) {
		_, err := cancelFn(s.nodeContext(), nodeID, id)
		if err != nil {
			return "", err
		}
		s.updateView(s.syncNodeState)
		return l10n.TR("speed.toast.cancel_requested"), nil
	})
}

func (s *viewState) openRemoteSpeed(nodeID string, task core.RunTask) {
	r := speedFromTask(task)
	r.nodeID = nodeID
	s.openRemoteSpeedTask(r)
}

func (s *viewState) openRemoteSpeedTask(selected *speedTask) {
	if selected == nil || selected.nodeID == "" {
		return
	}
	w := s.ensureSpeedWorkspace()
	s.closeOpenedReport()
	s.selected = "reports"
	s.reportsTab = reportsTabSpeed
	cp := *selected
	cp.samples, cp.summary, cp.result = nil, nil, nil
	readFn := s.nodes.readContextSpeedFn
	if readFn == nil && s.service != nil {
		readFn = s.service.ReadNodeContextSpeed
	}
	if readFn == nil {
		w.opened = &cp
		return
	}
	apply := func(res inferyard.ContextSpeedResult, e *core.ApiError) {
		w.reading = false
		if e != nil {
			w.readError = e.Message
			if w.readError == "" {
				w.readError = e.Code
			}
			if len(e.Limitations) > 0 {
				w.readError += " · " + strings.Join(e.Limitations, l10n.TR("speed.list_sep"))
			}
			return
		}
		applySpeedResult(&cp, res)
		w.opened = &cp
	}
	if s.preview != nil || (s.win == nil && s.updateWindow == nil) {
		w.opened, w.readError, w.reading = &cp, "", false
		res, e := readFn(s.nodeContext(), cp.nodeID, cp.id)
		apply(res, e)
		return
	}
	w.readSeq++
	seq := w.readSeq
	w.opened, w.readError, w.reading = &cp, "", true
	go func() {
		res, e := readFn(s.nodeContext(), cp.nodeID, cp.id)
		s.updateView(func() {
			if w.opened == nil || w.opened.id != cp.id || w.readSeq != seq {
				return
			}
			apply(res, e)
		})
	}()
}

func (s *viewState) selectRemoteTask(id string) {
	s.syncViewedDetailTask(id)
	s.selected = "benchmarks"
	s.benchFlowOpen = false
	s.detailID = id
	s.refreshRemoteViewedDetail()
}

func (s *viewState) refreshRemoteViewedDetail() {
	if !s.remoteView() || s.detailID == "" {
		return
	}
	nodeID := s.activeNodeID()
	if s.nodes.nodeRunDetailFn != nil {
		if d, err := s.nodes.nodeRunDetailFn(nodeID, s.detailID); err == nil {
			s.detail, s.detailError = &d, nil
			return
		}
	}
	if s.service != nil && s.preview == nil {
		if d, err := s.service.NodeRunDetail(nodeID, s.detailID); err == nil {
			s.detail, s.detailError = &d, nil
			return
		}
	}
	for _, job := range s.activeNode().Jobs {
		if job.Task.TaskId == s.detailID {
			d := core.RunTaskDetail{
				Task:      job.Task,
				Progress:  job.Progress,
				Resources: job.Resources,
			}
			s.detail, s.detailError = &d, nil
			return
		}
	}
}

func (s *viewState) cancelRemoteTaskByID(jobID string) {
	nodeID := s.activeNodeID()
	if nodeID == "" || jobID == "" {
		return
	}
	cancelFn := s.nodes.cancelBenchmarkFn
	if cancelFn == nil && s.service != nil {
		cancelFn = s.service.CancelNodeBenchmark
	}
	if cancelFn == nil {
		return
	}
	s.performRemoteAction("cancel-remote-job", func() (string, *core.ApiError) {
		_, err := cancelFn(s.nodeContext(), nodeID, jobID)
		if err != nil {
			return "", err
		}
		s.updateView(func() {
			s.syncNodeState()
			s.refreshRemoteViewedDetail()
		})
		return l10n.TR("dashboard.toast.cancel_requested"), nil
	})
}
