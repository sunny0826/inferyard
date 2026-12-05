package pages

import (
	"fmt"
	"math"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/components"
)

// viewSwap is preset 2j: when the view under a host changes, the outgoing
// one fades out moving away and the incoming one comes in from the way of
// travel. A host shown for the first time does not animate its view; the
// container it arrives in carries it.
type viewSwap struct {
	dir        float32
	horizontal bool
	animate    bool
}

type viewSwapState struct {
	key     string
	order   int
	dir     float32
	animate string
	epoch   int
}

func beginViewSwap(host ui.Element, key string, order int, horizontal bool) viewSwap {
	fresh := host.Bounds() == (ui.Rect{})
	st := ui.Local(host, "motion.swap", func() viewSwapState {
		return viewSwapState{key: key, order: order, dir: 1, epoch: motionEpochs[motionPage]}
	})
	if st == nil {
		return viewSwap{dir: 1, horizontal: horizontal}
	}
	if st.key != key {
		st.dir = 1
		if order < st.order {
			st.dir = -1
		}
		st.key, st.order = key, order
		if !fresh {
			st.animate = key
		}
	}
	if st.epoch != motionEpochs[motionPage] {
		st.epoch = motionEpochs[motionPage]
		st.animate = key
	}
	off := float32(motionPage.tokens().Offset)
	m := ui.Motion{Opacity: 0}
	if horizontal {
		m.X = -st.dir * off
	} else {
		m.Y = -st.dir * off
	}
	host.ChildExit(m)
	return viewSwap{dir: st.dir, horizontal: horizontal, animate: st.animate == key}
}

func (s viewSwap) enter(c *ui.Context, el ui.Element) ui.Element {
	k := motionPage
	tk := k.tokens()
	el.Transition(exitTransition(k, ui.Motion{Opacity: 0}))
	if !s.animate {
		return el
	}
	e := entrance{kind: k, move: k.curve(tk.Duration, motionEaseOut), fade: k.curve(tk.Fade, ui.EaseOut)}
	off := s.dir * float32(tk.Offset)
	if s.horizontal {
		e.x = off
	} else {
		e.y = off
	}
	return e.play(c, el)
}

// tabPanel builds the panel of the selected tab so that switching tabs
// slides the panels sideways in the direction of travel.
func tabPanel(c *ui.Context, key string, index int, gap float32, fn func()) {
	host := ui.Column(c.Key(key + "-panels")).FillWidth()
	swap := beginViewSwap(host, fmt.Sprint(index), index, true)
	host.Children(func() {
		panel := ui.Column(c.Key(fmt.Sprintf("%s-panel-%d", key, index))).FillWidth().Gap(gap)
		swap.enter(c, panel)
		panel.Children(fn)
	})
}

// staggerList is preset 2h. Items of a list shown for the first time, or
// filling a list that was empty, rise and fade in one after another; an
// item added later opens its own height while the others make room, then
// fades in; a removed one closes its gap.
type staggerList struct {
	c     *ui.Context
	count *int
	fresh bool
	gap   float32
	n     int
}

func beginStaggerList(c *ui.Context, host ui.Element, gap float32) *staggerList {
	count := ui.Local(host, "motion.list.count", func() int { return 0 })
	fresh := host.Bounds() == (ui.Rect{}) || count == nil || *count == 0
	return &staggerList{c: c, count: count, fresh: fresh, gap: gap}
}

// item builds one item of the list under key.
func (l *staggerList) item(key string, fn func()) {
	if motionInstant {
		el := ui.Column(l.c.Key(key)).FillWidth().Gap(l.gap)
		el.Children(fn)
		l.n++
		return
	}
	k := motionList
	tk := k.tokens()
	tr := ui.ElementTransition{
		Duration: k.dur(tk.Duration), Ease: motionEaseOut, Position: true,
		ExitDuration: k.dur(tk.Exit), ExitEase: motionEaseIn,
		Exit: &ui.Motion{Collapse: true},
	}
	e := entrance{kind: k, move: k.curve(tk.Duration, motionEaseOut), fade: k.curve(tk.Fade, ui.EaseOut)}
	if l.fresh {
		e.y = float32(tk.Offset)
		e.delay = time.Duration(min(l.n, 8)) * tk.Stagger
	} else {
		tr.Enter = &ui.Motion{Collapse: true}
		e.delay = tk.Duration / 2
	}
	el := ui.Column(l.c.Key(key)).FillWidth().Gap(l.gap).Transition(tr)
	e.play(l.c, el)
	el.Children(fn)
	l.n++
}

func (l *staggerList) end() {
	if l.count != nil {
		*l.count = l.n
	}
}

// componentFoldKeyed is a disclosure whose section opens over 280 ms
// (preset 2g): what is below moves down with its height, its content
// follows sliding down, and the arrow turns on the same curve.
func componentFoldKeyed(c *ui.Context, key, title string, fn func()) {
	theme := c.Theme()
	k := motionAccordion
	tk := k.tokens()
	container := ui.Column(c.Key(key)).Shrink(0)
	open := ui.Local(container, "open", func() bool { return false })
	container.Children(func() {
		p := ui.CollapsibleBase(c, open)
		trigger := p.Trigger.AlignSelf(ui.Start).AlignItems(ui.Center).Gap(theme.Space(1)).
			Padding(theme.Space(1), theme.Space(2), theme.Space(1), theme.Space(0.5)).Radius(theme.Radius)
		turn := float32(0)
		if *open {
			turn = 1
		}
		if !motionInstant {
			turn = trigger.AnimateTo("motion.chevron", turn, k.curve(tk.Duration, motionEaseOut))
		}
		trigger.Children(func() {
			components.Text(c, title).SingleLine()
			foldArrow(c, 90*turn)
		})
		if !*open {
			return
		}
		panel := ui.Column(c.Key("fold-panel")).FillWidth().
			Padding(theme.Space(1), 0, theme.Space(1), theme.Space(0.5)).Gap(theme.Space(2))
		if !motionInstant {
			panel.Transition(ui.ElementTransition{
				Duration: k.dur(tk.Duration), Ease: motionEaseOut,
				ExitDuration: k.dur(tk.Exit), ExitEase: motionEaseOut,
				Enter: &ui.Motion{Collapse: true}, Exit: &ui.Motion{Collapse: true, Opacity: 0},
			})
		}
		panel.Children(func() {
			body := ui.Column(c).FillWidth().Gap(theme.Space(2))
			entrance{kind: k, y: -float32(tk.Offset), delay: tk.Lag,
				move: k.curve(tk.Duration-tk.Lag, motionEaseOut), fade: k.curve(tk.Fade, ui.EaseOut)}.play(c, body)
			body.Children(fn)
		})
	})
}

func componentFold(c *ui.Context, title string, fn func()) {
	componentFoldKeyed(c, title, title, fn)
}

func foldArrow(c *ui.Context, degrees float32) ui.Element {
	t := c.Theme()
	return ui.Box(c).Size(t.Space(4), t.Space(4)).Shrink(0).Draw(func(p *ui.Painter, r ui.Rect) {
		sin, cos := math.Sincos(float64(degrees) * math.Pi / 180)
		at := func(x, y float32) (float32, float32) {
			return r.X + r.W/2 + x*float32(cos) - y*float32(sin), r.Y + r.H/2 + x*float32(sin) + y*float32(cos)
		}
		d := r.W / 8
		var path ui.Path
		path.MoveTo(at(-d, -2*d)).LineTo(at(d, 0)).LineTo(at(-d, 2*d))
		p.StrokePath(&path, 1.5, t.TextMuted)
	})
}
