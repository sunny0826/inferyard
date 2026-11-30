package pages

import (
	"fmt"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/components"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/icons/reicon"
	"inferyard/studio/internal/l10n"
)

func sweepStateKind(state string) stateKind {
	switch state {
	case core.SweepStateRunning:
		return stateActive
	case core.SweepStateCompleted:
		return stateSuccess
	case core.SweepStateInterrupted:
		return stateWarning
	case core.SweepStateCancelled:
		return stateNeutral
	default:
		return stateNeutral
	}
}

func sweepItemStateKind(status string) stateKind {
	switch status {
	case core.SweepItemRunning:
		return stateActive
	case core.SweepItemDone:
		return stateSuccess
	case core.SweepItemFailed:
		return stateDanger
	case core.SweepItemExcluded, core.SweepItemSkipped:
		return stateWarning
	default:
		return stateNeutral
	}
}

func sweepStateLabel(state string) string {
	return l10n.TR("sweep.state." + state)
}

func sweepItemStatusLabel(status string) string {
	return l10n.TR("sweep.item.status." + status)
}

// sweepResultView renders the live progress and final result page for an opened sweep batch.
func (s *viewState) sweepResultView(c *ui.Context) {
	t := tokens(c)
	r := s.sweepResultUI()
	rec, ok := s.findSweepRecord(r.openedID)
	if !ok {
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
			if outlineIconButton(c, reicon.ArrowLeft, tr(c, "benchmarks.tab.tasks")).Clicked() {
				s.closeSweep()
			}
			ui.Text(c, tr(c, "sweep.result.not_found")).FontSize(t.Type.Body).TextColor(t.Color.FgSecondary)
		})
		return
	}

	studioTooltipGroup(c, ui.Row(c).FillWidth().Wrap().AlignItems(ui.Center).Gap(t.Density.Row), func() {
		if outlineIconButton(c, reicon.ArrowLeft, tr(c, "benchmarks.tab.tasks")).Clicked() {
			s.closeSweep()
		}
		s.header(c, rec.Base.Model+" · "+rec.Base.Engine)
		inlineBadge(c, tr(c, "sweep.tab"), stateNeutral, badgeOptions{Size: sizeSM, Style: badgeOutline})
		inlineBadge(c, sweepStateLabel(rec.State), sweepStateKind(rec.State), badgeOptions{Size: sizeSM, Style: badgeDot})
		ui.Box(c).Grow(1)
		switch rec.State {
		case core.SweepStateRunning:
			cancelling := r.cancellingID == rec.ID
			if outlineIconButton(c, reicon.Square, tr(c, "sweep.action.cancel")).Disabled(cancelling || s.busy).Clicked() {
				s.cancelSweep(rec.ID)
			}
		case core.SweepStateInterrupted:
			if primaryIconButton(c, reicon.Play, tr(c, "sweep.action.continue")).Disabled(s.busy || s.activeSweepID() != "").Clicked() {
				s.continueSweep(rec.ID, false)
			}
		}
	})

	if r.continueConfirmID == rec.ID && len(r.continueConfirmServices) > 0 {
		noticeBanner(c, noticeBannerOptions{
			Kind:    stateWarning,
			Size:    bannerCompact,
			Message: trf(c, "sweep.confirm.services", "services", strings.Join(r.continueConfirmServices, ", ")),
			Actions: func() {
				if outlineButton(c, tr(c, "common.cancel")).Clicked() {
					r.continueConfirmID = ""
					r.continueConfirmServices = nil
				}
				if primaryButton(c, tr(c, "sweep.confirm.stop_and_continue")).Disabled(s.busy).Clicked() {
					s.continueSweep(rec.ID, true)
				}
			},
		})
	}

	s.renderSweepSummaryCard(c, rec)
	s.renderSweepItemsSection(c, rec)
}

func (s *viewState) renderSweepSummaryCard(c *ui.Context, rec core.SweepRecord) {
	t := tokens(c)
	done, failed, excluded, skipped, active := sweepProgressCounts(rec)
	total := len(rec.Items)
	finished := done + failed + excluded + skipped

	card(c, trf(c, "sweep.result.summary_title", "id", sweepShortID(rec.ID)), func() {
		ui.Row(c).FillWidth().Wrap().AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
			components.Icon(c, reicon.Cpu).Size(14, 14).TextColor(t.Color.FgSecondary)
			ui.Text(c, sweepHardwareSummary(rec.Hardware)).FontSize(t.Type.Caption).FontFeatures("tnum").TextColor(t.Color.FgPrimary).Grow(1).MinWidth(0)
		})
		meta := []string{
			trf(c, "sweep.result.floor", "tps", fmt.Sprintf("%.1f", rec.SpeedFloorTPS)),
			trf(c, "sweep.bundle.summary", "bundle", rec.Bundle),
			trf(c, "sweep.result.counts", "done", done, "total", total, "failed", failed, "excluded", excluded),
			trf(c, "sweep.result.elapsed", "duration", sweepElapsedText(rec, time.Now)),
		}
		if rec.ReasoningMode != "" {
			meta = append(meta, trf(c, "dashboard.exec.thinking_badge", "state", reasoningModeSummaryLabel(rec.ReasoningMode)))
		}
		ui.Text(c, strings.Join(meta, " · ")).FontSize(t.Type.Caption).FontFeatures("tnum").TextColor(t.Color.FgSecondary)
		if rec.State == core.SweepStateRunning && total > 0 {
			ratio := float64(finished) / float64(total)
			progressBar(c, ratio, trf(c, "sweep.result.progress", "finished", finished, "total", total, "remaining", active))
		}
	})
}

func (s *viewState) renderSweepItemsSection(c *ui.Context, rec core.SweepRecord) {
	t := tokens(c)
	r := s.sweepResultUI()
	isWin := strings.EqualFold(rec.Hardware.OS, "windows")

	section(c, tr(c, "sweep.result.items_title"), func() {
		for _, it := range rec.Items {
			item := it
			cardEl, _ := compactCard(c, ui.Column(c.Key(fmt.Sprintf("sweep-item-%s-%d", rec.ID, item.Index))).FillWidth().Gap(t.Density.Tight), t.Density.Row)
			cardEl.Children(func() {
				s.renderSweepItemHeader(c, rec, item)
				s.renderSweepItemMetricsAndDetail(c, rec, item)
				s.renderSweepItemActions(c, rec, item, r, isWin)
				if r.saveItemIndex == item.Index {
					s.renderSweepSavePresetForm(c, rec, item, r)
				}
			})
		}
	})
}

func (s *viewState) renderSweepItemHeader(c *ui.Context, rec core.SweepRecord, item core.SweepItem) {
	t := tokens(c)
	var paramParts []string
	for _, axis := range rec.Axes {
		val := item.Values[axis.Field]
		paramParts = append(paramParts, fmt.Sprintf("%s: %s", sweepAxisLabel(axis.Field), sweepValueSummary(axis.Field, val)))
	}
	title := fmt.Sprintf("#%d", item.Index+1)
	if len(paramParts) > 0 {
		title += " · " + strings.Join(paramParts, " · ")
	}
	ui.Row(c).FillWidth().Wrap().AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
		ui.Text(c, title).Bold().FontSize(t.Type.Body).FontFeatures("tnum").TextColor(t.Color.FgPrimary).Grow(1).MinWidth(0)
		if item.Exclusivity == core.ExclusivityExternal {
			inlineBadge(c, tr(c, "sweep.result.interfered"), stateWarning, badgeOptions{Size: sizeSM})
		}
		if item.Status == core.SweepItemDone && item.Metrics != nil && item.Metrics.DecodeTokensPerSecond != nil && *item.Metrics.DecodeTokensPerSecond < rec.SpeedFloorTPS {
			inlineBadge(c, tr(c, "sweep.result.below_floor"), stateWarning, badgeOptions{Size: sizeSM, Style: badgeOutline})
		}
		inlineBadge(c, sweepItemStatusLabel(item.Status), sweepItemStateKind(item.Status), badgeOptions{Size: sizeSM, Style: badgeDot})
	})
}

func (s *viewState) renderSweepItemMetricsAndDetail(c *ui.Context, rec core.SweepRecord, item core.SweepItem) {
	t := tokens(c)
	if item.Status == core.SweepItemDone || item.Metrics != nil {
		metricsLine := strings.Join([]string{
			trf(c, "sweep.metric.pass_rate", "value", formatSweepPassRate(item.Metrics)),
			trf(c, "sweep.metric.decode_speed", "value", formatSweepDecodeSpeed(item.Metrics)),
			trf(c, "sweep.metric.peak_memory", "value", formatSweepPeakMemory(item.Metrics)),
		}, " · ")
		ui.Text(c, metricsLine).FontSize(t.Type.Caption).FontFeatures("tnum").TextColor(t.Color.FgSecondary)
	}
	if item.Status == core.SweepItemExcluded && item.Reason != "" {
		detail := sweepExcludeLabel(item.Reason)
		if item.EstimatedGB != nil && item.AvailableGB != nil {
			est, avail := formatSweepMemoryPair(*item.EstimatedGB, *item.AvailableGB)
			detail += " · " + trf(c, "sweep.preview.memory", "estimated", est, "available", avail)
		}
		ui.Text(c, detail).FontSize(t.Type.Caption).FontFeatures("tnum").TextColor(t.Color.FgSecondary)
	}
	if item.Status == core.SweepItemFailed && item.Error != nil {
		msg := item.Error.Message
		if msg == "" {
			msg = human(item.Error.Code)
		}
		ui.Text(c, msg).FontSize(t.Type.Caption).TextColor(stateColor(c, stateDanger))
	}
}

func (s *viewState) renderSweepItemActions(c *ui.Context, rec core.SweepRecord, item core.SweepItem, r *sweepResultState, isWin bool) {
	t := tokens(c)
	hasCmd := len(item.Command) > 0
	hasLog := len(item.LogTail) > 0
	hasReport := item.ReportPath != ""
	canSave := item.Status == core.SweepItemDone
	if !hasCmd && !hasLog && !hasReport && !canSave {
		return
	}
	cmdExpanded := r.expandedCmd[item.Index]
	logExpanded := r.expandedLog[item.Index]
	ui.Row(c).FillWidth().Wrap().AlignItems(ui.Center).Gap(t.Density.Tight).Children(func() {
		if hasCmd {
			label := tr(c, "sweep.action.show_command")
			if cmdExpanded {
				label = tr(c, "sweep.action.hide_command")
			}
			if outlineButton(c, label).Clicked() {
				r.expandedCmd[item.Index] = !cmdExpanded
			}
		}
		if hasLog {
			label := tr(c, "sweep.action.show_log")
			if logExpanded {
				label = tr(c, "sweep.action.hide_log")
			}
			if outlineButton(c, label).Clicked() {
				r.expandedLog[item.Index] = !logExpanded
			}
		}
		if hasReport {
			if outlineIconButton(c, reicon.Eye, tr(c, "sweep.action.view_report")).Clicked() {
				s.openReport(item.ReportPath)
			}
		}
		if canSave {
			if outlineIconButton(c, reicon.Plus, tr(c, "sweep.action.save_preset")).Clicked() {
				if r.saveItemIndex == item.Index {
					r.saveItemIndex = -1
				} else {
					r.saveItemIndex = item.Index
					r.saveNameDraft = sweepDefaultPresetName(rec.ID)
					r.saveConfirmOverwrite = false
					r.saveError = ""
				}
			}
		}
	})
	if hasCmd && r.expandedCmd[item.Index] {
		cmdLine := formatShellCommand(item.Command, isWin)
		applyMaterial(c, ui.Row(c.Key(fmt.Sprintf("sweep-cmd-%d", item.Index))).FillWidth().AlignItems(ui.Center).Gap(t.Density.Row).Padding(t.Density.Tight, t.Density.Row), materialSunken).Children(func() {
			ui.Text(c, cmdLine).FontSize(t.Type.Caption).FontFeatures("tnum").TextColor(t.Color.FgPrimary).Selectable().Grow(1).MinWidth(0)
			if iconButton(c, reicon.Copy, tr(c, "services.params.cmd_copy"), components.IconButtonCompact).Clicked() {
				if s.preview != nil {
					s.enqueueStatusToast(tr(c, "services.usage.toast.copied_preview"))
				} else {
					c.WriteClipboardThen(cmdLine, func(err error) {
						if err != nil {
							s.enqueueStatusToast(l10n.TR("services.usage.toast.copy_failed"))
							return
						}
						s.enqueueStatusToast(l10n.TR("services.usage.toast.copied"))
					})
				}
			}
		})
	}
	if hasLog && r.expandedLog[item.Index] {
		applyMaterial(c, ui.Column(c.Key(fmt.Sprintf("sweep-log-%d", item.Index))).FillWidth().Padding(t.Density.Tight, t.Density.Row), materialSunken).Children(func() {
			ui.Text(c, strings.Join(item.LogTail, "\n")).FontSize(t.Type.Caption).TextColor(t.Color.FgSecondary).Selectable()
		})
	}
}

func (s *viewState) renderSweepSavePresetForm(c *ui.Context, rec core.SweepRecord, item core.SweepItem, r *sweepResultState) {
	t := tokens(c)
	applyMaterial(c, ui.Column(c.Key(fmt.Sprintf("sweep-save-preset-%d", item.Index))).FillWidth().Gap(t.Density.Tight).Padding(t.Density.Row, t.Density.Stack), materialSunken).Children(func() {
		prevDraft := r.saveNameDraft
		monoField(c, tr(c, "sweep.preset.name_label"), "", sweepDefaultPresetName(rec.ID), r.saveError, &r.saveNameDraft)
		if r.saveNameDraft != prevDraft {
			r.saveConfirmOverwrite = false
			r.saveError = ""
		}
		trimmed := strings.TrimSpace(r.saveNameDraft)
		exists := trimmed != "" && s.sweepPresetExists(rec.NodeID, item.Request.Model, item.Request.Engine, trimmed)
		if exists && r.saveConfirmOverwrite {
			noticeBanner(c, noticeBannerOptions{Kind: stateWarning, Size: bannerCompact, Message: trf(c, "sweep.preset.overwrite_prompt", "name", trimmed)})
		}
		ui.Row(c).FillWidth().Justify(ui.End).AlignItems(ui.Center).Gap(t.Density.Tight).Children(func() {
			if outlineButton(c, tr(c, "common.cancel")).Clicked() {
				r.saveItemIndex = -1
				r.saveConfirmOverwrite = false
				r.saveError = ""
			}
			btnLabel := tr(c, "sweep.preset.save_button")
			if exists && r.saveConfirmOverwrite {
				btnLabel = tr(c, "sweep.preset.confirm_overwrite")
			}
			if primaryButton(c, btnLabel).Disabled(trimmed == "").Clicked() {
				saved, needConfirm, errMsg := s.saveSweepItemAsPreset(rec, item, r.saveNameDraft, r.saveConfirmOverwrite)
				switch {
				case saved:
					r.saveItemIndex = -1
					r.saveConfirmOverwrite = false
					r.saveError = ""
				case needConfirm:
					r.saveConfirmOverwrite = true
					r.saveError = ""
				default:
					r.saveError = errMsg
				}
			}
		})
	})
}

// renderSweepListRow renders one sweep batch row inside the Benchmarks list.
func (s *viewState) renderSweepListRow(c *ui.Context, rec core.SweepRecord) {
	t := tokens(c)
	done, failed, excluded, skipped, _ := sweepProgressCounts(rec)
	total := len(rec.Items)
	finished := done + failed + excluded + skipped
	recCopy := rec
	title := rec.Base.Model + " · " + rec.Base.Engine
	sub := trf(c, "sweep.list.subtitle", "done", done, "total", total, "elapsed", sweepElapsedText(rec, time.Now))
	cardEl, rowR := compactCard(c, ui.Column(c.Key("bench-sweep-"+rec.ID)).FillWidth(), t.Density.Tight)
	iconR := concentricRadius(rowR, t.Density.Row)
	cardEl.Children(func() {
		listRow(c, listRowOptions{
			Radius:    rowR,
			BoldTitle: true,
			Leading:   func() { engineIconBox(c, s.engineIconHint(recCopy.Base.Engine), 32, iconR) },
			Title:     title,
			Subtitle:  sub,
			Trailing: func() {
				ui.Row(c).AlignItems(ui.Center).Gap(t.Density.Tight).Children(func() {
					inlineBadge(c, tr(c, "sweep.tab"), stateNeutral, badgeOptions{Size: sizeSM, Style: badgeOutline})
					inlineBadge(c, sweepStateLabel(recCopy.State), sweepStateKind(recCopy.State), badgeOptions{Size: sizeSM, Style: badgeDot})
					if recCopy.State == core.SweepStateInterrupted {
						if outlineIconButton(c, reicon.Play, tr(c, "sweep.action.continue")).Disabled(s.busy || s.activeSweepID() != "").Clicked() {
							s.continueSweep(recCopy.ID, false)
						}
					}
				})
			},
			OnClick: func() { s.openSweep(recCopy.ID) },
		})
		if recCopy.State == core.SweepStateRunning && total > 0 {
			ui.Box(c).FillWidth().Padding(0, t.Density.Stack, t.Density.Tight, t.Density.Stack).Children(func() {
				progressBar(c, float64(finished)/float64(total), title).Height(4)
			})
		}
	})
}

func (s *viewState) renderInterruptedSweepsSection(c *ui.Context) {
	var interrupted []core.SweepRecord
	for _, rec := range s.sweeps {
		if rec.State == core.SweepStateInterrupted {
			interrupted = append(interrupted, rec)
		}
	}
	if len(interrupted) == 0 {
		return
	}
	section(c, tr(c, "sweep.list.interrupted_group"), func() {
		for _, rec := range interrupted {
			s.renderSweepListRow(c, rec)
		}
	})
}
