package pages

import (
	"cmp"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/components"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/icons/reicon"
)

func (s *viewState) openBenchmarksFlow() {
	s.benchFlowOpen = true
	s.navigateTo("benchmarks", "")
}

func (s *viewState) flowHeader(c *ui.Context, title string) {
	t := tokens(c)
	studioTooltipGroup(c, ui.Row(c).FillWidth().Wrap().AlignItems(ui.Center).Gap(t.Density.Row), func() {
		s.header(c, title)
		if s.benchFlowOpen && !s.newTaskPending && !s.environmentMissing() {
			ui.Box(c).Grow(1)
			if outlineIconButton(c, reicon.History, tr(c, "reports.tab.history")).Clicked() {
				s.historyFromFlow = true
				s.benchFlowOpen = false
				s.benchmarksTab = benchmarksTabHistory
			}
		}
	})
}

func (s *viewState) modelArchFor(name string) string {
	trimmed := strings.TrimSpace(name)
	for _, m := range s.activeRegistry().Models {
		if m.Name == trimmed || modelLabel(m) == trimmed {
			return m.Architecture
		}
	}
	return ""
}

func (s *viewState) benchmarksView(c *ui.Context) {
	if s.remoteView() {
		if s.benchFlowOpen {
			s.remoteBenchmarkFlowView(c)
			return
		}
		s.benchmarksListView(c)
		return
	}
	if s.newTaskPending {
		s.dashboardView(c)
		return
	}
	if !s.benchFlowOpen && s.openedSweepID() != "" {
		s.sweepResultView(c)
		return
	}
	if s.environmentMissing() {
		s.header(c, tr(c, "benchmarks.page.title"))
		s.setupGuide(c)
		s.renderReadOnlySweepsFallback(c)
		return
	}
	defer s.historyOverlays(c)
	if s.benchFlowOpen {
		s.dashboardView(c)
		return
	}
	s.benchmarksListView(c)
}

func (s *viewState) benchmarksListView(c *ui.Context) {
	t := tokens(c)
	isRemote := s.remoteView()
	node := s.activeNode()
	if isRemote || s.benchmarksTab < benchmarksTabTasks || s.benchmarksTab > benchmarksTabHistory {
		s.benchmarksTab = benchmarksTabTasks
	}
	studioTooltipGroup(c, ui.Row(c).FillWidth().Wrap().AlignItems(ui.Center).Gap(t.Density.Row), func() {
		s.header(c, tr(c, "benchmarks.page.title"))
		if isRemote {
			statusText, statusKind := s.nodeStatusBadge(c, node)
			inlineBadge(c, s.nodeName(c, node), stateNeutral, badgeOptions{Size: sizeSM})
			inlineBadge(c, statusText, statusKind, badgeOptions{Size: sizeSM, Style: badgeDot})
		}
		ui.Box(c).Grow(1)
		if s.hasActiveBenchmarkFlow() {
			if outlineIconButton(c, reicon.Play, tr(c, "benchmarks.action.open_flow")).Clicked() {
				s.benchFlowOpen = true
				s.benchmarksTab = benchmarksTabTasks
			}
		}
		label := tr(c, "benchmarks.action.new")
		if isRemote {
			if node.Online && !s.busy {
				if primaryIconButton(c, reicon.Plus, label).Clicked() {
					s.openRemoteNewBenchmark()
				}
			} else {
				tip := tr(c, "nodes.remote.offline")
				if node.Online {
					tip = tr(c, "models.action.blocked.busy")
				}
				iconButtonWithTooltip(c, tip, func() ui.Element {
					return primaryIconButton(c, reicon.Plus, "").Label(label).Disabled(true)
				})
			}
			return
		}
		hint := s.newTaskEntryHintFor(contextLocale(c))
		if hint == "" {
			if primaryIconButton(c, reicon.Plus, label).Clicked() {
				s.newBenchmark()
			}
		} else {
			iconButtonWithTooltip(c, hint, func() ui.Element {
				return primaryIconButton(c, reicon.Plus, "").Label(label).Disabled(true)
			})
		}
	})

	if isRemote && !node.Online {
		s.libraryRemoteOfflineStrip(c, node)
	}
	if isRemote {
		s.benchmarksTasksTabView(c)
		return
	}

	ui.Column(c.Key("benchmarks-tabs")).FillWidth().Gap(t.Density.Section).Children(func() {
		s.pageUnderlineTabs(c, &s.benchmarksTab, tr(c, "benchmarks.tab.tasks"), tr(c, "reports.tab.history"))
		if s.benchmarksTab != benchmarksTabHistory {
			s.historyFromFlow = false
		}
		if s.benchmarksTab == benchmarksTabHistory {
			ui.Column(c).FillWidth().Gap(t.Density.Row).Children(func() {
				errorView(c, s.historyError)
				s.historyView(c)
			})
			return
		}
		s.benchmarksTasksTabView(c)
	})
}

func (s *viewState) benchmarksTasksTabView(c *ui.Context) {
	t := tokens(c)
	isRemote := s.remoteView()
	tasks := s.activeBenchmarkTasks()
	var extraSpeed core.RunTask
	var hasExtraSpeed bool
	if !isRemote {
		extraSpeed, hasExtraSpeed = s.unlistedCurrentSpeedTask()
	}

	if !isRemote && s.sweepsError != nil {
		errorView(c, s.sweepsError)
	}
	section(c, tr(c, "benchmarks.group.running"), func() {
		found := !isRemote && s.renderRunningSweeps(c)
		for _, task := range tasks {
			if terminal(task.State) || task.Queued || task.State == "queued" {
				continue
			}
			found = true
			s.renderBenchmarkTaskRow(c, task)
		}
		if hasExtraSpeed && !terminal(extraSpeed.State) && !extraSpeed.Queued {
			found = true
			s.renderBenchmarkTaskRow(c, extraSpeed)
		}
		if !found && !isRemote && s.shouldRenderActiveFlowRow() {
			found = true
			s.renderActiveFlowRow(c)
		}
		if !found {
			applyMaterial(c, ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(t.Density.Row).
				Padding(t.Density.Row, t.Density.Stack), materialSunken).Children(func() {
				components.Icon(c, reicon.Play).Size(14, 14).TextColor(t.Color.FgTertiary)
				ui.Text(c, tr(c, "benchmarks.group.running_empty")).FontSize(t.Type.Caption).TextColor(t.Color.FgSecondary)
			})
		}
	})

	if !isRemote {
		s.renderInterruptedSweepsSection(c)
	}

	section(c, tr(c, "benchmarks.group.queued"), func() {
		found := false
		for _, task := range tasks {
			if terminal(task.State) || (!task.Queued && task.State != "queued") {
				continue
			}
			found = true
			s.renderBenchmarkTaskRow(c, task)
		}
		if hasExtraSpeed && extraSpeed.Queued {
			found = true
			s.renderBenchmarkTaskRow(c, extraSpeed)
		}
		if !found {
			applyMaterial(c, ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(t.Density.Row).
				Padding(t.Density.Row, t.Density.Stack), materialSunken).Children(func() {
				components.Icon(c, reicon.Clock).Size(14, 14).TextColor(t.Color.FgTertiary)
				ui.Text(c, tr(c, "benchmarks.group.queued_empty")).FontSize(t.Type.Caption).TextColor(t.Color.FgSecondary)
			})
		}
	})

	s.renderBenchmarkRecentSection(c, isRemote, tasks)
}

func (s *viewState) renderRecentHistoryRunRow(c *ui.Context, r core.RunSummary) {
	t := tokens(c)
	loc := contextLocale(c)
	modelTitle := historyModel(r)
	title := modelTitle
	if b := strings.TrimSpace(emptyText(r.Bundle)); b != "" {
		title = modelTitle + " · " + b
	}
	subParts := []string{runScore(r)}
	if started := historyStarted(r); started != "—" {
		subParts = append(subParts, started)
	}
	runPath := r.Path
	sweepID := s.findSweepIDForRun(r)
	openedSweep := false
	cardEl, rowR := compactCard(c, ui.Column(c.Key("bench-recent-run-"+runPath)).FillWidth(), t.Density.Tight)
	iconR := concentricRadius(rowR, t.Density.Row)
	cardEl.Children(func() {
		listRow(c, listRowOptions{
			Radius:    rowR,
			Selected:  s.historyDetailPath != "" && s.historyDetailPath == runPath,
			BoldTitle: true,
			Leading:   func() { modelIconBox(c, s.modelIconHint(modelTitle), 32, iconR) },
			Title:     title,
			Subtitle:  strings.Join(subParts, " · "),
			Trailing: func() {
				ui.Row(c).AlignItems(ui.Center).Gap(t.Density.Tight).Children(func() {
					if sweepID != "" {
						if sweepHistoryBadgeClicked(c, "bench-recent-sweep-"+runPath) {
							openedSweep = true
							s.openSweepFromHistory(sweepID, false)
						}
					}
					if s.canResumeHistoryRun(r) {
						inlineBadge(c, tr(c, "dashboard.history.badge_resumable"), stateWarning, badgeOptions{Size: sizeSM})
					}
					inlineBadge(c, stateLabelFor(loc, r.Status), historyStatusKind(r.Status), badgeOptions{Size: sizeSM, Style: badgeDot})
				})
			},
			OnClick: func() {
				if !openedSweep && s.openedSweepID() == "" {
					s.openHistoryRunDetail(runPath)
				}
			},
		})
	})
}

func (s *viewState) unlistedCurrentSpeedTask() (core.RunTask, bool) {
	if s.speed == nil || s.speed.current == nil || !s.speed.current.active() {
		return core.RunTask{}, false
	}
	cur := s.speed.current
	for _, task := range s.tasks {
		if task.TaskId == cur.id {
			return core.RunTask{}, false
		}
	}
	return cur.toRunTask(), true
}

func (s *viewState) shouldRenderActiveFlowRow() bool {
	if s.speed != nil && s.speed.current != nil {
		return false
	}
	if s.binding {
		return true
	}
	if s.task.stage != "" && s.task.stage != "done" {
		for _, task := range s.tasks {
			if !terminal(task.State) {
				return false
			}
		}
		return true
	}
	return false
}

func (s *viewState) hasActiveBenchmarkFlow() bool {
	if s.remoteView() {
		return s.speed != nil && s.speed.current != nil && s.speed.current.nodeID == s.activeNodeID()
	}
	if s.speed != nil && s.speed.current != nil {
		return true
	}
	if s.binding || s.running() != nil {
		return true
	}
	if s.task.stage != "" && s.task.stage != "done" {
		return true
	}
	return false
}

func (s *viewState) renderActiveFlowRow(c *ui.Context) {
	t := tokens(c)
	title := tr(c, "dashboard.title")
	if s.model != "" {
		title = s.model
	}
	sub := tr(c, "benchmarks.badge.active_flow")
	if s.engine != "" {
		sub = s.engine + " · " + sub
	}
	cardEl, rowR := compactCard(c, ui.Column(c.Key("bench-active-flow")).FillWidth(), t.Density.Tight)
	iconR := concentricRadius(rowR, t.Density.Row)
	cardEl.Children(func() {
		listRow(c, listRowOptions{
			Radius:    rowR,
			BoldTitle: true,
			Leading:   func() { engineIconBox(c, s.engineIconHint(s.engine), 32, iconR) },
			Title:     title,
			Subtitle:  sub,
			Trailing: func() {
				inlineBadge(c, tr(c, "benchmarks.badge.active_flow"), stateActive, badgeOptions{Size: sizeSM, Style: badgeDot})
			},
			OnClick: func() { s.benchFlowOpen = true },
		})
	})
}

func (s *viewState) renderBenchmarkTaskRow(c *ui.Context, task core.RunTask) {
	t := tokens(c)
	title := benchmarkTaskTitle(c, task)
	sub := s.benchmarkTaskSubtitle(c, task)
	kind := stateNeutral
	switch task.State {
	case "running", "starting":
		kind = stateActive
	case "done":
		kind = stateSuccess
	case "failed":
		kind = stateDanger
	case "cancelled":
		kind = stateWarning
	}
	engName := s.engine
	if task.ContextSpeed != nil && task.ContextSpeed.Engine != "" {
		engName = task.ContextSpeed.Engine
	}
	isLive := !terminal(task.State) && !task.Queued && task.State != "queued"
	liveProgress := -1.0
	if isLive {
		if task.ContextSpeed != nil && task.ContextSpeed.Stage == "measuring" {
			liveProgress = float64(task.ContextSpeed.Completed) / 5
		} else if prog := s.activeTaskProgress(task); prog != nil && prog.Total != nil && *prog.Total > 0 {
			if prog.Done > 0 || prog.CurrentCaseId != nil {
				liveProgress = progressValue(prog.Done, prog.Total)
			}
		}
	}
	cardEl, rowR := compactCard(c, ui.Column(c.Key("bench-task-"+task.TaskId)).FillWidth(), t.Density.Tight)
	iconR := concentricRadius(rowR, t.Density.Row)
	cardEl.Children(func() {
		listRow(c, listRowOptions{
			Radius:    rowR,
			BoldTitle: true,
			Leading:   func() { engineIconBox(c, s.engineIconHint(engName), 32, iconR) },
			Title:     title,
			Subtitle:  sub,
			Trailing: func() {
				ui.Row(c).AlignItems(ui.Center).Gap(t.Density.Tight).Children(func() {
					if task.Exclusivity != "" {
						exclusivityBadge(c, task.Exclusivity)
					}
					inlineBadge(c, taskLabelFor(contextLocale(c), task), kind, badgeOptions{Size: sizeSM})
				})
			},
			OnClick: func() {
				if task.Kind == "context_speed" {
					if terminal(task.State) {
						if s.remoteView() {
							s.openRemoteSpeed(s.activeNodeID(), task)
						} else {
							s.openSpeed(task.TaskId)
						}
					} else {
						w := s.ensureSpeedWorkspace()
						if w.current == nil || w.current.id != task.TaskId {
							cur := speedFromTask(task)
							if s.remoteView() {
								cur.nodeID = s.activeNodeID()
							}
							w.current = cur
						}
						s.benchFlowOpen = true
					}
					return
				}
				s.selectTask(task.TaskId)
			},
		})
		if isLive {
			ui.Box(c).FillWidth().Padding(0, t.Density.Stack, t.Density.Tight, t.Density.Stack).Children(func() {
				progressBar(c, liveProgress, title).Height(4)
			})
		}
	})
}

func (s *viewState) renderRecentReportRow(c *ui.Context, rep core.ReportSummary) {
	t := tokens(c)
	repCopy := rep
	cardEl, rowR := compactCard(c, ui.Column(c.Key("bench-recent-rep-"+rep.ReportId)).FillWidth(), t.Density.Tight)
	iconR := concentricRadius(rowR, t.Density.Row)
	cardEl.Children(func() {
		listRow(c, listRowOptions{
			Radius:    rowR,
			BoldTitle: true,
			Leading: func() {
				ui.Box(c).Size(32, 32).Radius(iconR).Shrink(0).AlignSelf(ui.Center).
					Background(t.Color.Sunken).Border(1, t.Color.BorderSubtle).
					AlignItems(ui.Center).Justify(ui.Center).Children(func() {
					components.Icon(c, reicon.FileText).Size(16, 16).TextColor(t.Color.FgSecondary)
				})
			},
			Title:    reportHeadingFor(c, repCopy),
			Subtitle: reportSubheadingFor(c, repCopy),
			Trailing: func() {
				ui.Row(c).AlignItems(ui.Center).Gap(t.Density.Tight).Children(func() {
					if !repCopy.Unreadable {
						exclusivityBadge(c, s.reportExclusivity(repCopy.ReportId))
					}
					inlineBadge(c, tr(c, "benchmarks.badge.report"), stateSuccess, badgeOptions{Size: sizeSM})
				})
			},
			OnClick: func() { s.openReport(repCopy.ReportId) },
		})
	})
}

func (s *viewState) benchmarkTaskSubtitle(c *ui.Context, task core.RunTask) string {
	sub := taskLabelFor(contextLocale(c), task)
	if speed := task.ContextSpeed; task.Kind == "context_speed" && speed != nil {
		if engine := cmp.Or(strings.TrimSpace(speed.DisplayEngine), strings.TrimSpace(speed.Engine)); engine != "" {
			sub = engine + " · " + sub
		}
	}
	if terminal(task.State) || task.Queued || task.State == "queued" {
		if task.StartedAt != nil && *task.StartedAt != "" {
			sub += " · " + formatTimestamp(*task.StartedAt)
		}
		return sub
	}
	if task.ContextSpeed != nil && task.ContextSpeed.Stage == "measuring" {
		sub += " · " + trf(c, "speed.task.completed_count", "completed", task.ContextSpeed.Completed)
	} else if prog := s.activeTaskProgress(task); prog != nil && prog.Total != nil && *prog.Total > 0 {
		sub += " · " + trf(c, "dashboard.run.cases_progress", "done", prog.Done, "total", *prog.Total)
	}
	if task.State != "cancelling" && !task.AwaitingService {
		if elapsed := s.formatTaskElapsed(c, emptyText(task.StartedAt)); elapsed != "" {
			return sub + " · " + elapsed
		}
	}
	if task.StartedAt != nil && *task.StartedAt != "" {
		sub += " · " + formatTimestamp(*task.StartedAt)
	}
	return sub
}

func reportAlreadyListed(rep core.ReportSummary, seen map[string]bool) bool {
	if rep.ReportId != "" && seen[rep.ReportId] {
		return true
	}
	for _, run := range rep.RunSummaries {
		if run.RunID != "" && seen[run.RunID] {
			return true
		}
		if strings.TrimSpace(run.RunID) != "" {
			for k := range seen {
				if strings.Contains(k, run.RunID) {
					return true
				}
			}
		}
	}
	return false
}
