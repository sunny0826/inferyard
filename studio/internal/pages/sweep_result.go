package pages

import (
	"fmt"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/components"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/icons/remixicon"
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

func sweepStateLabel(state string) string { return l10n.TR("sweep.state." + state) }

func sweepItemStatusLabel(status string) string { return l10n.TR("sweep.item.status." + status) }

// sweepResultView renders the live progress and final result page for an opened sweep batch.
func (s *viewState) sweepResultView(c *ui.Context) {
	t := tokens(c)
	r := s.sweepResultUI()
	if r.loadError != nil {
		errorView(c, r.loadError)
		return
	}
	rec, ok := s.findSweepRecord(r.openedID)
	if !ok {
		if s.sweepsError != nil {
			errorView(c, s.sweepsError)
			return
		}
		ui.Text(c, tr(c, "sweep.result.not_found")).FontSize(t.Type.Body).TextColor(t.Color.FgSecondary)
		return
	}

	if r.continueConfirmID == rec.ID && r.continuingID != rec.ID && len(r.continueConfirmServices) > 0 {
		noticeBanner(c, noticeBannerOptions{
			Kind:    stateWarning,
			Size:    bannerCompact,
			Message: trf(c, "sweep.confirm.services", "services", strings.Join(r.continueConfirmServices, ", ")),
			Actions: func() {
				if outlineButton(c, tr(c, "common.cancel")).Clicked() {
					r.continueConfirmID = ""
					r.continueConfirmServices = nil
				}
				if primaryButton(c, tr(c, "sweep.confirm.stop_and_continue")).Disabled(s.busy || s.activeSweepID() != "" || s.sweepContinueBlocked(rec)).Clicked() {
					s.continueSweep(rec.ID, true)
				}
			},
		})
	}

	s.renderSweepSummaryCard(c, rec)
	s.renderSweepRecommendation(c, rec)
	if rec.IsCombo() {
		s.renderSweepComboTables(c, rec)
		return
	}
	s.renderSweepItemsTable(c, rec)
}

func (s *viewState) renderSweepSummaryCard(c *ui.Context, rec core.SweepRecord) {
	t := tokens(c)
	done, failed, excluded, skipped, active := sweepProgressCounts(rec)
	total := len(rec.Items)
	finished := done + failed + excluded + skipped

	card(c, trf(c, "sweep.result.summary_title", "id", sweepShortID(rec.ID)), func() {
		ui.Row(c).FillWidth().Wrap().AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
			components.Icon(c, remixicon.Cpu).Size(14, 14).TextColor(t.Color.FgSecondary)
			ui.Text(c, sweepHardwareSummary(rec.Hardware)).FontSize(t.Type.Caption).FontFeatures("tnum").TextColor(t.Color.FgPrimary).Grow(1).MinWidth(0)
		})
		meta := []string{
			trf(c, "sweep.result.floor", "tps", reportDecimal(rec.SpeedFloorTPS)),
			trf(c, "sweep.bundle.summary", "bundle", rec.Bundle),
			trf(c, "sweep.result.counts", "done", done, "total", total, "failed", failed, "excluded", excluded),
			trf(c, "sweep.result.elapsed", "duration", sweepElapsedText(rec, time.Now)),
		}
		if rec.ReasoningMode != "" {
			meta = append(meta, trf(c, "dashboard.exec.thinking_badge", "state", reasoningModeSummaryLabel(rec.ReasoningMode)))
		}
		ui.Text(c, strings.Join(meta, " · ")).FontSize(t.Type.Caption).FontFeatures("tnum").TextColor(t.Color.FgSecondary)
		if rec.State == core.SweepStateRunning && total > 0 {
			progressBar(c, float64(finished)/float64(total), trf(c, "sweep.result.progress", "finished", finished, "total", total, "remaining", active))
		}
	})
}

func sweepTableColumns(rec core.SweepRecord) []ui.TableColumn {
	cols := make([]ui.TableColumn, 0, len(rec.Axes)+5)
	cols = append(cols, ui.TableColumn{Title: "#", Width: 44})
	for _, axis := range rec.Axes {
		cols = append(cols, ui.TableColumn{Title: sweepAxisLabel(axis.Field), Width: 112})
	}
	return append(cols, sweepMetricColumns(rec)...)
}

func sweepMetricColumns(rec core.SweepRecord) []ui.TableColumn {
	return []ui.TableColumn{
		{Title: l10n.TR("sweep.table.col.status"), Width: 180},
		{Title: sweepSpeedTitle(core.SweepDisplayMetric(rec)), Width: 112},
		{Title: l10n.TR("sweep.table.col.pass_rate"), Width: 120},
		{Title: l10n.TR("sweep.table.col.peak_memory"), Width: 104},
	}
}

func (s *viewState) renderSweepItemsTable(c *ui.Context, rec core.SweepRecord) {
	t := tokens(c)
	axisCount := len(rec.Axes)
	s.renderSweepTable(c, rec, tr(c, "sweep.result.items_title"), rec.Items, sweepTableColumns(rec), &s.sweepResultUI().table, func(it core.SweepItem, col int) {
		switch {
		case col == 0:
			ui.Text(c, fmt.Sprintf("#%d", it.Index+1)).FontSize(t.Type.Caption).FontFeatures("tnum").TextColor(t.Color.FgSecondary)
		case col <= axisCount:
			axis := rec.Axes[col-1]
			ui.Text(c, sweepValueSummary(axis.Field, it.Values[axis.Field])).FontSize(t.Type.Caption).FontFeatures("tnum").TextColor(t.Color.FgPrimary)
		default:
			s.renderSweepMetricCell(c, rec, it, col-axisCount-1)
		}
	})
}

// renderSweepMetricCell draws the shared status / speed / pass-rate / memory columns, numbered from 0.
func (s *viewState) renderSweepMetricCell(c *ui.Context, rec core.SweepRecord, it core.SweepItem, col int) {
	t := tokens(c)
	switch col {
	case 0:
		ui.Row(c).AlignItems(ui.Center).Gap(t.Density.Tight).Children(func() {
			inlineBadge(c, sweepItemStatusLabel(it.Status), sweepItemStateKind(it.Status), badgeOptions{Size: sizeSM, Style: badgeDot})
			if it.Exclusivity == core.ExclusivityExternal {
				inlineBadge(c, tr(c, "sweep.result.interfered"), stateWarning, badgeOptions{Size: sizeSM})
			}
			if core.SweepUnranked(it, core.SweepDisplayMetric(rec)) {
				inlineBadge(c, tr(c, "sweep.result.unranked"), stateNeutral, badgeOptions{Size: sizeSM, Style: badgeOutline})
			} else if sweepBelowFloor(rec, it) {
				inlineBadge(c, tr(c, "sweep.result.below_floor"), stateWarning, badgeOptions{Size: sizeSM, Style: badgeOutline})
			}
		})
	case 1:
		ui.Text(c, formatSweepSpeed(it.Metrics, core.SweepDisplayMetric(rec))).FontSize(t.Type.Caption).FontFeatures("tnum").TextColor(t.Color.FgPrimary)
	case 2:
		ui.Text(c, formatSweepPassRate(it.Metrics)).FontSize(t.Type.Caption).FontFeatures("tnum").TextColor(t.Color.FgPrimary)
	case 3:
		ui.Text(c, formatSweepPeakMemory(it.Metrics)).FontSize(t.Type.Caption).FontFeatures("tnum").TextColor(t.Color.FgPrimary)
	}
}

func sweepBelowFloor(rec core.SweepRecord, it core.SweepItem) bool {
	speed := core.SweepSpeedTPS(it.Metrics, core.SweepDisplayMetric(rec))
	return it.Status == core.SweepItemDone && speed != nil && *speed < rec.SpeedFloorTPS
}

// renderSweepTable shows items with a selectable row and the selected item's detail card below.
func (s *viewState) renderSweepTable(c *ui.Context, rec core.SweepRecord, title string, items []core.SweepItem, cols []ui.TableColumn, table *pageTableState, cell func(core.SweepItem, int)) {
	r := s.sweepResultUI()
	section(c, title, func() {
		selectableTable(table, func(i int) any { return items[i].Index }, func(i int) string { return fmt.Sprintf("#%d", items[i].Index+1) })
		pageTable(c, table, title, cols, len(items), func(row, col int) { cell(items[row], col) })
		if len(items) == 0 {
			return
		}
		sel := 0
		if table.Selected != nil && *table.Selected >= 0 && *table.Selected < len(items) {
			sel = *table.Selected
		}
		s.renderSweepItemDetail(c, rec, items[sel], r)
	})
}

func (s *viewState) renderSweepItemDetail(c *ui.Context, rec core.SweepRecord, item core.SweepItem, r *sweepResultState) {
	t := tokens(c)
	isWin := strings.EqualFold(rec.Hardware.OS, "windows")
	headingText := fmt.Sprintf("#%d", item.Index+1)
	if rec.IsCombo() {
		headingText += " · " + item.Request.Engine + " · " + item.Request.Model
	}
	if params := sweepItemParamSummary(rec, item); params != "" {
		headingText += " · " + params
	}
	cardEl, _ := compactCard(c, ui.Column(c.Key(fmt.Sprintf("sweep-detail-%s-%d", rec.ID, item.Index))).FillWidth().Gap(t.Density.Tight), t.Density.Row)
	cardEl.Children(func() {
		ui.Row(c).FillWidth().Wrap().AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
			ui.Text(c, headingText).Bold().FontSize(t.Type.Body).FontFeatures("tnum").TextColor(t.Color.FgPrimary).Grow(1).MinWidth(0)
			if item.Exclusivity == core.ExclusivityExternal {
				inlineBadge(c, tr(c, "sweep.result.interfered"), stateWarning, badgeOptions{Size: sizeSM})
			}
			inlineBadge(c, sweepItemStatusLabel(item.Status), sweepItemStateKind(item.Status), badgeOptions{Size: sizeSM, Style: badgeDot})
		})
		if item.Status == core.SweepItemExcluded && item.Reason != "" {
			detail := sweepExcludeLabel(item.Reason)
			if item.EstimatedGB != nil && item.AvailableGB != nil {
				est, avail := formatSweepMemoryPair(*item.EstimatedGB, *item.AvailableGB)
				detail += " · " + trf(c, "sweep.preview.memory", "estimated", est, "available", avail)
			}
			ui.Text(c, detail).FontSize(t.Type.Caption).FontFeatures("tnum").TextColor(t.Color.FgSecondary)
		}
		if item.Status == core.SweepItemFailed && item.Error != nil {
			headline, extraLines, detailText, logTailText := resolveErrorBannerParts(item.Error)
			dangerFg := stateColor(c, stateDanger)
			if headline != "" {
				ui.Text(c, headline).FontSize(t.Type.Caption).TextColor(dangerFg)
			}
			for _, line := range extraLines {
				ui.Text(c, line).FontSize(t.Type.Caption).TextColor(dangerFg)
			}
			if detailText != "" {
				applyMaterial(c, ui.Column(c).FillWidth().Padding(t.Density.Tight, t.Density.Row), materialSunken).Children(func() {
					ui.Text(c, detailText).FontSize(t.Type.Caption).TextColor(t.Color.FgPrimary).Selectable()
				})
			}
			if logTailText != "" && !r.expandedLog[item.Index] {
				applyMaterial(c, ui.Column(c).FillWidth().Gap(t.Density.Hairline).Padding(t.Density.Tight, t.Density.Row), materialSunken).Children(func() {
					ui.Text(c, tr(c, "services.exited.log_tail")).FontSize(t.Type.ShellLabel).TextColor(t.Color.FgSecondary)
					ui.Text(c, logTailText).FontSize(t.Type.Caption).TextColor(t.Color.FgPrimary).Selectable()
				})
			}
		}
		s.renderSweepItemActions(c, rec, item, r, isWin)
		if r.saveItemIndex == item.Index {
			s.renderSweepSavePresetForm(c, rec, item, r)
		}
	})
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
	sweepItemActionLabel := func(base string) string {
		if rec.IsCombo() {
			return fmt.Sprintf("%s · #%d", base, item.Index+1)
		}
		return base
	}
	ui.Row(c).FillWidth().Wrap().AlignItems(ui.Center).Gap(t.Density.Tight).Children(func() {
		if hasCmd {
			label := tr(c, "sweep.action.show_command")
			if cmdExpanded {
				label = tr(c, "sweep.action.hide_command")
			}
			if outlineButton(c, label).Label(sweepItemActionLabel(label)).Clicked() {
				r.expandedCmd[item.Index] = !cmdExpanded
			}
		}
		if hasLog {
			label := tr(c, "sweep.action.show_log")
			if logExpanded {
				label = tr(c, "sweep.action.hide_log")
			}
			if outlineButton(c, label).Label(sweepItemActionLabel(label)).Clicked() {
				r.expandedLog[item.Index] = !logExpanded
			}
		}
		if hasReport {
			label := tr(c, "sweep.action.view_report")
			if outlineIconButton(c, remixicon.Eye, label).Label(sweepItemActionLabel(label)).Clicked() {
				s.openSweepReport(rec.ID, item.ReportPath)
			}
		}
		if canSave {
			label := tr(c, "sweep.action.save_preset")
			if outlineIconButton(c, remixicon.Plus, label).Label(sweepItemActionLabel(label)).Clicked() {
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
			if iconButton(c, remixicon.Copy, tr(c, "services.params.cmd_copy"), components.IconButtonCompact).Clicked() {
				if s.preview != nil {
					s.enqueueStatusToast(tr(c, "services.usage.toast.copied_preview"))
				} else {
					c.WriteClipboardThen(cmdLine, func(err error) {
						if err != nil {
							s.enqueueErrorToast(l10n.TR("services.usage.toast.copy_failed"))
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
