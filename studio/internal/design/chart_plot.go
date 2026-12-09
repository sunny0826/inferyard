package design

import (
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	base "github.com/egoist/mygo/ui/chart"
	"github.com/oneo-me/onevra/source/components"
	"github.com/oneo-me/onevra/source/components/chart"
)

type ResourceHoverGroupState struct {
	HoverChartID                 uint64
	HoverSince, LastActiveAt     time.Time
	PointerActive, AnyOverInPass bool
}

type resourcePlotLocal struct {
	px, py                        float32
	wasOver, byPointer, dismissed bool
	last                          int
}

type ResourcePlotOptions struct {
	ID, Label, Description string
	Height                 float32
	Detail                 func(*ui.Context, int)
}

func ResourcePlotPrepare(data chart.Data, state *chart.State) ([]int, [][]float64, base.Linear, bool) {
	var seriesIdx []int
	var allValues [][]float64
	lo, hi, valid := 0.0, 0.0, false
	for j, s := range data.Series {
		if state != nil && state.Hidden[s.ID] {
			continue
		}
		values := make([]float64, len(data.Labels))
		for i := range values {
			if i >= len(s.Values) || math.IsNaN(s.Values[i]) || math.IsInf(s.Values[i], 0) {
				values[i] = math.NaN()
				continue
			}
			v := s.Values[i]
			values[i], valid = v, true
			lo, hi = min(lo, v), max(hi, v)
		}
		seriesIdx, allValues = append(seriesIdx, j), append(allValues, values)
	}
	if lo == hi {
		hi = lo + 1
	}
	y := base.NewLinear(lo, hi).Nice(4)
	if math.IsNaN(y.Lo) || math.IsInf(y.Lo, 0) || math.IsNaN(y.Hi) || math.IsInf(y.Hi, 0) || math.IsInf(y.Hi-y.Lo, 0) {
		valid = false
	}
	return seriesIdx, allValues, y, valid
}

func ResourceDescribePoint(data chart.Data, seriesIdx []int, idx int) string {
	if idx < 0 || idx >= len(data.Labels) {
		return ""
	}
	parts := []string{data.Labels[idx]}
	for _, j := range seriesIdx {
		s := data.Series[j]
		if idx < len(s.Values) && !math.IsNaN(s.Values[idx]) && !math.IsInf(s.Values[idx], 0) {
			parts = append(parts, s.Label+": "+strconv.FormatFloat(s.Values[idx], 'g', 5, 64))
		}
	}
	return strings.Join(parts, "; ")
}

func ResourceLinePlot(c *ui.Context, grp *ResourceHoverGroupState, state *chart.State, data chart.Data, opts ResourcePlotOptions) ui.Element {
	e := ui.Column(c).FillWidth().MinWidth(0).Gap(c.Theme().Space(3))
	if state == nil {
		state = ui.Local(e, "resource-plot-state", func() chart.State { return chart.State{Index: -1} })
	}
	h := pick(opts.Height > 0, opts.Height, float32(140))
	e.Children(func() {
		seriesIdx, allValues, y, valid := ResourcePlotPrepare(data, state)
		if state.Index < -1 || state.Index >= len(data.Labels) || !valid {
			state.Index = -1
		}
		if !valid {
			ui.Column(c).FillWidth().Height(h).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
				components.Text(c, "—").TextColor(c.Theme().TextMuted)
			})
			return
		}
		renderResourcePlotBody(c, grp, state, data, opts, h, seriesIdx, allValues, y)
	})
	return e
}

func renderResourcePlotBody(c *ui.Context, grp *ResourceHoverGroupState, state *chart.State, data chart.Data, opts ResourcePlotOptions, plotH float32, seriesIdx []int, allValues [][]float64, y base.Linear) {
	theme, tok, coord, now := c.Theme(), TokensOf(c), SyncHoverCoordinator(c), FrameNow(c)
	x := base.NewBand(data.Labels...).Padding(.3, .3)
	xs := make([]float32, len(data.Labels))
	for i := range xs {
		xs[i] = x.At(i)
	}
	holder := ui.Column(c).FillWidth().MinWidth(0).Height(plotH).Padding(8, 8, 0, 0)
	width := holder.LayoutBounds().W
	if width <= 0 {
		if winW, _ := c.Size(); winW > 0 {
			contentW := max(float32(280), winW-320)
			width = pick(CompactLayout(c), contentW, max(float32(240), (contentW-tok.Density.Stack)/2))
		} else {
			width = 360
		}
	}
	axisSize := tok.Type.ShellLabel
	yTicks := y.Ticks(4)
	leftAxisW := TabularSampleWidth(c, "9999.9", axisSize, 400)
	for _, tick := range yTicks {
		if tw := TabularSampleWidth(c, tick.Label, axisSize, 400); tw > leftAxisW {
			leftAxisW = tw
		}
	}
	tickWidth := theme.Space(11)
	for _, label := range data.Labels {
		w, _ := c.MeasureText(0, ui.Span{Text: label, Size: axisSize, Features: "tnum"})
		tickWidth = max(tickWidth, min(theme.Space(24), w+theme.Space(3)))
	}
	step := max(1, int(math.Ceil(float64(len(xs))/float64(max(1, int((width-leftAxisW-16)/tickWidth))))))
	var ticks []base.Tick
	for i := 0; i < len(xs); i += step {
		ticks = append(ticks, base.Tick{At: xs[i], Label: data.Labels[i]})
	}
	axes := base.Axes{Left: yTicks, Bottom: ticks, Label: func(side base.Side, tick base.Tick) {
		if side == base.Left {
			ui.Row(c).Width(leftAxisW).Justify(ui.End).Children(func() {
				components.Text(c, tick.Label).NoWrap().FontSize(axisSize).FontFeatures("tnum").TextColor(theme.TextMuted)
			})
			return
		}
		if side == base.Bottom {
			lbl := components.Text(c, tick.Label).SingleLine().MaxWidth(max(28, tickWidth-8)).Ellipsis("…").
				FontSize(axisSize).FontFeatures("tnum").TextColor(theme.TextMuted)
			TooltipIfTruncated(c, lbl, tick.Label, tick.Label, axisSize, false)
			return
		}
		components.Text(c, tick.Label).NoWrap().FontSize(axisSize).FontFeatures("tnum").TextColor(theme.TextMuted)
	}}

	holder.Children(func() {
		base.Plot(c, axes, func(area ui.Element) {
			area.Role(ui.RoleGroup).Label(opts.Label).Description(opts.Description).Focusable()
			st := ui.Local(area, "resource-plot-sel", func() resourcePlotLocal { return resourcePlotLocal{last: -1} })
			n, positions := len(xs), xs
			if aw, raw := area.Bounds().W, area.LayoutBounds().W; aw > 0 && raw > 0 && aw != raw {
				positions = make([]float32, n)
				for i, xv := range xs {
					positions[i] = xv * raw / aw
				}
			}

			announce := false
			moveKey := func(i int) {
				state.Index, st.byPointer, st.dismissed, announce = max(0, min(n-1, i)), false, false, true
			}
			switch {
			case n == 0:
			case area.Shortcut(0, ui.KeyRight):
				moveKey(pick(state.Index < 0, 0, state.Index+1))
			case area.Shortcut(0, ui.KeyLeft):
				moveKey(pick(state.Index < 0, n-1, state.Index-1))
			case area.Shortcut(0, ui.KeyHome):
				moveKey(0)
			case area.Shortcut(0, ui.KeyEnd):
				moveKey(n - 1)
			case state.Index >= 0 && area.Shortcut(0, ui.KeyEscape):
				state.Index, st.byPointer, st.dismissed = -1, false, true
			}

			px, py, over := area.PointerPosition()
			clicked := !area.IsDisabled() && (area.Pressed() || area.Clicked())
			if clicked && n > 0 {
				aw := area.Bounds().W
				state.Index = pick(aw > 0, base.Nearest(positions, px/max(1, aw)), 0)
				st.byPointer, st.dismissed = false, false
				if grp != nil {
					grp.PointerActive, grp.LastActiveAt = true, now
				}
			}
			if over && !area.IsDisabled() && n > 0 {
				if grp != nil {
					grp.AnyOverInPass = true
				}
				moved := !st.wasOver || px != st.px || py != st.py
				if moved {
					st.dismissed = false
				}
				if grp != nil && grp.HoverChartID != area.ID() {
					grp.HoverChartID, grp.HoverSince = area.ID(), now
				}
				if grp != nil && !st.dismissed && !clicked {
					warm := grp.PointerActive || (!grp.LastActiveAt.IsZero() && now.Sub(grp.LastActiveAt) <= LabelWarmWindow)
					if warm {
						grp.PointerActive, grp.LastActiveAt = true, now
					} else if wait := LabelOpenDelay - now.Sub(grp.HoverSince); wait > 0 {
						c.After(wait)
					} else if !coord.IsFast(c, now) {
						grp.PointerActive, grp.LastActiveAt = true, now
					}
					if grp.PointerActive && !announce {
						if aw := area.Bounds().W; aw > 0 && (!st.byPointer || moved || state.Index < 0) {
							state.Index, st.byPointer = base.Nearest(positions, px/aw), true
						}
						grp.LastActiveAt = now
					}
				}
				st.wasOver, st.px, st.py = true, px, py
			} else if st.wasOver {
				st.wasOver, st.dismissed = false, false
				if st.byPointer {
					state.Index, st.byPointer = -1, false
				}
			}

			selected := state.Index
			if selected >= 0 {
				desc := ResourceDescribePoint(data, seriesIdx, selected)
				area.Value(desc)
				if announce && selected != st.last {
					c.Announce(desc)
				}
			}
			st.last = selected

			area.Draw(func(painter *ui.Painter, r ui.Rect) {
				for _, tick := range axes.Left {
					painter.Line(r.X, base.Y(r, tick.At), r.X+r.W, base.Y(r, tick.At), 1, theme.Border.Alpha(pick(tick.Value == 0, float32(.8), float32(.45))))
				}
				if selected >= 0 {
					w := max(12, r.W/float32(len(xs))*.8)
					painter.Fill(ui.Rect{X: base.X(r, xs[selected]) - w/2, Y: r.Y, W: w, H: r.H}, theme.Text.Alpha(.025), 6)
				}
			})

			for k, j := range seriesIdx {
				s, vals := data.Series[j], allValues[k]
				shade := pick(s.Color != (ui.Color{}), s.Color, theme.Accent)
				ui.Box(c).Key(s.ID).Absolute().Left(0).Right(0).Top(0).Bottom(0).Children(func() {
					ys := make([]float32, len(vals))
					for i, v := range vals {
						ys[i] = y.At(v)
					}
					ui.Box(c).Absolute().Left(0).Right(0).Top(0).Bottom(0).Draw(func(p *ui.Painter, r ui.Rect) {
						p.StrokePath(base.Line(r, xs, ys, base.CurveMonotone), 2, shade)
					})
					for i, v := range vals {
						if math.IsNaN(v) || math.IsInf(v, 0) || (len(xs) > 32 && i != selected) {
							continue
						}
						if i == selected {
							base.Point(c, xs[i], ys[i], 16, 16).Radius(8).Background(shade.Alpha(.16))
						}
						base.Point(c, xs[i], ys[i], 6, 6).Radius(3).Background(shade)
					}
				})
			}

			if selected >= 0 {
				base.RuleX(c, xs[selected], 1).Background(theme.TextMuted.Alpha(.3))
			}
			if selected < 0 || st.dismissed || !((st.byPointer && over && grp != nil && grp.PointerActive) || (!st.byPointer && area.Focused())) {
				return
			}
			var anchor ui.Element
			if st.byPointer && over {
				anchor = ui.Box(c).Absolute().Left(px).Top(py).Size(0, 0).PassThrough()
			} else {
				anchor = base.RuleX(c, xs[selected], 0).PassThrough()
			}
			ui.Overlay(c, func() {
				tip := ui.Column(c.Key("resource-chart-tip-"+opts.ID)).Lang(ContextLocale(c)).Absolute().PassThrough().Role(ui.RoleTooltip).
					AttachTo(anchor, ui.AnchorEnd, ui.AnchorStart).AttachEdgeMargin(tok.Density.Row).MarginStart(theme.Space(3)).
					MinWidth(theme.Space(30)).MaxWidth(theme.Space(80)).Padding(theme.Space(2), theme.Space(2.5)).Gap(theme.Space(1)).
					Radius(tok.Radius.Floating).Background(tok.Color.Elevated).Border(1, tok.Color.BorderDefault).TextColor(tok.Color.FgPrimary).
					Shadow(0, theme.Space(1), theme.Space(4), 0, ui.RGBA(0, 0, 0, .14)).Transition(TooltipTransition(c, c.Preferences().ReduceMotion))
				tip.Children(func() {
					if opts.Detail != nil {
						opts.Detail(c, selected)
					}
				})
				TooltipEntrance(c, tip)
			})
		}).Fill().MinWidth(0).Gap(10)
	})
}
