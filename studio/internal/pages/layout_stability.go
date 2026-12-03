package pages

import (
	"math"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/components"
)

// collapseTransition returns the shared height-collapse transition backed by
// motionAccordion tokens. When ReduceMotion is enabled, changes settle at once.
func collapseTransition(c *ui.Context) ui.ElementTransition {
	if c.Preferences().ReduceMotion {
		return ui.ElementTransition{Duration: -1, ExitDuration: -1}
	}
	k := motionAccordion
	tk := k.tokens()
	return ui.ElementTransition{
		Duration:     k.dur(tk.Duration),
		Ease:         motionEaseOut,
		ExitDuration: k.dur(tk.Exit),
		ExitEase:     motionEaseIn,
		Enter:        &ui.Motion{Collapse: true, Opacity: 0},
		Exit:         &ui.Motion{Collapse: true, Opacity: 0},
	}
}

// sizeHeightTransition smoothly eases container height changes (such as a
// message wrapping from one line to two) without snapping siblings below.
func sizeHeightTransition(c *ui.Context) ui.ElementTransition {
	if c.Preferences().ReduceMotion {
		return ui.ElementTransition{Duration: -1, ExitDuration: -1}
	}
	k := motionAccordion
	tk := k.tokens()
	return ui.ElementTransition{
		Duration: k.dur(tk.Duration),
		Ease:     motionEaseOut,
		Height:   true,
	}
}

// collapseReveal mounts a keyed column directly inside a persistent parent
// Column when visible is true so mygo animates both height and parent gap
// without leaving an empty ghost gap when hidden.
func collapseReveal(c *ui.Context, key string, visible bool, gap float32, fn func()) {
	if !visible {
		return
	}
	ui.Column(c.Key(key)).FillWidth().MinWidth(0).Gap(gap).
		Transition(collapseTransition(c)).Children(fn)
}

func captionLineHeight(c *ui.Context) float32 {
	t := tokens(c)
	_, h := c.MeasureText(0, ui.Span{Text: "Ag", Size: t.Type.Caption})
	return max(float32(16), float32(math.Ceil(float64(h))))
}

func shellLabelLineHeight(c *ui.Context) float32 {
	t := tokens(c)
	_, h := c.MeasureText(0, ui.Span{Text: "Ag", Size: t.Type.ShellLabel})
	return max(float32(13), float32(math.Ceil(float64(h))))
}

func boldStableWidth(c *ui.Context, label string, size float32) float32 {
	w, _ := c.MeasureText(0, ui.Span{Text: label, Size: size, Weight: 700})
	return float32(math.Ceil(float64(w)))
}

func tabularSampleWidth(c *ui.Context, sample string, size float32, weight int) float32 {
	span := ui.Span{Text: sample, Size: size, Weight: weight}
	w, _ := c.MeasureText(0, span)
	return float32(math.Ceil(float64(w))) + 2
}

func kvLabelWidth(c *ui.Context) float32 {
	w, _ := c.Size()
	base := max(float32(140), float32(math.Ceil(float64(c.Theme().Rem(12)))))
	if w > 0 && w < 720 {
		return min(base, 148)
	}
	return min(base, 200)
}

func buttonHorizontalPad(t designTokens, size controlSize) float32 {
	switch size {
	case sizeSM:
		return t.Density.Row
	case sizeLG:
		return t.Density.Section
	default:
		return t.Density.Stack
	}
}

func buttonFontSize(t designTokens, size controlSize) float32 {
	if size == sizeSM {
		return t.Type.Caption
	}
	return t.Type.Body
}

type busyHoldButtonState struct {
	idleWidth float32
	lastLabel string
}

// busyHoldButton keeps the button's exact measured idle width and height while
// active, showing a centered spinner in place of the label so adjacent controls
// never jump when a busy indicator appears or clears.
func busyHoldButton(c *ui.Context, variant components.ButtonVariant, label string, active bool) ui.Element {
	t := tokens(c)
	b := styleButtonSize(c, components.Button(c, "", variant), sizeMD).Label(label)
	if variant == components.ButtonSecondary {
		applySecondaryButtonPalette(c, b)
	}
	showSpinner := delayedVisible(c, b, "btn-spinner", active)
	st := ui.Local(b, "busy-hold-w", func() busyHoldButtonState {
		return busyHoldButtonState{lastLabel: label}
	})
	if st.lastLabel != label && !showSpinner {
		st.lastLabel = label
		st.idleWidth = 0
	}
	textW, _ := c.MeasureText(0, ui.Span{Text: label, Size: t.Type.Body})
	naturalW := float32(math.Ceil(float64(textW))) + t.Density.Stack*2 + 2
	if !showSpinner {
		if measured := b.LayoutBounds().W; measured > 0 {
			st.idleWidth = measured
		}
	}
	applyButtonOpticalPadding(b, t, sizeMD, buttonIconNone)
	if showSpinner {
		holdW := max(naturalW, st.idleWidth)
		b.Width(holdW).Justify(ui.Center).AlignItems(ui.Center)
		b.Children(func() {
			components.Spinner(c, components.SpinnerRing).Size(14, 14).
				Label(trf(c, "common.loading.action_busy", "label", label))
		})
		return b
	}
	b.Children(func() {
		ui.Text(c, label).SingleLine()
	})
	return b
}

type morphingButtonState struct {
	curLabel  string
	prevLabel string
	changedAt time.Time
}

// morphingLabelButton eases width over ~240ms ease-out and cross-fades labels
// when a control settles on a label of another length (1b), without reserving
// empty width for the longest possible label. Under ReduceMotion it snaps at once.
func morphingLabelButton(c *ui.Context, key string, variant components.ButtonVariant, size controlSize, label string) ui.Element {
	t := tokens(c)
	b := styleButtonSize(c, components.Button(c.Key(key), "", variant), size).Label(label)
	switch variant {
	case components.ButtonSecondary:
		applySecondaryButtonPalette(c, b)
	case components.ButtonOutline:
		if !c.Preferences().HighContrast {
			b.Background(t.Color.Surface).TextColor(t.Color.FgPrimary).Border(1, t.Color.BorderDefault)
			applyDeferredButtonFace(b, t.Radius.Control, t.Color.SurfaceHover, t.Color.SurfacePressed, t.Color.BorderStrong, t.Color.BorderStrong)
		}
	}
	fontSize := buttonFontSize(t, size)
	padX := buttonHorizontalPad(t, size)
	textW, _ := c.MeasureText(0, ui.Span{Text: label, Size: fontSize})
	targetW := float32(math.Ceil(float64(textW))) + padX*2 + 2

	st := ui.Local(b, "morph-label", func() morphingButtonState {
		return morphingButtonState{curLabel: label}
	})
	now := c.Now()
	if st.curLabel != label {
		st.prevLabel = st.curLabel
		st.curLabel = label
		st.changedAt = now
	}

	k := motionPage
	tk := k.tokens()
	morphDur := max(k.dur(tk.Duration), time.Millisecond)
	fadeDur := max(k.dur(tk.Fade), time.Millisecond)

	reduced := c.Preferences().ReduceMotion
	w := targetW
	if !reduced {
		w = b.AnimateWith("morph-w", targetW, morphDur, motionEaseOut)
	}
	b.Width(w).Justify(ui.Center).AlignItems(ui.Center).Clip()

	crossFading := !reduced && st.prevLabel != "" && !st.changedAt.IsZero() && now.Sub(st.changedAt) < fadeDur
	progress := float32(1)
	if crossFading {
		progress = float32(now.Sub(st.changedAt)) / float32(fadeDur)
		if progress < 0 {
			progress = 0
		} else if progress > 1 {
			progress = 1
		}
		c.After(16 * time.Millisecond)
	} else {
		st.prevLabel = ""
	}

	b.Children(func() {
		ui.Box(c).FillWidth().AlignItems(ui.Center).Justify(ui.Center).Children(func() {
			if crossFading {
				ui.Box(c).Absolute().Left(0).Right(0).Top(0).Bottom(0).
					AlignItems(ui.Center).Justify(ui.Center).Opacity(1 - progress).PassThrough().Children(func() {
					ui.Text(c, st.prevLabel).FontSize(fontSize).SingleLine()
				})
			}
			cur := ui.Text(c, label).FontSize(fontSize).SingleLine()
			if crossFading {
				cur.Opacity(progress)
			}
		})
	})
	return b
}

// stableFieldMessageSlot reserves a permanent single-line slot below a form
// control (1c): shows hint when present, empty room otherwise, replaced in
// place by an error message. Returns the active text element so the owning
// ui.Field can wire DescribedBy / ErrorMessage without duplicating visible text.
func stableFieldMessageSlot(c *ui.Context, hint, errMsg string) ui.Element {
	t := tokens(c)
	lineH := captionLineHeight(c)
	var msgEl ui.Element
	slot := ui.Column(c).FillWidth().MinWidth(0).MinHeight(lineH).
		Transition(sizeHeightTransition(c))
	slot.Children(func() {
		switch {
		case errMsg != "":
			msgEl = ui.Text(c, errMsg).FontSize(t.Type.Caption).TextColor(t.Color.Danger.Fg).Role(ui.RoleAlert)
		case hint != "":
			msgEl = ui.Text(c, hint).FontSize(t.Type.Caption).TextColor(t.Color.FgSecondary)
		default:
			ui.Box(c).Height(lineH)
		}
	})
	return msgEl
}

func elapsedPillMinWidth(c *ui.Context) float32 {
	t := tokens(c)
	sample := trf(c, "common.elapsed.running", "duration", formatElapsedDurationFor(contextLocale(c), 59*time.Minute+59*time.Second))
	return tabularSampleWidth(c, sample, t.Type.Caption, 400)
}
