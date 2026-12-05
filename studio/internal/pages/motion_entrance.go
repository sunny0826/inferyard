package pages

import (
	"time"

	"github.com/egoist/mygo/ui"
)

// entrance is where an element starts as it comes in. One progress channel
// (which may overshoot 1) moves its offset and per-axis scale; a second,
// shorter channel fades it, so it is fully shown before it settles.
type entrance struct {
	kind     motionKind
	x, y     float32 // start offset in DIPs
	sx, sy   float32 // start scale per axis; 0 means 1
	fadeFrom float32 // start opacity
	move     ui.Animation
	fade     ui.Animation
	delay    time.Duration
}

const (
	motionProgressKey = "motion.p"
	motionFadeKey     = "motion.o"
)

// play runs the entrance on el the first frame it shows, and again when
// the debug tuner replays its kind. A running entrance is never restarted
// by a rebuild, so an interrupting close leaves from where it is.
func (e entrance) play(c *ui.Context, el ui.Element) ui.Element {
	if !el.Valid() || motionInstant {
		return el
	}
	reduced := c.Preferences().ReduceMotion
	move, fade := e.move, e.fade
	if move.Duration == 0 && move.Spring == (ui.SpringOptions{}) {
		move = e.kind.curve(e.kind.tokens().Duration, motionEaseOut)
	}
	if fade.Duration == 0 {
		fade = e.kind.curve(e.kind.tokens().Fade, ui.EaseOut)
	}
	if !reduced {
		move.Delay += e.kind.dur(e.delay)
		fade.Delay += e.kind.dur(e.delay)
	}
	fade.NonMotion = true
	epoch := ui.Local(el, "motion.epoch", func() int { return -1 })
	if epoch != nil && (*epoch != motionEpochs[e.kind] || el.Bounds() == (ui.Rect{})) {
		*epoch = motionEpochs[e.kind]
		el.Jump(motionProgressKey, 0)
		el.Jump(motionFadeKey, e.fadeFrom)
	}
	p := el.AnimateTo(motionProgressKey, 1, move)
	o := el.AnimateTo(motionFadeKey, 1, fade)
	if o < 1 {
		el.Opacity(max(0, o))
	}
	if p != 1 && !reduced {
		q := 1 - p
		sx, sy := e.sx, e.sy
		if sx == 0 {
			sx = 1
		}
		if sy == 0 {
			sy = 1
		}
		el.Transform(ui.Scaling(1-(1-sx)*q, 1-(1-sy)*q).Then(ui.Translation(e.x*q, e.y*q)))
	}
	return el
}

// exitTransition makes el leave over the kind's exit time on ease-in,
// toward m, from wherever its entrance had got to. Layout changes while it
// is shown do not animate.
func exitTransition(k motionKind, m ui.Motion) ui.ElementTransition {
	if motionInstant {
		return ui.ElementTransition{}
	}
	return ui.ElementTransition{
		Duration:     k.dur(k.tokens().Exit),
		Ease:         motionEaseIn,
		ExitDuration: k.dur(k.tokens().Exit),
		ExitEase:     motionEaseIn,
		Colors:       true,
		Exit:         &m,
	}
}

// openSide is the way an attached element opens from its trigger.
type openSide struct{ dx, dy float32 }

func anchorFractions(a ui.Anchor) (fx, fy float32) {
	switch a {
	case ui.AnchorTopStart:
		a = ui.AnchorTopLeft
	case ui.AnchorStart:
		a = ui.AnchorLeft
	case ui.AnchorBottomStart:
		a = ui.AnchorBottomLeft
	case ui.AnchorTopEnd:
		a = ui.AnchorTopRight
	case ui.AnchorEnd:
		a = ui.AnchorRight
	case ui.AnchorBottomEnd:
		a = ui.AnchorBottomRight
	}
	return float32(a%3) / 2, float32(a/3) / 2
}

// attachedSide reads which way the layout opened el from its target,
// after any flip.
func attachedSide(el ui.Element) openSide {
	at, self := el.AttachedAnchors()
	ax, ay := anchorFractions(at)
	sx, sy := anchorFractions(self)
	var s openSide
	switch {
	case ay == 1 && sy == 0:
		s.dy = 1
	case ay == 0 && sy == 1:
		s.dy = -1
	}
	switch {
	case ax == 1 && sx == 0:
		s.dx = 1
	case ax == 0 && sx == 1:
		s.dx = -1
	}
	if s.dx == 0 && s.dy == 0 {
		s.dy = 1
	}
	return s
}

// bounceForWidth shrinks the overshoot of larger surfaces: full bounce up
// to 240 DIPs wide, about half of it from 420.
func bounceForWidth(y1 float64, width float32) float64 {
	f := float64(min(max((480-width)/240, 0.45), 1))
	return 1 + (y1-1)*f
}

// attachedEntrance is the squash-and-offset entrance of a popover, menu or
// side panel opening from its trigger (presets 2a, 2b). side picks the
// opening axis; the origin sits on the trigger's side via AttachedOrigin.
func attachedEntrance(c *ui.Context, el ui.Element, kind motionKind, width float32) ui.Element {
	tk := kind.tokens()
	side := attachedSide(el)
	e := entrance{kind: kind}
	e.move = kind.curve(tk.Duration, motionBounceEase(bounceForWidth(tk.BounceY1, width)))
	exit := ui.Motion{Opacity: 0, Scale: 0.96}
	if kind == motionSubmenu && side.dx != 0 {
		e.x, e.sx, e.sy = -side.dx*float32(tk.Offset), float32(tk.Squash), 0.98
		exit.X = -side.dx * 4
	} else {
		dy := side.dy
		if dy == 0 {
			dy = 1
		}
		e.y, e.sx, e.sy = -dy*float32(tk.Offset), 0.96, float32(tk.Squash)
		exit.Y = -dy * 4
	}
	el.AttachedOrigin().Transition(exitTransition(kind, exit))
	return e.play(c, el)
}

// contentEntrance is principle e: the content of a surface follows it a
// little later, sliding in from x DIPs and from opacity 0.72.
func contentEntrance(c *ui.Context, el ui.Element, kind motionKind, x, y float32) ui.Element {
	tk := kind.tokens()
	return entrance{
		kind: kind, x: x, y: y, fadeFrom: 0.72, delay: tk.Lag,
		move: kind.curve(max(tk.Duration, 240*time.Millisecond)-tk.Lag, motionEaseOut),
		fade: kind.curve(tk.Fade, ui.EaseOut),
	}.play(c, el)
}

// recede: the content behind an open dialog, preview or drawer shrinks to
// 0.95 and blurs. Layers ask for it while open; the shell applies it once
// every layer of the frame has been built.
var recedeDemand bool

func requestRecede() { recedeDemand = true }

func applyRecede(c *ui.Context, root ui.Element) {
	want := recedeDemand
	recedeDemand = false
	if !root.Valid() || motionInstant {
		return
	}
	target := float32(0)
	d := 240 * time.Millisecond
	if want {
		target, d = 1, 360*time.Millisecond
	}
	r := root.AnimateTo("motion.recede", target, ui.Animation{
		Duration: max(time.Duration(float64(d)/motionPlayback), time.Millisecond), Ease: motionEaseRecede,
	})
	if r <= 0.001 {
		return
	}
	if !c.Preferences().ReduceMotion {
		s := 1 - 0.05*r
		root.Transform(ui.Scaling(s, s))
	}
	root.Blur(4 * r)
}

// tooltipTransition keeps a tooltip gliding between neighbouring triggers
// (its warm handoff) and makes it leave quickly; tooltipEntrance brings it
// in the first frame it shows.
func tooltipTransition(reduced bool) ui.ElementTransition {
	if motionInstant {
		return ui.ElementTransition{}
	}
	k := motionTooltip
	return ui.ElementTransition{
		Duration:     k.dur(k.tokens().Duration),
		Ease:         motionEaseOut,
		ExitDuration: k.dur(k.tokens().Exit),
		ExitEase:     motionEaseIn,
		Position:     !reduced,
		Colors:       reduced,
		Exit:         &ui.Motion{Opacity: 0, Scale: 0.97},
	}
}

// tooltipEntrance is preset 2f: from the trigger's side, 4 DIPs toward it
// and a little smaller, without a bounce.
func tooltipEntrance(c *ui.Context, tip ui.Element) ui.Element {
	tk := motionTooltip.tokens()
	side := attachedSide(tip)
	s := float32(tk.StartScale)
	tip.AttachedOrigin()
	return entrance{
		kind: motionTooltip,
		x:    -side.dx * float32(tk.Offset), y: -side.dy * float32(tk.Offset),
		sx: s, sy: s,
		move: motionTooltip.curve(tk.Duration, motionEaseOut),
		fade: motionTooltip.curve(tk.Fade, ui.EaseOut),
	}.play(c, tip)
}

// scrimTransition fades a modal layer's dim in and out with its surface.
func scrimTransition(k motionKind) ui.ElementTransition {
	tk := k.tokens()
	return ui.ElementTransition{
		Duration: k.dur(max(2*tk.Fade, 180*time.Millisecond)), ExitDuration: k.dur(tk.Exit), ExitEase: motionEaseIn,
		Colors: true, Enter: &ui.Motion{Opacity: 0}, Exit: &ui.Motion{Opacity: 0},
	}
}

// previewEntrance is preset 2d: a window opened by a click on content
// grows from the point clicked, clamped inside the window, on a spring.
// The point is the pointer's in the frame the window first shows; opened
// from the keyboard, it grows from its centre.
func previewEntrance(c *ui.Context, panel ui.Element) ui.Element {
	if !panel.Valid() {
		return panel
	}
	k := motionPreview
	tk := k.tokens()
	click := ui.Local(panel, "motion.click", func() [3]float32 { return [3]float32{} })
	if click != nil && panel.Bounds() == (ui.Rect{}) {
		w, h := c.Size()
		px, py, over := c.Root().PointerPosition()
		if over && w > 0 && h > 0 {
			*click = [3]float32{min(max(px, 0), w), min(max(py, 0), h), 1}
		} else {
			*click = [3]float32{}
		}
	}
	panel.Transition(exitTransition(k, ui.Motion{Opacity: 0, Scale: 0.96}))
	s := float32(tk.StartScale)
	b := panel.LayoutBounds()
	if b.W <= 0 || b.H <= 0 {
		// Not laid out yet: hold it unseen for a frame, until the point
		// clicked can be placed on it.
		panel.Opacity(0)
		c.Invalidate()
		return panel
	}
	if click != nil && (*click)[2] == 1 {
		panel.TransformOrigin(((*click)[0]-b.X)/b.W, ((*click)[1]-b.Y)/b.H)
	}
	return entrance{kind: k, sx: s, sy: s,
		move: k.spring(tk.Stiffness, tk.Damping), fade: k.curve(tk.Fade, ui.EaseOut)}.play(c, panel)
}

// previewControlsEntrance brings a preview window's own buttons in after
// it, from 0.7 on a softer spring.
func previewControlsEntrance(c *ui.Context, el ui.Element) ui.Element {
	k := motionPreview
	tk := k.tokens()
	return entrance{kind: k, sx: 0.7, sy: 0.7, delay: tk.Lag,
		move: k.spring(640, 38), fade: k.curve(tk.Fade, ui.EaseOut)}.play(c, el)
}

// sheetEntrance slides a drawer in from the right edge of the window, with
// no overshoot (preset 2j), and back out to it.
func sheetEntrance(c *ui.Context, panel ui.Element, width float32) ui.Element {
	k := motionSheet
	tk := k.tokens()
	panel.Transition(exitTransition(k, ui.Motion{Opacity: 1, X: width}))
	return entrance{kind: k, x: width, fadeFrom: 0.4,
		move: k.curve(tk.Duration, motionEaseOut), fade: k.curve(tk.Fade, ui.EaseOut)}.play(c, panel)
}

// edgeEntrance is preset 2i: a toast, notification or banner comes from
// the window edge it lives on (dir -1 for the top, 1 for the bottom), a
// little smaller, on a spring.
func edgeEntrance(c *ui.Context, el ui.Element, dir float32) ui.Element {
	k := motionToast
	tk := k.tokens()
	s := float32(tk.StartScale)
	return entrance{kind: k, y: dir * float32(tk.Offset), sx: s, sy: s,
		move: toastSpring(), fade: k.curve(tk.Fade, ui.EaseOut)}.play(c, el)
}

// toastSpring is the spring toasts come in on, and that the toasts already
// shown move on as they make room.
func toastSpring() ui.Animation {
	tk := motionToast.tokens()
	return motionToast.spring(tk.Stiffness, tk.Damping)
}
