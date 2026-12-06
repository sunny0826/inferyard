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

func runTaskIcon(kind stateKind) func() *ui.SVG {
	switch kind {
	case stateActive:
		return remixicon.Activity
	case stateSuccess:
		return remixicon.CircleCheck
	case stateDanger:
		return remixicon.CircleAlert
	case stateWarning:
		return remixicon.TriangleAlert
	default:
		return remixicon.FileText
	}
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
		ui.Row(c).FillWidth().Wrap().AlignItems(ui.Center).Gap(tok.Density.Stack).Children(func() {
			ui.Box(c).Size(36, 36).Radius(tok.Radius.Inset).Shrink(0).
				Background(scale.SubtleBg).Border(1, scale.Border).
				AlignItems(ui.Center).Justify(ui.Center).Children(func() {
				if active {
					dotMatrix(c, dotMatrixOptions{
						Key:        "detail-task-active-" + t.TaskId,
						Pattern:    dots.PatternEqualizer,
						Lattice:    dots.LatticeRounded,
						Size:       20,
						Grid:       5,
						Color:      semanticAccentColor(c, scale),
						Decorative: true,
					})
				} else {
					components.Icon(c, runTaskIcon(kind)).Size(17, 17).TextColor(semanticAccentColor(c, scale))
				}
			})
			ui.Column(c).Grow(1).MinWidth(180).Gap(2).Children(func() {
				ui.Row(c).Wrap().AlignItems(ui.Center).Gap(tok.Density.Row).Children(func() {
					heading(c, benchmarkTaskTitle(c, t), 2)
					locLabel := taskLabelFor(contextLocale(c), t)
					pill := ui.Row(c).Shrink(0).AlignSelf(ui.Center).AlignItems(ui.Center).Gap(tok.Density.Tight).
						Padding(tok.Density.Tight, tok.Density.Row).Radius(tok.Radius.Full).
						Background(scale.SubtleBg).Border(1, ui.Color{}).Label(locLabel)
					if c.Preferences().HighContrast {
						pill.Background(tok.Color.Surface).Border(1, scale.Border)
					}
					pill.Children(func() {
						ui.Box(c).Size(10, 10).Shrink(0).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
							staticStatusDot(c, scale.Solid)
						})
						ui.Text(c, locLabel).FontSize(c.Theme().Rem(.86)).FontFeatures("tnum").TextColor(scale.Fg).SingleLine()
					})
				})
				ui.Text(c, t.TaskId).FontSize(tok.Type.Caption).FontFeatures("tnum").TextColor(tok.Color.FgSecondary).SingleLine().Selectable()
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
		runPathRaw := emptyText(t.RunPath)
		collapseReveal(c, "detail-run-path-"+t.TaskId, runPathRaw != "", 0, func() {
			applyMaterial(c, ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(tok.Density.Row).
				Padding(tok.Density.Row, tok.Density.Stack), materialSunken).Children(func() {
				components.Icon(c, remixicon.Folder).Size(14, 14).TextColor(tok.Color.FgSecondary).Shrink(0)
				disp := trf(c, "detail.run_dir", "path", runPathRaw)
				pathEl := ui.Text(c, disp).
					FontSize(tok.Type.Caption).TextColor(tok.Color.FgSecondary).Grow(1).MinWidth(0).SingleLine().TruncateMiddle().Selectable()
				studioTooltipIfTruncated(c, pathEl, disp, runPathRaw, tok.Type.Caption, false)
			})
		})
		collapseReveal(c, "detail-task-error-"+t.TaskId, t.Error != nil, 0, func() {
			errorView(c, t.Error)
		})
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
	return &core.RunTaskDetail{
		Task:     *task,
		Progress: s.runProgress,
	}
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
	passPrefix := reportQualityFor(c, &passKey)
	failPrefix := stateLabelFor(contextLocale(c), "failed")
	padX := t.Density.Row*2 + 2
	passMinW := tabularSampleWidth(c, fmt.Sprintf("%s %d", passPrefix, sampleMax), badgeFont, 400) + padX
	failMinW := tabularSampleWidth(c, fmt.Sprintf("%s %d", failPrefix, sampleMax), badgeFont, 400) + padX

	passKind := stateNeutral
	if passCount > 0 {
		passKind = stateSuccess
	}
	failKind := stateNeutral
	if failCount > 0 {
		failKind = stateDanger
	}
	inlineBadge(c, fmt.Sprintf("%s %d", passPrefix, passCount), passKind, badgeOptions{Size: sizeSM, Style: badgeSoft}).MinWidth(passMinW)
	inlineBadge(c, fmt.Sprintf("%s %d", failPrefix, failCount), failKind, badgeOptions{Size: sizeSM, Style: badgeSoft}).MinWidth(failMinW)
}

func (s *viewState) inlineDetailCasesCard(c *ui.Context, d *core.RunTaskDetail) {
	tok := tokens(c)
	isRunning := !terminal(d.Task.State) && d.Task.State != "cancelling"
	applyMaterial(c, ui.Column(c.Key("inline-detail-cases-card-"+d.Task.TaskId)).FillWidth().MinWidth(0).Gap(tok.Density.CardGap).Padding(tok.Card.Padding), materialCard).Children(func() {
		ui.Row(c).FillWidth().MinHeight(badgeRowMinHeight(c)).Wrap().AlignItems(ui.Center).Gap(tok.Density.Row).Children(func() {
			heading(c, tr(c, "common.loading.live_progress_title"), 2)
			ui.Box(c).Grow(1)
			if d.Progress != nil {
				passCount, failCount := countCaseOutcomes(d.Progress.Cases)
				detailOutcomeBadges(c, passCount, failCount, d.Progress.Total)
			}
		})
		runPathRaw := emptyText(d.Task.RunPath)
		collapseReveal(c, "inline-detail-run-path-"+d.Task.TaskId, runPathRaw != "", 0, func() {
			applyMaterial(c, ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(tok.Density.Row).
				Padding(tok.Density.Row, tok.Density.Stack), materialSunken).Children(func() {
				components.Icon(c, remixicon.Folder).Size(14, 14).TextColor(tok.Color.FgSecondary).Shrink(0)
				disp := trf(c, "detail.run_dir", "path", runPathRaw)
				pathEl := ui.Text(c, disp).
					FontSize(tok.Type.Caption).TextColor(tok.Color.FgSecondary).Grow(1).MinWidth(0).SingleLine().TruncateMiddle().Selectable()
				studioTooltipIfTruncated(c, pathEl, disp, runPathRaw, tok.Type.Caption, false)
			})
		})
		ui.Column(c.Key("inline-detail-progress-body-" + d.Task.TaskId)).FillWidth().MinWidth(0).
			Gap(tok.Density.CardGap).Transition(sizeHeightTransition(c)).Children(func() {
			if d.Progress == nil {
				ui.Row(c.Key("inline-detail-waiting-" + d.Task.TaskId)).FillWidth().Wrap().AlignItems(ui.Center).Gap(tok.Density.Row).Children(func() {
					ui.Box(c).Size(14, 14).Shrink(0).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
						if isRunning {
							dotLoader(c, dots.PatternPulse, 14, tok.Color.Active.Solid, "")
						} else {
							staticStatusDot(c, tok.Color.Active.Solid)
						}
					})
					prettyText(c, tr(c, "detail.waiting_progress")).FontSize(tok.Type.Caption).TextColor(tok.Color.FgSecondary)
				})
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
		ui.Row(c).FillWidth().MinHeight(badgeRowMinHeight(c)).Wrap().AlignItems(ui.Center).Gap(tok.Density.Row).Children(func() {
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
		})
		ui.Column(c.Key("detail-progress-body-" + d.Task.TaskId)).FillWidth().MinWidth(0).
			Gap(tok.Density.CardGap).Transition(sizeHeightTransition(c)).Children(func() {
			s.detailProgress(c, d)
		})
	})
}

func (s *viewState) detailProgress(c *ui.Context, d *core.RunTaskDetail) {
	tok := tokens(c)
	p := d.Progress
	isRunning := !terminal(d.Task.State) && d.Task.State != "cancelling"
	if p == nil {
		ui.Row(c.Key("detail-waiting-elapsed-" + d.Task.TaskId)).FillWidth().Wrap().AlignItems(ui.Center).Gap(tok.Density.Row).Children(func() {
			ui.Box(c).Size(14, 14).Shrink(0).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
				if isRunning {
					dotLoader(c, dots.PatternPulse, 14, tok.Color.Active.Solid, "")
				} else {
					staticStatusDot(c, tok.Color.Active.Solid)
				}
			})
			prettyText(c, tr(c, "detail.waiting_progress")).FontSize(tok.Type.Caption).TextColor(tok.Color.FgSecondary)
		})
		progressBar(c, -1, tr(c, "detail.progress_bar_label")).Height(10)
		return
	}
	headline := progressHeadline(p)
	val := progressValue(p.Done, p.Total)
	_, metricLineH := c.MeasureText(0, ui.Span{Text: "100.0%", Size: tok.Type.Metric, Weight: 700, Features: "tnum"})
	headlineMinH := max(float32(28), float32(math.Ceil(float64(metricLineH))))
	pctMinW := tabularSampleWidth(c, "100.0%", tok.Type.Metric, 700)
	ui.Row(c.Key("detail-elapsed-" + d.Task.TaskId)).FillWidth().MinHeight(headlineMinH).Wrap().AlignItems(ui.Center).Gap(tok.Density.Row).Children(func() {
		balancedText(c, headline).Bold().FontSize(tok.Type.Section).FontFeatures("tnum")
		ui.Box(c).Grow(1)
		ui.Row(c).MinWidth(pctMinW).Justify(ui.End).Shrink(0).Children(func() {
			if val >= 0 {
				pctColor := stateColor(c, stateActive)
				if val >= 1 {
					pctColor = stateColor(c, stateSuccess)
				}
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
		curCase := trf(c, "detail.current_case", "case_id", reportText(emptyText(p.CurrentCaseId)))
		curCaseEl := ui.Text(c, curCase).
			FontSize(tok.Type.Caption).FontFeatures("tnum").TextColor(tok.Color.FgPrimary).Grow(1).MinWidth(0).SingleLine()
		studioTooltipIfTruncated(c, curCaseEl, curCase, curCase, tok.Type.Caption, false)
		detailOutcomeBadges(c, passCount, failCount, p.Total)
	})

	s.detailCasesTable(c, p, isRunning)
}
