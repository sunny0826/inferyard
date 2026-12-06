package pages

import (
	"regexp"
	"strings"
	"unicode"

	"github.com/egoist/mygo/ui"
)

var (
	reNoBreakUnit   = regexp.MustCompile(`(\d)\s+(GiB\+?|MiB\+?|KiB|TiB|GB\+?|MB|KB|TB|tok/s|B/s|ms|s|tokens|token|B)\b`)
	reNoBreakEmDash = regexp.MustCompile(`—\s+(\S)`)
)

// uiLang returns the active BCP 47 language tag ("zh-Hans" or "en") so the
// native text stack picks the right Han glyph forms and font fallback.
func uiLang(c *ui.Context) string {
	return contextLocale(c)
}

// bindNoBreakPairs inserts non-breaking spaces (U+00A0) between pairs that
// must not split across lines in wrapped prose: a number and its unit, or an
// em dash and the token immediately after it.
func bindNoBreakPairs(s string) string {
	if s == "" || !strings.ContainsRune(s, ' ') {
		return s
	}
	out := reNoBreakUnit.ReplaceAllString(s, "$1\u00a0$2")
	out = reNoBreakEmDash.ReplaceAllString(out, "—\u00a0$1")
	return out
}

// prettyText renders a wrapped prose paragraph, description, or banner message
// using text-wrap: pretty semantics and non-breaking spaces on number+unit and
// em-dash pairs, while keeping the original clean string as its accessible label.
func prettyText(c *ui.Context, s string) ui.Element {
	bound := bindNoBreakPairs(s)
	el := ui.Text(c, bound).Pretty()
	if bound != s {
		el.Label(s)
	}
	return el
}

// balancedText renders a short wrapping heading or card title using
// text-wrap: balance semantics so multi-line headings split evenly.
func balancedText(c *ui.Context, s string) ui.Element {
	return ui.Text(c, s).Balance()
}

// hasDigit reports whether s contains an ASCII digit (used to apply tabular
// numerals selectively to numeric controls without affecting prose labels).
func hasDigit(s string) bool {
	for _, r := range s {
		if unicode.IsDigit(r) {
			return true
		}
	}
	return false
}

// tooltipOnParentIfTruncated checks whether textEl is visually cut off and, if
// so, attaches a hover tooltip to its clickable parent without making textEl
// itself Focusable (which would steal pointer clicks from parent).
func tooltipOnParentIfTruncated(c *ui.Context, parent, textEl ui.Element, displayedText, fullText string, fontSize float32, weight int) {
	if fullText == "" || !parent.Valid() || !textEl.Valid() {
		return
	}
	if isElementTextTruncated(c, textEl, displayedText, fullText, fontSize, weight) {
		studioTooltip(c, parent, fullText)
	}
}

// hoverTooltipIfTruncated attaches a pointer hover tooltip directly to a
// truncated text element inside a clickable table cell without calling
// Focusable(), avoiding nested focusable controls inside clickable rows.
func hoverTooltipIfTruncated(c *ui.Context, el ui.Element, displayedText, fullText string, fontSize float32, weight int) {
	if fullText == "" || !el.Valid() {
		return
	}
	if isElementTextTruncated(c, el, displayedText, fullText, fontSize, weight) {
		studioTooltip(c, el, fullText)
	}
}

func isCJKOpeningPunctuation(r rune) bool {
	switch r {
	case '（', '「', '『', '《', '【', '〈', '“', '‘', '(', '[', '{':
		return true
	}
	return false
}

// fitCanvasSingleLine truncates a canvas-drawn ui.Span with an ellipsis so it
// never exceeds maxW or overflows a fixed single-line slot, avoiding a dangling
// opening bracket right before the ellipsis (CJK kinsoku).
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
