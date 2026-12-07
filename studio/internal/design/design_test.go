package design

import (
	"math"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/components"
	"github.com/oneo-me/onevra/source/components/chart"
	"inferyard/studio/internal/dots"
)

func almostEq(a, b, tol float32) bool {
	return float32(math.Abs(float64(a-b))) <= tol
}

func TestDesignTokensAndWindowScopedAppearanceIsolation(t *testing.T) {
	if got := ConcentricRadius(12, 16); got != 8 {
		t.Fatalf("ConcentricRadius(12, 16) = %.1f, want 8", got)
	}
	if got := ConcentricRadius(6, 4); got != 4 {
		t.Fatalf("ConcentricRadius(6, 4) = %.1f, want 4", got)
	}
	if len(AllAccentSpecs()) != 5 || len(AllFontSizeSpecs()) != 5 {
		t.Fatalf("unexpected spec counts: accents=%d fonts=%d", len(AllAccentSpecs()), len(AllFontSizeSpecs()))
	}

	var accentA, accentB string
	var fontA, fontB string
	var tokA, tokB Tokens
	ttA := ui.NewTester(func(c *ui.Context) {
		SetWindowAccent(c, AccentTeal)
		SetWindowFontSize(c, FontSizeLarger)
		accentA = AccentFor(c)
		fontA = FontSizeFor(c)
		tokA = TokensOf(c)
		ApplyMaterial(c, ui.Column(c).FillWidth(), MaterialCard)
	}, 400, 200)
	ttB := ui.NewTesterWith(func(c *ui.Context) {
		SetWindowAccent(c, AccentTerracotta)
		SetWindowFontSize(c, FontSizeSmaller)
		accentB = AccentFor(c)
		fontB = FontSizeFor(c)
		tokB = TokensOf(c)
		ApplyMaterial(c, ui.Column(c).FillWidth(), MaterialFloating)
	}, 400, 200, ui.TesterOptions{Preferences: ui.Preferences{HighContrast: true}})

	ttA.Frame()
	ttB.Frame()
	if accentA != AccentTeal || accentB != AccentTerracotta {
		t.Fatalf("window accent bleed: A=%q B=%q", accentA, accentB)
	}
	if fontA != FontSizeLarger || fontB != FontSizeSmaller || !(FontSizeSpecFor(fontA).Scale > 1 && FontSizeSpecFor(fontB).Scale < 1) {
		t.Fatalf("window font size isolation failed: fontA=%q fontB=%q", fontA, fontB)
	}
	if tokA.Color.Sunken == tokB.Color.Sunken || tokB.Color.BorderSubtle != tokB.Color.BorderDefault {
		t.Fatalf("high-contrast / accent token mismatch: A=%+v B=%+v", tokA.Color, tokB.Color)
	}

	// Verify concurrent reads/writes on default accent & font size are race-free.
	prevAccent, prevFont := DefaultAccent(), DefaultFontSize()
	t.Cleanup(func() {
		SetDefaultAccent(prevAccent)
		SetDefaultFontSize(prevFont)
	})
	var wg sync.WaitGroup
	for _, id := range []string{AccentCobalt, AccentIndigo, AccentTeal, AccentTerracotta, AccentMono} {
		wg.Add(1)
		go func(acc string) {
			defer wg.Done()
			SetDefaultAccent(acc)
			_ = DefaultAccent()
			SetDefaultFontSize(FontSizeLarge)
			_ = DefaultFontSize()
		}(id)
	}
	wg.Wait()
}

func TestTactileButtonTokensMetricsAndMaterial(t *testing.T) {
	var sm, md, lg TactileButtonMetrics
	mTT := ui.NewTester(func(c *ui.Context) {
		sm = TactileButtonMetricsFor(c, SizeSM)
		md = TactileButtonMetricsFor(c, SizeMD)
		lg = TactileButtonMetricsFor(c, SizeLG)
	}, 320, 120)
	mTT.Frame()
	if !almostEq(sm.Height, 24, 1e-4) || !almostEq(md.Height, 28, 1e-4) || !almostEq(lg.Height, 32, 1e-4) || !almostEq(md.U, 28.0/56.0, 1e-5) {
		t.Fatalf("unexpected button metrics: sm=%+v md=%+v lg=%+v", sm, md, lg)
	}
	for _, dark := range []bool{false, true} {
		for _, v := range []components.ButtonVariant{components.ButtonPrimary, components.ButtonSecondary, components.ButtonOutline} {
			vt := TactileButtonTokensFor(v, dark)
			if vt.Pressed.FaceFrom != vt.Rest.FaceTo || vt.Pressed.FaceTo != vt.Rest.FaceFrom || vt.Pressed.PressY != 1 {
				t.Fatalf("dark=%v variant=%v pressed gradient/PressY mismatch", dark, v)
			}
		}
		if ghost := TactileGhostTokens(dark); ghost.Rest.FaceFrom.A != 0 || ghost.Hover.FaceFrom.A == 0 {
			t.Fatalf("dark=%v ghost tokens invalid", dark)
		}
		if txt := TactileTextTokens(dark); !txt.IsText || txt.Underline.A == 0 {
			t.Fatalf("dark=%v text tokens invalid", dark)
		}
	}

	var hovered, pressed bool
	var hcTokens TactileVariantTokens
	tt := ui.NewTesterWith(func(c *ui.Context) {
		hcTokens = HighContrastVariantTokens(c, TactilePrimaryTokens(false))
		m := TactileButtonMetricsFor(c, SizeMD)
		b := components.Button(c, "Save", components.ButtonPrimary).MinHeight(m.Height).Padding(0, m.PaddingX)
		_, _, hovered, pressed = ApplyTactileButtonMaterial(c, b, TactilePrimaryTokens(false), m)
	}, 320, 120, ui.TesterOptions{Preferences: ui.Preferences{HighContrast: true}})
	tt.Frame()
	if hcTokens.Rest.Drop[0].Color.A != 0 || hcTokens.Rest.Inset[0].Color.A != 0 {
		t.Fatalf("high contrast must strip tactile shadows: %+v", hcTokens.Rest)
	}
	info, ok := tt.AccessByRole(ui.RoleButton, "Save")
	if !ok {
		t.Fatal("missing Save button")
	}
	cx, cy := info.Bounds.X+info.Bounds.W/2, info.Bounds.Y+info.Bounds.H/2
	tt.Move(cx, cy)
	tt.Frame()
	if !hovered || pressed {
		t.Fatalf("expected hovered=true pressed=false, got hovered=%v pressed=%v", hovered, pressed)
	}
	tt.Press(cx, cy)
	tt.Frame()
	if !pressed {
		t.Fatalf("expected pressed=true while pressing button")
	}
	tt.CancelPress()
}

func TestMotionPlaybackInstantCurvesSpringsAndPerRootIsolation(t *testing.T) {
	if peak, _ := BezierPeak(0.2, 1.45, 0.35); math.Abs((peak-1)*100-6.6) > 0.3 {
		t.Fatalf("menu curve overshoot = %.2f%%, want ~6.6%%", (peak-1)*100)
	}
	k, d := SpringFromRatio(0.68, 180*time.Millisecond)
	if p, _ := SpringPeak(k, d); p < 1.04 || p > 1.065 {
		t.Fatalf("panel spring overshoot = %.3f, want ~5%%", p-1)
	}
	if BounceForWidth(1.45, 600) >= 1.45 || BounceForWidth(1.45, 200) != 1.45 {
		t.Fatal("larger surfaces must bounce less")
	}

	var durInstant, durFast time.Duration
	var animInstant, animFast bool
	var recedeInstant, recedeNormal bool

	ttInstant := ui.NewTester(func(c *ui.Context) {
		SetMotionInstant(c, true)
		durInstant = MotionDuration(c, 200*time.Millisecond)
		animInstant = MotionAnimated(c)
		RequestRecede(c)
		recedeInstant = RecedeRequested(c)
		root := ui.Column(c).Fill()
		ApplyRecede(c, root)
	}, 320, 200)

	ttFast := ui.NewTester(func(c *ui.Context) {
		SetMotionPlayback(c, 2.0)
		durFast = MotionDuration(c, 200*time.Millisecond)
		animFast = MotionAnimated(c)
		recedeNormal = RecedeRequested(c)
		el := ui.Box(c.Key("anim-box")).Size(200, 100).Label("anim-box")
		Entrance{Kind: MotionMenu, Y: -8, SX: 0.96, SY: 0.86}.Play(c, el)
	}, 400, 300)

	ttInstant.Frame()
	ttFast.Frame()

	if durInstant != time.Millisecond || animInstant {
		t.Fatalf("instant mode failed: dur=%v animated=%v", durInstant, animInstant)
	}
	if durFast != 100*time.Millisecond || !animFast {
		t.Fatalf("2x playback mode failed: dur=%v animated=%v", durFast, animFast)
	}
	if !recedeInstant || recedeNormal {
		t.Fatalf("recede demand leaked across roots: instant=%v normal=%v", recedeInstant, recedeNormal)
	}
	start, ok := ttFast.Find("anim-box")
	if !ok || start.H >= 100 {
		t.Fatalf("expected squashed entrance on first frame, got %+v (ok=%v)", start, ok)
	}
	ttFast.Advance(time.Second)
	end, ok := ttFast.Find("anim-box")
	if !ok || !almostEq(end.W, 200, 0.5) || !almostEq(end.H, 100, 0.5) {
		t.Fatalf("entrance did not settle: %+v", end)
	}
}

func TestHoverIntentDelayWarmWindowFastPointerAndTooltipGroups(t *testing.T) {
	tt := ui.NewTester(func(c *ui.Context) {
		SetMotionInstant(c, true)
		ui.Row(c).Padding(16).Gap(8).Children(func() {
			TooltipGroup(c, ui.Row(c).Gap(8), func() {
				b1 := components.Button(c, "First", components.ButtonSecondary)
				Tooltip(c, b1, "First tooltip")
				b2 := components.Button(c, "Second", components.ButtonSecondary)
				Tooltip(c, b2, "Second tooltip")
			})
		})
	}, 480, 160)
	tt.Frame()

	r1, ok := tt.Find("First")
	if !ok {
		t.Fatal("missing First button")
	}
	r2, ok := tt.Find("Second")
	if !ok {
		t.Fatal("missing Second button")
	}

	// Hovering over First must NOT show tooltip before LabelOpenDelay.
	tt.Move(r1.X+r1.W/2, r1.Y+r1.H/2)
	tt.Frame()
	tt.Advance(200 * time.Millisecond)
	tt.Frame()
	if _, shown := tt.AccessByRole(ui.RoleTooltip, ""); shown || tt.HasText("First tooltip") {
		t.Fatal("tooltip opened before LabelOpenDelay")
	}

	// After resting past LabelOpenDelay, tooltip opens.
	tt.Advance(LabelOpenDelay)
	tt.Frame()
	if !tt.HasText("First tooltip") {
		t.Fatalf("tooltip did not open after LabelOpenDelay; texts=%v", tt.Texts())
	}

	// Moving immediately to sibling inside TooltipGroup opens immediately via warm window.
	tt.Move(r2.X+r2.W/2, r2.Y+r2.H/2)
	tt.Advance(20 * time.Millisecond)
	tt.Frame()
	if !tt.HasText("Second tooltip") {
		t.Fatalf("warm sibling tooltip did not open immediately; texts=%v", tt.Texts())
	}

	// Pressing Escape dismisses active tooltip.
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if tt.HasText("Second tooltip") {
		t.Fatal("Escape did not dismiss active tooltip")
	}
}

func TestDotMatrixChartPlotPipelineRailAndNestedDialogDepthIsolation(t *testing.T) {
	// 1. DotMatrix sizing, role, and pattern morphing.
	pat := dots.PatternOrbit
	ttDots := ui.NewTester(func(c *ui.Context) {
		DotMatrix(c, DotMatrixOptions{Key: "iso-dot", Pattern: pat, Lattice: dots.LatticeCircle, Size: 22, Grid: 5, Label: "Syncing"})
	}, 200, 100)
	ttDots.Frame()
	if _, ok := ttDots.AccessByRole(ui.RoleProgress, "Syncing"); !ok {
		t.Fatal("expected RoleProgress for DotMatrix orbit")
	}
	pat = dots.PatternCheck
	ttDots.Advance(100 * time.Millisecond)
	ttDots.Frame()
	if _, ok := ttDots.AccessByRole(ui.RoleStatus, "Syncing"); !ok {
		t.Fatal("expected RoleStatus after morphing to outcome pattern")
	}

	// 2. Pure ResourceLinePlot & PipelineCard without core.Service or viewState.
	data := chart.Data{
		Labels: []string{"00:00", "00:01", "00:02"},
		Series: []chart.Series{{ID: "rss", Label: "RSS", Values: []float64{1.5, math.NaN(), 2.5}}},
	}
	seriesIdx, _, _, valid := ResourcePlotPrepare(data, nil)
	if !valid || len(seriesIdx) != 1 {
		t.Fatalf("ResourcePlotPrepare failed: valid=%v series=%v", valid, seriesIdx)
	}
	if desc := ResourceDescribePoint(data, seriesIdx, 2); desc != "00:02; RSS: 2.5" {
		t.Fatalf("ResourceDescribePoint = %q", desc)
	}
	var chartState chart.State
	ttViz := ui.NewTester(func(c *ui.Context) {
		SetMotionInstant(c, true)
		ui.Column(c).FillWidth().Gap(12).Children(func() {
			ResourceLinePlot(c, nil, &chartState, data, ResourcePlotOptions{ID: "rss", Label: "Memory Curve", Height: 120})
			PipelineCard(c, PipelineCardOptions{
				Key:       "iso-pipe",
				RowLabel:  "Workflow",
				StepCount: "2 / 3",
				StepKind:  StateActive,
				Current:   1,
				Steps:     []WorkflowStepItem{{Label: "Prepare"}, {Label: "Measure"}, {Label: "Report"}},
				Progress:  WorkflowProgressInfo{Active: true, Static: true, Value: 0.5, PercentLabel: "50%", AriaLabel: "Measuring"},
			})
		})
	}, 640, 400)
	ttViz.Frame()
	if _, ok := ttViz.AccessByRole(ui.RoleGroup, "Memory Curve"); !ok {
		t.Fatal("missing ResourceLinePlot RoleGroup")
	}
	if _, ok := ttViz.AccessByRole(ui.RoleProgress, "Measuring"); !ok {
		t.Fatal("missing PipelineRail RoleProgress")
	}

	// 3. Nested DialogFrame depth is root-scoped and isolated across windows.
	outerOpen, innerOpen := true, true
	var seenOuter, seenInner, seenOther, seenAfter int
	ttDlgA := ui.NewTester(func(c *ui.Context) {
		SetMotionInstant(c, true)
		DialogFrame(c, &outerOpen, DialogFrameOptions{Label: "Outer"}, func(ui.Element) {
			seenOuter = DialogDepth(c)
			DialogFrame(c, &innerOpen, DialogFrameOptions{Label: "Inner"}, func(ui.Element) {
				seenInner = DialogDepth(c)
			})
		})
		seenAfter = DialogDepth(c)
	}, 640, 480)
	ttDlgB := ui.NewTester(func(c *ui.Context) {
		SetMotionInstant(c, true)
		seenOther = DialogDepth(c)
		ui.Box(c).Fill()
	}, 320, 240)
	ttDlgA.Frame()
	ttDlgB.Frame()
	if seenOuter != 1 || seenInner != 2 || seenAfter != 0 || seenOther != 0 {
		t.Fatalf("dialog depth mismatch: outer=%d inner=%d after=%d other=%d", seenOuter, seenInner, seenAfter, seenOther)
	}
}
