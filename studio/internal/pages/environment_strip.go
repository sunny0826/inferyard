package pages

import (
	"fmt"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/components"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/dots"
	remixicon "inferyard/studio/internal/icons/kubai"
)

func envStepIndex(steps []core.SetupStep) (current, total int) {
	total = len(steps)
	if total == 0 {
		return 1, 4
	}
	for i, step := range steps {
		if step.Status == core.StepRunning || step.Status == core.StepFailed {
			return i + 1, total
		}
	}
	done := 0
	for _, step := range steps {
		if step.Status == core.StepDone || step.Status == core.StepSkipped {
			done++
		}
	}
	return min(total, done+1), total
}

func envStepLabel(c *ui.Context, id core.SetupStepID) string {
	switch id {
	case core.StepDirectories:
		return tr(c, "env.step.directories")
	case core.StepCLI:
		return tr(c, "env.step.cli")
	case core.StepWorkspace:
		return tr(c, "env.step.workspace")
	case core.StepDeviceScan:
		return tr(c, "env.step.device_scan")
	default:
		return string(id)
	}
}

func envActiveStep(steps []core.SetupStep) *core.SetupStep {
	for i := range steps {
		if steps[i].Status == core.StepRunning {
			return &steps[i]
		}
	}
	for i := range steps {
		if steps[i].Status == core.StepFailed {
			return &steps[i]
		}
	}
	return nil
}

func (s *viewState) envStripTitle(c *ui.Context, st core.EnvironmentState) string {
	cur, total := envStepIndex(st.Steps)
	switch st.Phase {
	case core.EnvPhaseRunning:
		return trf(c, "env.strip.running_title", "current", cur, "total", total)
	case core.EnvPhaseFailed:
		return tr(c, "env.strip.failed_title")
	case core.EnvPhaseCancelled:
		return tr(c, "env.strip.cancelled_title")
	case core.EnvPhaseBoundBlocked:
		return tr(c, "env.strip.bound_title")
	default:
		return tr(c, "env.strip.idle_title")
	}
}

func (s *viewState) envStripStateKind(st core.EnvironmentState) stateKind {
	switch st.Phase {
	case core.EnvPhaseRunning:
		return stateActive
	case core.EnvPhaseFailed:
		return stateDanger
	case core.EnvPhaseBoundBlocked, core.EnvPhaseCancelled, core.EnvPhaseIdle:
		return stateWarning
	default:
		return stateSuccess
	}
}

func (s *viewState) environmentStrip(c *ui.Context) {
	t := tokens(c)
	visible := s.envStripVisible()
	collapseReveal(c, "environment-setup-strip", visible, t.Density.Tight, func() {
		st := s.effectiveEnvState()
		kind := s.envStripStateKind(st)
		inSettings := canonicalPageID(s.selected) == "settings"
		bound := s.service != nil && s.service.BoundPaths() != nil
		running := st.Phase == core.EnvPhaseRunning
		hc := c.Preferences().HighContrast
		sc := stateScale(c, kind)

		host := ui.Column(c.Key("env-strip-card")).FillWidth().Padding(12, t.Card.PaddingX).Gap(t.Density.Row).
			Radius(t.Radius.Surface).Background(t.Color.Surface)
		if st.Phase == core.EnvPhaseFailed || st.Phase == core.EnvPhaseBoundBlocked {
			host.Border(pick(hc, float32(1.5), t.Card.Edge), pick(hc, sc.Solid, sc.Border))
		} else {
			host.Border(t.Card.Edge, t.Color.BorderSubtle)
		}
		applyShadow(host, t.Elevation.XS)

		_, elapsed := delayedElapsed(c, host, "env-strip-running", running)

		hostInnerW := max(float32(200), containerWidth(c, host, 0)-t.Card.PaddingX*2-2)
		host.Children(func() {
			withContainerWidthHint(c, hostInnerW, func() {
				// Header row: status indicator + title + compact action buttons
				hWrapCenter(c, t.Density.Row, func() {
					hRow(c, t.Density.Row, func() {
						switch st.Phase {
						case core.EnvPhaseRunning:
							dotLoader(c, dots.PatternOrbit, 14, t.Color.Active.Solid, "")
						case core.EnvPhaseFailed:
							components.Icon(c, remixicon.CircleAlert).Size(15, 15).Shrink(0).TextColor(stateColor(c, stateDanger)).Role(ui.RoleNone)
						case core.EnvPhaseBoundBlocked:
							components.Icon(c, remixicon.TriangleAlert).Size(15, 15).Shrink(0).TextColor(stateColor(c, stateWarning)).Role(ui.RoleNone)
						default:
							components.Icon(c, remixicon.SlidersHorizontal).Size(15, 15).Shrink(0).TextColor(t.Color.FgSecondary).Role(ui.RoleNone)
						}
						ui.Text(c, s.envStripTitle(c, st)).FontWeight(600).FontSize(t.Type.Body).TextColor(t.Color.FgPrimary).Grow(1).MinWidth(0)
					}).Grow(1).MinWidth(200)

					studioTooltipGroup(c, ui.Row(c).Shrink(0).Wrap().AlignItems(ui.Center).Gap(t.Density.Tight), func() {
						if !inSettings && !bound {
							cfgLabel := tr(c, pick(s.envConfigOpen, "env.action.hide_config", "env.action.config"))
							if outlineButton(c, cfgLabel).Expanded(s.envConfigOpen).Clicked() {
								s.envConfigOpen = !s.envConfigOpen
							}
						}
						switch st.Phase {
						case core.EnvPhaseRunning:
							if st.Cancelable {
								button(c, tr(c, "common.cancel")).OnClick(s.cancelEnvironmentSetup)
							}
						case core.EnvPhaseFailed:
							primaryActionButton(c, tr(c, "common.retry"), false).OnClick(s.startEnvironmentSetup)
						case core.EnvPhaseBoundBlocked:
							primaryActionButton(c, tr(c, "env.action.recheck"), false).OnClick(s.startEnvironmentSetup)
						case core.EnvPhaseCancelled:
							primaryActionButton(c, tr(c, "env.action.resume_setup"), false).OnClick(s.startEnvironmentSetup)
						default:
							primaryActionButton(c, tr(c, "env.action.start_setup"), false).OnClick(s.startEnvironmentSetup)
						}
					})
				})

				// 4-step horizontal progress pills
				s.renderEnvStepsRow(c, st.Steps)

				// Active progress bar & detail line while running
				if running {
					active := envActiveStep(st.Steps)
					progressVal := -1.0
					detail := tr(c, "env.status.preparing")
					if active != nil {
						if strings.TrimSpace(active.Detail) != "" {
							detail = active.Detail
						}
						if active.Progress != nil {
							progressVal = *active.Progress
							detail = fmt.Sprintf("%s (%.0f%%)", detail, progressVal*100)
						}
					}
					vStack(c, t.Density.Tight, func() {
						progressBar(c, progressVal, tr(c, "env.progress.aria"))
						ui.Text(c, detail).FontSize(t.Type.Caption).TextColor(t.Color.FgSecondary)
						if elapsed >= loadingSlowThreshold {
							ui.Text(c, tr(c, "env.status.slow_notice")).FontSize(t.Type.Caption).TextColor(t.Color.FgTertiary)
						}
					})
				}

				// Bound mode guidance
				if st.Phase == core.EnvPhaseBoundBlocked {
					ui.Text(c, tr(c, "env.bound.notice")).FontSize(t.Type.Caption).TextColor(t.Color.FgSecondary)
				}

				// Single-layer error diagnostics when failed
				if st.Phase == core.EnvPhaseFailed && st.Error != nil {
					s.renderEnvErrorDetail(c, st.Error)
				}

				// Inline quick config (workspace path + download source + proxy)
				showInlineConfig := s.envConfigOpen && !inSettings && !bound
				collapseReveal(c, "env-strip-inline-config", showInlineConfig, 0, func() {
					s.renderEnvInlineConfig(c)
				})
			})
		})
	})
}

func (s *viewState) renderEnvStepsRow(c *ui.Context, steps []core.SetupStep) {
	t := tokens(c)
	row := ui.Row(c.Key("env-steps-row")).FillWidth().MinWidth(0).Wrap().AlignItems(ui.Center).Gap(t.Density.Tight)
	showChevrons := !compactForWidth(c, containerWidth(c, row, 0), 560)
	row.Children(func() {
		for i, step := range steps {
			if i > 0 && showChevrons {
				components.Icon(c, remixicon.ChevronRight).Size(12, 12).Shrink(0).TextColor(t.Color.FgTertiary).Role(ui.RoleNone)
			}
			s.renderEnvStepChip(c, step)
		}
	})
}

func (s *viewState) renderEnvStepChip(c *ui.Context, step core.SetupStep) {
	t := tokens(c)
	bg, fg, border := t.Color.Sunken, t.Color.FgSecondary, t.Color.BorderSubtle
	switch step.Status {
	case core.StepDone, core.StepSkipped:
		sc := stateScale(c, stateSuccess)
		bg, fg, border = sc.SubtleBg, sc.Fg, sc.Border
	case core.StepRunning:
		sc := stateScale(c, stateActive)
		bg, fg, border = sc.SubtleBg, sc.Fg, sc.Border
	case core.StepFailed:
		sc := stateScale(c, stateDanger)
		bg, fg, border = sc.SubtleBg, sc.Fg, sc.Border
	}
	label := envStepLabel(c, step.ID)
	weight := pick(step.Status == core.StepRunning || step.Status == core.StepFailed, 600, 500)
	summary := ""
	if step.ID == core.StepCLI && step.Summary != "" {
		summary = step.Summary
	}
	var labelEl, sumEl ui.Element
	pill := ui.Row(c.Key("env-step-"+string(step.ID))).MaxWidthPercent(100).MinWidth(0).AlignItems(ui.Center).Gap(5).
		Padding(4, 9).Radius(t.Radius.Control).Background(bg).Border(1, border)
	pill.Children(func() {
		switch step.Status {
		case core.StepDone, core.StepSkipped:
			components.Icon(c, remixicon.Check).Size(12, 12).Shrink(0).TextColor(fg).Role(ui.RoleNone)
		case core.StepRunning:
			dotLoader(c, dots.PatternOrbit, 12, t.Color.Active.Solid, "")
		case core.StepFailed:
			components.Icon(c, remixicon.CircleAlert).Size(12, 12).Shrink(0).TextColor(fg).Role(ui.RoleNone)
		default:
			ui.Box(c).Size(6, 6).Shrink(0).Radius(t.Radius.Full).Background(t.Color.FgTertiary)
		}
		labelEl = ui.Text(c, label).FontSize(t.Type.Caption).FontWeight(weight).TextColor(fg).MinWidth(0).SingleLine()
		if summary != "" {
			sumEl = ui.Text(c, summary).FontSize(t.Type.Caption).FontFeatures("tnum").TextColor(t.Color.FgTertiary).MinWidth(0).SingleLine().TruncateMiddle()
		}
	})
	if summary != "" {
		tooltipOnParentIfAnyTruncated(c, pill,
			truncatedTextCandidate{el: labelEl, text: label, size: t.Type.Caption, weight: weight},
			truncatedTextCandidate{el: sumEl, text: summary, size: t.Type.Caption, weight: 400},
		)
	} else {
		tooltipOnParentIfTruncated(c, pill, labelEl, label, t.Type.Caption, weight)
	}
}

func (s *viewState) renderEnvErrorDetail(c *ui.Context, apiErr *core.ApiError) {
	t := tokens(c)
	headline := resolveErrorHeadlineText(apiErr)
	logTail := strings.TrimSpace(stringDetail(apiErr.Details, "log_tail"))
	detailText := strings.TrimSpace(stringDetail(apiErr.Details, "detail"))
	var restDetails map[string]any
	if len(apiErr.Details) > 0 {
		restDetails = make(map[string]any, len(apiErr.Details))
		for k, v := range apiErr.Details {
			if k == "detail" || k == "log_tail" || k == internalErrorScopeKey {
				continue
			}
			restDetails[k] = v
		}
	}
	hasDiagMeta := apiErr.Code != "" || len(apiErr.Limitations) > 0 || len(restDetails) > 0
	cardInsetWell(c, ui.Column(c.Key("env-error-well")).FillWidth().Padding(t.Density.Row, t.Density.Stack).Gap(t.Density.Tight)).Children(func() {
		hRow(c, t.Density.Row, func() {
			ui.Text(c, headline).FontSize(t.Type.Caption).FontWeight(500).TextColor(stateColor(c, stateDanger)).Grow(1).MinWidth(0)
			if diag := formatErrorDiagnostics(apiErr, headline); diag != "" {
				outlineIconButton(c, remixicon.Copy, tr(c, "common.error.copy_diagnostics")).OnClick(func() {
					s.copyToClipboardKeys(c, diag, "common.error.diagnostics_copied", "common.error.diagnostics_copy_failed")
				})
			}
		})
		if detailText != "" && detailText != headline {
			if strings.Contains(detailText, "\n") {
				diagnosticLogBlock(c, "env-error-detail-"+apiErr.Code, "", detailText, true)
			} else {
				diagnosticCalloutLine(c, detailText, stateDanger)
			}
		}
		if logTail != "" {
			diagnosticLogBlock(c, "env-error-log-"+apiErr.Code, tr(c, "services.exited.log_tail"), logTail, true)
		}
		if hasDiagMeta {
			diagnosticDetailsFold(c, apiErr, restDetails)
		}
	})
}

func (s *viewState) renderEnvInlineConfig(c *ui.Context) {
	t := tokens(c)
	cardInsetWell(c, ui.Column(c.Key("env-inline-config-well")).FillWidth().Padding(t.Density.Stack, t.Density.Section).Gap(t.Density.Stack)).Children(func() {
		// 1. Workspace directory
		effRoot := emptyText(s.settings.Effective.WorkspaceRoot)
		wsLabel := tr(c, "settings.workspace.label")
		wsErr := s.browseError(browseWorkspace.key, settingsPathError(s.workspace, effRoot))
		vStack(c, t.Density.Tight, func() {
			hWrap(c, t.Density.Row, func() {
				ui.Text(c, wsLabel).FontWeight(600).FontSize(t.Type.Caption).TextColor(t.Color.FgPrimary).Grow(1).MinWidth(0)
				if s.workspaceEdited() {
					smBadge(c, tr(c, "common.unsaved_changes"), stateWarning, badgeSoft)
				}
			})
			hWrap(c, t.Density.Row, func() {
				if studioTextBox(c, &s.workspace).Grow(1).MinWidth(200).Label(wsLabel).Submitted() {
					s.saveWorkspaceSettings(c)
				}
				button(c, tr(c, "browse.button")).Shrink(0).Disabled(s.busy || !s.canBrowse()).OnClick(func() { s.browsePath(&s.workspace, browseWorkspace) })
				primaryActionButton(c, tr(c, "common.save"), s.actionBusy("save-workspace")).Shrink(0).
					Disabled(!s.canSaveWorkspace()).OnClick(func() { s.saveWorkspaceSettings(c) })
			})
			if wsErr != "" {
				ui.Text(c, wsErr).FontSize(t.Type.Caption).TextColor(stateColor(c, stateDanger))
			}
		})

		cardDivider(c)

		// 2. Download source
		s.downloadSourceSettingRow(c)

		cardDivider(c)

		// 3. Download proxy
		s.proxySettingRows(c)
	})
}

func (s *viewState) sidebarEnvironmentRow(c *ui.Context) {
	if !s.envStripVisible() {
		return
	}
	t := tokens(c)
	st := s.effectiveEnvState()
	kind := s.envStripStateKind(st)
	running := st.Phase == core.EnvPhaseRunning
	failed := st.Phase == core.EnvPhaseFailed || st.Phase == core.EnvPhaseBoundBlocked
	label := s.envStripTitle(c, st)
	s.sidebarStatusRow(c, sidebarStatusSpec{
		key: "sidebar-env-status", label: label, ariaLabel: label,
		dot: !failed, dotPulse: running, kind: kind, highlight: failed, progress: -1,
		popWidth: c.Theme().Space(80),
		leadingWith: func(hovered bool) {
			if failed {
				components.Icon(c, remixicon.CircleAlert).Size(15, 15).TextColor(stateColor(c, kind)).Role(ui.RoleNone)
				return
			}
			if running {
				dotLoader(c, dots.PatternOrbit, 14, t.Color.Active.Solid, "")
				return
			}
			components.Icon(c, remixicon.SlidersHorizontal).Size(15, 15).TextColor(pick(hovered, t.Color.FgPrimary, t.Color.FgSecondary)).Role(ui.RoleNone)
		},
		open: &s.sidebarEnvOpen,
		pop: func(close func()) {
			vStack(c, t.Density.Row, func() {
				heading(c, label, 3)
				for _, step := range st.Steps {
					hRow(c, t.Density.Tight, func() {
						s.renderEnvStepChip(c, step)
						if step.Detail != "" {
							truncText(c, step.Detail, t.Type.Caption, 400, t.Color.FgSecondary, true).Grow(1)
						}
					}).MinWidth(0)
				}
				hWrap(c, t.Density.Tight, func() {
					if running && st.Cancelable {
						button(c, tr(c, "common.cancel")).OnClick(func() { s.cancelEnvironmentSetup(); close() })
					} else if st.Phase == core.EnvPhaseBoundBlocked {
						primaryActionButton(c, tr(c, "env.action.recheck"), false).OnClick(func() { s.startEnvironmentSetup(); close() })
					} else {
						primaryActionButton(c, tr(c, pick(st.Phase == core.EnvPhaseFailed, "common.retry", "env.action.resume_setup")), false).OnClick(func() { s.startEnvironmentSetup(); close() })
					}
					if canonicalPageID(s.selected) != "settings" && (s.service == nil || s.service.BoundPaths() == nil) {
						button(c, tr(c, "env.action.config")).OnClick(func() {
							s.envConfigOpen = true
							s.pageScroll().ScrollTo(0, 0, ui.Animation{})
							close()
						})
					}
				})
			})
		},
	})
}
