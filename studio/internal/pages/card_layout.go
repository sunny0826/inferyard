package pages

import (
	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/components"
)

// cardDivider renders a subtle full-width 1px hairline inside a card container.
func cardDivider(c *ui.Context) ui.Element {
	return ui.Box(c).FillWidth().Height(1).Background(tokens(c).Color.BorderSubtle)
}

// cardVerticalDivider renders a subtle 1px vertical hairline between horizontal card columns.
func cardVerticalDivider(c *ui.Context) ui.Element {
	return ui.Box(c).Width(1).FillHeight().Shrink(0).Background(tokens(c).Color.BorderSubtle)
}

// cardInsetWell styles a recessed Sunken data strip or KPI tile inside a Surface card.
// It omits redundant box borders in normal mode to avoid double-bordered visual clutter,
// keeping a crisp border only when HighContrast is enabled.
func cardInsetWell(c *ui.Context, el ui.Element) ui.Element {
	t := tokens(c)
	el.Background(t.Color.Sunken).Radius(t.Radius.Inset).NoShadow()
	if c.Preferences().HighContrast {
		el.Border(1, t.Color.BorderSubtle)
	}
	return el
}

// cardFooterBar anchors a card's bottom action row beneath a subtle hairline divider.
func cardFooterBar(c *ui.Context, actions func()) {
	if actions == nil {
		return
	}
	t := tokens(c)
	ui.Column(c).FillWidth().Gap(t.Density.Stack).Padding(t.Density.Tight, 0, 0, 0).Children(func() {
		cardDivider(c)
		ui.Row(c).FillWidth().Wrap().AlignItems(ui.Center).Gap(t.Density.Row).Children(actions)
	})
}

// cardSettingRow renders a clean horizontal setting row inside a card:
// title + optional description on the left, right-aligned control on the right.
func cardSettingRow(c *ui.Context, title, description string, control func()) {
	t := tokens(c)
	ui.Row(c).FillWidth().Wrap().AlignItems(ui.Center).Gap(t.Density.Section).Children(func() {
		ui.Column(c).Grow(1).MinWidth(180).Gap(t.Density.Hairline).Children(func() {
			ui.Text(c, title).FontWeight(600).FontSize(t.Type.Body).TextColor(t.Color.FgPrimary)
			if description != "" {
				ui.Text(c, description).FontSize(t.Type.Caption).TextColor(t.Color.FgSecondary)
			}
		})
		if control != nil {
			ui.Row(c).Shrink(0).AlignItems(ui.Center).Gap(t.Density.Row).Children(control)
		}
	})
}

// groupedSection renders an outside section title above one grouped Surface card.
// Rows inside the card separate cleanly with cardDivider(c) instead of fragmenting into many boxes.
func groupedSection(c *ui.Context, title string, headerRight func(), body func()) {
	t := tokens(c)
	ui.Column(c).FillWidth().Gap(t.Density.Row).Children(func() {
		if title != "" || headerRight != nil {
			ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(t.Density.Row).Padding(0, 2).Children(func() {
				if title != "" {
					ui.Text(c, title).FontWeight(600).FontSize(t.Type.Section).TextColor(t.Color.FgSecondary).Grow(1).MinWidth(0).SingleLine()
				}
				if headerRight != nil {
					headerRight()
				}
			})
		}
		applyMaterial(c, ui.Column(c).FillWidth().MinWidth(0).Gap(t.Density.CardGap).Padding(t.Card.PaddingY, t.Card.PaddingX), materialCard).
			Children(body)
	})
}

// dangerSection renders an outside crimson section title above a Surface card with a
// crisp subtle danger hairline border, isolating destructive actions cleanly at the bottom of a page.
func dangerSection(c *ui.Context, title string, body func()) {
	t := tokens(c)
	ui.Column(c).FillWidth().Gap(t.Density.Row).Children(func() {
		if title != "" {
			ui.Text(c, title).FontWeight(600).FontSize(t.Type.Section).TextColor(t.Color.Danger.Fg).Padding(0, 2).SingleLine()
		}
		box := ui.Column(c).FillWidth().MinWidth(0).Gap(t.Density.CardGap).
			Padding(t.Card.PaddingY, t.Card.PaddingX).
			Radius(t.Radius.Surface).
			Background(t.Color.Surface).
			Border(t.Card.Edge, t.Color.Danger.Border)
		if c.Preferences().HighContrast {
			box.Border(1.5, t.Color.Danger.Solid)
		} else {
			applyShadow(box, t.Elevation.XS)
		}
		box.Children(body)
	})
}

type kpiStripItem struct {
	Icon     func() *ui.SVG
	Label    string
	Value    string
	Unit     string
	Sub      string
	DotKind  stateKind
	ShowDot  bool
	BarRatio float64
	ShowBar  bool
	BarKind  stateKind
}

// kpiStrip renders a calm row of lightweight telemetry tiles at the top of operational pages.
func kpiStrip(c *ui.Context, items []kpiStripItem) {
	if len(items) == 0 {
		return
	}
	t := tokens(c)
	cols := len(items)
	if w, _ := c.Size(); w > 0 && w < 760 {
		cols = 1
	}
	ui.Grid(c).FillWidth().Columns(cols).Gap(t.Density.CardGap).Children(func() {
		for _, item := range items {
			tile := ui.Column(c).FillWidth().MinWidth(0).Gap(6).
				Padding(12, 16).
				Radius(t.Radius.Floating).
				Background(t.Color.Surface).
				Border(t.Card.Edge, t.Color.BorderSubtle)
			if c.Preferences().HighContrast {
				tile.Border(1.5, t.Color.BorderDefault)
			}
			tile.Children(func() {
				ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(6).Children(func() {
					if item.Icon != nil {
						components.Icon(c, item.Icon).Size(13, 13).TextColor(t.Color.FgTertiary).Role(ui.RoleNone)
					}
					ui.Text(c, item.Label).FontSize(t.Type.Caption).TextColor(t.Color.FgSecondary).SingleLine()
				})
				ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(6).Children(func() {
					if item.ShowDot {
						ui.Box(c).Size(7, 7).Radius(t.Radius.Full).Shrink(0).Background(stateScale(c, item.DotKind).Solid)
					}
					ui.Text(c, item.Value).FontWeight(600).FontSize(t.Type.Metric).FontFeatures("tnum").
						TextColor(t.Color.FgPrimary).SingleLine()
					if item.Unit != "" {
						ui.Text(c, item.Unit).FontSize(t.Type.Caption).FontFeatures("tnum").
							TextColor(t.Color.FgTertiary).SingleLine()
					}
				})
				if item.ShowBar {
					barColor := t.Color.Accent
					if item.BarKind != stateNeutral {
						barColor = stateScale(c, item.BarKind).Solid
					}
					ratio := max(0, min(1, item.BarRatio))
					ui.Box(c).FillWidth().Height(4).Draw(func(p *ui.Painter, r ui.Rect) {
						if r.W <= 0 || r.H <= 0 {
							return
						}
						rad := r.H / 2
						p.Fill(r, t.Color.BorderSubtle, rad)
						if ratio > 0 {
							fillW := min(r.W, max(r.H, r.W*float32(ratio)))
							p.Fill(ui.Rect{X: r.X, Y: r.Y, W: fillW, H: r.H}, barColor, rad)
						}
					})
				} else if item.Sub != "" {
					ui.Text(c, item.Sub).FontSize(t.Type.Caption).FontFeatures("tnum").
						TextColor(t.Color.FgTertiary).SingleLine()
				}
			})
		}
	})
}

type labeledActionTone int

const (
	labeledActionSecondary labeledActionTone = iota
	labeledActionPrimary
	labeledActionQuietDanger
)

// tactileLabeledButton renders a compact 32px tactile keycap button with a leading icon and short label.
func tactileLabeledButton(c *ui.Context, tone labeledActionTone, icon func() *ui.SVG, text string) ui.Element {
	t := tokens(c)
	var b ui.Element
	var fg ui.Color
	switch tone {
	case labeledActionPrimary:
		b = primaryButton(c, "")
		fg = t.Color.FgOnAccent
	case labeledActionQuietDanger:
		b = quietDangerButton(c, "")
		fg = t.Color.Danger.Fg
	default:
		b = button(c, "")
		fg = t.Color.FgPrimary
	}
	b.Padding(0, 11).Label(text).Children(func() {
		ui.Row(c).AlignItems(ui.Center).Gap(6).Children(func() {
			if icon != nil {
				components.Icon(c, icon).Size(14, 14).TextColor(fg).Role(ui.RoleNone)
			}
			ui.Text(c, text).FontSize(t.Type.Caption).FontWeight(500).TextColor(fg).SingleLine().Role(ui.RoleNone)
		})
	})
	return b
}
