package pages

import (
	"regexp"
	"strings"
	"unicode"

	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/components"
)

func cardDivider(c *ui.Context) ui.Element {
	return ui.Box(c).FillWidth().Height(1).Background(tokens(c).Color.BorderSubtle)
}

func cardVerticalDivider(c *ui.Context) ui.Element {
	return ui.Box(c).Width(1).FillHeight().Shrink(0).Background(tokens(c).Color.BorderSubtle)
}

func cardInsetWell(c *ui.Context, el ui.Element) ui.Element {
	t := tokens(c)
	el.Background(t.Color.Sunken).Radius(t.Radius.Inset).NoShadow()
	if c.Preferences().HighContrast {
		el.Border(1, t.Color.BorderSubtle)
	}
	return el
}

func cardSettingRow(c *ui.Context, title, description string, control func()) {
	t := tokens(c)
	ui.Row(c).FillWidth().Wrap().AlignItems(ui.Center).Gap(t.Density.Section).Children(func() {
		ui.Column(c).Grow(1).MinWidth(180).Gap(t.Density.Hairline).Children(func() {
			balancedText(c, title).FontWeight(600).FontSize(t.Type.Body).TextColor(t.Color.FgPrimary)
			if description != "" {
				prettyText(c, description).FontSize(t.Type.Caption).TextColor(t.Color.FgSecondary)
			}
		})
		if control != nil {
			ui.Row(c).Shrink(0).AlignItems(ui.Center).Gap(t.Density.Row).Children(control)
		}
	})
}

func groupedSection(c *ui.Context, title string, headerRight func(), body func()) {
	t := tokens(c)
	ui.Column(c).FillWidth().Gap(t.Density.Row).Children(func() {
		if title != "" || headerRight != nil {
			ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(t.Density.Row).Padding(0, 2).Children(func() {
				if title != "" {
					el := ui.Text(c, title).FontWeight(600).FontSize(t.Type.Section).TextColor(t.Color.FgSecondary).Grow(1).MinWidth(0).SingleLine()
					studioTooltipIfTruncated(c, el, title, title, t.Type.Section, true)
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
						components.Icon(c, item.Icon).Size(13, 13).Shrink(0).TextColor(t.Color.FgTertiary).Role(ui.RoleNone)
					}
					lbl := ui.Text(c, item.Label).FontSize(t.Type.Caption).TextColor(t.Color.FgSecondary).MinWidth(0).SingleLine()
					studioTooltipIfTruncated(c, lbl, item.Label, item.Label, t.Type.Caption, false)
				})
				ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(6).Children(func() {
					if item.ShowDot {
						ui.Box(c).Size(7, 7).Radius(t.Radius.Full).Shrink(0).Background(stateScale(c, item.DotKind).Solid)
					}
					ui.Text(c, item.Value).FontWeight(600).FontSize(t.Type.Metric).FontFeatures("tnum").
						TextColor(t.Color.FgPrimary).MinWidth(0).SingleLine()
					if item.Unit != "" {
						ui.Text(c, item.Unit).FontSize(t.Type.Caption).FontFeatures("tnum").
							TextColor(t.Color.FgTertiary).Shrink(0).SingleLine()
					}
				})
				ui.Row(c).FillWidth().MinHeight(captionLineHeight(c)).AlignItems(ui.Center).Children(func() {
					if item.ShowBar {
						barColor := pick(item.BarKind != stateNeutral, stateScale(c, item.BarKind).Solid, t.Color.Accent)
						miniProgressBar(c, item.BarRatio, barColor, 0)
					} else if item.Sub != "" {
						truncText(c, item.Sub, t.Type.Caption, 400, t.Color.FgTertiary, true)
					}
				})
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

func tactileLabeledButton(c *ui.Context, tone labeledActionTone, icon func() *ui.SVG, text string) ui.Element {
	t := tokens(c)
	dark := c.Theme().Dark
	var b ui.Element
	var fg ui.Color
	switch tone {
	case labeledActionPrimary:
		b = sizedButton(c, components.ButtonPrimary, sizeSM, "")
		fg = tactilePrimaryTokens(dark).Rest.Label
	case labeledActionQuietDanger:
		b = quietDangerButton(c, "")
		fg = t.Color.Danger.Fg
	default:
		b = sizedButton(c, components.ButtonSecondary, sizeSM, "")
		fg = tactileSecondaryTokens(dark).Rest.Label
	}
	m := tactileButtonMetricsFor(c, sizeSM)
	b.MinHeight(m.Height).Padding(0, m.IconPaddingX).Label(text).Children(func() {
		ui.Row(c).AlignItems(ui.Center).Gap(m.IconGap).Children(func() {
			if icon != nil {
				components.Icon(c, icon).Size(m.IconSize, m.IconSize).TextColor(fg).Role(ui.RoleNone)
			}
			ui.Text(c, text).FontSize(m.LabelSize).FontWeight(600).TextColor(fg).SingleLine().Role(ui.RoleNone)
		})
	})
	return b
}

var (
	reNoBreakUnit   = regexp.MustCompile(`(\d)\s+(GiB\+?|MiB\+?|KiB|TiB|GB\+?|MB|KB|TB|tok/s|B/s|ms|s|tokens|token|B)\b`)
	reNoBreakEmDash = regexp.MustCompile(`—\s+(\S)`)
)

func uiLang(c *ui.Context) string { return contextLocale(c) }

func bindNoBreakPairs(s string) string {
	if s == "" || !strings.ContainsRune(s, ' ') {
		return s
	}
	out := reNoBreakUnit.ReplaceAllString(s, "$1\u00a0$2")
	return reNoBreakEmDash.ReplaceAllString(out, "—\u00a0$1")
}

func prettyText(c *ui.Context, s string) ui.Element {
	bound := bindNoBreakPairs(s)
	el := ui.Text(c, bound).Pretty()
	if bound != s {
		el.Label(s)
	}
	return el
}

func balancedText(c *ui.Context, s string) ui.Element { return ui.Text(c, s).Balance() }

func hasDigit(s string) bool {
	for _, r := range s {
		if unicode.IsDigit(r) {
			return true
		}
	}
	return false
}

func tooltipOnParentIfTruncated(c *ui.Context, parent, textEl ui.Element, displayedText, fullText string, fontSize float32, weight int) {
	if fullText == "" || !parent.Valid() || !textEl.Valid() {
		return
	}
	if isElementTextTruncated(c, textEl, displayedText, fullText, fontSize, weight) {
		studioTooltip(c, parent, fullText)
	}
}

func hoverTooltipIfTruncated(c *ui.Context, el ui.Element, displayedText, fullText string, fontSize float32, weight int) {
	tooltipOnParentIfTruncated(c, el, el, displayedText, fullText, fontSize, weight)
}

func isCJKOpeningPunctuation(r rune) bool {
	switch r {
	case '（', '「', '『', '《', '【', '〈', '“', '‘', '(', '[', '{':
		return true
	}
	return false
}

func fitCanvasSingleLine(p *ui.Painter, span ui.Span, maxW float32) (ui.Span, float32) {
	if maxW <= 0 || span.Text == "" {
		w, _ := p.MeasureText(0, span)
		return span, w
	}
	w, _ := p.MeasureText(0, span)
	if w <= maxW {
		return span, w
	}
	runes := []rune(span.Text)
	lo, hi := 0, len(runes)
	best := span
	best.Text = "…"
	bestW, _ := p.MeasureText(0, best)
	for lo < hi {
		mid := (lo + hi + 1) / 2
		end := mid
		for end > 0 && (unicode.IsSpace(runes[end-1]) || isCJKOpeningPunctuation(runes[end-1])) {
			end--
		}
		cand := span
		cand.Text = string(runes[:end]) + "…"
		cw, _ := p.MeasureText(0, cand)
		if cw <= maxW {
			lo = mid
			best = cand
			bestW = cw
		} else {
			hi = mid - 1
		}
	}
	return best, bestW
}

func pick[T any](cond bool, a, b T) T {
	if cond {
		return a
	}
	return b
}

func appendNonEmpty(dst []string, items ...string) []string {
	for _, s := range items {
		if s != "" {
			dst = append(dst, s)
		}
	}
	return dst
}

func setMap[K comparable, V any](m *map[K]V, k K, v V) {
	if *m == nil {
		*m = map[K]V{}
	}
	(*m)[k] = v
}

func vStack(c *ui.Context, gap float32, fn func()) ui.Element {
	return ui.Column(c).FillWidth().Gap(gap).Children(fn)
}

func vGrow(c *ui.Context, gap float32, fn func()) ui.Element {
	return ui.Column(c).Grow(1).MinWidth(0).Gap(gap).Children(fn)
}

func hRow(c *ui.Context, gap float32, fn func()) ui.Element {
	return ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(gap).Children(fn)
}

func hWrap(c *ui.Context, gap float32, fn func()) ui.Element {
	return ui.Row(c).FillWidth().Wrap().AlignItems(ui.Center).Gap(gap).Children(fn)
}

func hCenter(c *ui.Context, gap float32, fn func()) ui.Element {
	return ui.Row(c).AlignItems(ui.Center).Gap(gap).Children(fn)
}

func hShrink(c *ui.Context, gap float32, fn func()) ui.Element {
	return ui.Row(c).Shrink(0).AlignItems(ui.Center).Gap(gap).Children(fn)
}

func hWrapCenter(c *ui.Context, gap float32, fn func()) ui.Element {
	return ui.Row(c).Wrap().AlignItems(ui.Center).Gap(gap).Children(fn)
}

func dialogActionsRow(c *ui.Context, fn func()) ui.Element {
	return ui.Row(c).FillWidth().Wrap().Justify(ui.End).AlignItems(ui.Center).Gap(tokens(c).Density.Row).Children(fn)
}

func staggerColumn(c *ui.Context, key string, gap float32, fn func(*staggerList)) {
	list := ui.Column(c.Key(key)).FillWidth().Gap(gap)
	items := beginStaggerList(c, list, gap)
	list.Children(func() { fn(items) })
	items.end()
}

func cardColumn(c *ui.Context, gap float32, fn func()) ui.Element {
	t := tokens(c)
	return applyMaterial(c, ui.Column(c).FillWidth().MinWidth(0).Gap(gap).Padding(t.Card.Padding), materialCard).Children(fn)
}

func sunkenColumn(c *ui.Context, padY, padX, gap float32, fn func()) ui.Element {
	t := tokens(c)
	return ui.Column(c).FillWidth().Gap(gap).Padding(padY, padX).Radius(t.Radius.Control).
		Background(t.Color.Sunken).Border(1, t.Color.BorderSubtle).Children(fn)
}

func smBadge(c *ui.Context, label string, kind stateKind, style badgeStyle) ui.Element {
	return inlineBadge(c, label, kind, badgeOptions{Size: sizeSM, Style: style})
}

func captionNum(c *ui.Context, text string) ui.Element {
	return secondaryCaption(c, text).FontFeatures("tnum")
}

func mutedNum(c *ui.Context, text string) ui.Element {
	return tertiaryCaption(c, text).FontFeatures("tnum")
}

func truncText(c *ui.Context, text string, size float32, weight int, color ui.Color, tabular bool) ui.Element {
	el := ui.Text(c, text).FontSize(size).TextColor(color).MinWidth(0).SingleLine()
	if weight >= 700 {
		el.Bold()
	} else if weight > 0 && weight != 400 {
		el.FontWeight(weight)
	}
	if tabular {
		el.FontFeatures("tnum")
	}
	studioTooltipIfTruncated(c, el, text, text, size, weight >= 600)
	return el
}

func miniProgressBar(c *ui.Context, ratio float64, barColor ui.Color, maxW float32) ui.Element {
	t := tokens(c)
	clamped := max(0, min(1, ratio))
	box := ui.Box(c).FillWidth().Height(4)
	if maxW > 0 {
		box.MaxWidth(maxW)
	}
	return box.Draw(func(p *ui.Painter, r ui.Rect) {
		if r.W <= 0 || r.H <= 0 {
			return
		}
		rad := r.H / 2
		p.Fill(r, t.Color.BorderSubtle, rad)
		if clamped > 0 {
			fillW := min(r.W, max(r.H, r.W*float32(clamped)))
			p.Fill(ui.Rect{X: r.X, Y: r.Y, W: fillW, H: r.H}, barColor, rad)
		}
	})
}

func logTailWell(c *ui.Context, title, text string, padY, padX, radius float32) {
	t := tokens(c)
	ui.Column(c).FillWidth().Gap(t.Density.Hairline).Padding(padY, padX).Radius(radius).
		Background(t.Color.Sunken).Border(1, t.Color.BorderSubtle).Children(func() {
		if title != "" {
			ui.Text(c, title).FontSize(t.Type.ShellLabel).TextColor(t.Color.FgSecondary)
		}
		ui.Text(c, text).FontSize(t.Type.Caption).TextColor(t.Color.FgPrimary).Selectable()
	})
}
