package design

import (
	"slices"
	"strings"
	"testing"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"
)

func withCanvasPainter(t *testing.T, fn func(*ui.Painter)) {
	t.Helper()
	called := false
	tt := ui.NewTester(func(c *ui.Context) {
		ui.Box(c).Size(420, 60).Draw(func(p *ui.Painter, _ ui.Rect) {
			called = true
			fn(p)
		})
	}, 420, 60)
	tt.Frame()
	if !called {
		t.Fatal("canvas draw callback was not invoked")
	}
}

func assertGraphemeSafeCut(t *testing.T, orig, cut string) {
	t.Helper()
	if !utf8.ValidString(cut) {
		t.Fatalf("invalid UTF-8: %q", cut)
	}
	if cut == orig || cut == "…" {
		return
	}
	pre, suf, ok := strings.Cut(cut, "…")
	if !ok {
		t.Fatalf("missing ellipsis in %q", cut)
	}
	offs := GraphemeByteOffsets(orig)
	if pre != "" {
		if !strings.HasPrefix(orig, pre) || !slices.Contains(offs, len(pre)) {
			t.Fatalf("prefix %q split grapheme in %q", pre, orig)
		}
		if r, _ := utf8.DecodeLastRuneInString(pre); r == 0x200D {
			t.Fatalf("prefix %q ends with ZWJ", pre)
		}
	}
	if suf != "" {
		if !strings.HasSuffix(orig, suf) || !slices.Contains(offs, len(orig)-len(suf)) {
			t.Fatalf("suffix %q split grapheme in %q", suf, orig)
		}
		r, _ := utf8.DecodeRuneInString(suf)
		if r == 0x200D || unicode.Is(unicode.Mn, r) || (r >= 0x1F3FB && r <= 0x1F3FF) {
			t.Fatalf("suffix %q starts with extender %U", suf, r)
		}
	}
}

func TestGraphemeByteOffsetsSafety(t *testing.T) {
	if got := GraphemeByteOffsets(""); !slices.Equal(got, []int{0}) {
		t.Fatalf("empty offsets = %v, want [0]", got)
	}
	want := []string{"👨‍👩‍👧‍👦", "👍🏽", "e\u0301", "模", "型", "A"}
	mixed := strings.Join(want, "")
	offs := GraphemeByteOffsets(mixed)
	var got []string
	for i := 1; i < len(offs); i++ {
		chunk := mixed[offs[i-1]:offs[i]]
		if !utf8.ValidString(chunk) {
			t.Fatalf("invalid UTF-8 chunk %q", chunk)
		}
		got = append(got, chunk)
	}
	if !slices.Equal(got, want) {
		t.Fatalf("clusters = %q, want %q", got, want)
	}
}

func TestFitCanvasSingleLineGraphemeAndModelTruncation(t *testing.T) {
	emoji := "👨‍👩‍👧‍👦👍🏽e\u0301-👨‍👩‍👧‍👦👍🏽e\u0301-模型"
	modelA := "模型测试-Qwen4-35B-Uncensored-AD-Q4_K_M.gguf"
	modelB := "模型测试-Qwen4-35B-Uncensored-AD-Q8_0.gguf"

	withCanvasPainter(t, func(p *ui.Painter) {
		span := func(s string) ui.Span { return ui.Span{Text: s, Size: 13} }
		ellW, _ := p.MeasureText(0, span("…"))
		for _, mid := range []bool{false, true} {
			for _, w := range []float32{ellW + 2, 36, 60, 96} {
				got, gw := FitCanvasSingleLine(p, span(emoji), w, mid)
				assertGraphemeSafeCut(t, emoji, got.Text)
				if gw > w+0.5 && got.Text != "…" {
					t.Fatalf("mid=%v maxW=%.1f: %q width=%.1f", mid, w, got.Text, gw)
				}
			}
		}

		fullW, _ := p.MeasureText(0, span(modelA))
		if fit, _ := FitCanvasSingleLine(p, span(modelA), fullW+10, true); fit.Text != modelA {
			t.Fatalf("fitting text altered: %q", fit.Text)
		}

		tightW := fullW * 0.62
		cutA, wA := FitCanvasSingleLine(p, span(modelA), tightW, true)
		cutB, wB := FitCanvasSingleLine(p, span(modelB), tightW, true)
		assertGraphemeSafeCut(t, modelA, cutA.Text)
		assertGraphemeSafeCut(t, modelB, cutB.Text)
		if wA > tightW+0.5 || wB > tightW+0.5 {
			t.Fatalf("widths exceed %.1f: wA=%.1f wB=%.1f", tightW, wA, wB)
		}
		if cutA.Text == cutB.Text || !strings.HasSuffix(cutA.Text, "Q4_K_M.gguf") || !strings.HasSuffix(cutB.Text, "Q8_0.gguf") {
			t.Fatalf("middle truncation lost suffixes: A=%q B=%q", cutA.Text, cutB.Text)
		}

		endCut, _ := FitCanvasSingleLine(p, span(modelA), tightW, false)
		assertGraphemeSafeCut(t, modelA, endCut.Text)

		punctW, _ := p.MeasureText(0, span("模型配置（…"))
		if pCut, _ := FitCanvasSingleLine(p, span("模型配置（详细参数）"), punctW+1, false); strings.HasSuffix(pCut.Text, "（…") {
			t.Fatalf("dangling opening punct: %q", pCut.Text)
		}
	})
}

func TestTruncateCodeGroupsPreservesWholeGroups(t *testing.T) {
	if TruncateCodeGroups("  ", 1, 1) != "" || TruncateCodeGroups("sk-proj-abcd", 2, 1) != "sk-proj-abcd" {
		t.Fatal("empty or fitting code changed unexpectedly")
	}
	keyA := TruncateCodeGroups("sk-proj-1234-5678-9012-abcd", 2, 1)
	keyB := TruncateCodeGroups("sk-proj-1234-5678-9012-ef99", 2, 1)
	if keyA != "sk-proj…abcd" || keyB != "sk-proj…ef99" {
		t.Fatalf("dashed keys: A=%q B=%q", keyA, keyB)
	}
	if got := TruncateCodeGroups("20261209T114500Z-llama-qwen4-a1b2c3d4", 1, 1); got != "20261209T114500Z…a1b2c3d4" {
		t.Fatalf("multi-dash run ID = %q", got)
	}
	runA := TruncateCodeGroups("20261209T114500Z-a1b2c3d4e5f67890", 1, 1)
	runB := TruncateCodeGroups("20261209T114500Z-a1b2c3d4e5f69999", 1, 1)
	if runA == runB || !strings.HasSuffix(runA, "7890") || !strings.HasSuffix(runB, "9999") {
		t.Fatalf("run IDs lost distinguishing tails: A=%q B=%q", runA, runB)
	}
	if c, s := TruncateCodeGroups("1234:5678:90ab:cdef", 1, 1), TruncateCodeGroups("1234 5678 9012 3456", 1, 1); c != "1234…cdef" || s != "1234…3456" {
		t.Fatalf("colon/space 4-char groups: %q / %q", c, s)
	}
}

func TestNumericAndTimestampFormattingNeverCutsDigits(t *testing.T) {
	for _, tc := range []struct {
		in   float64
		want string
	}{{42.6, "42.6"}, {1250, "1.25k"}, {12500, "12.5k"}, {-12500, "-12.5k"}, {2_340_000, "2.3M"}, {1_500_000_000, "1.5B"}} {
		if got := CompactNumber(tc.in); got != tc.want || strings.Contains(got, "…") {
			t.Fatalf("CompactNumber(%v) = %q, want %q", tc.in, got, tc.want)
		}
	}

	const base float32 = 20
	samples := []string{"12.4 tok/s", "1,234.5 tok/s", "98.7 tok/s"}
	const full = "2026-12-09 14:30:22"
	var spacious, mid, floor float32
	var tsFull, tsNoSec, tsNoYear, tsDate, tsISO string

	tt := ui.NewTester(func(c *ui.Context) {
		wideW, _ := c.MeasureText(0, ui.Span{Text: samples[1], Size: base, Weight: 600, Features: "tnum"})
		spacious = FitMetricScale(c, samples, base, 600, wideW+40)
		mid = FitMetricScale(c, samples, base, 600, wideW*0.92)
		floor = FitMetricScale(c, samples, base, 600, wideW*0.40)

		tsW := func(s string) float32 {
			w, _ := c.MeasureText(0, ui.Span{Text: s, Size: 12, Features: "tnum"})
			return w
		}
		wFull, wNoSec, wNoYear := tsW(full), tsW("2026-12-09 14:30"), tsW("12-09 14:30")
		tsFull = CompactTimestamp(c, full, 12, wFull+10)
		tsNoSec = CompactTimestamp(c, full, 12, (wFull+wNoSec)/2)
		tsNoYear = CompactTimestamp(c, full, 12, (wNoSec+wNoYear)/2)
		tsDate = CompactTimestamp(c, full, 12, wNoYear-2)
		tsISO = CompactTimestamp(c, "2026-12-09T14:30:22", 12, (wFull+wNoSec)/2)
	}, 400, 120)
	tt.Frame()

	if !almostEq(FitMetricScale(nil, samples, base, 600, 50), base, 1e-4) || !almostEq(spacious, base, 1e-4) {
		t.Fatalf("spacious/nil FitMetricScale failed: %.3f", spacious)
	}
	if !(mid < base && mid > base*0.85) || !almostEq(floor, base*0.85, 1e-4) {
		t.Fatalf("FitMetricScale bounds failed: mid=%.3f floor=%.3f", mid, floor)
	}
	gotTS := []string{tsFull, tsNoSec, tsNoYear, tsDate, tsISO}
	wantTS := []string{full, "2026-12-09 14:30", "12-09 14:30", "12-09", "2026-12-09 14:30"}
	if !slices.Equal(gotTS, wantTS) {
		t.Fatalf("CompactTimestamp = %q, want %q", gotTS, wantTS)
	}
}

func applyTestFontScale(c *ui.Context, fontSize string) {
	SetWindowFontSize(c, fontSize)
	th := *c.Theme()
	th.FontSize = ApplyFontSizeFor(c, 13.0)
	ApplyThemePreferences(&th, c)
	c.SetTheme(&th)
}

func TestOverflowWidthBreakpointsAndGridColumns(t *testing.T) {
	var defNarrow, defWide, largeAt, scaleAt bool
	var colsWide, colsMid, colsTiny, largeCols int

	ttDef := ui.NewTester(func(c *ui.Context) {
		applyTestFontScale(c, FontSizeDefault)
		defNarrow, defWide = CompactForWidth(c, 500, 600), CompactForWidth(c, 600, 600)
		colsWide = GridColumnsForWidth(c, 660, 150, 12, 4)
		colsMid = GridColumnsForWidth(c, 340, 150, 12, 4)
		colsTiny = GridColumnsForWidth(c, 120, 150, 12, 4)
	}, 720, 120)
	ttLarge := ui.NewTester(func(c *ui.Context) {
		applyTestFontScale(c, FontSizeLarger)
		largeAt = CompactForWidth(c, 600, 600)
		largeCols = GridColumnsForWidth(c, 660, 150, 12, 4)
	}, 720, 120)
	ttScale := ui.NewTesterWith(func(c *ui.Context) {
		applyTestFontScale(c, FontSizeDefault)
		scaleAt = CompactForWidth(c, 660, 600)
	}, 720, 120, ui.TesterOptions{Preferences: ui.Preferences{TextScale: 1.25}})

	ttDef.Frame()
	ttLarge.Frame()
	ttScale.Frame()

	if !defNarrow || defWide || !largeAt || !scaleAt {
		t.Fatalf("CompactForWidth mismatch: narrow=%v wide=%v large=%v scale=%v", defNarrow, defWide, largeAt, scaleAt)
	}
	if colsWide != 4 || colsMid != 2 || colsTiny != 1 || largeCols >= colsWide || largeCols < 1 {
		t.Fatalf("GridColumnsForWidth mismatch: wide=%d mid=%d tiny=%d large=%d", colsWide, colsMid, colsTiny, largeCols)
	}
}

func hoverAndAdvance(tt *ui.Tester, r ui.Rect, wait time.Duration) {
	tt.Move(r.X+r.W/2, r.Y+r.H/2)
	tt.Frame()
	if wait > 0 {
		tt.Advance(wait)
		tt.Frame()
	}
}

func tooltipOverlayActive(tt *ui.Tester, fullText string) bool {
	_, shown := tt.AccessByRole(ui.RoleTooltip, "")
	if !shown || fullText == "" {
		return shown
	}
	n := 0
	for _, s := range tt.Texts() {
		if s == fullText {
			n++
		}
	}
	return n >= 2
}

type tooltipFixture struct {
	tt                              *ui.Tester
	rectA, rectB, rectOK, rectWrap  ui.Rect
	truncA, truncB, truncOK, truncW bool
	truncPreCut                     bool
	longA, longB, shortOK, wrapText string
}

func newTruncatedTooltipFixture() *tooltipFixture {
	f := &tooltipFixture{
		longA:    "Qwen4-35B-Uncensored-AD-Q4_K_M.gguf",
		longB:    "Qwen4-35B-Uncensored-AD-Q8_0.gguf",
		shortOK:  "OK",
		wrapText: "Wrapped multi-line explanation that fits comfortably inside its box",
	}
	fullID := "sk-proj-1234-5678-9012-abcd"
	shortID := TruncateCodeGroups(fullID, 2, 1)
	opt := TooltipStyleOptions{FontSize: 13, AlignStart: true, ShowArrow: true}

	f.tt = ui.NewTester(func(c *ui.Context) {
		SetMotionInstant(c, true)
		ui.Column(c).Padding(16).Gap(10).Children(func() {
			elA := ui.Text(c, f.longA).FontSize(13).Width(70).SingleLine().TruncateMiddle()
			f.truncA, f.rectA = ElementTextTruncated(c, elA, f.longA, f.longA, 13, 400), elA.Bounds()
			TooltipIfTruncatedStyled(c, elA, f.longA, f.longA, opt)

			elB := ui.Text(c, f.longB).FontSize(13).Width(70).SingleLine().TruncateMiddle()
			f.truncB, f.rectB = ElementTextTruncated(c, elB, f.longB, f.longB, 13, 400), elB.Bounds()
			TooltipIfTruncatedStyled(c, elB, f.longB, f.longB, opt)

			elOK := ui.Text(c, f.shortOK).FontSize(13).Width(200).SingleLine()
			f.truncOK, f.rectOK = ElementTextTruncated(c, elOK, f.shortOK, f.shortOK, 13, 400), elOK.Bounds()
			TooltipIfTruncatedStyled(c, elOK, f.shortOK, f.shortOK, opt)

			elW := ui.Text(c, f.wrapText).FontSize(13).Width(200).Wrap()
			f.truncW, f.rectWrap = ElementTextTruncated(c, elW, f.wrapText, f.wrapText, 13, 400), elW.Bounds()
			TooltipIfTruncatedStyled(c, elW, f.wrapText, f.wrapText, opt)

			elID := ui.Text(c, shortID).FontSize(13).Width(200).SingleLine()
			f.truncPreCut = ElementTextTruncated(c, elID, shortID, fullID, 13, 400)
		})
	}, 480, 280)
	f.tt.Frame()
	f.tt.Frame()
	return f
}

func TestTooltipIfTruncatedHoverDelayWarmWindowAndWrapping(t *testing.T) {
	f := newTruncatedTooltipFixture()
	if !f.truncA || !f.truncB || f.truncOK || f.truncW || !f.truncPreCut {
		t.Fatalf("truncation flags: A=%v B=%v OK=%v wrap=%v preCut=%v", f.truncA, f.truncB, f.truncOK, f.truncW, f.truncPreCut)
	}
	for _, r := range []ui.Rect{f.rectOK, f.rectWrap} {
		hoverAndAdvance(f.tt, r, LabelOpenDelay+100*time.Millisecond)
		if tooltipOverlayActive(f.tt, "") {
			t.Fatalf("non-truncated element at %+v showed tooltip", r)
		}
	}

	hoverAndAdvance(f.tt, f.rectA, 200*time.Millisecond)
	if tooltipOverlayActive(f.tt, "") {
		t.Fatal("tooltip opened before LabelOpenDelay")
	}
	f.tt.Advance(LabelOpenDelay)
	f.tt.Frame()
	if !tooltipOverlayActive(f.tt, f.longA) {
		t.Fatalf("tooltip missing full text %q; texts=%v", f.longA, f.tt.Texts())
	}

	// Move immediately to second truncated item within LabelWarmWindow (no 500ms wait).
	f.tt.Move(f.rectB.X+f.rectB.W/2, f.rectB.Y+f.rectB.H/2)
	f.tt.Advance(20 * time.Millisecond)
	f.tt.Frame()
	if !tooltipOverlayActive(f.tt, f.longB) || tooltipOverlayActive(f.tt, f.longA) {
		t.Fatalf("warm-window tooltip failed to switch to %q; texts=%v", f.longB, f.tt.Texts())
	}
}

func TestTooltipIfTruncatedKeyboardFocusShowsImmediately(t *testing.T) {
	f := newTruncatedTooltipFixture()
	f.tt.Key(0, ui.KeyTab)
	f.tt.Frame()
	if !tooltipOverlayActive(f.tt, f.longA) {
		t.Fatalf("keyboard focus did not show tooltip immediately; texts=%v", f.tt.Texts())
	}
}

func TestTooltipOnParentIfTruncatedFocusAndHover(t *testing.T) {
	const longName = "recompute-20261205/gguf/Qwen4-35B-Uncensored-AD-Q4_K_M.gguf"
	var cutRect, fitRect ui.Rect
	tt := ui.NewTester(func(c *ui.Context) {
		SetMotionInstant(c, true)
		ui.Column(c).Padding(16).Gap(10).Children(func() {
			addRow := func(label, text string, w float32) ui.Rect {
				var txt ui.Element
				row := ui.Row(c).Width(w).Padding(4, 6).Role(ui.RoleButton).Label(label).Focusable().Children(func() {
					txt = ui.Text(c, text).FontSize(13).MinWidth(0).Grow(1).SingleLine().TruncateMiddle()
				})
				TooltipOnParentIfTruncated(c, row, txt, text, text, TooltipStyleOptions{FontSize: 13})
				return row.Bounds()
			}
			cutRect = addRow("Cut", longName, 76)
			fitRect = addRow("Fit", "OK", 200)
		})
	}, 420, 180)
	tt.Frame()
	tt.Frame()

	tt.Key(0, ui.KeyTab)
	tt.Frame()
	if !tooltipOverlayActive(tt, longName) {
		t.Fatalf("parent focus did not show tooltip; texts=%v", tt.Texts())
	}
	tt.Key(0, ui.KeyTab)
	tt.Frame()
	if info, ok := tt.AccessByRole(ui.RoleButton, "Fit"); !ok || !info.Focused || tooltipOverlayActive(tt, "") {
		t.Fatalf("second Tab should move straight to Fit without tooltip: ok=%v focused=%v", ok, info.Focused)
	}

	hoverAndAdvance(tt, fitRect, LabelOpenDelay+100*time.Millisecond)
	if tooltipOverlayActive(tt, "") {
		t.Fatal("hovering non-truncated parent showed tooltip")
	}
	hoverAndAdvance(tt, cutRect, LabelOpenDelay+100*time.Millisecond)
	if !tooltipOverlayActive(tt, longName) {
		t.Fatalf("hovering truncated parent did not show tooltip; texts=%v", tt.Texts())
	}
}
