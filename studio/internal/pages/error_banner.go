package pages

import (
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/components"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/icons/remixicon"
	"inferyard/studio/internal/l10n"
)

func resolveErrorBannerCopy(e *core.ApiError) (string, []string) {
	if e == nil {
		return "", nil
	}
	headline, extraLines, detailText, _ := resolveErrorBannerParts(e)
	if strings.TrimSpace(stringDetail(e.Details, "detail")) == "" && detailText != "" {
		extraLines = append(extraLines, detailText)
	}
	return headline, extraLines
}

func errorRecoveryBanner(c *ui.Context, e *core.ApiError, actions func()) {
	errorRecoveryBannerWithHeadline(c, "", "", e, actions)
}

func errorRecoveryBannerWithHeadline(c *ui.Context, title, customHeadline string, e *core.ApiError, actions func()) {
	if e == nil {
		return
	}
	message, extraLines, detailText, logTailText := resolveErrorBannerParts(e)
	if strings.TrimSpace(customHeadline) != "" {
		message = customHeadline
	}
	diagText := formatErrorDiagnostics(e, message)
	host := ui.Column(c.Key("error-banner-" + e.Code)).FillWidth().Transition(collapseTransition(c))
	pendingToast := ui.Local(host, "copy-diag-toast", func() *toastSpec { return nil })
	if *pendingToast != nil {
		spec := **pendingToast
		*pendingToast = nil
		timeout := spec.Duration
		if timeout == 0 {
			timeout = statusToastDuration(spec.Title)
		}
		c.AddToast(ui.Toast{
			ID:      spec.ID,
			Title:   spec.Title,
			Timeout: timeout,
			Data: toastRenderData{
				Kind:      spec.Kind,
				Phase:     1,
				CreatedAt: time.Now(),
				Duration:  timeout,
			},
		})
	}
	owner := activeFrameViewState()

	var restDetails map[string]any
	if len(e.Details) > 0 {
		restDetails = make(map[string]any, len(e.Details))
		for k, v := range e.Details {
			if k == "detail" || k == "log_tail" || k == internalErrorScopeKey {
				continue
			}
			restDetails[k] = v
		}
	}
	hasDiagMeta := e.Code != "" || len(e.Limitations) > 0 || len(restDetails) > 0
	hasDetails := len(extraLines) > 0 || detailText != "" || logTailText != "" || hasDiagMeta

	var detailsFn func()
	if hasDetails {
		detailsFn = func() {
			t := tokens(c)
			scale := stateScale(c, stateDanger)
			if len(extraLines) > 0 {
				ui.Column(c).FillWidth().Gap(t.Density.Tight).Children(func() {
					for _, msg := range extraLines {
						prettyText(c, msg).FontSize(t.Type.Caption).LineHeight(1.45).TextColor(scale.Fg)
					}
				})
			}
			if detailText != "" {
				if strings.Contains(detailText, "\n") {
					diagnosticLogBlock(c, "error-detail-"+e.Code, "", detailText, false)
				} else {
					diagnosticCalloutLine(c, detailText, stateDanger)
				}
			}
			if logTailText != "" {
				diagnosticLogBlock(c, "error-log-"+e.Code, tr(c, "services.exited.log_tail"), logTailText, false)
			}
			if hasDiagMeta {
				diagnosticDetailsFold(c, e, restDetails)
			}
		}
	}

	host.Children(func() {
		noticeBanner(c, noticeBannerOptions{
			Kind:    stateDanger,
			Icon:    remixicon.CircleAlert,
			Title:   title,
			Message: message,
			Actions: func() {
				if diagText != "" {
					copyLabel := tr(c, "common.error.copy_diagnostics")
					if outlineIconButton(c, remixicon.Copy, copyLabel).Clicked() {
						if owner != nil && owner.preview != nil {
							owner.enqueueStatusToast(tr(c, "common.error.diagnostics_copied_preview"))
						} else {
							c.WriteClipboardThen(diagText, func(err error) {
								if owner != nil {
									if err != nil {
										owner.enqueueErrorToast(l10n.TR("common.error.diagnostics_copy_failed"))
										return
									}
									owner.enqueueStatusToast(l10n.TR("common.error.diagnostics_copied"))
									return
								}
								if err != nil {
									*pendingToast = &toastSpec{
										ID:       "studio-error-toast",
										Kind:     toastKindDanger,
										Title:    l10n.TR("common.error.diagnostics_copy_failed"),
										Duration: 5 * time.Second,
									}
									return
								}
								copiedTitle := l10n.TR("common.error.diagnostics_copied")
								*pendingToast = &toastSpec{
									ID:       "studio-status-toast",
									Kind:     toastKindStatus,
									Title:    copiedTitle,
									Duration: statusToastDuration(copiedTitle),
								}
							})
						}
					}
				}
				if actions != nil {
					actions()
				}
			},
			Details: detailsFn,
		})
	})
}

func diagnosticCalloutLine(c *ui.Context, text string, kind stateKind) {
	text = strings.TrimSpace(text)
	if text == "" {
		return
	}
	t := tokens(c)
	scale := stateScale(c, kind)
	accent := scale.Border
	if c.Preferences().HighContrast {
		accent = scale.Solid
	}
	ui.Row(c).FillWidth().AlignItems(ui.Stretch).Gap(t.Density.Row).Padding(1, 0).Children(func() {
		ui.Box(c).Width(2).Shrink(0).Radius(t.Radius.Full).Background(accent)
		ui.Text(c, text).FontSize(t.Type.Caption).LineHeight(1.45).TextColor(t.Color.FgPrimary).Selectable().Grow(1).MinWidth(0)
	})
}

func diagnosticLogBlock(c *ui.Context, key, title, body string, onSunken bool) {
	body = strings.TrimSpace(body)
	if body == "" {
		return
	}
	t := tokens(c)
	bg := t.Color.Sunken
	if onSunken {
		bg = t.Color.Surface
	}
	border := t.Color.BorderDefault
	if c.Theme().Dark && !c.Preferences().HighContrast {
		border = t.Color.BorderSubtle
	}
	box := ui.Column(c.Key(key)).FillWidth().MinWidth(0).
		Radius(t.Radius.Control).
		Background(bg).
		Border(1, border)
	box.Children(func() {
		if title != "" {
			ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(t.Density.Tight + 2).
				Padding(t.Density.Tight+2, t.Density.Stack).Children(func() {
				components.Icon(c, remixicon.Code).Size(12, 12).Shrink(0).TextColor(t.Color.FgTertiary).Role(ui.RoleNone)
				ui.Text(c, title).FontSize(t.Type.ShellLabel).FontWeight(500).TextColor(t.Color.FgSecondary).SingleLine()
			})
			cardDivider(c)
		}
		components.ScrollView(c, components.ScrollViewOptions{}).FillWidth().MaxHeight(180).Children(func() {
			ui.Box(c).FillWidth().Padding(t.Density.Row+2, t.Density.Stack).Children(func() {
				ui.Text(c, body).
					Font("monospace").
					FontSize(c.Theme().Rem(0.86)).
					LineHeight(1.5).
					TextColor(t.Color.FgPrimary).
					Selectable()
			})
		})
	})
}

func diagnosticCodeChip(c *ui.Context, code string) {
	t := tokens(c)
	border := t.Color.BorderDefault
	if c.Theme().Dark && !c.Preferences().HighContrast {
		border = t.Color.BorderSubtle
	}
	ui.Box(c).Shrink(0).Padding(2, 7).Radius(t.Radius.XS).
		Background(t.Color.Sunken).Border(1, border).Children(func() {
		ui.Text(c, code).
			Font("monospace").
			FontSize(c.Theme().Rem(0.84)).
			TextColor(t.Color.FgPrimary).
			Selectable().
			SingleLine()
	})
}

func diagnosticMetaRow(c *ui.Context, label string, content func()) {
	t := tokens(c)
	ui.Row(c).FillWidth().Wrap().AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
		ui.Text(c, label).FontSize(t.Type.Caption).TextColor(t.Color.FgTertiary).MinWidth(76).SingleLine()
		ui.Row(c).Grow(1).MinWidth(0).Wrap().AlignItems(ui.Center).Gap(t.Density.Tight + 2).Children(content)
	})
}

func diagnosticDetailsFold(c *ui.Context, e *core.ApiError, restDetails map[string]any) {
	t := tokens(c)
	k := motionAccordion
	tk := k.tokens()
	container := ui.Column(c.Key("error-details-" + e.Code)).FillWidth().Shrink(0)
	open := ui.Local(container, "open", func() bool { return false })
	container.Children(func() {
		p := ui.CollapsibleBase(c, open)
		trigger := p.Trigger.AlignSelf(ui.Start).AlignItems(ui.Center).Gap(t.Density.Tight).
			Padding(3, 6, 3, 2).Radius(t.Radius.SM)
		fg := t.Color.FgSecondary
		if trigger.Hovered() || *open {
			fg = t.Color.FgPrimary
		}
		if trigger.Hovered() {
			trigger.Background(t.Color.SurfaceHover)
		}
		turn := float32(0)
		if *open {
			turn = 1
		}
		if !motionInstant {
			turn = trigger.AnimateTo("motion.chevron", turn, k.curve(tk.Duration, motionEaseOut))
		}
		trigger.Children(func() {
			ui.Text(c, tr(c, "common.error.details")).FontSize(t.Type.Caption).FontWeight(500).TextColor(fg).SingleLine()
			foldArrow(c, 90*turn)
		})
		if !*open {
			return
		}
		panel := ui.Column(c.Key("fold-panel")).FillWidth().
			Padding(t.Density.Tight, 0, 0, 0).Gap(t.Density.Tight + 2)
		if !motionInstant {
			panel.Transition(ui.ElementTransition{
				Duration: k.dur(tk.Duration), Ease: motionEaseOut,
				ExitDuration: k.dur(tk.Exit), ExitEase: motionEaseOut,
				Enter: &ui.Motion{Collapse: true}, Exit: &ui.Motion{Collapse: true, Opacity: 0},
			})
		}
		panel.Children(func() {
			cardDivider(c)
			body := ui.Column(c).FillWidth().Gap(t.Density.Tight + 2).Padding(2, 0, 0, 0)
			entrance{
				kind:  k,
				y:     -float32(tk.Offset),
				delay: tk.Lag,
				move:  k.curve(tk.Duration-tk.Lag, motionEaseOut),
				fade:  k.curve(tk.Fade, ui.EaseOut),
			}.play(c, body)
			body.Children(func() {
				if e.Code != "" {
					diagnosticMetaRow(c, tr(c, "common.error.code_label"), func() {
						diagnosticCodeChip(c, e.Code)
					})
				}
				if len(e.Limitations) > 0 {
					diagnosticMetaRow(c, tr(c, "common.error.limitations_label"), func() {
						for _, item := range e.Limitations {
							if v := strings.TrimSpace(item); v != "" {
								diagnosticCodeChip(c, v)
							}
						}
					})
				}
				if len(restDetails) > 0 {
					kvview(c, "kv-error-details", restDetails)
				}
			})
		})
	})
}
