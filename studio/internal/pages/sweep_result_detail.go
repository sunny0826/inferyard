package pages

import (
	"fmt"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/components"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/icons/remixicon"
	"inferyard/studio/internal/l10n"
)

func sweepToggleIconButton(c *ui.Context, icon func() *ui.SVG, label string, active bool) ui.Element {
	if !active {
		return outlineIconButton(c, icon, label)
	}
	scale := stateScale(c, stateActive)
	t := tokens(c)
	hovBg := scale.SubtleBg.Mix(t.Color.SurfaceHover, .35)
	prsBg := scale.SubtleBg.Mix(t.Color.SurfacePressed, .5)
	topHi, botLip, shCol, shY, shBlur := tactileNeutralDepth(c.Theme().Dark)
	return studioSquareIconButton(c, icon, label, tactileButtonFaceSpec{
		radius:         t.Radius.Control,
		restBg:         scale.SubtleBg,
		hoverBg:        hovBg,
		pressedBg:      prsBg,
		disabledBg:     scale.SubtleBg,
		restBorder:     scale.Border,
		hoverBorder:    scale.Solid,
		pressedBorder:  scale.Solid,
		disabledBorder: t.Color.BorderSubtle,
		topHighlight:   topHi,
		bottomLip:      botLip,
		shadowColor:    shCol,
		shadowY:        shY,
		shadowBlur:     shBlur,
	}, scale.Fg)
}

func (s *viewState) copySweepCommand(c *ui.Context, cmdLine string) {
	if s.preview != nil {
		s.enqueueStatusToast(tr(c, "services.usage.toast.copied_preview"))
		return
	}
	c.WriteClipboardThen(cmdLine, func(err error) {
		if err != nil {
			s.enqueueErrorToast(l10n.TR("services.usage.toast.copy_failed"))
			return
		}
		s.enqueueStatusToast(l10n.TR("services.usage.toast.copied"))
	})
}

func (s *viewState) renderSweepCommandBar(c *ui.Context, key, cmdLine string, onSurface bool) {
	t := tokens(c)
	bg := t.Color.Sunken
	if onSurface {
		bg = t.Color.Surface
	}
	ui.Row(c.Key(key)).FillWidth().AlignItems(ui.Center).Gap(t.Density.Row).
		Padding(t.Density.Tight, t.Density.Tight, t.Density.Tight, t.Density.Row).Radius(t.Radius.Control).
		Background(bg).Border(1, t.Color.BorderSubtle).Children(func() {
		components.Icon(c, remixicon.Code).Size(14, 14).TextColor(t.Color.FgSecondary).Shrink(0)
		ui.Text(c, cmdLine).FontSize(t.Type.Caption).FontFeatures("tnum").TextColor(t.Color.FgPrimary).Selectable().Grow(1).MinWidth(0)
		if outlineIconButton(c, remixicon.Copy, tr(c, "services.params.cmd_copy")).Shrink(0).Clicked() {
			s.copySweepCommand(c, cmdLine)
		}
	})
}

func (s *viewState) renderSweepItemDetail(c *ui.Context, rec core.SweepRecord, item core.SweepItem, r *sweepResultState, table *pageTableState) {
	t := tokens(c)
	isWin := strings.EqualFold(rec.Hardware.OS, "windows")
	var summaryParts []string
	if rec.IsCombo() {
		summaryParts = append(summaryParts, item.Request.Engine, item.Request.Model)
	}
	if params := sweepItemParamSummaryFor(c, rec, item); params != "" {
		summaryParts = append(summaryParts, params)
	}
	summaryText := strings.Join(summaryParts, " · ")

	hasCmd := len(item.Command) > 0
	hasLog := len(item.LogTail) > 0
	hasReport := item.ReportPath != ""
	canSave := item.Status == core.SweepItemDone
	hasActions := hasCmd || hasLog || hasReport || canSave
	cmdExpanded := r.expandedCmd[item.Index]
	logExpanded := r.expandedLog[item.Index]
	saveOpen := r.saveItemIndex == item.Index

	detailEl := cardInsetWell(c, ui.Column(c.Key(fmt.Sprintf("sweep-detail-%s-r%d", rec.ID, item.Round))).FillWidth().Gap(t.Density.Row).
		Padding(10, t.Density.Stack)).
		Transition(sizeHeightTransition(c))
	detailEl.Children(func() {
		ui.Row(c).FillWidth().Wrap().AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
			ui.Row(c).Grow(1).MinWidth(180).Wrap().AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
				idxKind := stateNeutral
				if sweepIsRecommendedItem(rec, item.Index) {
					idxKind = stateSuccess
				}
				inlineBadge(c, fmt.Sprintf("#%d", item.Index+1), idxKind, badgeOptions{Size: sizeSM, Style: badgeOutline})
				if summaryText != "" {
					ui.Text(c, summaryText).Bold().FontSize(t.Type.Body).FontFeatures("tnum").TextColor(t.Color.FgPrimary).MinWidth(0)
				}
				if item.Exclusivity == core.ExclusivityExternal {
					inlineBadge(c, tr(c, "sweep.result.interfered"), stateWarning, badgeOptions{Size: sizeSM})
				}
				inlineBadge(c, sweepItemStatusLabelFor(c, item.Status), sweepItemStateKind(item.Status), badgeOptions{Size: sizeSM, Style: badgeDot})
			})
			if hasActions {
				actionLabel := func(base string) string {
					return fmt.Sprintf("%s · #%d", base, item.Index+1)
				}
				studioTooltipGroup(c, ui.Row(c).Shrink(0).AlignItems(ui.Center).Gap(t.Density.Tight), func() {
					if hasCmd {
						cmdLabel := tr(c, "sweep.action.show_command")
						if cmdExpanded {
							cmdLabel = tr(c, "sweep.action.hide_command")
						}
						if sweepToggleIconButton(c, remixicon.Code, cmdLabel, cmdExpanded).Label(actionLabel(cmdLabel)).Clicked() {
							r.expandedCmd[item.Index] = !cmdExpanded
						}
					}
					if hasLog {
						logLabel := tr(c, "sweep.action.show_log")
						if logExpanded {
							logLabel = tr(c, "sweep.action.hide_log")
						}
						if sweepToggleIconButton(c, remixicon.FileText, logLabel, logExpanded).Label(actionLabel(logLabel)).Clicked() {
							r.expandedLog[item.Index] = !logExpanded
						}
					}
					if hasReport {
						repLabel := tr(c, "sweep.action.view_report")
						if outlineIconButton(c, remixicon.Eye, repLabel).Label(actionLabel(repLabel)).Clicked() {
							s.openSweepReport(rec.ID, item.ReportPath)
						}
					}
					if canSave {
						saveLabel := tr(c, "sweep.action.save_preset")
						if sweepToggleIconButton(c, remixicon.FolderPlus, saveLabel, saveOpen).Label(actionLabel(saveLabel)).Clicked() {
							if saveOpen {
								r.saveItemIndex = -1
							} else {
								r.saveItemIndex = item.Index
								r.revealItemIndex = item.Index
								r.saveNameDraft = sweepDefaultPresetName(rec.ID)
								r.saveConfirmOverwrite = false
								r.saveError = ""
							}
						}
					}
				})
			}
		})

		if item.Status == core.SweepItemExcluded && item.Reason != "" {
			detail := sweepExcludeLabelFor(c, item.Reason)
			if item.EstimatedGB != nil && item.AvailableGB != nil {
				est, avail := formatSweepMemoryPair(*item.EstimatedGB, *item.AvailableGB)
				detail += " · " + trf(c, "sweep.preview.memory", "estimated", est, "available", avail)
			}
			ui.Text(c, detail).FontSize(t.Type.Caption).FontFeatures("tnum").TextColor(t.Color.FgSecondary)
		}

		errorLogTail := ""
		if item.Status == core.SweepItemFailed && item.Error != nil {
			headline, extraLines, detailText, logTailText := resolveErrorBannerParts(item.Error)
			errorLogTail = logTailText
			dangerFg := stateColor(c, stateDanger)
			if headline != "" {
				ui.Text(c, headline).FontSize(t.Type.Caption).TextColor(dangerFg)
			}
			for _, line := range extraLines {
				ui.Text(c, line).FontSize(t.Type.Caption).TextColor(dangerFg)
			}
			if detailText != "" {
				ui.Column(c).FillWidth().Padding(t.Density.Tight, t.Density.Row).Radius(t.Radius.Control).
					Background(t.Color.Surface).Border(1, t.Color.BorderSubtle).Children(func() {
					ui.Text(c, detailText).FontSize(t.Type.Caption).TextColor(t.Color.FgPrimary).Selectable()
				})
			}
		}

		collapseReveal(c, fmt.Sprintf("sweep-cmd-wrap-%d", item.Index), hasCmd && cmdExpanded, 0, func() {
			s.renderSweepCommandBar(c, fmt.Sprintf("sweep-cmd-%d", item.Index), formatShellCommand(item.Command, isWin), true)
		})
		showLogBlock := (hasLog && logExpanded) || errorLogTail != ""
		collapseReveal(c, fmt.Sprintf("sweep-log-wrap-%d", item.Index), showLogBlock, 0, func() {
			ui.Column(c.Key(fmt.Sprintf("sweep-log-%d", item.Index))).FillWidth().Gap(t.Density.Hairline).
				Padding(t.Density.Tight, t.Density.Row).Radius(t.Radius.Control).
				Background(t.Color.Surface).Border(1, t.Color.BorderSubtle).
				Transition(sizeHeightTransition(c)).Children(func() {
				if hasLog && logExpanded {
					ui.Text(c, strings.Join(item.LogTail, "\n")).FontSize(t.Type.Caption).FontFeatures("tnum").TextColor(t.Color.FgSecondary).Selectable()
				} else if errorLogTail != "" {
					ui.Text(c, tr(c, "services.exited.log_tail")).FontSize(t.Type.ShellLabel).TextColor(t.Color.FgSecondary)
					ui.Text(c, errorLogTail).FontSize(t.Type.Caption).TextColor(t.Color.FgPrimary).Selectable()
				}
			})
		})
		collapseReveal(c, fmt.Sprintf("sweep-save-wrap-%d", item.Index), saveOpen, 0, func() {
			s.renderSweepSavePresetForm(c, rec, item, r)
		})
	})
	if r.revealItemIndex == item.Index {
		detailEl.ScrollIntoView(ui.ScrollIntoViewOptions{Block: ui.ScrollNearest, Animation: &ui.Smooth})
		if r.saveItemIndex == item.Index {
			r.saveInputFocus.Focus(c)
		} else if table != nil {
			table.Focus(c)
		}
		r.revealItemIndex = -1
	}
}

func (s *viewState) renderSweepSavePresetForm(c *ui.Context, rec core.SweepRecord, item core.SweepItem, r *sweepResultState) {
	t := tokens(c)
	ui.Column(c.Key(fmt.Sprintf("sweep-save-preset-%d", item.Index))).FillWidth().Gap(t.Density.Row).
		Padding(t.Density.Row, t.Density.Stack).Radius(t.Radius.Control).
		Background(t.Color.Surface).Border(1, t.Color.BorderSubtle).Children(func() {
		prevDraft := r.saveNameDraft
		validatedField(c, validatedFieldOptions{
			Label: tr(c, "sweep.preset.name_label"),
			Error: r.saveError,
			Input: func() {
				studioTextBox(c, &r.saveNameDraft).FillWidth().Placeholder(sweepDefaultPresetName(rec.ID)).Bind(&r.saveInputFocus)
			},
		})
		if r.saveNameDraft != prevDraft {
			r.saveConfirmOverwrite = false
			r.saveError = ""
		}
		trimmed := strings.TrimSpace(r.saveNameDraft)
		exists := trimmed != "" && s.sweepPresetExists(rec.NodeID, item.Request.Model, item.Request.Engine, trimmed)
		confirmOverwrite := exists && r.saveConfirmOverwrite
		collapseReveal(c, fmt.Sprintf("sweep-save-overwrite-%d", item.Index), confirmOverwrite, 0, func() {
			noticeBanner(c, noticeBannerOptions{Kind: stateWarning, Size: bannerCompact, Message: trf(c, "sweep.preset.overwrite_prompt", "name", trimmed)})
		})
		ui.Row(c).FillWidth().Justify(ui.End).AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
			if outlineButton(c, tr(c, "common.cancel")).Clicked() {
				r.saveItemIndex = -1
				r.saveConfirmOverwrite = false
				r.saveError = ""
			}
			btnLabel := tr(c, "sweep.preset.save_button")
			if confirmOverwrite {
				btnLabel = tr(c, "sweep.preset.confirm_overwrite")
			}
			if morphingLabelButton(c, fmt.Sprintf("sweep-save-btn-%d", item.Index), components.ButtonPrimary, sizeMD, btnLabel).Disabled(trimmed == "").Clicked() {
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
