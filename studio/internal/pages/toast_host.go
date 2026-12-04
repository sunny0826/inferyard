package pages

import (
	"fmt"
	"math"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/components"
	"inferyard/studio/internal/dots"
	"inferyard/studio/internal/icons/remixicon"
)

type toastKind int

const (
	toastKindStatus toastKind = iota
	toastKindAction
	toastKindProgress
	toastKindDanger
	toastKindWarning
)

type toastSpec struct {
	ID            string
	Kind          toastKind
	Title         string
	Action        string
	OnAction      func()
	RestoredTitle string
	Duration      time.Duration
	Phase         int
	CloseOnly     bool
	FromProgress  bool
}

type toastRenderData struct {
	ID           string
	Kind         toastKind
	Phase        int
	CreatedAt    time.Time
	Duration     time.Duration
	ShowClose    bool
	FromProgress bool
}

type toastCountdownState struct {
	phase     int
	startedAt time.Time
	elapsed   time.Duration
	lastFrame time.Time
}

var toastResizeEase = ui.CubicBezier(0.32, 0.72, 0, 1)

func statusToastDuration(title string) time.Duration {
	n := utf8.RuneCountInString(strings.TrimSpace(title))
	switch {
	case n <= 10:
		return 3200 * time.Millisecond
	case n <= 20:
		return 4000 * time.Millisecond
	default:
		return 5000 * time.Millisecond
	}
}

func (s *viewState) enqueueToast(spec toastSpec) {
	if strings.TrimSpace(spec.Title) == "" && !spec.CloseOnly {
		return
	}
	s.pendingToasts = append(s.pendingToasts, spec)
}

func (s *viewState) enqueueStatusToast(title string) {
	title = strings.TrimSpace(title)
	if title == "" {
		return
	}
	s.enqueueToast(toastSpec{
		ID:       "studio-status-toast",
		Kind:     toastKindStatus,
		Title:    title,
		Duration: statusToastDuration(title),
	})
}

func (s *viewState) enqueueErrorToast(title string) {
	title = strings.TrimSpace(title)
	if title == "" {
		return
	}
	s.enqueueToast(toastSpec{
		ID:       "studio-error-toast",
		Kind:     toastKindDanger,
		Title:    title,
		Duration: 5 * time.Second,
	})
}

func (s *viewState) enqueueWarningToast(title string) {
	title = strings.TrimSpace(title)
	if title == "" {
		return
	}
	s.enqueueToast(toastSpec{
		ID:       "studio-warning-toast",
		Kind:     toastKindWarning,
		Title:    title,
		Duration: 4500 * time.Millisecond,
	})
}

func (s *viewState) enqueueActionToast(id, title, actionLabel, restoredTitle string, duration time.Duration, onAction func()) {
	if id == "" {
		id = "studio-action-toast"
	}
	if duration < 5*time.Second {
		duration = 6 * time.Second
	}
	s.enqueueToast(toastSpec{
		ID:            id,
		Kind:          toastKindAction,
		Title:         strings.TrimSpace(title),
		Action:        actionLabel,
		OnAction:      onAction,
		RestoredTitle: strings.TrimSpace(restoredTitle),
		Duration:      duration,
	})
}

func (s *viewState) enqueueProgressToast(id, title string) {
	if id == "" {
		id = "studio-progress-toast"
	}
	s.enqueueToast(toastSpec{
		ID:       id,
		Kind:     toastKindProgress,
		Title:    strings.TrimSpace(title),
		Duration: -1,
	})
}

func (s *viewState) resolveProgressToast(id, title, actionLabel string, onAction func()) {
	if id == "" {
		id = "studio-progress-toast"
	}
	duration := 3200 * time.Millisecond
	if actionLabel != "" {
		duration = 5 * time.Second
	}
	s.enqueueToast(toastSpec{
		ID:           id,
		Kind:         toastKindStatus,
		Title:        strings.TrimSpace(title),
		Action:       actionLabel,
		OnAction:     onAction,
		Duration:     duration,
		Phase:        1,
		FromProgress: true,
	})
}

func (s *viewState) failProgressToast(id, title string) {
	if id == "" {
		id = "studio-progress-toast"
	}
	s.enqueueToast(toastSpec{
		ID: id, Kind: toastKindDanger, Title: strings.TrimSpace(title),
		Duration: 4500 * time.Millisecond, Phase: 1, FromProgress: true,
	})
}

func (s *viewState) dismissToast(id string) {
	s.enqueueToast(toastSpec{ID: id, CloseOnly: true})
}

func (s *viewState) flushToasts(c *ui.Context) {
	if s.pendingToast != "" {
		message := s.pendingToast
		s.pendingToast = ""
		s.enqueueStatusToast(message)
	}
	if len(s.pendingToasts) == 0 {
		return
	}
	queue := s.pendingToasts
	s.pendingToasts = nil
	now := time.Now()
	for _, spec := range queue {
		if spec.CloseOnly {
			c.CloseToast(spec.ID)
			if s.activeToastID == spec.ID {
				s.activeToastID = ""
			}
			continue
		}
		if s.activeToastID != "" && s.activeToastID != spec.ID {
			c.CloseToast(s.activeToastID)
		}
		s.activeToastID = spec.ID
		s.toastPhase++
		phase := s.toastPhase
		if spec.Phase > 0 {
			phase = s.toastPhase
		}
		timeout := spec.Duration
		if timeout == 0 {
			timeout = statusToastDuration(spec.Title)
		}
		showClose := spec.Kind == toastKindAction || spec.Action != ""
		var onAction func()
		if spec.OnAction != nil {
			specCopy := spec
			onAction = func() {
				specCopy.OnAction()
				if specCopy.RestoredTitle != "" {
					s.enqueueToast(toastSpec{
						ID:       specCopy.ID,
						Kind:     toastKindStatus,
						Title:    specCopy.RestoredTitle,
						Duration: 1500 * time.Millisecond,
						Phase:    1,
					})
				}
			}
		}
		c.AddToast(ui.Toast{
			ID:       spec.ID,
			Title:    spec.Title,
			Timeout:  timeout,
			Action:   spec.Action,
			OnAction: onAction,
			Data: toastRenderData{
				ID:           spec.ID,
				Kind:         spec.Kind,
				Phase:        phase,
				CreatedAt:    now,
				Duration:     timeout,
				ShowClose:    showClose,
				FromProgress: spec.FromProgress,
			},
		})
	}
}

func studioToasts(c *ui.Context) {
	t := tokens(c)
	reduced := c.Preferences().ReduceMotion
	const topInset float32 = 8

	exitMotion := &ui.Motion{Y: -6, Scale: .96, Opacity: 0}
	exitDuration := motionToast.dur(motionToast.tokens().Exit)
	resizeDuration := 380 * time.Millisecond
	if reduced {
		exitMotion = &ui.Motion{Opacity: 0}
		resizeDuration = 150 * time.Millisecond
	}

	ui.ToastViewportBase(c, func(viewport ui.Element, toasts []ui.Toast) {
		viewport.AlignItems(ui.Center).Justify(ui.Start).Padding(topInset, 16, 16, 16)
		if len(toasts) == 0 {
			return
		}
		// Keep one toast visible at a time: always render the newest one.
		toast := toasts[len(toasts)-1]
		data, ok := toast.Data.(toastRenderData)
		if !ok {
			data = toastRenderData{
				Kind:      toastKindStatus,
				Phase:     1,
				Duration:  statusToastDuration(toast.Title),
				ShowClose: toast.Action != "",
			}
		}

		parts := ui.ToastBase(c, toast)
		paused := viewport.Hovered() || viewport.FocusWithin()

		padRight := t.Density.Stack
		if data.ShowClose || toast.Action != "" {
			padRight = t.Density.Row
		}
		pill := applyShadow(
			parts.Root.MinHeight(t.Control.MD+4).MaxWidth(560).
				Padding(t.Density.Row, padRight, t.Density.Row, t.Density.Row).
				Radius(t.Radius.Floating).Clip().
				Background(t.Color.Elevated).
				Border(1, t.Color.BorderDefault),
			t.Elevation.MD,
		).Transition(ui.ElementTransition{
			Duration:     resizeDuration,
			Ease:         toastResizeEase,
			ExitDuration: exitDuration,
			ExitEase:     ui.EaseIn,
			Width:        true,
			Colors:       reduced,
			Exit:         exitMotion,
		})
		edgeEntrance(c, pill.TransformOrigin(.5, 0), -1)

		pill.Children(func() {
			ui.Row(c).AlignItems(ui.Center).Gap(t.Density.Row).MinWidth(0).Children(func() {
				studioToastIcon(c, pill, data, paused, reduced)
				studioToastBody(c, parts, toast, data, reduced)
			})
		})
	})
}

func toastIconColorsAndGlyph(t designTokens, kind toastKind) (bg, fg ui.Color, icon func() *ui.SVG) {
	switch kind {
	case toastKindDanger:
		return t.Color.Danger.SubtleBg, t.Color.Danger.Fg, remixicon.CircleAlert
	case toastKindWarning:
		return t.Color.Warning.SubtleBg, t.Color.Warning.Fg, remixicon.TriangleAlert
	default:
		return t.Color.Success.SubtleBg, t.Color.Success.Fg, remixicon.Check
	}
}

func studioToastIcon(c *ui.Context, host ui.Element, data toastRenderData, paused, reduced bool) {
	t := tokens(c)
	iconTransition := ui.ElementTransition{
		Duration:     300 * time.Millisecond,
		Ease:         toastResizeEase,
		ExitDuration: 180 * time.Millisecond,
		ExitEase:     ui.EaseIn,
		Enter:        &ui.Motion{Scale: .5, Rotate: -40, Blur: 4, Opacity: 0},
		Exit:         &ui.Motion{Scale: .5, Blur: 4, Opacity: 0},
	}
	if reduced {
		iconTransition = ui.ElementTransition{
			Duration:     150 * time.Millisecond,
			ExitDuration: 150 * time.Millisecond,
			Enter:        &ui.Motion{Opacity: 0},
			Exit:         &ui.Motion{Opacity: 0},
		}
	}

	innerRadius := concentricRadius(t.Radius.Floating, t.Density.Row)
	ui.Box(c).Size(24, 24).Shrink(0).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
		if data.Kind == toastKindProgress || ((data.Kind == toastKindStatus || data.Kind == toastKindDanger) && data.FromProgress) {
			bg, fg, pat := t.Color.Active.SubtleBg, t.Color.Active.Fg, dots.PatternOrbit
			switch data.Kind {
			case toastKindStatus:
				bg, fg, pat = t.Color.Success.SubtleBg, t.Color.Success.Fg, dots.PatternCheck
			case toastKindDanger:
				bg, fg, pat = t.Color.Danger.SubtleBg, t.Color.Danger.Fg, dots.PatternCross
			}
			ui.Box(c.Key("toast-dots-slot-"+data.ID)).
				Size(24, 24).Radius(innerRadius).AlignItems(ui.Center).Justify(ui.Center).
				Background(bg).Children(func() {
				dotStatusMorph(c, "toast-dots-"+data.ID, pat, 16, fg, "")
			})
			return
		}
		slot := ui.Box(c.Key(fmt.Sprintf("toast-icon-%d-%d", data.Kind, data.Phase))).
			Size(24, 24).Radius(innerRadius).AlignItems(ui.Center).Justify(ui.Center).
			Transition(iconTransition)

		switch data.Kind {
		case toastKindAction:
			slot.Background(t.Color.AccentSubtleBg).Children(func() {
				studioCountdownRing(c, host, data, paused, reduced)
			})
		default:
			bg, fg, glyph := toastIconColorsAndGlyph(t, data.Kind)
			slot.Background(bg).Children(func() {
				components.Icon(c, glyph).Size(14, 14).TextColor(fg).Role(ui.RoleNone)
			})
		}
	})
}

func studioToastBody(c *ui.Context, parts ui.ToastParts, toast ui.Toast, data toastRenderData, reduced bool) {
	t := tokens(c)
	contentTransition := ui.ElementTransition{
		Duration:     300 * time.Millisecond,
		Ease:         toastResizeEase,
		ExitDuration: motionToast.dur(motionToast.tokens().Exit),
		ExitEase:     motionEaseIn,
		Exit:         &ui.Motion{Y: -5, Blur: 4, Opacity: 0},
	}
	if reduced {
		contentTransition.Exit = &ui.Motion{Opacity: 0}
	}

	innerRadius := concentricRadius(t.Radius.Floating, t.Density.Row)
	body := ui.Row(c.Key(fmt.Sprintf("toast-body-%d", data.Phase))).
		AlignItems(ui.Center).Gap(t.Density.Row).MinWidth(0).Transition(contentTransition)
	contentEntrance(c, body, motionToast, 0, 6)
	body.Children(func() {
		ui.Text(c, toast.Title).FontSize(t.Type.Body).TextColor(t.Color.FgPrimary).MaxWidth(420).MinWidth(0).SingleLine()
		if toast.Action != "" || data.ShowClose {
			ui.Row(c).Shrink(0).AlignItems(ui.Center).Gap(t.Density.Tight).Children(func() {
				if toast.Action != "" {
					btn := parts.ActionButton().MinHeight(t.Control.SM).Padding(0, t.Density.Stack).Radius(innerRadius).
						AlignItems(ui.Center).Justify(ui.Center).Label(toast.Action)
					if btn.Pressed() {
						btn.Background(t.Color.AccentSelection)
					} else if btn.Hovered() {
						btn.Background(t.Color.AccentSubtleBg)
					}
					btn.Children(func() {
						ui.Text(c, toast.Action).FontSize(t.Type.Caption).Bold().TextColor(t.Color.Active.Fg).SingleLine()
					})
				}
				if data.ShowClose {
					closeLabel := tr(c, "common.toast.dismiss")
					closeBtn := parts.CloseButton().Size(t.Control.SM, t.Control.SM).Radius(innerRadius).
						AlignItems(ui.Center).Justify(ui.Center).Label(closeLabel)
					if closeBtn.Pressed() {
						closeBtn.Background(t.Color.SurfacePressed)
					} else if closeBtn.Hovered() {
						closeBtn.Background(t.Color.SurfaceHover)
					}
					closeBtn.Children(func() {
						components.Icon(c, remixicon.X).Size(14, 14).TextColor(t.Color.FgSecondary).Role(ui.RoleNone)
					})
					studioTooltip(c, closeBtn, closeLabel)
				}
			})
		}
	})
}

func studioCountdownRing(c *ui.Context, host ui.Element, data toastRenderData, paused, reduced bool) {
	t := tokens(c)
	cd := ui.Local(host, "countdown", func() toastCountdownState {
		now := time.Now()
		return toastCountdownState{phase: data.Phase, startedAt: now, lastFrame: now}
	})
	now := time.Now()
	if cd.phase != data.Phase {
		cd.phase = data.Phase
		cd.startedAt = now
		cd.elapsed = 0
		cd.lastFrame = now
	} else {
		if !paused && !cd.lastFrame.IsZero() {
			if delta := now.Sub(cd.lastFrame); delta > 0 && delta < 2*time.Second {
				cd.elapsed += delta
			}
		}
		cd.lastFrame = now
	}
	total := data.Duration
	if total <= 0 {
		total = 6 * time.Second
	}
	remaining := max(0, total-cd.elapsed)
	fraction := float64(remaining) / float64(total)
	secs := int(math.Ceil(remaining.Seconds()))
	if secs < 1 {
		secs = 1
	}
	if reduced && !paused && remaining > 0 {
		if wait := remaining - time.Duration(secs-1)*time.Second + 15*time.Millisecond; wait > 0 {
			c.After(wait)
		}
	}

	ui.Box(c).Size(24, 24).AlignItems(ui.Center).Justify(ui.Center).Draw(func(p *ui.Painter, r ui.Rect) {
		cx, cy := r.X+r.W/2, r.Y+r.H/2
		rad := float32(8.5)
		p.Stroke(ui.Rect{X: cx - rad, Y: cy - rad, W: rad * 2, H: rad * 2}, t.Color.Active.Solid.Alpha(.18), rad, 1.75)
		if fraction > 0.01 {
			start := -math.Pi / 2
			end := start + 2*math.Pi*fraction
			p.StrokePolyline(arcPoints(cx, cy, rad, start, end, 24), 1.75, t.Color.Active.Solid)
		}
		if !paused && remaining > 0 && !reduced {
			p.AnimationFrame()
		}
	}).Children(func() {
		ui.Text(c, fmt.Sprintf("%d", secs)).FontSize(c.Theme().Rem(.80)).Bold().FontFeatures("tnum").TextColor(t.Color.FgPrimary).SingleLine()
	})
}

func arcPoints(cx, cy, radius float32, startAngle, endAngle float64, segments int) [][2]float32 {
	if segments < 2 {
		segments = 2
	}
	pts := make([][2]float32, 0, segments+1)
	for i := 0; i <= segments; i++ {
		t := float64(i) / float64(segments)
		a := startAngle + (endAngle-startAngle)*t
		pts = append(pts, [2]float32{
			cx + radius*float32(math.Cos(a)),
			cy + radius*float32(math.Sin(a)),
		})
	}
	return pts
}
