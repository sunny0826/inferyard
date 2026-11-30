package pages

import (
	"fmt"

	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/components"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/icons/reicon"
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
		return reicon.Activity
	case stateSuccess:
		return reicon.CircleCheck
	case stateDanger:
		return reicon.CircleAlert
	case stateWarning:
		return reicon.TriangleAlert
	default:
		return reicon.FileText
	}
}

func (s *viewState) detailView(c *ui.Context) {
	tok := tokens(c)
	if s.remoteView() {
		s.refreshRemoteViewedDetail()
	}
	s.subpageHeader(c, tr(c, "detail.title"))
	if s.detailError != nil {
		errorRecoveryBanner(c, s.detailError, func() {
			refreshIconButton(c, tr(c, "detail.retry_load"), false).OnClick(func() { s.selectTask(s.detailID) })
		})
		if s.detail == nil {
			return
		}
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
	t := d.Task
	kind := runTaskStateKind(t)
	scale := stateScale(c, kind)
	active := !terminal(t.State) && t.State != "cancelling" && !t.Queued
	var cancelConfirmed bool
	applyMaterial(c, ui.Column(c.Key("detail-task-card")).FillWidth().MinWidth(0).Gap(tok.Density.CardGap).Padding(tok.Card.Padding), materialCard).Children(func() {
		ui.Row(c).FillWidth().Wrap().AlignItems(ui.Center).Gap(tok.Density.Stack).Children(func() {
			ui.Box(c).Size(36, 36).Radius(tok.Radius.Inset).Shrink(0).
				Background(scale.SubtleBg).Border(1, scale.Border).
				AlignItems(ui.Center).Justify(ui.Center).Children(func() {
				components.Icon(c, runTaskIcon(kind)).Size(17, 17).TextColor(semanticAccentColor(c, scale))
			})
			ui.Column(c).Grow(1).MinWidth(180).Gap(2).Children(func() {
				ui.Row(c).Wrap().AlignItems(ui.Center).Gap(tok.Density.Row).Children(func() {
					heading(c, text(t.Bundle), 2)
					locLabel := taskLabelFor(contextLocale(c), t)
					if active {
						pill := ui.Row(c).Shrink(0).AlignItems(ui.Center).Gap(tok.Density.Tight).
							Padding(tok.Density.Tight, tok.Density.Row).Radius(tok.Radius.Full).
							Background(scale.SubtleBg).Label(locLabel)
						if c.Preferences().HighContrast {
							pill.Background(tok.Color.Surface).Border(1, scale.Border)
						}
						pill.Children(func() {
							ambientLifecycleDot(c, scale, true)
							ui.Text(c, locLabel).FontSize(c.Theme().Rem(.86)).FontFeatures("tnum").TextColor(scale.Fg).SingleLine()
						})
					} else {
						inlineBadge(c, locLabel, kind, badgeOptions{Size: sizeSM, Style: badgeSoft})
					}
				})
				ui.Text(c, t.TaskId).FontSize(tok.Type.Caption).FontFeatures("tnum").TextColor(tok.Color.FgSecondary).SingleLine().Selectable()
			})
			wholeRound := !s.remoteView() && s.task.stage != ""
			cancelOption := destructiveOption{
				kind: destructiveCancelRun, id: t.TaskId, label: tr(c, "detail.cancel.label"), confirmLabel: tr(c, "detail.cancel.confirm"),
				prompt:   cancelRunPrompt(wholeRound),
				disabled: (s.remoteView() && !s.activeNodeOnline()) || (s.busy && s.task.stage == "") || terminal(t.State) || t.State == "cancelling",
			}
			if wholeRound {
				cancelConfirmed = s.dangerIconDestructiveDialog(c, reicon.Square, cancelOption)
			} else {
				cancelConfirmed = s.dangerIconDestructiveAction(c, reicon.Square, cancelOption)
			}
		})
		runPathRaw := emptyText(t.RunPath)
		applyMaterial(c, ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(tok.Density.Row).
			Padding(tok.Density.Row, tok.Density.Stack), materialSunken).Children(func() {
			components.Icon(c, reicon.Folder).Size(14, 14).TextColor(tok.Color.FgSecondary).Shrink(0)
			dispPath := text(t.RunPath)
			if runPathRaw != "" {
				dispPath = runPathRaw
			}
			disp := trf(c, "detail.run_dir", "path", dispPath)
			pathEl := ui.Text(c, disp).
				FontSize(tok.Type.Caption).TextColor(tok.Color.FgSecondary).Grow(1).MinWidth(0).SingleLine().TruncateMiddle().Selectable()
			if runPathRaw != "" {
				studioTooltipIfTruncated(c, pathEl, disp, runPathRaw, tok.Type.Caption, false)
			}
		})
		errorView(c, t.Error)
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
	s.resourceViewFor(c, d.Task.TaskId, d.Resources)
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
	s.resourceViewFor(c, d.Task.TaskId, d.Resources)
	s.detailCaseDrawer(c, d)
}

func (s *viewState) inlineDetailCasesCard(c *ui.Context, d *core.RunTaskDetail) {
	tok := tokens(c)
	isRunning := !terminal(d.Task.State) && d.Task.State != "cancelling"
	applyMaterial(c, ui.Column(c.Key("inline-detail-cases-card-"+d.Task.TaskId)).FillWidth().MinWidth(0).Gap(tok.Density.CardGap).Padding(tok.Card.Padding), materialCard).Children(func() {
		ui.Row(c).FillWidth().Wrap().AlignItems(ui.Center).Gap(tok.Density.Row).Children(func() {
			heading(c, tr(c, "detail.live_progress_card"), 2)
			ui.Box(c).Grow(1)
			if d.Progress != nil {
				passCount, failCount := countCaseOutcomes(d.Progress.Cases)
				if passCount > 0 {
					passKey := "pass"
					inlineBadge(c, fmt.Sprintf("%s %d", reportQualityFor(c, &passKey), passCount), stateSuccess, badgeOptions{Size: sizeSM, Style: badgeSoft})
				}
				if failCount > 0 {
					inlineBadge(c, fmt.Sprintf("%s %d", stateLabelFor(contextLocale(c), "failed"), failCount), stateDanger, badgeOptions{Size: sizeSM, Style: badgeSoft})
				}
			}
		})
		if runPathRaw := emptyText(d.Task.RunPath); runPathRaw != "" {
			applyMaterial(c, ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(tok.Density.Row).
				Padding(tok.Density.Row, tok.Density.Stack), materialSunken).Children(func() {
				components.Icon(c, reicon.Folder).Size(14, 14).TextColor(tok.Color.FgSecondary).Shrink(0)
				disp := trf(c, "detail.run_dir", "path", runPathRaw)
				pathEl := ui.Text(c, disp).
					FontSize(tok.Type.Caption).TextColor(tok.Color.FgSecondary).Grow(1).MinWidth(0).SingleLine().TruncateMiddle().Selectable()
				studioTooltipIfTruncated(c, pathEl, disp, runPathRaw, tok.Type.Caption, false)
			})
		}
		if d.Progress == nil {
			ui.Row(c.Key("inline-detail-waiting-" + d.Task.TaskId)).FillWidth().Wrap().AlignItems(ui.Center).Gap(tok.Density.Row).Children(func() {
				ambientLifecycleDot(c, tok.Color.Active, isRunning)
				ui.Text(c, tr(c, "detail.waiting_progress")).FontSize(tok.Type.Caption).TextColor(tok.Color.FgSecondary)
			})
			return
		}
		s.detailCasesTable(c, d.Progress)
	})
}

func (s *viewState) detailProgressCard(c *ui.Context, d *core.RunTaskDetail) {
	tok := tokens(c)
	elapsed := ""
	if !terminal(d.Task.State) && d.Task.State != "cancelling" && !d.Task.AwaitingService {
		elapsed = s.formatTaskElapsed(c, emptyText(d.Task.StartedAt))
	}
	applyMaterial(c, ui.Column(c.Key("detail-progress-card-"+d.Task.TaskId)).FillWidth().MinWidth(0).Gap(tok.Density.CardGap).Padding(tok.Card.Padding), materialCard).Children(func() {
		ui.Row(c).FillWidth().Wrap().AlignItems(ui.Center).Gap(tok.Density.Row).Children(func() {
			heading(c, tr(c, "detail.live_progress_card"), 2)
			ui.Box(c).Grow(1)
			if elapsed != "" {
				applyMaterial(c, ui.Row(c).AlignItems(ui.Center).Gap(tok.Density.Tight).
					Padding(tok.Density.Hairline, tok.Density.Row), materialSunken).Children(func() {
					components.Icon(c, reicon.Clock).Size(12, 12).TextColor(tok.Color.FgSecondary)
					ui.Text(c, elapsed).FontSize(tok.Type.Caption).FontFeatures("tnum").TextColor(tok.Color.FgPrimary).SingleLine()
				})
			}
		})
		s.detailProgress(c, d)
	})
}

func (s *viewState) detailProgress(c *ui.Context, d *core.RunTaskDetail) {
	tok := tokens(c)
	p := d.Progress
	isRunning := !terminal(d.Task.State) && d.Task.State != "cancelling"
	if p == nil {
		ui.Row(c.Key("detail-waiting-elapsed-" + d.Task.TaskId)).FillWidth().Wrap().AlignItems(ui.Center).Gap(tok.Density.Row).Children(func() {
			ambientLifecycleDot(c, tok.Color.Active, isRunning)
			ui.Text(c, tr(c, "detail.waiting_progress")).FontSize(tok.Type.Caption).TextColor(tok.Color.FgSecondary)
		})
		progressBar(c, -1, tr(c, "detail.progress_bar_label")).Height(10)
		return
	}
	headline := progressHeadline(p)
	val := progressValue(p.Done, p.Total)
	ui.Row(c.Key("detail-elapsed-" + d.Task.TaskId)).FillWidth().Wrap().AlignItems(ui.Center).Gap(tok.Density.Row).Children(func() {
		ui.Text(c, headline).Bold().FontSize(tok.Type.Section).FontFeatures("tnum")
		ui.Box(c).Grow(1)
		if val >= 0 {
			pctColor := stateColor(c, stateActive)
			if val >= 1 {
				pctColor = stateColor(c, stateSuccess)
			}
			ui.Text(c, fmt.Sprintf("%.1f%%", val*100)).Bold().FontSize(tok.Type.Metric).FontFeatures("tnum").TextColor(pctColor)
		}
	})
	progressBar(c, val, tr(c, "detail.progress_bar_label")).Height(10)

	passCount, failCount := countCaseOutcomes(p.Cases)
	applyMaterial(c, ui.Row(c).FillWidth().Wrap().AlignItems(ui.Center).Gap(tok.Density.Row).
		Padding(tok.Density.Row, tok.Density.Stack), materialSunken).Children(func() {
		if isRunning {
			ambientLifecycleDot(c, tok.Color.Active, true)
		} else {
			components.Icon(c, reicon.Play).Size(13, 13).TextColor(tok.Color.FgTertiary)
		}
		ui.Text(c, trf(c, "detail.current_case", "case_id", text(p.CurrentCaseId))).
			FontSize(tok.Type.Caption).FontFeatures("tnum").TextColor(tok.Color.FgPrimary).Grow(1).MinWidth(0).SingleLine()
		if passCount > 0 {
			passKey := "pass"
			inlineBadge(c, fmt.Sprintf("%s %d", reportQualityFor(c, &passKey), passCount), stateSuccess, badgeOptions{Size: sizeSM, Style: badgeSoft})
		}
		if failCount > 0 {
			inlineBadge(c, fmt.Sprintf("%s %d", stateLabelFor(contextLocale(c), "failed"), failCount), stateDanger, badgeOptions{Size: sizeSM, Style: badgeSoft})
		}
	})

	s.detailCasesTable(c, p)
}
