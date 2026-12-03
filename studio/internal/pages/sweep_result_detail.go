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

func sweepCompactLabeledButton(c *ui.Context, icon func() *ui.SVG, shortText, ariaLabel string, active, primary bool) ui.Element {
	t := tokens(c)
	var b ui.Element
	var fg ui.Color
	switch {
	case primary:
		b = sizedButton(c, components.ButtonPrimary, sizeSM, "")
		fg = t.Color.FgOnAccent
	case active:
		scale := stateScale(c, stateActive)
		hovBg := scale.SubtleBg.Mix(t.Color.SurfaceHover, .35)
		prsBg := scale.SubtleBg.Mix(t.Color.SurfacePressed, .5)
		topHi, botLip, shCol, shY, shBlur := tactileNeutralDepth(c.Theme().Dark)
		b = ui.ButtonBase(c).AlignItems(ui.Center).Justify(ui.Center).
			MinHeight(t.Control.SM).Radius(t.Radius.Control)
		applyTactileButtonFace(b, tactileButtonFaceSpec{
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
		})
		fg = scale.Fg
	default:
		b = sizedButton(c, components.ButtonSecondary, sizeSM, "")
		fg = t.Color.FgPrimary
	}
	b.Padding(0, 10).Label(ariaLabel).Children(func() {
		ui.Row(c).AlignItems(ui.Center).Gap(5).Children(func() {
			if icon != nil {
				components.Icon(c, icon).Size(13, 13).TextColor(fg).Shrink(0).Role(ui.RoleNone)
			}
			ui.Text(c, shortText).FontSize(t.Type.Caption).FontWeight(500).TextColor(fg).SingleLine().Role(ui.RoleNone)
		})
	})
	return b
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

// renderSweepCollapsibleCommandBar displays a calm one-line startup command preview with copy and expand toggle.
func (s *viewState) renderSweepCollapsibleCommandBar(c *ui.Context, key, cmdLine string, expanded *bool) {
	t := tokens(c)
	isOpen := expanded != nil && *expanded
	ui.Column(c.Key(key)).FillWidth().MinWidth(0).Gap(0).
		Radius(t.Radius.Control).Background(t.Color.Sunken).Border(1, t.Color.BorderSubtle).Clip().Children(func() {
		ui.Row(c).FillWidth().MinWidth(0).AlignItems(ui.Center).Gap(t.Density.Row).
			Padding(t.Density.Tight, t.Density.Tight, t.Density.Tight, t.Density.Row+2).Children(func() {
			components.Icon(c, remixicon.Code).Size(13, 13).TextColor(t.Color.FgTertiary).Shrink(0).Role(ui.RoleNone)
			ui.Text(c, cmdLine).FontSize(t.Type.Caption).FontFeatures("tnum").
				TextColor(t.Color.FgSecondary).SingleLine().Grow(1).MinWidth(0)
			studioTooltipGroup(c, ui.Row(c).Shrink(0).AlignItems(ui.Center).Gap(t.Density.Tight), func() {
				if expanded != nil {
					toggleIcon := remixicon.ChevronDown
					toggleLabel := tr(c, "sweep.action.show_command")
					if isOpen {
						toggleIcon = remixicon.ChevronUp
						toggleLabel = tr(c, "sweep.action.hide_command")
					}
					if cardGhostIconButton(c, toggleIcon, toggleLabel).Clicked() {
						*expanded = !isOpen
					}
				}
				if cardGhostIconButton(c, remixicon.Copy, tr(c, "services.params.cmd_copy")).Clicked() {
					s.copySweepCommand(c, cmdLine)
				}
			})
		})
		collapseReveal(c, key+"-full", isOpen, 0, func() {
			cardDivider(c)
			ui.Box(c).FillWidth().Padding(t.Density.Row, t.Density.Row+2).Background(t.Color.Surface).Children(func() {
				ui.Text(c, cmdLine).FontSize(t.Type.Caption).FontFeatures("tnum").TextColor(t.Color.FgPrimary).Selectable()
			})
		})
	})
}

func (s *viewState) renderSweepCommandBar(c *ui.Context, key, cmdLine string, onSurface bool) {
	t := tokens(c)
	bg := t.Color.Sunken
	if onSurface {
		bg = t.Color.Surface
	}
	ui.Row(c.Key(key)).FillWidth().AlignItems(ui.Start).Gap(t.Density.Row).
		Padding(t.Density.Row, t.Density.Row, t.Density.Row, t.Density.Row+2).Radius(t.Radius.Control).
		Background(bg).Border(1, t.Color.BorderSubtle).Children(func() {
		ui.Box(c).Padding(2, 0, 0, 0).Shrink(0).Children(func() {
			components.Icon(c, remixicon.Code).Size(14, 14).TextColor(t.Color.FgSecondary).Role(ui.RoleNone)
		})
		ui.Text(c, cmdLine).FontSize(t.Type.Caption).FontFeatures("tnum").TextColor(t.Color.FgPrimary).Selectable().Grow(1).MinWidth(0)
		if cardGhostIconButton(c, remixicon.Copy, tr(c, "services.params.cmd_copy")).Shrink(0).Clicked() {
			s.copySweepCommand(c, cmdLine)
		}
	})
}

func (s *viewState) renderSweepItemDetail(c *ui.Context, rec core.SweepRecord, item core.SweepItem, r *sweepResultState, table *pageTableState, layout sweepTableLayout) {
	t := tokens(c)
	isWin := strings.EqualFold(rec.Hardware.OS, "windows")

	hasCmd := len(item.Command) > 0
	hasLog := len(item.LogTail) > 0
	hasReport := item.ReportPath != ""
	canSave := item.Status == core.SweepItemDone
	hasActions := hasCmd || hasLog || hasReport || canSave
	cmdExpanded := r.expandedCmd[item.Index]
	logExpanded := r.expandedLog[item.Index]
	saveOpen := r.saveItemIndex == item.Index

	guideX := layout.padX + 12
	guideColor := t.Color.Accent
	switch {
	case sweepIsRecommendedItem(rec, item.Index):
		guideColor = semanticAccentColor(c, stateScale(c, stateSuccess))
	case item.Status == core.SweepItemFailed:
		guideColor = semanticAccentColor(c, stateScale(c, stateDanger))
	case item.Status == core.SweepItemExcluded:
		guideColor = t.Color.BorderStrong
	}

	detailEl := ui.Column(c.Key(fmt.Sprintf("sweep-detail-%s-%d", rec.ID, item.Index))).FillWidth().MinWidth(0).
		Gap(0).Background(t.Color.Sunken).
		Transition(sizeHeightTransition(c))

	detailEl.Children(func() {
		cardDivider(c)
		ui.Column(c).FillWidth().MinWidth(0).Gap(t.Density.Row).
			Padding(10, layout.padX, 12, layout.padX+26).
			Draw(func(p *ui.Painter, rect ui.Rect) {
				if rect.H > 0 {
					p.Fill(ui.Rect{X: rect.X + guideX, Y: rect.Y, W: 2, H: rect.H}, guideColor, 0)
				}
			}).Children(func() {
		// Top meta + labeled actions bar.
		ui.Row(c).FillWidth().Wrap().AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
			ui.Row(c).Grow(1).MinWidth(160).Wrap().AlignItems(ui.Center).Gap(6).Children(func() {
				var metaParts []string
				if item.Request.ContextSize > 0 {
					metaParts = append(metaParts, tr(c, "sweep.axis.context_size")+" "+formatContextTokens(item.Request.ContextSize))
				}
				if item.Status == core.SweepItemExcluded {
					if reason := sweepExcludeSummary(c, item); reason != "" {
						metaParts = append(metaParts, reason)
					}
				}
				if len(metaParts) > 0 {
					ui.Text(c, strings.Join(metaParts, " · ")).FontSize(t.Type.Caption).FontFeatures("tnum").TextColor(t.Color.FgSecondary)
				} else {
					ui.Text(c, sweepItemStatusLabelFor(c, item.Status)).FontSize(t.Type.Caption).TextColor(t.Color.FgSecondary)
				}
				if item.Exclusivity == core.ExclusivityExternal {
					inlineBadge(c, tr(c, "sweep.result.interfered"), stateWarning, badgeOptions{Size: sizeSM})
				}
			})
			if hasActions {
				actionLabel := func(base string) string {
					return fmt.Sprintf("%s · #%d", base, item.Index+1)
				}
				ui.Row(c).Shrink(0).Wrap().AlignItems(ui.Center).Gap(6).Children(func() {
					if hasCmd {
						cmdAria := tr(c, "sweep.action.show_command")
						if cmdExpanded {
							cmdAria = tr(c, "sweep.action.hide_command")
						}
						if sweepCompactLabeledButton(c, remixicon.Code, tr(c, "sweep.action.command_short"), actionLabel(cmdAria), cmdExpanded, false).Clicked() {
							r.expandedCmd[item.Index] = !cmdExpanded
						}
					}
					if hasLog {
						logAria := tr(c, "sweep.action.show_log")
						if logExpanded {
							logAria = tr(c, "sweep.action.hide_log")
						}
						if sweepCompactLabeledButton(c, remixicon.FileText, tr(c, "sweep.action.log_short"), actionLabel(logAria), logExpanded, false).Clicked() {
							r.expandedLog[item.Index] = !logExpanded
						}
					}
					if hasReport {
						repLabel := tr(c, "sweep.action.view_report")
						if sweepCompactLabeledButton(c, remixicon.Eye, repLabel, actionLabel(repLabel), false, false).Clicked() {
							s.openSweepReport(rec.ID, item.ReportPath)
						}
					}
					if canSave {
						saveLabel := tr(c, "sweep.action.save_preset")
						if sweepCompactLabeledButton(c, remixicon.FolderPlus, saveLabel, actionLabel(saveLabel), saveOpen, false).Clicked() {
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

		errorLogTail := ""
		if item.Status == core.SweepItemFailed && item.Error != nil {
			headline, extraLines, detailText, logTailText := resolveErrorBannerParts(item.Error)
			errorLogTail = logTailText
			dangerFg := stateColor(c, stateDanger)
			if headline != "" {
				ui.Text(c, headline).FontWeight(500).FontSize(t.Type.Caption).TextColor(dangerFg)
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
				Padding(t.Density.Row, t.Density.Row+2).Radius(t.Radius.Control).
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
