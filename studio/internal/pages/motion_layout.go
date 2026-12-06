package pages

import (
	"fmt"
	"math"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/components"
)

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

func tabPanel(c *ui.Context, key string, index int, gap float32, fn func()) {
	host := ui.Column(c.Key(key + "-panels")).FillWidth()
	swap := beginViewSwap(host, fmt.Sprint(index), index, true)
	host.Children(func() {
		panel := ui.Column(c.Key(fmt.Sprintf("%s-panel-%d", key, index))).FillWidth().Gap(gap)
		swap.enter(c, panel)
		panel.Children(fn)
	})
}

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

func componentFoldKeyed(c *ui.Context, key, title string, fn func()) {
	foldKeyedWith(c, key, title, false, false, fn)
}

func foldKeyedWith(c *ui.Context, key, title string, compact, withDivider bool, fn func()) {
	theme := c.Theme()
	t := tokens(c)
	k := motionAccordion
	tk := k.tokens()
	container := ui.Column(c.Key(key)).Shrink(0)
	if compact {
		container.FillWidth()
	}
	open := ui.Local(container, "open", func() bool { return false })
	container.Children(func() {
		p := ui.CollapsibleBase(c, open)
		trigger := p.Trigger.AlignSelf(ui.Start).AlignItems(ui.Center)
		if compact {
			trigger.Gap(t.Density.Tight).Padding(3, 6, 3, 2).Radius(t.Radius.SM)
			if trigger.Hovered() {
				trigger.Background(t.Color.SurfaceHover)
			}
		} else {
			trigger.Gap(theme.Space(1)).Padding(theme.Space(1), theme.Space(2), theme.Space(1), theme.Space(0.5)).Radius(theme.Radius)
		}
		turn := float32(0)
		if *open {
			turn = 1
		}
		if !motionInstant {
			turn = trigger.AnimateTo("motion.chevron", turn, k.curve(tk.Duration, motionEaseOut))
		}
		trigger.Children(func() {
			if compact {
				fg := t.Color.FgSecondary
				if trigger.Hovered() || *open {
					fg = t.Color.FgPrimary
				}
				ui.Text(c, title).FontSize(t.Type.Caption).FontWeight(500).TextColor(fg).SingleLine()
			} else {
				components.Text(c, title).SingleLine()
			}
			foldArrow(c, 90*turn)
		})
		if !*open {
			return
		}
		panel := ui.Column(c.Key("fold-panel")).FillWidth()
		if compact {
			panel.Padding(t.Density.Tight, 0, 0, 0).Gap(t.Density.Tight + 2)
		} else {
			panel.Padding(theme.Space(1), 0, theme.Space(1), theme.Space(0.5)).Gap(theme.Space(2))
		}
		if !motionInstant {
			panel.Transition(ui.ElementTransition{
				Duration: k.dur(tk.Duration), Ease: motionEaseOut,
				ExitDuration: k.dur(tk.Exit), ExitEase: motionEaseOut,
				Enter: &ui.Motion{Collapse: true}, Exit: &ui.Motion{Collapse: true, Opacity: 0},
			})
		}
		panel.Children(func() {
			if withDivider {
				cardDivider(c)
			}
			body := ui.Column(c).FillWidth()
			if compact {
				body.Gap(t.Density.Tight + 2).Padding(2, 0, 0, 0)
			} else {
				body.Gap(theme.Space(2))
			}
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
