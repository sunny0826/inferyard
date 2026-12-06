package pages

import (
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf16"

	"github.com/egoist/mygo/ui"
	"inferyard/studio/internal/l10n"
)

func utf16Slice(s string, start, end int) string {
	u := utf16.Encode([]rune(s))
	start = max(0, min(start, len(u)))
	end = max(start, min(end, len(u)))
	return string(utf16.Decode(u[start:end]))
}

func shapeLines(s, lang string, font ui.Font, shape ui.TextShape) []string {
	l := ui.ShapeRichTextWith([]ui.Span{{Text: s, Lang: lang}}, font, shape)
	raw := l.Lines()
	out := make([]string, len(raw))
	for i, ln := range raw {
		out[i] = strings.TrimSpace(utf16Slice(s, ln.Start, ln.End))
	}
	return out
}

func TestTypographyBindNoBreakPairs(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"~6 GiB Apple Silicon footprint", "~6\u00a0GiB Apple Silicon footprint"},
		{"reaching 180+ tok/s and 48 tok/s decode", "reaching 180+ tok/s and 48\u00a0tok/s decode"},
		{"suitable for 64 GiB+ memory hosts", "suitable for 64\u00a0GiB+ memory hosts"},
		{"Starting (PID 42) — loading the model", "Starting (PID 42) —\u00a0loading the model"},
		{"在 64 GiB Apple Silicon 上解码速度约 64 tok/s。", "在 64\u00a0GiB Apple Silicon 上解码速度约 64\u00a0tok/s。"},
		{"Plain prose without units stays identical.", "Plain prose without units stays identical."},
	}
	for _, tc := range cases {
		if got := bindNoBreakPairs(tc.in); got != tc.want {
			t.Errorf("bindNoBreakPairs(%q)\n got: %q\nwant: %q", tc.in, got, tc.want)
		}
	}
}

func TestTypographyHeadingBalanceBeforeAfter(t *testing.T) {
	title := l10n.T(l10n.LanguageEn, "models.serve.handoff.title")
	font := ui.Font{Size: 16, Weight: 700}
	// Pick a realistic dialog/card width where the heading wraps onto 2 lines
	// with a lone trailing word before Balance().
	var chosenW float32
	var before, after []string
	var beforeSpread, afterSpread float32
	for w := float32(180); w <= 360; w += 8 {
		lb := ui.ShapeRichTextWith([]ui.Span{{Text: title, Lang: "en"}}, font, ui.TextShape{Width: w})
		la := ui.ShapeRichTextWith([]ui.Span{{Text: title, Lang: "en"}}, font, ui.TextShape{Width: w, Balance: true})
		bLines, aLines := lb.Lines(), la.Lines()
		if len(bLines) == 2 && len(aLines) == 2 {
			bs := float32(math.Abs(float64(bLines[0].Rect.W - bLines[1].Rect.W)))
			as := float32(math.Abs(float64(aLines[0].Rect.W - aLines[1].Rect.W)))
			if as+20 < bs {
				chosenW = w
				before = shapeLines(title, "en", font, ui.TextShape{Width: w})
				after = shapeLines(title, "en", font, ui.TextShape{Width: w, Balance: true})
				beforeSpread, afterSpread = bs, as
				break
			}
		}
	}
	if chosenW == 0 {
		t.Fatalf("did not find a 2-line wrap width where Balance() narrows spread for %q", title)
	}
	t.Logf("HEADING BALANCE (width=%.0fpx) %q:\n  BEFORE (spread=%.1fpx): %q\n  AFTER  (spread=%.1fpx): %q",
		chosenW, title, beforeSpread, before, afterSpread, after)
	if afterSpread >= beforeSpread {
		t.Fatalf("expected balanced spread %.1f < default spread %.1f", afterSpread, beforeSpread)
	}
}

func TestTypographyParagraphPrettyAndNBSPBeforeAfter(t *testing.T) {
	enPara := l10n.T(l10n.LanguageEn, "core.catalog.model.qwen3_5_9b_mlx_4bit.summary")
	font := ui.Font{Size: 13, Weight: 400}

	var chosenW float32
	var before, after []string
	for w := float32(220); w <= 420; w += 4 {
		b := shapeLines(enPara, "en", font, ui.TextShape{Width: w})
		a := shapeLines(bindNoBreakPairs(enPara), "en", font, ui.TextShape{Width: w, Pretty: true})
		if len(b) >= 2 && len(a) == len(b) {
			lastB := strings.Fields(b[len(b)-1])
			lastA := strings.Fields(a[len(a)-1])
			if len(lastB) == 1 && len(lastA) >= 2 {
				chosenW = w
				before, after = b, a
				break
			}
		}
	}
	if chosenW == 0 {
		t.Fatalf("did not find width where Pretty() removes lone trailing word for %q", enPara)
	}
	t.Logf("PARAGRAPH PRETTY (width=%.0fpx):\n  BEFORE: %q\n  AFTER : %q", chosenW, before, after)

	// Mixed Chinese-English paragraph with number+unit pairs: ensure "64 GiB" and
	// "64 tok/s" never split across lines after bindNoBreakPairs + Pretty().
	zhPara := l10n.T(l10n.LanguageZhHans, "core.catalog.model.qwen4_35b_a3b_q4km.summary")
	zhBound := bindNoBreakPairs(zhPara)
	var zhChosenW float32
	var zhBefore, zhAfter []string
	for w := float32(220); w <= 420; w += 2 {
		b := shapeLines(zhPara, "zh-Hans", font, ui.TextShape{Width: w})
		a := shapeLines(zhBound, "zh-Hans", font, ui.TextShape{Width: w, Pretty: true})
		splitBefore := false
		for i := 0; i < len(b)-1; i++ {
			if (strings.HasSuffix(b[i], "64") && (strings.HasPrefix(b[i+1], "GiB") || strings.HasPrefix(b[i+1], "tok/s"))) ||
				(strings.HasSuffix(b[i], "约 64") && strings.HasPrefix(b[i+1], "tok/s")) {
				splitBefore = true
				break
			}
		}
		if splitBefore {
			zhChosenW = w
			zhBefore, zhAfter = b, a
			break
		}
	}
	if zhChosenW == 0 {
		t.Fatalf("expected to find a width where unbound number+unit splits in %q", zhPara)
	}
	for i := 0; i < len(zhAfter)-1; i++ {
		if strings.HasSuffix(zhAfter[i], "64") && (strings.HasPrefix(zhAfter[i+1], "GiB") || strings.HasPrefix(zhAfter[i+1], "tok/s")) {
			t.Fatalf("number+unit still split after bindNoBreakPairs at width=%.0fpx: %q", zhChosenW, zhAfter)
		}
	}
	t.Logf("MIXED ZH-EN PARAGRAPH (width=%.0fpx):\n  BEFORE: %q\n  AFTER : %q", zhChosenW, zhBefore, zhAfter)
}

func TestTypographyTabularNumbersWidthStability(t *testing.T) {
	var prop1, prop8, tab1, tab8, helper1, helper8 float32
	tt := ui.NewTester(func(c *ui.Context) {
		prop1, _ = c.MeasureText(0, ui.Span{Text: "111.1 tok/s", Size: 16, Weight: 600})
		prop8, _ = c.MeasureText(0, ui.Span{Text: "888.8 tok/s", Size: 16, Weight: 600})
		tab1, _ = c.MeasureText(0, ui.Span{Text: "111.1 tok/s", Size: 16, Weight: 600, Features: "tnum"})
		tab8, _ = c.MeasureText(0, ui.Span{Text: "888.8 tok/s", Size: 16, Weight: 600, Features: "tnum"})
		helper1 = tabularSampleWidth(c, "111.1", 16, 600)
		helper8 = tabularSampleWidth(c, "888.8", 16, 600)
		ui.Box(c).Fill()
	}, 400, 120)
	tt.Frame()

	t.Logf("CHANGING NUMBER WIDTHS (16px 600wt):\n  BEFORE proportional: 111.1=%.2fpx vs 888.8=%.2fpx (delta=%.2fpx)\n  AFTER  tnum        : 111.1=%.2fpx vs 888.8=%.2fpx (delta=%.2fpx)",
		prop1, prop8, math.Abs(float64(prop8-prop1)), tab1, tab8, math.Abs(float64(tab8-tab1)))

	if math.Abs(float64(tab8-tab1)) > 0.05 {
		t.Fatalf("expected tnum widths to match: 111.1=%.2f vs 888.8=%.2f", tab1, tab8)
	}
	if helper1 != helper8 {
		t.Fatalf("tabularSampleWidth must use tnum: 111.1=%.2f vs 888.8=%.2f", helper1, helper8)
	}
}

func TestTypographyButtonNoWrapAndTruncatedListRowTooltip(t *testing.T) {
	longTitle := "Qwen3.5-35B-A3B-Instruct-UD-Q4_K_XL-Very-Long-Quantized-Filename.gguf"
	btnLabel := "View Details"
	clicked := false
	var btnRect ui.Rect

	tt := ui.NewTester(func(c *ui.Context) {
		ui.Column(c).Lang("en").Width(280).Padding(8).Children(func() {
			listRow(c, listRowOptions{
				Title:    longTitle,
				Subtitle: "llama.cpp · 16K context · 64.2 tok/s",
				OnClick:  func() { clicked = true },
				Trailing: func() {
					b := outlineButton(c, btnLabel)
					if r := b.Bounds(); r.W > 0 {
						btnRect = r
					}
				},
			})
		})
	}, 320, 120)
	tt.Frame()
	tt.Frame()

	rowInfo, ok := tt.AccessByRole(ui.RoleButton, longTitle)
	if !ok {
		t.Fatalf("missing clickable listRow access node for %q", longTitle)
	}
	rowRect := rowInfo.Bounds
	t.Logf("TRUNCATED ROW + BUTTON (rowW=%.0fpx, btnRect=%.0fx%.0fpx, tooltipDesc=%q)", rowRect.W, btnRect.W, btnRect.H, rowInfo.Description)

	if btnRect.W <= 0 || btnRect.H <= 0 {
		t.Fatalf("expected non-empty trailing button rect, got %+v", btnRect)
	}
	if btnRect.H > 40 {
		t.Fatalf("button wrapped onto multiple lines in narrow row: rect=%+v", btnRect)
	}
	if !strings.Contains(rowInfo.Description, longTitle) {
		t.Fatalf("expected truncated listRow tooltip description to include full title %q, got %q", longTitle, rowInfo.Description)
	}
	// Clicking clickable listRow must still trigger OnClick (tooltip on parent must not steal click).
	tt.ClickAt(rowRect.X+24, rowRect.Y+rowRect.H/2)
	tt.Frame()
	if !clicked {
		t.Fatalf("clicking truncated listRow did not trigger OnClick (nested Focusable regression?)")
	}
}

func TestTypographyCanvasSingleLineKinsokuAndHTMLSwitches(t *testing.T) {
	// Verify canvas single-line truncation never leaves a dangling opening bracket before "…".
	var fitText string
	var fitW float32
	tt := ui.NewTester(func(c *ui.Context) {
		ui.Box(c).Size(200, 40).Draw(func(p *ui.Painter, _ ui.Rect) {
			sp := ui.Span{Text: "结构化输出（严格模式验证）", Size: 11.5, Weight: 600, Lang: "zh-Hans"}
			res, w := fitCanvasSingleLine(p, sp, 78)
			fitText, fitW = res.Text, w
		})
	}, 220, 60)
	tt.Frame()

	t.Logf("CANVAS TRUNCATION (maxW=78px): %q (w=%.1fpx)", fitText, fitW)
	if fitText == "" || !strings.HasSuffix(fitText, "…") {
		t.Fatalf("expected ellipsized canvas label, got %q", fitText)
	}
	if fitW > 78.5 {
		t.Fatalf("canvas label exceeded maxW=78: %.1fpx (%q)", fitW, fitText)
	}
	prefix := []rune(strings.TrimSuffix(fitText, "…"))
	if len(prefix) > 0 && isCJKOpeningPunctuation(prefix[len(prefix)-1]) {
		t.Fatalf("canvas truncation left dangling opening bracket before ellipsis: %q", fitText)
	}

	// Verify HTML review template carries the CSS typography switches and no forbidden break rules.
	htmlPath := filepath.Join("..", "..", "..", "cli", "scripts", "phase2_review.html")
	raw, err := os.ReadFile(htmlPath)
	if err != nil {
		t.Fatalf("read phase2_review.html: %v", err)
	}
	html := string(raw)
	for _, want := range []string{
		`lang="zh-CN"`,
		`text-wrap:balance`,
		`text-wrap:pretty`,
		`font-variant-numeric:tabular-nums`,
		`white-space:nowrap`,
		`min-width:0`,
		`:lang(zh){text-autospace:normal;text-spacing-trim:trim-start}`,
		`:lang(zh) p{text-align:justify;max-width:38em}`,
		`text-autospace:no-autospace`,
	} {
		if !strings.Contains(html, want) {
			t.Errorf("phase2_review.html missing CSS switch %q", want)
		}
	}
	for _, forbidden := range []string{"line-break:anywhere", "line-break: anywhere", "word-break:break-all", "word-break: break-all"} {
		if strings.Contains(html, forbidden) {
			t.Errorf("phase2_review.html contains forbidden rule %q", forbidden)
		}
	}
}
