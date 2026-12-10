package design

import (
	"slices"
	"strings"
	"testing"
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
	if mac, card := TruncateCodeGroups("aa:bb:cc:dd:ee:ff", 2, 2), TruncateCodeGroups("4532 8910 2345 6789 0123", 2, 1); mac != "aa:bb…ee:ff" || card != "4532 8910…0123" {
		t.Fatalf("colon/space multi-group truncation split group: %q / %q", mac, card)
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

	var linuxScale float32
	ttLinux := ui.NewTester(func(c *ui.Context) {
		SetWindowFontSize(c, FontSizeDefault)
		th := *c.Theme()
		th.FontSize = 14.0
		c.SetTheme(&th)
		linuxScale = FontScaleFactor(c)
	}, 720, 120)

	ttDef.Frame()
	ttLarge.Frame()
	ttScale.Frame()
	ttLinux.Frame()

	if !almostEq(linuxScale, 1.0, 1e-4) {
		t.Fatalf("FontScaleFactor on 14px Linux/Windows default = %.3f, want 1.0", linuxScale)
	}
	if !defNarrow || defWide || !largeAt || !scaleAt {
		t.Fatalf("CompactForWidth mismatch: narrow=%v wide=%v large=%v scale=%v", defNarrow, defWide, largeAt, scaleAt)
	}
	if colsWide != 4 || colsMid != 2 || colsTiny != 1 || largeCols >= colsWide || largeCols < 1 {
		t.Fatalf("GridColumnsForWidth mismatch: wide=%d mid=%d tiny=%d large=%d", colsWide, colsMid, colsTiny, largeCols)
	}
}

func TestContainerWidthHintStackAndTransitionsRespectInstant(t *testing.T) {
	var shellW, outerW, innerW, afterW float32
	var trInstant, trAnim, sibAnim ui.ElementTransition
	var cjkH, capH float32
	tt := ui.NewTester(func(c *ui.Context) {
		SetContentWidthHint(c, 840)
		shellW = EstimatedContentWidth(c)
		WithContainerWidthHint(c, 420, func() {
			outerW = EstimatedContentWidth(c)
			WithContainerWidthHint(c, 260, func() {
				innerW = EstimatedContentWidth(c)
			})
		})
		afterW = EstimatedContentWidth(c)

		SetMotionInstant(c, false)
		trAnim = CollapseTransition(c)
		sibAnim = SiblingPositionTransition(c)
		SetMotionInstant(c, true)
		trInstant = CollapseTransition(c)

		tok := TokensOf(c)
		_, cjkH = c.MeasureText(0, ui.Span{Text: "汉测", Size: tok.Type.Caption})
		capH = CaptionLineHeight(c)
	}, 1200, 300)
	tt.Frame()

	if shellW != 840 || outerW != 420 || innerW != 260 || afterW != 840 {
		t.Fatalf("width hint stack mismatch: shell=%.1f outer=%.1f inner=%.1f after=%.1f", shellW, outerW, innerW, afterW)
	}
	if !trAnim.Position || !trAnim.Height || !sibAnim.Position || sibAnim.Height {
		t.Fatalf("unexpected transition flags: collapse=%+v sibling=%+v", trAnim, sibAnim)
	}
	if trInstant.Duration >= 0 || trInstant.ExitDuration >= 0 {
		t.Fatalf("CollapseTransition ignored MotionInstant: %+v", trInstant)
	}
	if capH < cjkH {
		t.Fatalf("CaptionLineHeight %.1f < CJK height %.1f", capH, cjkH)
	}
}
