package pages

import (
	"cmp"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/components"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/icons/remixicon"
)

func (s *viewState) openBenchmarksFlow() {
	s.benchFlowOpen = true
	s.navigateTo("benchmarks", "")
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
		if s.openedSweepID() != "" {
			s.sweepResultView(c)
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
		tabPanel(c, "benchmarks", s.benchmarksTab, t.Density.Section, func() {
			if s.benchmarksTab == benchmarksTabHistory {
				ui.Column(c).FillWidth().Gap(t.Density.Row).Children(func() {
					errorView(c, s.historyError)
					errorView(c, s.sweepsError)
					s.historyView(c)
				})
				return
			}
			s.benchmarksTasksTabView(c)
		})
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
	lookup := s.buildSweepRunLookup()
	section(c, tr(c, "benchmarks.group.running"), func() {
		s.taskRows(c, "benchmarks-running-list", lookup, func(items *staggerList, row func(core.RunTask)) {
			found, absorbedTasks := s.renderRunningSweeps(c, items, tasks, lookup)
			for _, task := range tasks {
				if terminal(task.State) || task.Queued || task.State == "queued" || absorbedTasks[task.TaskId] {
					continue
				}
				found = true
				row(task)
			}
			if hasExtraSpeed && !terminal(extraSpeed.State) && !extraSpeed.Queued {
				found = true
				row(extraSpeed)
			}
			if !found && !isRemote && s.shouldRenderActiveFlowRow() {
				found = true
				items.item("active-flow", func() { s.renderActiveFlowRow(c) })
			}
			if !found {
				items.item("running-empty", func() {
					applyMaterial(c, ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(t.Density.Row).
						Padding(t.Density.Row, t.Density.Stack), materialSunken).Children(func() {
						components.Icon(c, remixicon.Play).Size(14, 14).TextColor(t.Color.FgTertiary)
						ui.Text(c, tr(c, "benchmarks.group.running_empty")).FontSize(t.Type.Caption).TextColor(t.Color.FgSecondary)
					})
				})
			}
		})
	})

	s.renderInterruptedSweepsSection(c)

	var queuedTasks []core.RunTask
	for _, task := range tasks {
		if terminal(task.State) || (!task.Queued && task.State != "queued") {
			continue
		}
		queuedTasks = append(queuedTasks, task)
	}
	if hasExtraSpeed && extraSpeed.Queued {
		queuedTasks = append(queuedTasks, extraSpeed)
	}
	collapseReveal(c, "benchmarks-queued-section", len(queuedTasks) > 0, 0, func() {
		section(c, tr(c, "benchmarks.group.queued"), func() {
			s.taskRows(c, "benchmarks-queued-list", lookup, func(_ *staggerList, row func(core.RunTask)) {
				for _, task := range queuedTasks {
					row(task)
				}
			})
		})
	})

	s.renderBenchmarkRecentSection(c, isRemote, tasks, lookup)
}

func (s *viewState) localSpeedCurrent() *speedTask {
	if s == nil || s.speed == nil || s.speed.current == nil || s.speed.current.nodeID != "" {
		return nil
	}
	return s.speed.current
}

func (s *viewState) activeSpeedCurrent() *speedTask {
	if s == nil || s.speed == nil || s.speed.current == nil {
		return nil
	}
	if s.remoteView() {
		if s.speed.current.nodeID != s.activeNodeID() {
			return nil
		}
		return s.speed.current
	}
	return s.localSpeedCurrent()
}

func (s *viewState) unlistedCurrentSpeedTask() (core.RunTask, bool) {
	cur := s.localSpeedCurrent()
	if cur == nil || !cur.active() {
		return core.RunTask{}, false
	}
	for _, task := range s.tasks {
		if task.TaskId == cur.id {
			return core.RunTask{}, false
		}
	}
	return cur.toRunTask(), true
}

func (s *viewState) shouldRenderActiveFlowRow() bool {
	if s.localSpeedCurrent() != nil {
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
		return s.activeSpeedCurrent() != nil
	}
	if s.localSpeedCurrent() != nil {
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
				ui.Row(c).AlignItems(ui.Center).Gap(t.Density.Tight).Children(func() {
					computeBackendBadge(c, s.engineComputeBackendByName(s.engine))
					inlineBadge(c, tr(c, "benchmarks.badge.active_flow"), stateActive, badgeOptions{Size: sizeSM, Style: badgeDot})
				})
			},
			OnClick: func() { s.benchFlowOpen = true },
		})
	})
}

func (s *viewState) renderBenchmarkTaskRow(c *ui.Context, task core.RunTask) {
	s.renderBenchmarkTaskRowWithLookup(c, task, s.buildSweepRunLookup())
}

func (s *viewState) effectiveLiveTask(task core.RunTask) core.RunTask {
	if !terminal(task.State) && !task.Queued && task.State == "starting" && task.PreparationStage == "" {
		if prog := s.activeTaskProgress(task); prog != nil && (prog.Done > 0 || prog.CurrentCaseId != nil) {
			task.State = "running"
		}
	}
	return task
}

func (s *viewState) renderBenchmarkTaskRowWithLookup(c *ui.Context, task core.RunTask, lookup sweepRunLookup) {
	t := tokens(c)
	task = s.effectiveLiveTask(s.enrichTaskForDisplay(task))
	title := benchmarkTaskTitle(c, task)
	sub := s.benchmarkTaskSubtitle(c, task)
	kind := runTaskStateKind(task)
	engName := strings.TrimSpace(task.EngineName)
	if task.ContextSpeed != nil && task.ContextSpeed.Engine != "" {
		engName = task.ContextSpeed.Engine
	}
	isLive := !terminal(task.State) && !task.Queued && task.State != "queued"
	iconEngName := cmp.Or(engName, strings.TrimSpace(task.EngineFamily))
	if iconEngName == "" && isLive && !s.remoteView() {
		iconEngName = s.engine
	}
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
	sweepID := lookup.sweepIDForTask(task)
	openedSweep := false
	cardEl, rowR := compactCard(c, ui.Column(c.Key("bench-task-"+task.TaskId)).FillWidth(), t.Density.Tight)
	iconR := concentricRadius(rowR, t.Density.Row)
	cardEl.Children(func() {
		listRow(c, listRowOptions{
			Radius:    rowR,
			BoldTitle: true,
			Leading:   func() { engineIconBox(c, s.engineIconHint(iconEngName), 32, iconR) },
			Title:     title,
			Subtitle:  sub,
			Trailing: func() {
				ui.Row(c).AlignItems(ui.Center).Gap(t.Density.Tight).Children(func() {
					taskBackend := task.Backend
					if taskBackend == "" && engName != "" && (!s.remoteView() || task.Kind == "context_speed") {
						taskBackend = s.engineComputeBackendByName(engName)
					}
					computeBackendBadge(c, taskBackend)
					if sweepID != "" {
						if sweepHistoryBadgeClicked(c, "bench-task-sweep-"+task.TaskId) {
							openedSweep = true
							s.openSweepFromHistory(sweepID, false)
						}
					}
					if task.Exclusivity != "" {
						exclusivityBadge(c, task.Exclusivity)
					}
					inlineBadge(c, taskLabelFor(contextLocale(c), task), kind, badgeOptions{Size: sizeSM, Style: badgeDot}).
						MinWidth(taskStatusBadgeMinWidth(c))
				})
			},
			OnClick: func() {
				if openedSweep || (!s.remoteView() && s.openedSweepID() != "") {
					return
				}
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

func (s *viewState) benchmarkLiveProgressText(c *ui.Context, task core.RunTask) string {
	var parts []string
	if task.ContextSpeed != nil && task.ContextSpeed.Stage == "measuring" {
		parts = append(parts, trf(c, "speed.task.completed_count", "completed", task.ContextSpeed.Completed))
	} else if prog := s.activeTaskProgress(task); prog != nil && prog.Total != nil && *prog.Total > 0 {
		parts = append(parts, trf(c, "dashboard.run.cases_progress", "done", prog.Done, "total", *prog.Total))
	}
	if task.State != "cancelling" && !task.AwaitingService {
		if elapsed := s.formatTaskElapsed(c, emptyText(task.StartedAt)); elapsed != "" {
			parts = append(parts, elapsed)
		} else if task.StartedAt != nil && *task.StartedAt != "" {
			parts = append(parts, formatTimestamp(*task.StartedAt))
		}
	} else if task.StartedAt != nil && *task.StartedAt != "" {
		parts = append(parts, formatTimestamp(*task.StartedAt))
	}
	return strings.Join(parts, " · ")
}

func (s *viewState) benchmarkTaskSubtitle(c *ui.Context, task core.RunTask) string {
	var parts []string
	if speed := task.ContextSpeed; task.Kind == "context_speed" && speed != nil {
		if engine := cmp.Or(strings.TrimSpace(speed.DisplayEngine), strings.TrimSpace(speed.Engine)); engine != "" {
			parts = append(parts, engine)
		}
	} else if engine := strings.TrimSpace(task.EngineName); engine != "" {
		parts = append(parts, engine)
	}
	if terminal(task.State) {
		if ts := cmp.Or(emptyText(task.FinishedAt), emptyText(task.StartedAt), task.CreatedAt); ts != "" {
			parts = append(parts, formatTimestamp(ts))
		}
		if len(parts) == 0 {
			return taskLabelFor(contextLocale(c), task)
		}
		return strings.Join(parts, " · ")
	}
	if task.Queued || task.State == "queued" {
		if ts := cmp.Or(emptyText(task.StartedAt), task.CreatedAt); ts != "" {
			parts = append(parts, formatTimestamp(ts))
		}
		if len(parts) == 0 {
			return taskLabelFor(contextLocale(c), task)
		}
		return strings.Join(parts, " · ")
	}
	if live := s.benchmarkLiveProgressText(c, task); live != "" {
		parts = append(parts, live)
	}
	if len(parts) == 0 {
		return taskLabelFor(contextLocale(c), task)
	}
	return strings.Join(parts, " · ")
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

func taskStatusBadgeMinWidth(c *ui.Context) float32 {
	fontSize := c.Theme().Rem(.86)
	loc := contextLocale(c)
	var maxW float32
	for _, state := range []string{"starting", "running", "cancelling", "done", "failed", "cancelled", "queued"} {
		if w := tabularSampleWidth(c, stateLabelFor(loc, state), fontSize, 400); w > maxW {
			maxW = w
		}
	}
	return maxW + 5 + tokens(c).Density.Tight
}

func sweepStateBadgeMinWidth(c *ui.Context) float32 {
	fontSize := c.Theme().Rem(.86)
	var maxW float32
	for _, state := range []string{core.SweepStateRunning, core.SweepStateCompleted, core.SweepStateInterrupted, core.SweepStateCancelled, "preparing"} {
		if w := tabularSampleWidth(c, sweepStateLabelFor(c, state), fontSize, 400); w > maxW {
			maxW = w
		}
	}
	return maxW + 5 + tokens(c).Density.Tight
}

func (s *viewState) renderInterruptedSweepsSection(c *ui.Context) {
	var interrupted []core.SweepRecord
	for _, rec := range s.sweeps {
		if rec.State == core.SweepStateInterrupted && s.sweepOnActiveNode(rec) {
			interrupted = append(interrupted, rec)
		}
	}
	collapseReveal(c, "benchmarks-interrupted-section", len(interrupted) > 0, 0, func() {
		section(c, tr(c, "sweep.list.interrupted_group"), func() {
			gap := tokens(c).Density.CardGap
			list := ui.Column(c.Key("benchmarks-interrupted-list")).FillWidth().Gap(gap)
			items := beginStaggerList(c, list, gap)
			list.Children(func() {
				for _, rec := range interrupted {
					recCopy := rec
					items.item("sweep-int-"+recCopy.ID, func() { s.renderSweepListRow(c, recCopy) })
				}
			})
			items.end()
		})
	})
}

// taskRows lays benchmark task rows out as a list whose rows come in one
// after another and make room for each other (preset 2h).
func (s *viewState) taskRows(c *ui.Context, key string, lookup sweepRunLookup, build func(items *staggerList, row func(core.RunTask))) {
	gap := tokens(c).Density.CardGap
	list := ui.Column(c.Key(key)).FillWidth().Gap(gap)
	items := beginStaggerList(c, list, gap)
	list.Children(func() {
		build(items, func(task core.RunTask) {
			items.item("task-"+task.TaskId, func() { s.renderBenchmarkTaskRowWithLookup(c, task, lookup) })
		})
	})
	items.end()
}
