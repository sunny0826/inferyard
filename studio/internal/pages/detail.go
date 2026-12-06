package pages

import (
	"fmt"
	"math"

	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/components"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/dots"
	"inferyard/studio/internal/icons/remixicon"
	"inferyard/studio/internal/l10n"
)

func runTaskStateKind(task core.RunTask) stateKind {
	if task.Queued && task.State == "starting" {
		return stateNeutral
	}
	if task.Exit != nil {
		switch task.Exit.ExitCode {
		case 0:
			return stateSuccess
		case 2, 3:
			return stateWarning
		case 4:
			return stateDanger
		case 130:
			return stateNeutral
		}
	}
	switch task.State {
	case "starting", "running", "cancelling":
		return stateActive
	case "done":
		return stateSuccess
	case "failed":
		return stateDanger
	case "cancelled":
		return stateWarning
	}
	return stateNeutral
}

var runTaskIcons = map[stateKind]func() *ui.SVG{
	stateActive:  remixicon.Activity,
	stateSuccess: remixicon.CircleCheck,
	stateDanger:  remixicon.CircleAlert,
	stateWarning: remixicon.TriangleAlert,
}

func runTaskIcon(kind stateKind) func() *ui.SVG {
	if ic, ok := runTaskIcons[kind]; ok {
		return ic
	}
	return remixicon.FileText
}

func detailRunPathRow(c *ui.Context, key, runPathRaw string) {
	tok := tokens(c)
	collapseReveal(c, key, runPathRaw != "", 0, func() {
		applyMaterial(c, ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(tok.Density.Row).
			Padding(tok.Density.Row, tok.Density.Stack), materialSunken).Children(func() {
			components.Icon(c, remixicon.Folder).Size(14, 14).TextColor(tok.Color.FgSecondary).Shrink(0)
			disp := trf(c, "detail.run_dir", "path", runPathRaw)
			pathEl := ui.Text(c, disp).FontSize(tok.Type.Caption).TextColor(tok.Color.FgSecondary).Grow(1).MinWidth(0).SingleLine().TruncateMiddle().Selectable()
			studioTooltipIfTruncated(c, pathEl, disp, runPathRaw, tok.Type.Caption, false)
		})
	})
}

func detailWaitingProgressRow(c *ui.Context, key string, isRunning bool) {
	tok := tokens(c)
	ui.Row(c.Key(key)).FillWidth().Wrap().AlignItems(ui.Center).Gap(tok.Density.Row).Children(func() {
		ui.Box(c).Size(14, 14).Shrink(0).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
			if isRunning {
				dotLoader(c, dots.PatternPulse, 14, tok.Color.Active.Solid, "")
			} else {
				staticStatusDot(c, tok.Color.Active.Solid)
			}
		})
		prettyText(c, tr(c, "detail.waiting_progress")).FontSize(tok.Type.Caption).TextColor(tok.Color.FgSecondary)
	})
}

func (s *viewState) detailView(c *ui.Context) {
	tok := tokens(c)
	if s.remoteView() {
		s.refreshRemoteViewedDetail()
	}
	collapseReveal(c, "detail-error-banner", s.detailError != nil, 0, func() {
		errorRecoveryBanner(c, s.detailError, func() {
			refreshIconButton(c, tr(c, "detail.retry_load"), false).OnClick(func() { s.selectTask(s.detailID) })
		})
	})
	if s.detailError != nil && s.detail == nil {
		return
	}
	if s.detail == nil {
		host := ui.Column(c.Key("detail-loading-" + s.detailID)).FillWidth().Gap(tok.Density.Section)
		show := delayedVisible(c, host, "detail-load", true)
		host.Children(func() {
			if show {
				detailLoadingSkeleton(c)
			}
		})
		return
	}
	d := s.detail
	s.syncViewedDetailTask(d.Task.TaskId)
	t := s.effectiveLiveTask(s.enrichTaskForDisplay(d.Task))
	kind := runTaskStateKind(t)
	scale := stateScale(c, kind)
	active := !terminal(t.State) && t.State != "cancelling" && !t.Queued
	var cancelConfirmed bool
	applyMaterial(c, ui.Column(c.Key("detail-task-card")).FillWidth().MinWidth(0).Gap(tok.Density.CardGap).Padding(tok.Card.Padding), materialCard).Children(func() {
		hWrap(c, tok.Density.Stack, func() {
			ui.Box(c).Size(36, 36).Radius(tok.Radius.Inset).Shrink(0).
				Background(scale.SubtleBg).Border(1, scale.Border).
				AlignItems(ui.Center).Justify(ui.Center).Children(func() {
				if active {
					dotMatrix(c, dotMatrixOptions{
						Key: "detail-task-active-" + t.TaskId, Pattern: dots.PatternEqualizer, Lattice: dots.LatticeRounded,
						Size: 20, Grid: 5, Color: semanticAccentColor(c, scale), Decorative: true,
					})
				} else {
					components.Icon(c, runTaskIcon(kind)).Size(17, 17).TextColor(semanticAccentColor(c, scale))
				}
			})
			ui.Column(c).Grow(1).MinWidth(180).Gap(2).Children(func() {
				hWrapCenter(c, tok.Density.Row, func() {
					heading(c, benchmarkTaskTitle(c, t), 2)
					locLabel := taskLabelFor(contextLocale(c), t)
					pill := ui.Row(c).Shrink(0).AlignSelf(ui.Center).AlignItems(ui.Center).Gap(tok.Density.Tight).
						Padding(tok.Density.Tight, tok.Density.Row).Radius(tok.Radius.Full).
						Background(scale.SubtleBg).Border(1, ui.Color{}).Label(locLabel)
					if c.Preferences().HighContrast {
						pill.Background(tok.Color.Surface).Border(1, scale.Border)
					}
					pill.Children(func() {
						ui.Box(c).Size(10, 10).Shrink(0).AlignItems(ui.Center).Justify(ui.Center).Children(func() { staticStatusDot(c, scale.Solid) })
						ui.Text(c, locLabel).FontSize(c.Theme().Rem(.86)).FontFeatures("tnum").TextColor(scale.Fg).SingleLine()
					})
				})
				captionNum(c, t.TaskId).SingleLine().Selectable()
			})
			wholeRound := !s.remoteView() && s.task.stage != ""
			cancelOption := destructiveOption{
				kind: destructiveCancelRun, id: t.TaskId, label: tr(c, "common.confirm.cancel_run.label"), confirmLabel: tr(c, "common.confirm.cancel_run.confirm"),
				prompt:   cancelRunPrompt(wholeRound),
				disabled: (s.remoteView() && !s.activeNodeOnline()) || (s.busy && s.task.stage == "") || terminal(t.State) || t.State == "cancelling",
			}
			if wholeRound {
				cancelConfirmed = s.dangerIconDestructiveDialog(c, remixicon.Square, cancelOption)
			} else {
				cancelConfirmed = s.dangerIconDestructiveAction(c, remixicon.Square, cancelOption)
			}
		})
		detailRunPathRow(c, "detail-run-path-"+t.TaskId, emptyText(t.RunPath))
		collapseReveal(c, "detail-task-error-"+t.TaskId, t.Error != nil, 0, func() { errorView(c, t.Error) })
	})
	if cancelConfirmed {
		if s.remoteView() {
			s.cancelRemoteTaskByID(t.TaskId)
			return
		}
		if s.task.stage != "" {
			s.newBenchmarkWithSelection(s.engine, s.model)
			return
		}
		id := t.TaskId
		if s.simulate(previewCancelRun{id: id}) {
			return
		}
		s.work(func() (string, *core.ApiError) {
			_, e := s.cancelRunTask(id)
			return l10n.TR("dashboard.toast.cancel_requested"), e
		})
	}
	s.detailProgressCard(c, d)
	s.resourceViewForTask(c, d.Task, d.Resources)
	s.detailCaseDrawer(c, d)
}

func (s *viewState) activeRunDetailSnapshot() *core.RunTaskDetail {
	task := s.running()
	if task == nil {
		return nil
	}
	if s.activeRunDetail != nil && s.activeRunDetail.Task.TaskId == task.TaskId {
		return s.activeRunDetail
	}
	if s.detail != nil && s.detail.Task.TaskId == task.TaskId {
		return s.detail
	}
	if s.preview != nil {
		if d := s.preview.detail(task.TaskId); d != nil {
			return d
		}
	}
	return &core.RunTaskDetail{Task: *task, Progress: s.runProgress}
}

func (s *viewState) inlineRunDetailView(c *ui.Context) {
	d := s.activeRunDetailSnapshot()
	if d == nil {
		return
	}
	s.syncViewedDetailTask(d.Task.TaskId)
	s.inlineDetailCasesCard(c, d)
	s.resourceViewForTask(c, d.Task, d.Resources)
	s.detailCaseDrawer(c, d)
}

func detailOutcomeBadges(c *ui.Context, passCount, failCount int, total *int64) {
	t := tokens(c)
	badgeFont := c.Theme().Rem(.86)
	sampleMax := 999
	if total != nil && *total > 0 {
		sampleMax = int(*total)
	}
	passKey := "pass"
	passPrefix, failPrefix := reportQualityFor(c, &passKey), stateLabelFor(contextLocale(c), "failed")
	padX := t.Density.Row*2 + 2
	passMinW := tabularSampleWidth(c, fmt.Sprintf("%s %d", passPrefix, sampleMax), badgeFont, 400) + padX
	failMinW := tabularSampleWidth(c, fmt.Sprintf("%s %d", failPrefix, sampleMax), badgeFont, 400) + padX
	smBadge(c, fmt.Sprintf("%s %d", passPrefix, passCount), pick(passCount > 0, stateSuccess, stateNeutral), badgeSoft).MinWidth(passMinW)
	smBadge(c, fmt.Sprintf("%s %d", failPrefix, failCount), pick(failCount > 0, stateDanger, stateNeutral), badgeSoft).MinWidth(failMinW)
}

func (s *viewState) inlineDetailCasesCard(c *ui.Context, d *core.RunTaskDetail) {
	tok := tokens(c)
	isRunning := !terminal(d.Task.State) && d.Task.State != "cancelling"
	applyMaterial(c, ui.Column(c.Key("inline-detail-cases-card-"+d.Task.TaskId)).FillWidth().MinWidth(0).Gap(tok.Density.CardGap).Padding(tok.Card.Padding), materialCard).Children(func() {
		hWrap(c, tok.Density.Row, func() {
			heading(c, tr(c, "common.loading.live_progress_title"), 2)
			ui.Box(c).Grow(1)
			if d.Progress != nil {
				passCount, failCount := countCaseOutcomes(d.Progress.Cases)
				detailOutcomeBadges(c, passCount, failCount, d.Progress.Total)
			}
		}).MinHeight(badgeRowMinHeight(c))
		detailRunPathRow(c, "inline-detail-run-path-"+d.Task.TaskId, emptyText(d.Task.RunPath))
		ui.Column(c.Key("inline-detail-progress-body-" + d.Task.TaskId)).FillWidth().MinWidth(0).
			Gap(tok.Density.CardGap).Transition(sizeHeightTransition(c)).Children(func() {
			if d.Progress == nil {
				detailWaitingProgressRow(c, "inline-detail-waiting-"+d.Task.TaskId, isRunning)
				return
			}
			s.detailCasesTable(c, d.Progress, isRunning)
		})
	})
}

func (s *viewState) detailProgressCard(c *ui.Context, d *core.RunTaskDetail) {
	tok := tokens(c)
	elapsed := ""
	if !terminal(d.Task.State) && d.Task.State != "cancelling" && !d.Task.AwaitingService {
		elapsed = s.formatTaskElapsed(c, emptyText(d.Task.StartedAt))
	}
	applyMaterial(c, ui.Column(c.Key("detail-progress-card-"+d.Task.TaskId)).FillWidth().MinWidth(0).Gap(tok.Density.CardGap).Padding(tok.Card.Padding), materialCard).Children(func() {
		hWrap(c, tok.Density.Row, func() {
			heading(c, tr(c, "common.loading.live_progress_title"), 2)
			ui.Box(c).Grow(1)
			if elapsed != "" {
				applyMaterial(c, ui.Row(c).AlignItems(ui.Center).Gap(tok.Density.Tight).
					Padding(tok.Density.Hairline, tok.Density.Row), materialSunken).Children(func() {
					components.Icon(c, remixicon.Clock).Size(12, 12).TextColor(tok.Color.FgSecondary).Shrink(0)
					ui.Box(c).MinWidth(elapsedPillMinWidth(c)).Children(func() {
						ui.Text(c, elapsed).FontSize(tok.Type.Caption).FontFeatures("tnum").TextColor(tok.Color.FgPrimary).SingleLine()
					})
				})
			}
		}).MinHeight(badgeRowMinHeight(c))
		ui.Column(c.Key("detail-progress-body-" + d.Task.TaskId)).FillWidth().MinWidth(0).
			Gap(tok.Density.CardGap).Transition(sizeHeightTransition(c)).Children(func() {
			s.detailProgress(c, d)
		})
	})
}

func (s *viewState) detailProgress(c *ui.Context, d *core.RunTaskDetail) {
	tok, p := tokens(c), d.Progress
	isRunning := !terminal(d.Task.State) && d.Task.State != "cancelling"
	if p == nil {
		detailWaitingProgressRow(c, "detail-waiting-elapsed-"+d.Task.TaskId, isRunning)
		progressBar(c, -1, tr(c, "detail.progress_bar_label")).Height(10)
		return
	}
	headline, val := progressHeadline(p), progressValue(p.Done, p.Total)
	_, metricLineH := c.MeasureText(0, ui.Span{Text: "100.0%", Size: tok.Type.Metric, Weight: 700, Features: "tnum"})
	headlineMinH := max(float32(28), float32(math.Ceil(float64(metricLineH))))
	pctMinW := tabularSampleWidth(c, "100.0%", tok.Type.Metric, 700)
	ui.Row(c.Key("detail-elapsed-" + d.Task.TaskId)).FillWidth().MinHeight(headlineMinH).Wrap().AlignItems(ui.Center).Gap(tok.Density.Row).Children(func() {
		balancedText(c, headline).Bold().FontSize(tok.Type.Section).FontFeatures("tnum")
		ui.Box(c).Grow(1)
		ui.Row(c).MinWidth(pctMinW).Justify(ui.End).Shrink(0).Children(func() {
			if val >= 0 {
				pctColor := stateColor(c, pick(val >= 1, stateSuccess, stateActive))
				ui.Text(c, fmt.Sprintf("%.1f%%", val*100)).Bold().FontSize(tok.Type.Metric).FontFeatures("tnum").TextColor(pctColor).SingleLine()
			}
		})
	})
	progressBar(c, val, tr(c, "detail.progress_bar_label")).Height(10)

	passCount, failCount := countCaseOutcomes(p.Cases)
	applyMaterial(c, ui.Row(c).FillWidth().Wrap().AlignItems(ui.Center).Gap(tok.Density.Row).
		Padding(tok.Density.Row, tok.Density.Stack), materialSunken).Children(func() {
		ui.Box(c).Size(14, 14).Shrink(0).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
			if isRunning {
				dotLoader(c, dots.PatternOrbit, 14, tok.Color.Active.Solid, "")
			} else {
				components.Icon(c, remixicon.Play).Size(13, 13).TextColor(tok.Color.FgTertiary)
			}
		})
		truncText(c, trf(c, "detail.current_case", "case_id", reportText(emptyText(p.CurrentCaseId))), tok.Type.Caption, 400, tok.Color.FgPrimary, true).Grow(1)
		detailOutcomeBadges(c, passCount, failCount, p.Total)
	})

	s.detailCasesTable(c, p, isRunning)
}

func caseStateKind(state string) stateKind {
	switch state {
	case "done", "complete", "completed":
		return stateSuccess
	case "running", "starting":
		return stateActive
	case "failed":
		return stateDanger
	case "cancelled":
		return stateWarning
	default:
		return stateNeutral
	}
}

func countCaseOutcomes(cases []core.CaseProgress) (passCount, failCount int) {
	for _, item := range cases {
		if item.State == "failed" {
			failCount++
		} else if q := emptyText(item.QualityState); q == "pass" || q == "passed" {
			passCount++
		}
	}
	return passCount, failCount
}

func (s *viewState) detailCasesTable(c *ui.Context, p *core.RunProgress, taskRunning bool) {
	tok := tokens(c)
	const detailCasePageSize = 50
	visibleCases, page, pages := paginateSlice(p.Cases, &s.casesTablePage, detailCasePageSize)
	collapseReveal(c, "detail-cases-pagination", pages > 1, 0, func() {
		renderPagerBar(c, &s.casesTablePage, pages,
			trf(c, "detail.table.page_status", "page", page+1, "totalPages", pages, "count", len(p.Cases)),
			tr(c, "common.pagination.prev_cases"), tr(c, "common.pagination.next_cases"), tok.Control.MD)
	})
	columns := []ui.TableColumn{
		{Title: tr(c, "common.col.case"), MinWidth: 160},
		{Title: tr(c, "common.status"), MinWidth: 108},
		{Title: tr(c, "common.col.category"), MinWidth: 96},
		{Title: tr(c, "common.col.quality"), MinWidth: 88},
		{Title: tr(c, "common.duration"), MinWidth: 88},
		{Title: tr(c, "detail.col.error_category"), MinWidth: 132},
	}
	selectableTable(&s.casesTable, func(i int) any { return visibleCases[i].CaseId }, func(i int) string { return visibleCases[i].CaseId })
	tableLabel, loc := tr(c, "detail.cases_table_label"), contextLocale(c)
	rowCellMinH := max(float32(36)-c.Theme().Space(3), captionLineHeight(c)+tok.Density.Tight*2+2)
	insetTableBox(c, "detail-cases-inset", true, func() {
		tbl := pageTable(c, &s.casesTable, tableLabel, columns, len(visibleCases), func(row, col int) {
			item := visibleCases[row]
			switch col {
			case 0:
				ui.Text(c, item.CaseId).FontFeatures("tnum").SingleLine().Selectable()
			case 1:
				live := taskRunning && (item.State == "running" || item.State == "starting")
				inlineBadge(c, stateLabelFor(loc, item.State), caseStateKind(item.State), badgeOptions{Size: sizeSM, Style: badgeDot, Live: live})
			case 2:
				rawCat := ""
				if item.Category != nil {
					rawCat = categoryLabelFor(c, *item.Category)
				}
				ui.Text(c, pick(rawCat != "", rawCat, "—")).TextColor(pick(rawCat != "", tok.Color.FgSecondary, tok.Color.FgTertiary)).SingleLine().Selectable()
			case 3:
				qText := caseQualityFor(c, item)
				ui.Row(c).MinHeight(rowCellMinH).AlignItems(ui.Center).Children(func() {
					switch emptyText(item.QualityState) {
					case "pass", "passed":
						smBadge(c, qText, stateSuccess, badgeSoft)
					case "fail", "failed":
						smBadge(c, qText, stateDanger, badgeSoft)
					case "unscorable":
						smBadge(c, qText, stateWarning, badgeSoft)
					default:
						tertiaryCaption(c, qText).SingleLine().Selectable()
					}
				})
			case 4:
				ui.Text(c, formatDurationMs(item.DurationMs)).FontFeatures("tnum").
					TextColor(pick(item.DurationMs != nil, tok.Color.FgPrimary, tok.Color.FgTertiary)).SingleLine().Selectable()
			case 5:
				errText := caseErrorCategoryFor(c, item)
				errColor := pick(item.ErrorCategory != nil && *item.ErrorCategory != "", stateScale(c, stateDanger).Fg, tok.Color.FgTertiary)
				hRow(c, tok.Density.Tight, func() {
					ui.Text(c, errText).TextColor(errColor).Grow(1).MinWidth(0).SingleLine().Selectable()
					components.Icon(c, remixicon.ChevronRight).Size(14, 14).Shrink(0).TextColor(tok.Color.FgTertiary).Role(ui.RoleNone)
				})
			}
		}).Label(tableLabel)
		tbl.Height(pick(len(visibleCases) == 0, detailCasesTableHeight(c.Theme(), 0), detailCasesTableMaxHeight))
	})
	if s.casesTable.clicked || s.casesTable.submitted {
		if idx := selectedRow(&s.casesTable, len(visibleCases)); idx >= 0 {
			s.detailCaseID = visibleCases[idx].CaseId
		}
	}
}

const detailCasesTableMaxHeight float32 = 300

func detailCasesTableHeight(theme *ui.Theme, rows int) float32 {
	return min(theme.Space(8)+1+theme.Space(8)*float32(max(1, rows)), detailCasesTableMaxHeight)
}

func progressHeadline(p *core.RunProgress) string {
	label := l10n.TRf("dashboard.run.cases_progress", "done", p.Done, "total", progressTotal(p.Total))
	if phase := emptyText(p.Phase); phase != "" {
		return stateLabel(phase) + " · " + label
	}
	return label
}

func caseQuality(item core.CaseProgress) string { return caseQualityFor(nil, item) }

func caseQualityFor(c *ui.Context, item core.CaseProgress) string {
	if item.QualityState == nil || *item.QualityState == "" {
		return "—"
	}
	return reportQualityFor(c, item.QualityState)
}

func caseErrorCategoryFor(_ *ui.Context, item core.CaseProgress) string {
	return optionalTextFor(nil, item.ErrorCategory)
}

func optionalText(value *string) string { return optionalTextFor(nil, value) }

func optionalTextFor(_ *ui.Context, value *string) string {
	if value == nil || *value == "" {
		return "—"
	}
	return *value
}
