package design

import (
	"time"

	"github.com/egoist/mygo/ui"
)

type Entrance struct {
	Kind     MotionKind
	X, Y     float32
	SX, SY   float32
	FadeFrom float32
	Move     ui.Animation
	Fade     ui.Animation
	Delay    time.Duration
}

const (
	motionProgressKey = "motion.p"
	motionFadeKey     = "motion.o"
)

func (e Entrance) Play(c *ui.Context, el ui.Element) ui.Element {
	cfg := MotionState(c)
	if !el.Valid() || cfg.Instant {
		return el
	}
	reduced := c.Preferences().ReduceMotion
	move, fade := e.Move, e.Fade
	if move.Duration == 0 && move.Spring == (ui.SpringOptions{}) {
		move = e.Kind.Curve(c, cfg.Tokens[e.Kind].Duration, MotionEaseOut)
	}
	if fade.Duration == 0 {
		fade = e.Kind.Curve(c, cfg.Tokens[e.Kind].Fade, ui.EaseOut)
	}
	if !reduced {
		move.Delay += e.Kind.Dur(c, e.Delay)
		fade.Delay += e.Kind.Dur(c, e.Delay)
	}
	fade.NonMotion = true
	epoch := ui.Local(el, "motion.epoch", func() int { return -1 })
	if epoch != nil && (*epoch != cfg.Epochs[e.Kind] || el.Bounds() == (ui.Rect{})) {
		*epoch = cfg.Epochs[e.Kind]
		el.Jump(motionProgressKey, 0)
		el.Jump(motionFadeKey, e.FadeFrom)
	}
	p := el.AnimateTo(motionProgressKey, 1, move)
	o := el.AnimateTo(motionFadeKey, 1, fade)
	if o < 1 {
		el.Opacity(max(0, o))
	}
	if p != 1 && !reduced {
		q := 1 - p
		sx, sy := e.SX, e.SY
		if sx == 0 {
			sx = 1
		}
		if sy == 0 {
			sy = 1
		}
		el.Transform(ui.Scaling(1-(1-sx)*q, 1-(1-sy)*q).Then(ui.Translation(e.X*q, e.Y*q)))
	}
	return el
}

func ExitTransition(c *ui.Context, k MotionKind, m ui.Motion) ui.ElementTransition {
	if MotionInstant(c) {
		return ui.ElementTransition{}
	}
	exitDur := k.Dur(c, k.Tokens(c).Exit)
	return ui.ElementTransition{
		Duration:     exitDur,
		Ease:         MotionEaseIn,
		ExitDuration: exitDur,
		ExitEase:     MotionEaseIn,
		Colors:       true,
		Exit:         &m,
	}
}

type OpenSide struct{ DX, DY float32 }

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

func AttachedSide(el ui.Element) OpenSide {
	at, self := el.AttachedAnchors()
	ax, ay := anchorFractions(at)
	sx, sy := anchorFractions(self)
	var s OpenSide
	switch {
	case ay == 1 && sy == 0:
		s.DY = 1
	case ay == 0 && sy == 1:
		s.DY = -1
	}
	switch {
	case ax == 1 && sx == 0:
		s.DX = 1
	case ax == 0 && sx == 1:
		s.DX = -1
	}
	if s.DX == 0 && s.DY == 0 {
		s.DY = 1
	}
	return s
}

func BounceForWidth(y1 float64, width float32) float64 {
	f := float64(min(max((480-width)/240, 0.45), 1))
	return 1 + (y1-1)*f
}

func AttachedEntrance(c *ui.Context, el ui.Element, kind MotionKind, width float32) ui.Element {
	tk := kind.Tokens(c)
	side := AttachedSide(el)
	e := Entrance{Kind: kind}
	e.Move = kind.Curve(c, tk.Duration, MotionBounceEase(BounceForWidth(tk.BounceY1, width)))
	exit := ui.Motion{Opacity: 0, Scale: 0.96}
	if kind == MotionSubmenu && side.DX != 0 {
		e.X, e.SX, e.SY = -side.DX*float32(tk.Offset), float32(tk.Squash), 0.98
		exit.X = -side.DX * 4
	} else {
		dy := side.DY
		if dy == 0 {
			dy = 1
		}
		e.Y, e.SX, e.SY = -dy*float32(tk.Offset), 0.96, float32(tk.Squash)
		exit.Y = -dy * 4
	}
	el.AttachedOrigin().Transition(ExitTransition(c, kind, exit))
	return e.Play(c, el)
}

func ContentEntrance(c *ui.Context, el ui.Element, kind MotionKind, x, y float32) ui.Element {
	tk := kind.Tokens(c)
	return Entrance{
		Kind: kind, X: x, Y: y, FadeFrom: 0.72, Delay: tk.Lag,
		Move: kind.Curve(c, max(tk.Duration, 240*time.Millisecond)-tk.Lag, MotionEaseOut),
		Fade: kind.Curve(c, tk.Fade, ui.EaseOut),
	}.Play(c, el)
}

type recedeState struct {
	demand bool
}

func recedeStateFor(c *ui.Context) *recedeState {
	if c == nil {
		return nil
	}
	root := c.Root()
	if !root.Valid() {
		return nil
	}
	return ui.Local(root, "design.motion.recede", func() recedeState { return recedeState{} })
}

func RequestRecede(c *ui.Context) {
	if st := recedeStateFor(c); st != nil {
		st.demand = true
	}
}

func RecedeRequested(c *ui.Context) bool {
	if st := recedeStateFor(c); st != nil {
		return st.demand
	}
	return false
}

func ApplyRecede(c *ui.Context, root ui.Element) {
	want := false
	if st := recedeStateFor(c); st != nil {
		want = st.demand
		st.demand = false
	}
	if !root.Valid() || MotionInstant(c) {
		return
	}
	target := float32(0)
	d := 240 * time.Millisecond
	if want {
		target, d = 1, 360*time.Millisecond
	}
	r := root.AnimateTo("motion.recede", target, ui.Animation{
		Duration: MotionDuration(c, d), Ease: MotionEaseRecede,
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

func TooltipTransition(c *ui.Context, reduced bool) ui.ElementTransition {
	if MotionInstant(c) {
		return ui.ElementTransition{}
	}
	k := MotionTooltip
	tk := k.Tokens(c)
	return ui.ElementTransition{
		Duration:     k.Dur(c, tk.Duration),
		Ease:         MotionEaseOut,
		ExitDuration: k.Dur(c, tk.Exit),
		ExitEase:     MotionEaseIn,
		Position:     !reduced,
		Colors:       reduced,
		Exit:         &ui.Motion{Opacity: 0, Scale: 0.97},
	}
}

func TooltipEntrance(c *ui.Context, tip ui.Element) ui.Element {
	tk := MotionTooltip.Tokens(c)
	side := AttachedSide(tip)
	s := float32(tk.StartScale)
	tip.AttachedOrigin()
	return Entrance{
		Kind: MotionTooltip,
		X:    -side.DX * float32(tk.Offset), Y: -side.DY * float32(tk.Offset),
		SX: s, SY: s,
		Move: MotionTooltip.Curve(c, tk.Duration, MotionEaseOut),
		Fade: MotionTooltip.Curve(c, tk.Fade, ui.EaseOut),
	}.Play(c, tip)
}

func ScrimTransition(c *ui.Context, k MotionKind) ui.ElementTransition {
	tk := k.Tokens(c)
	return ui.ElementTransition{
		Duration: k.Dur(c, max(2*tk.Fade, 180*time.Millisecond)), ExitDuration: k.Dur(c, tk.Exit), ExitEase: MotionEaseIn,
		Colors: true, Enter: &ui.Motion{Opacity: 0}, Exit: &ui.Motion{Opacity: 0},
	}
}

func PreviewEntrance(c *ui.Context, panel ui.Element) ui.Element {
	if !panel.Valid() {
		return panel
	}
	k := MotionPreview
	tk := k.Tokens(c)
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
	panel.Transition(ExitTransition(c, k, ui.Motion{Opacity: 0, Scale: 0.96}))
	s := float32(tk.StartScale)
	probed := ui.Local(panel, "motion.zero_bounds_probed", func() [2]float32 { return [2]float32{-1, -1} })
	b := panel.LayoutBounds()
	if b.W <= 0 || b.H <= 0 {
		panel.Opacity(0)
		w, h := c.Size()
		if probed != nil && ((*probed)[0] != w || (*probed)[1] != h) {
			*probed = [2]float32{w, h}
			c.Invalidate()
		}
		return panel
	}
	if probed != nil {
		*probed = [2]float32{-1, -1}
	}
	if click != nil && (*click)[2] == 1 {
		panel.TransformOrigin(((*click)[0]-b.X)/b.W, ((*click)[1]-b.Y)/b.H)
	}
	return Entrance{
		Kind: k, SX: s, SY: s,
		Move: k.Spring(c, tk.Stiffness, tk.Damping), Fade: k.Curve(c, tk.Fade, ui.EaseOut),
	}.Play(c, panel)
}

func PreviewControlsEntrance(c *ui.Context, el ui.Element) ui.Element {
	k := MotionPreview
	tk := k.Tokens(c)
	return Entrance{
		Kind: k, SX: 0.7, SY: 0.7, Delay: tk.Lag,
		Move: k.Spring(c, 640, 38), Fade: k.Curve(c, tk.Fade, ui.EaseOut),
	}.Play(c, el)
}

func SheetEntrance(c *ui.Context, panel ui.Element, width float32) ui.Element {
	k := MotionSheet
	tk := k.Tokens(c)
	panel.Transition(ExitTransition(c, k, ui.Motion{Opacity: 1, X: width}))
	return Entrance{
		Kind: k, X: width, FadeFrom: 0.4,
		Move: k.Curve(c, tk.Duration, MotionEaseOut), Fade: k.Curve(c, tk.Fade, ui.EaseOut),
	}.Play(c, panel)
}

func EdgeEntrance(c *ui.Context, el ui.Element, dir float32) ui.Element {
	k := MotionToast
	tk := k.Tokens(c)
	s := float32(tk.StartScale)
	return Entrance{
		Kind: k, Y: dir * float32(tk.Offset), SX: s, SY: s,
		Move: ToastSpring(c), Fade: k.Curve(c, tk.Fade, ui.EaseOut),
	}.Play(c, el)
}

func ToastSpring(c *ui.Context) ui.Animation {
	tk := MotionToast.Tokens(c)
	return MotionToast.Spring(c, tk.Stiffness, tk.Damping)
}
