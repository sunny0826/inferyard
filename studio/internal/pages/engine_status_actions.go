package pages

import (
	"math"

	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/components"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/dots"
	"inferyard/studio/internal/icons/remixicon"
	"inferyard/studio/internal/l10n"
)

type engineHeaderActionOptions struct {
	statusText  string
	actionLabel string
	kind        stateKind
	action      string
	busy        bool
	disabled    bool
	tooltip     string
}

func enginePillSolidFill(dark, pressed bool, kind stateKind) ui.Color {
	bp := paletteFor(dark).buttons
	pick := func(token, tokenPressed ui.Color, light, lightPressed, darkH, darkPressed string) ui.Color {
		if pressed && tokenPressed.A > 0 {
			return tokenPressed
		}
		if !pressed && token.A > 0 {
			return token
		}
		if dark {
			if pressed {
				return ui.Hex(darkPressed)
			}
			return ui.Hex(darkH)
		}
		if pressed {
			return ui.Hex(lightPressed)
		}
		return ui.Hex(light)
	}
	switch kind {
	case stateDanger:
		return pick(bp.dangerSolid, bp.dangerSolidPressed, "#be2436", "#9f1c2c", "#c93647", "#b02c3b")
	case stateActive:
		return pick(ui.Color{}, ui.Color{}, "#255b98", "#255b98", "#2e6db0", "#2e6db0")
	default:
		return pick(bp.engineRunning, bp.engineRunningPressed, "#16794b", "#0f5434", "#208a58", "#197449")
	}
}

func engineHeaderActionButton(c *ui.Context, opts engineHeaderActionOptions) ui.Element {
	return withDisabledTooltip(c, opts.tooltip, func() ui.Element {
		t := tokens(c)
		theme := c.Theme()
		scale := stateScale(c, opts.kind)
		actionText := tr(c, "common.start")
		if opts.action == "stop" {
			actionText = tr(c, "common.stop")
		} else if opts.kind == stateDanger {
			actionText = tr(c, "common.retry")
		}
		wStatus, _ := c.MeasureText(0, ui.Span{Text: opts.statusText, Size: t.Type.Caption, Weight: 700})
		wAction, _ := c.MeasureText(0, ui.Span{Text: actionText, Size: t.Type.Caption, Weight: 700})
		pillMinW := max(float32(86), float32(math.Ceil(float64(max(wStatus, wAction)+12+theme.Space(1.5)+theme.Space(5.25)+4))))
		b := ui.ButtonBase(c).MinWidth(pillMinW).MinHeight(t.Control.SM).Padding(0, theme.Space(3), 0, theme.Space(2.25)).Radius(t.Radius.Full).Label(opts.actionLabel)
		b.Disabled(opts.disabled)

		showSpinner := opts.busy
		if opts.action == "start" {
			showSpinner = delayedVisible(c, b, "engine-start-spinner", opts.busy)
		}

		labelText := opts.statusText
		hovered := !b.IsDisabled() && (b.Hovered() || b.Pressed() || b.FocusVisible())
		if hovered {
			labelText = actionText
		}

		var bg, border, fg, iconFg ui.Color
		borderWidth := float32(1)
		switch {
		case c.Preferences().HighContrast:
			borderWidth = 1.5
			if b.IsDisabled() {
				bg, border, fg = t.Color.Sunken, t.Color.BorderSubtle, t.Color.FgDisabled
				iconFg = fg
			} else {
				bg, border, fg = t.Color.Surface, scale.Border, t.Color.FgPrimary
				iconFg = fg
				if b.Pressed() {
					bg = t.Color.SurfacePressed
				} else if b.Hovered() {
					bg = t.Color.SurfaceHover
				}
				if hovered {
					if opts.action == "stop" {
						border = t.Color.Danger.Solid
					} else {
						border = t.Color.Success.Solid
					}
				}
			}
		case opts.action == "stop":
			if b.IsDisabled() {
				bg, border, fg = scale.SubtleBg, scale.Solid.Alpha(.16), scale.Fg.Alpha(.58)
				iconFg = scale.Solid.Alpha(.55)
			} else {
				fg = ui.Hex("#ffffff")
				iconFg = fg
				fillKind := opts.kind
				if hovered {
					fillKind = stateDanger
				}
				bg = enginePillSolidFill(c.Theme().Dark, b.Pressed(), fillKind)
				border = bg
				b.Shadow(0, 1, 3, 0, ui.RGBA(0, 0, 0, .14))
			}
		default:
			if b.IsDisabled() {
				bg, border, fg = t.Color.Sunken, t.Color.BorderSubtle, t.Color.FgDisabled
				iconFg = fg
			} else if hovered {
				fg = ui.Hex("#ffffff")
				iconFg = fg
				bg = enginePillSolidFill(c.Theme().Dark, b.Pressed(), stateSuccess)
				border = bg
				b.Shadow(0, 1, 3, 0, ui.RGBA(0, 0, 0, .14))
			} else if opts.kind == stateDanger {
				bg, border, fg = scale.SubtleBg, scale.Solid.Alpha(.34), scale.Fg
				iconFg = fg
				b.Shadow(0, 1, 2, 0, ui.RGBA(0, 0, 0, .06))
			} else {
				bg, border, fg = t.Color.Surface, t.Color.BorderStrong, t.Color.FgPrimary
				iconFg = t.Color.Success.Fg
				b.Shadow(0, 1, 2, 0, ui.RGBA(0, 0, 0, .07))
			}
		}

		b.Background(bg).Border(borderWidth, border).TextColor(fg)
		b.Children(func() {
			ui.Row(c).AlignItems(ui.Center).Justify(ui.Center).Gap(theme.Space(1.5)).Children(func() {
				ui.Box(c).Size(12, 12).Shrink(0).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
					switch {
					case showSpinner:
						dotLoader(c, dots.PatternSpinner, 12, iconFg, trf(c, "engine.action.in_progress", "action", opts.actionLabel))
					case opts.action == "stop" && b.IsDisabled():
						ui.Box(c).Size(6, 6).Radius(t.Radius.Full).Background(iconFg)
					case opts.action == "stop":
						ui.Box(c).Size(8, 8).Radius(2).Background(iconFg)
					default:
						components.Icon(c, remixicon.Play).Size(11, 11).TextColor(iconFg)
					}
				})
				ui.Text(c, labelText).Bold().FontSize(t.Type.Caption).TextColor(fg).SingleLine()
			})
		})
		return b
	})
}

func (s *viewState) openEngineWebUI(c *ui.Context, rawURL string) {
	u, ok := validLoopbackURL(rawURL)
	if !ok {
		return
	}
	if s.preview != nil {
		s.enqueueStatusToast(tr(c, "engine.toast.webui_opened_preview"))
		return
	}
	c.OpenURLThen(u, func(err error) {
		if err != nil {
			s.enqueueErrorToast(l10n.TR("engine.toast.webui_open_failed"))
			return
		}
		s.enqueueStatusToast(l10n.TR("engine.toast.webui_opened"))
	})
}

func (s *viewState) copyEngineEndpoint(c *ui.Context, rawURL string) {
	if u, ok := validLoopbackURL(rawURL); ok {
		s.copyToClipboardKeys(c, u, "engine.toast.endpoint_copied_preview", "engine.toast.endpoint_copied", "engine.toast.endpoint_copy_failed")
	}
}

func (s *viewState) openEngineCardLog(logPath string) {
	if s.preview != nil {
		s.enqueueStatusToast(l10n.TR("engine.toast.no_log_preview"))
		return
	}
	s.openEngineLogFile(logPath)
}

func (s *viewState) managedEngineCandidate() string {
	if s.task.start.candidate != "" {
		return s.task.start.candidate
	}
	return s.candidate
}

func (s *viewState) canStartManagedEngine() bool {
	state := s.engineState.State
	return (state == "" || state == "stopped" || state == "failed") &&
		!s.busy && !s.newTaskPending && !s.queueActivity().active() && s.managedEngineCandidate() != ""
}

func (s *viewState) startManagedEngine() {
	if !s.canStartManagedEngine() {
		return
	}
	candidate := s.managedEngineCandidate()
	if s.simulate(previewManagedEngine{candidate: candidate}) {
		return
	}
	const toastID = "start-managed-engine"
	s.engineStartToastID = toastID
	s.enqueueProgressToast(toastID, l10n.TR("engine.toast.starting"))
	s.guideWorkAs("start-engine", func() (string, *core.ApiError) {
		state, e := s.service.StartEngine(candidate)
		if e != nil {
			s.engineStartToastID = ""
			s.failProgressToast(toastID, l10n.TR("engine.toast.start_failed"))
			return "", e
		}
		if state.State == "running" {
			s.engineStartToastID = ""
			s.resolveProgressToast(toastID, l10n.TR("common.engine_ready"), "", nil)
		}
		return "", nil
	})
}

func (s *viewState) stopOrphanButton(c *ui.Context) {
	if s.destructiveDialog(c, destructiveOption{
		kind: destructiveStopOrphan, label: tr(c, "engine.orphan.stop"), confirmLabel: tr(c, "engine.orphan.stop_confirm"),
		prompt:   tr(c, "engine.orphan.stop_prompt"),
		disabled: s.busy || s.running() != nil,
	}) {
		if s.simulate(previewStopEngine) {
			return
		}
		s.work(func() (string, *core.ApiError) {
			state, e := s.service.StopOrphanEngine()
			if state.State == "stopped" {
				return l10n.TR("engine.orphan.stopped_cleared"), e
			}
			return l10n.TR("engine.orphan.stop_requested"), e
		})
	}
	collapseReveal(c, "engine-orphan-discard", orphanRecordRecoverable(s.engineState), tokens(c).Density.Tight, func() {
		if s.destructiveDialog(c, destructiveOption{
			kind: destructiveDiscardOrphan, label: tr(c, "engine.orphan.discard"), confirmLabel: tr(c, "engine.orphan.discard_confirm"),
			prompt:   tr(c, "engine.orphan.discard_prompt"),
			disabled: s.busy || s.running() != nil,
		}) {
			if s.simulate(previewStopEngine) {
				return
			}
			s.work(func() (string, *core.ApiError) {
				_, e := s.service.DiscardOrphanRecord()
				return l10n.TR("engine.orphan.discarded"), e
			})
		}
	})
}

func orphanRecordRecoverable(state core.EngineState) bool {
	if state.State != "orphaned" || state.Error == nil {
		return false
	}
	switch state.Error.Code {
	case "engine_owner_invalid", "service_identity_unreadable", "engine_owner_remove_failed":
		return true
	}
	return false
}
