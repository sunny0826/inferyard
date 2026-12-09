package pages

import (
	"cmp"
	"slices"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/components"
	"inferyard/studio/internal/core"
	remixicon "inferyard/studio/internal/icons/kubai"
	"inferyard/studio/internal/inferyard"
	"inferyard/studio/internal/l10n"
)

const (
	benchmarksTabTasks = iota
	benchmarksTabHistory
)

func historyStatusKind(status string) stateKind {
	switch status {
	case "complete", "completed":
		return stateSuccess
	case "partial", "dirty", "run_incomplete":
		return stateWarning
	case "failed", "invalid":
		return stateDanger
	default:
		return stateNeutral
	}
}

func (s *viewState) canResumeHistoryRun(r core.RunSummary) bool {
	return r.BatchId != nil && r.Resumable && !s.denied[r.Path]
}

func historyModel(r core.RunSummary) string {
	return cmp.Or(strings.TrimSpace(emptyText(r.ModelName)), l10n.TR("dashboard.history.model_unrecorded"))
}

func historyBundleDisplay(r core.RunSummary) string {
	return cmp.Or(strings.TrimSpace(emptyText(r.Bundle)), "—")
}

func historyStarted(r core.RunSummary) string {
	if raw := strings.TrimSpace(emptyText(r.StartedAt)); raw != "" {
		return formatTimestamp(raw)
	}
	return "—"
}

func (s *viewState) filterHistoryRuns(runs []core.RunSummary) []core.RunSummary {
	q, filter := strings.ToLower(strings.TrimSpace(s.historyQuery)), s.historyStatusFilter
	if q == "" && filter == "" {
		return runs
	}
	lookup := s.buildSweepRunLookup()
	out := make([]core.RunSummary, 0, len(runs))
	for _, r := range runs {
		switch filter {
		case "complete":
			if r.Status != "complete" && r.Status != "completed" {
				continue
			}
		case "incomplete":
			if r.Status == "complete" || r.Status == "completed" {
				continue
			}
		case "resumable":
			if !s.canResumeHistoryRun(r) {
				continue
			}
		}
		if q != "" {
			sweepTag := ""
			if sid := lookup.sweepIDForRun(r); sid != "" {
				sweepTag = "sweep " + l10n.TR("sweep.history.badge") + " " + sid
			}
			haystack := strings.ToLower(strings.Join([]string{
				r.RunId, emptyText(r.ModelName), emptyText(r.Bundle), emptyText(r.Engine),
				emptyText(r.Backend), core.ComputeBackendLabel(emptyText(r.Backend)), emptyText(r.BatchId), sweepTag,
			}, " "))
			if !strings.Contains(haystack, q) {
				continue
			}
		}
		out = append(out, r)
	}
	return out
}

func (s *viewState) openHistoryRunDetail(path string) { s.historyDetailPath = path }

func (s *viewState) findHistoryRunByPath(path string) (core.RunSummary, bool) {
	if path != "" {
		for _, r := range s.historyRuns() {
			if r.Path == path {
				return r, true
			}
		}
	}
	return core.RunSummary{}, false
}

func (s *viewState) findBatchForHistoryRun(path string) *core.BatchSummary {
	for i := range s.history.Batches {
		if slices.ContainsFunc(s.history.Batches[i].Runs, func(r core.RunSummary) bool { return r.Path == path }) {
			return &s.history.Batches[i]
		}
	}
	return nil
}

func (s *viewState) findReportForRun(r core.RunSummary) string {
	targetPath := cleanMatchPath(r.Path)
	for _, rep := range s.reports {
		if rep.Unreadable {
			continue
		}
		if r.RunId != "" && slices.Contains(rep.RunIds, r.RunId) {
			return rep.ReportId
		}
		if targetPath != "" && slices.ContainsFunc(rep.RunPaths, func(rp *string) bool { return cleanMatchPath(emptyText(rp)) == targetPath }) {
			return rep.ReportId
		}
	}
	return ""
}

func (s *viewState) findTaskForHistoryRun(r core.RunSummary) *core.RunTask {
	targetPath := cleanMatchPath(r.Path)
	if targetPath == "" {
		return nil
	}
	for i := range s.tasks {
		if cleanMatchPath(emptyText(s.tasks[i].RunPath)) == targetPath {
			return &s.tasks[i]
		}
	}
	return nil
}

func (s *viewState) createReportFromPaths(c *ui.Context, paths []string) {
	if len(paths) == 0 {
		return
	}
	const toastID = "create-report-toast"
	loc := contextLocale(c)
	s.enqueueProgressToast(toastID, tr(c, "reports.toast.creating"))
	s.workAs("create-report", func() (string, *core.ApiError) {
		report, e := s.service.CreateReport(core.CreateReportRequest{RunPaths: paths})
		if e != nil {
			s.updateView(func() { s.failProgressToast(toastID, l10n.T(loc, "reports.toast.create_failed")) })
			return "", e
		}
		reportID := report.ReportId
		s.updateView(func() {
			s.lastManualReportID = reportID
			s.resolveProgressToast(toastID, l10n.T(loc, "common.report_ready"), l10n.T(loc, "common.action.view_report"), func() {
				s.openReport(reportID)
			})
		})
		return "", nil
	})
}

func (s *viewState) rerunFromHistoryRun(r core.RunSummary) {
	s.historyDetailPath = ""
	eng, mod := s.resolveHistoryRerunSelection(r)
	wantBundle := strings.TrimSpace(emptyText(r.Bundle))
	s.newBenchmarkWithSelection(eng, mod)
	if wantBundle != "" && s.progress != nil && slices.ContainsFunc(s.progress.Bundles, func(b inferyard.BundleProgress) bool { return b.Bundle == wantBundle }) {
		s.selectedBundles = map[string]bool{wantBundle: true}
	}
}

func (s *viewState) historyOverlays(c *ui.Context) {
	s.historyRunDrawer(c)
	s.reportSourcesDialog(c)
}

func (s *viewState) historyView(c *ui.Context) {
	t, loc := tokens(c), contextLocale(c)
	runs := s.historyRuns()
	filtered := s.filterHistoryRuns(runs)
	filterOptions := []components.NativeSelectOption[string]{
		{Value: "", Label: tr(c, "dashboard.history.filter.all")},
		{Value: "complete", Label: tr(c, "common.state.complete")},
		{Value: "incomplete", Label: tr(c, "common.state.incomplete")},
		{Value: "resumable", Label: tr(c, "dashboard.history.badge_resumable")},
	}
	var emptyAction func()
	if !s.environmentMissing() && !s.roundWorkActive() {
		emptyAction = func() { primaryButton(c, tr(c, "benchmarks.action.new")).OnClick(s.newBenchmark) }
	}
	filterableTable(c, filterableTableOptions{
		SearchPlaceholder: tr(c, "dashboard.history.search_placeholder"),
		Query:             &s.historyQuery,
		Filters: func() {
			segmentedControl(c, tr(c, "dashboard.history.filter_label"), &s.historyStatusFilter, filterOptions)
		},
		Actions: func() {
			ui.Box(c).Grow(1)
			refreshIconButton(c, tr(c, "dashboard.history.refresh"), s.refreshing).Disabled(s.busy).OnClick(s.refreshAction)
			outlineIconButton(c, remixicon.Plus, tr(c, "reports.action.create_from_history")).Disabled(len(runs) == 0).OnClick(func() {
				s.reportDialogOpen, s.reportDiscardConfirm = true, false
			})
		},
		HasActiveFilters: s.historyStatusFilter != "",
		OnClearFilters:   func() { s.historyQuery, s.historyStatusFilter = "", "" },
		TotalCount:       len(runs), FilteredCount: len(filtered),
		EmptyTitle: tr(c, "dashboard.history.empty_title"), EmptyDescription: tr(c, "dashboard.history.empty_desc"), EmptyAction: emptyAction,
		Table: func() {
			lookup, openedSweepFromBadge := s.buildSweepRunLookup(), false
			selectableTable(&s.historyTable, func(i int) any { return filtered[i].Path }, func(i int) string { return filtered[i].RunId })
			c.Key("history-table")
			tableLabel := tr(c, "dashboard.history.table_label")
			rem := c.Theme().Rem
			pageTable(c, &s.historyTable, tableLabel, []ui.TableColumn{
				{Title: tr(c, "common.model"), MinWidth: rem(18)},
				{Title: tr(c, "common.task_set"), MinWidth: rem(11)},
				{Title: tr(c, "common.status"), MinWidth: rem(15)},
				{Title: tr(c, "common.metric.score"), MinWidth: rem(13.5)},
				{Title: tr(c, "dashboard.history.col_started"), MinWidth: rem(12.5)},
			}, len(filtered), func(row, col int) {
				r := filtered[row]
				switch col {
				case 0:
					modelTitle := historyModel(r)
					hCenter(c, t.Density.Row, func() {
						modelIconBox(c, s.modelIconHint(modelTitle), 22, t.Radius.XS)
						mdlEl := ui.Text(c, modelTitle).Bold().SingleLine().TruncateMiddle().Grow(1).MinWidth(0)
						studioTooltipIfTruncated(c, mdlEl, modelTitle, modelTitle, t.Type.Body, true)
						computeBackendBadge(c, emptyText(r.Backend))
					}).FillWidth().MinWidth(0)
				case 1:
					bundleDisp := historyBundleDisplay(r)
					bEl := ui.Text(c, bundleDisp).MinWidth(0).SingleLine().TruncateMiddle()
					if bundleDisp != "—" {
						studioTooltipIfTruncated(c, bEl, bundleDisp, bundleDisp, t.Type.Body, false)
					}
				case 2:
					sid, resumable := lookup.sweepIDForRun(r), s.canResumeHistoryRun(r)
					renderBadges := func() {
						hCenter(c, t.Density.Tight, func() {
							smBadge(c, stateLabelFor(loc, r.Status), historyStatusKind(r.Status), badgeDot)
							if sid != "" && sweepHistoryBadgeClicked(c, "history-sweep-"+r.Path) {
								openedSweepFromBadge = true
								s.openSweepFromHistory(sid, true)
							}
							if resumable {
								smBadge(c, tr(c, "dashboard.history.badge_resumable"), stateWarning, badgeSoft)
							}
						}).Shrink(0)
					}
					if sid != "" || resumable {
						horizontalFadeStrip(c, "hist-status-"+r.Path, fadeStripOptions{MaxWidthPercent: 100, ShowArrows: true}, renderBadges)
					} else {
						renderBadges()
					}
				case 3:
					scoreStr := runScore(r)
					scoreEl := ui.Text(c, scoreStr).FontFeatures("tnum").MinWidth(0).SingleLine()
					studioTooltipIfTruncated(c, scoreEl, scoreStr, scoreStr, t.Type.Body, false)
				case 4:
					fullTS := historyStarted(r)
					tsRow := ui.Row(c).FillWidth().MinWidth(0).AlignItems(ui.Center).Gap(t.Density.Tight)
					colAvailW := max(float32(60), containerWidth(c, tsRow, rem(12.5))-14-t.Density.Tight)
					shownTS := compactTimestamp(c, fullTS, t.Type.Caption, colAvailW)
					tsRow.Children(func() {
						tsEl := ui.Text(c, shownTS).FontSize(t.Type.Caption).FontFeatures("tnum").TextColor(t.Color.FgSecondary).Grow(1).MinWidth(0).SingleLine()
						if fullTS != "—" {
							studioTooltipIfTruncated(c, tsEl, shownTS, fullTS, t.Type.Caption, false)
						}
						components.Icon(c, remixicon.ChevronRight).Size(14, 14).Shrink(0).TextColor(t.Color.FgTertiary).Role(ui.RoleNone)
					})
				}
			}).MaxHeight(c.Theme().Space(10)*10 + c.Theme().Space(9)).Label(tableLabel)
			if !openedSweepFromBadge && s.openedSweepID() == "" && (s.historyTable.clicked || s.historyTable.submitted) {
				if idx := selectedRow(&s.historyTable, len(filtered)); idx >= 0 {
					s.openHistoryRunDetail(filtered[idx].Path)
				}
			}
		},
	})
	s.renderHistoryMetadataFooter(c)
}

func (s *viewState) historyRunDrawer(c *ui.Context) {
	open := s.historyDetailPath != ""
	var run core.RunSummary
	if open {
		var ok bool
		if run, ok = s.findHistoryRunByPath(s.historyDetailPath); !ok {
			open, s.historyDetailPath = false, ""
		}
	}
	c.Key("history-run-drawer")
	title := tr(c, "shell.page.run_detail")
	drawer(c, &open, drawerOptions{Label: title, Title: title, Width: c.Theme().Space(138)}, func(panel ui.Element) {
		t, loc := tokens(c), contextLocale(c)
		modelTitle, bundleLabel := historyModel(run), historyBundleDisplay(run)
		engineLabel := strings.TrimSpace(emptyText(run.Engine))
		sweepID, sweepAmbiguous := s.sweepAttributionForRun(run)
		sealedLabel := tr(c, pick(run.Sealed, "dashboard.history.sealed", "dashboard.history.unsealed"))
		sealedKind := pick(run.Sealed, stateInfo, stateWarning)

		drawerScrollScaffold(c, "history-drawer-scroll-"+run.Path, func() {
			applyMaterial(c, ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(t.Density.Stack).Padding(t.Card.Padding), materialSunken).Children(func() {
				modelIconBox(c, s.modelIconHint(modelTitle), 36, t.Radius.SM)
				vGrow(c, t.Density.Tight, func() {
					heroEl := ui.Text(c, modelTitle).Bold().FontSize(t.Type.CardTitle).MinWidth(0).MaxLines(2).Selectable()
					studioTooltipIfTruncated(c, heroEl, modelTitle, modelTitle, t.Type.CardTitle, true)
					hWrapCenter(c, t.Density.Tight, func() {
						if bundleLabel != "—" {
							smBadge(c, bundleLabel, stateNeutral, badgeOutline)
						}
						if engineLabel != "" {
							s.enginePill(c, engineLabel)
						}
						computeBackendBadge(c, emptyText(run.Backend))
						smBadge(c, stateLabelFor(loc, run.Status), historyStatusKind(run.Status), badgeDot)
						if sweepID != "" && sweepHistoryBadgeClicked(c, "history-drawer-sweep-"+run.Path) {
							s.openSweepFromHistory(sweepID, s.benchmarksTab == benchmarksTabHistory)
							return
						}
						smBadge(c, sealedLabel, sealedKind, badgeSoft)
					})
				})
			})

			ui.Grid(c).Columns(pick(compactLayout(c), 1, 2)).Gap(t.Density.Row).Children(func() {
				metricCard(c, tr(c, "common.metric.score"), runScore(run), "", "")
				metricCard(c, tr(c, "common.duration"), runDuration(run), "", "")
			})

			applyMaterial(c, ui.Column(c).FillWidth().Gap(0).Padding(t.Density.Row, t.Card.Padding), materialCard).Children(func() {
				keyValueRow(c, tr(c, "dashboard.history.col_run_id"), run.RunId, true)
				reportKVDivider(c)
				if sweepID != "" {
					modeVal := trf(c, "sweep.history.mode", "id", truncateCodeGroups(sweepID, 1, 1))
					modeRow := ui.Row(c).FillWidth().MinWidth(0).Wrap().AlignItems(ui.Start).Gap(t.Density.Section).Padding(t.Density.Tight, 0)
					labelW := kvLabelWidthFor(c, containerWidth(c, modeRow, 0))
					modeRow.Children(func() {
						ui.Box(c).Width(labelW).Shrink(0).Children(func() {
							ui.Text(c, tr(c, "dashboard.history.mode_label")).FontSize(t.Type.Caption).TextColor(t.Color.FgSecondary)
						})
						valEl := ui.Text(c, modeVal).FontSize(t.Type.Body).TextColor(t.Color.FgPrimary).Grow(1).MinWidth(140).Selectable()
						studioTooltipIfTruncated(c, valEl, modeVal, sweepID, t.Type.Body, false)
					})
				} else {
					modeVal := tr(c, "dashboard.history.mode_standalone")
					switch {
					case s.findBatchForHistoryRun(run.Path) != nil:
						batch := s.findBatchForHistoryRun(run.Path)
						modeVal = trf(c, "dashboard.history.batch_header", "id", batch.BatchId, "status", aggregateStatus(batch.Runs))
					case run.BatchId != nil && *run.BatchId != "":
						modeVal = *run.BatchId
					case sweepAmbiguous:
						modeVal = tr(c, "sweep.history.mode_ambiguous")
					case s.sweepsError != nil || s.sweepsPartial:
						modeVal = tr(c, "sweep.history.mode_unknown")
					}
					keyValueRow(c, tr(c, "dashboard.history.mode_label"), modeVal, false)
				}
				reportKVDivider(c)
				evidenceVal := sealedLabel
				if comp := strings.TrimSpace(emptyText(run.Completeness)); comp != "" {
					evidenceVal = sealedLabel + " · " + stateLabelFor(loc, comp)
				}
				keyValueRow(c, tr(c, "dashboard.history.evidence_label"), evidenceVal, false)
				reportKVDivider(c)
				keyValueRow(c, tr(c, "dashboard.history.col_started"), historyStarted(run), true)
				if fin := strings.TrimSpace(emptyText(run.FinishedAt)); fin != "" {
					reportKVDivider(c)
					keyValueRow(c, tr(c, "dashboard.history.col_finished"), formatTimestamp(fin), true)
				}
				if run.StopReason != nil && strings.TrimSpace(*run.StopReason) != "" {
					reportKVDivider(c)
					keyValueRow(c, tr(c, "common.stop_reason"), stopReasonLabelFor(c, *run.StopReason), false)
				}
				reportKVDivider(c)
				pathKeyValueRow(c, tr(c, "dashboard.history.run_path_label"), run.Path)
			})
		}, func() {
			if sweepID != "" && outlineIconButton(c, remixicon.SlidersHorizontal, tr(c, "sweep.history.open_batch")).Clicked() {
				s.openSweepFromHistory(sweepID, s.benchmarksTab == benchmarksTabHistory)
				return
			}
			if task := s.findTaskForHistoryRun(run); task != nil && outlineIconButton(c, remixicon.Info, tr(c, "dashboard.history.live_detail")).Clicked() {
				s.historyDetailPath = ""
				s.selectTask(task.TaskId)
				s.selected = "benchmarks"
				return
			}
			rerunBlocked := ""
			if s.environmentMissing() {
				rerunBlocked = l10n.T(loc, "shell.nav.new_task_hint.env_missing")
			} else if s.roundWorkActive() {
				rerunBlocked = l10n.T(loc, "shell.nav.new_task_hint.round_active")
			}
			if rerunBlocked == "" {
				if outlineIconButton(c, remixicon.RotateCw, tr(c, "dashboard.history.rerun_same")).Clicked() {
					s.rerunFromHistoryRun(run)
					return
				}
			} else {
				iconButtonWithTooltip(c, rerunBlocked, func() ui.Element {
					return outlineIconButton(c, remixicon.RotateCw, "").Label(tr(c, "dashboard.history.rerun_same")).Disabled(true)
				})
			}
			if s.canResumeHistoryRun(run) {
				outlineIconButton(c, remixicon.Play, tr(c, "dashboard.history.resume_button")).Disabled(s.busy).OnClick(func() {
					source := run
					s.historyDetailPath, s.resumeSource, s.resumeDiscardConfirm, s.endpoint, s.pid = "", &source, false, "", ""
				})
			} else if run.BatchId != nil && run.Status != "complete" && run.Status != "completed" {
				iconButtonWithTooltip(c, tr(c, "dashboard.history.not_resumable"), func() ui.Element {
					return outlineIconButton(c, remixicon.Play, "").Label(tr(c, "dashboard.history.resume_button")).Disabled(true)
				})
			}
			if repID := s.findReportForRun(run); repID != "" {
				if primaryIconButton(c, remixicon.Eye, tr(c, "common.action.view_report")).Clicked() {
					s.historyDetailPath = ""
					s.openReport(repID)
					return
				}
			} else if primaryIconButton(c, remixicon.FileText, tr(c, "reports.dialog.create")).Disabled(s.busy || s.actionBusy("create-report")).Clicked() {
				s.historyDetailPath = ""
				s.createReportFromPaths(c, []string{run.Path})
				return
			}
		})
	})
	if !open {
		s.historyDetailPath = ""
	}
}
