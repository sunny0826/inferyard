package kubai

import (
	"image"
	"math"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

func TestAllIconsHaveValidMotionSpecs(t *testing.T) {
	entries, err := specFS.ReadDir("spec")
	if err != nil {
		t.Fatalf("read spec dir: %v", err)
	}
	if len(entries) != len(allIcons) {
		t.Fatalf("spec file count = %d, want %d", len(entries), len(allIcons))
	}
	for _, entry := range allIcons {
		svg := entry.fn()
		name, ok := NameOf(svg)
		if !ok || name != entry.file {
			t.Fatalf("%s: NameOf=%q,%v want %q", entry.name, name, ok, entry.file)
		}
		sp := SpecFor(svg)
		if sp == nil {
			t.Fatalf("%s: SpecFor returned nil", entry.name)
		}
		if !sp.HasMotion() {
			t.Fatalf("%s: expected HasMotion=true", entry.name)
		}
		if len(sp.Layers) == 0 {
			t.Fatalf("%s: empty layers", entry.name)
		}
		// Render a mid-motion frame for every single icon to ensure zero panics,
		// valid path scaling (including globe meridian zero-crossing), and non-empty pixels.
		mid := sp.DurationMs() * 0.35
		img := ui.Render(func(c *ui.Context) {
			ui.Box(c).Size(48, 48).Draw(func(p *ui.Painter, r ui.Rect) {
				sp.Paint(p, r, mid, ui.RGB(20, 24, 30))
			})
		}, 48, 48, 2)
		if countNonTransparent(img) == 0 {
			t.Fatalf("%s: rendered empty mid-motion frame at %.1fms", entry.name, mid)
		}
	}
}

func TestMotionMathKeyEffects(t *testing.T) {
	// Bell wiggle: clapper has 50ms delay relative to body.
	bell := SpecByName("bell")
	pEarly := bell.Eval(30)
	if math.Abs(pEarly["body"].R) < 0.5 {
		t.Fatalf("bell body should already be wiggling at 30ms, got R=%.3f", pEarly["body"].R)
	}
	if pEarly["clapper"].R != 0 {
		t.Fatalf("bell clapper should still wait during 50ms delay, got R=%.3f", pEarly["clapper"].R)
	}
	pLater := bell.Eval(120)
	if math.Abs(pLater["clapper"].R) < 0.5 {
		t.Fatalf("bell clapper should wiggle after delay, got R=%.3f", pLater["clapper"].R)
	}

	// Check draw: progress climbs smoothly from 0 to 1.
	chk := SpecByName("check")
	p0 := chk.Eval(0)["check"]
	pMid := chk.Eval(190)["check"]
	pEnd := chk.Eval(400)["check"]
	if !p0.HasW || p0.W != 0 || pMid.W <= 0.4 || pMid.W >= 0.99 || pEnd.W < 0.999 {
		t.Fatalf("check draw progress unexpected: 0ms=%.3f 190ms=%.3f 400ms=%.3f", p0.W, pMid.W, pEnd.W)
	}

	// Folder-plus oBadge: origin should resolve near the badge (not default 12,12).
	fp := SpecByName("folder-plus")
	pBadge := fp.Eval(100)["badge"]
	if !pBadge.HasOrigin || (pBadge.Origin[0] == 12 && pBadge.Origin[1] == 12) {
		t.Fatalf("folder-plus badge origin should come from badge bounds, got %+v", pBadge.Origin)
	}

	// Globe turn: looping and handles zero-crossing gracefully.
	globe := SpecByName("globe")
	if !globe.Loops() {
		t.Fatalf("globe should report Loops=true")
	}
	// Evaluate at meridian crossing (t = 450ms -> q = 0 for west).
	img := ui.Render(func(c *ui.Context) {
		ui.Box(c).Size(48, 48).Draw(func(p *ui.Painter, r ui.Rect) {
			globe.Paint(p, r, 450, ui.RGB(20, 24, 30))
		})
	}, 48, 48, 2)
	if countNonTransparent(img) == 0 {
		t.Fatal("globe zero-crossing frame rendered empty")
	}

	// Copy and sliders occlusion: occluder indices must be wired.
	for _, name := range []string{"copy", "sliders"} {
		sp := SpecByName(name)
		found := false
		for _, l := range sp.Layers {
			if len(l.occluders) > 0 {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("%s: expected at least one layer with occluders", name)
		}
	}
}

func TestHoverTriggerPlaysAnimatesPixelsAndSettles(t *testing.T) {
	tt := ui.NewTester(func(c *ui.Context) {
		btn := ui.ButtonBase(c).Size(64, 64).AlignItems(ui.Center).Justify(ui.Center).Label("Refresh")
		btn.Children(func() {
			Icon(c, RefreshCw, 28, ui.RGB(20, 24, 30), btn)
		})
	}, 80, 80)
	tt.Frame()
	restImg := cloneRGBA(tt.Image())

	// Hover the enclosing button (not necessarily the exact icon center) to trigger motion.
	tt.Move(6, 6)
	tt.Advance(140 * time.Millisecond)
	midImg := cloneRGBA(tt.Image())
	if diffPixels(restImg, midImg) == 0 {
		t.Fatal("expected hovered RefreshCw icon to differ visually during motion")
	}

	// Move away and advance past duration: should settle back to static rest pixels.
	tt.Move(78, 78)
	tt.Advance(1300 * time.Millisecond)
	settledImg := cloneRGBA(tt.Image())
	if d := diffPixels(restImg, settledImg); d != 0 {
		t.Fatalf("expected settled icon to return to exact static rest frame, got %d differing pixels", d)
	}
}

func TestReduceMotionDisablesIconMotion(t *testing.T) {
	tt := ui.NewTesterWith(func(c *ui.Context) {
		btn := ui.ButtonBase(c).Size(64, 64).AlignItems(ui.Center).Justify(ui.Center).Label("Bell")
		btn.Children(func() {
			Icon(c, Bell, 28, ui.RGB(20, 24, 30), btn)
		})
	}, 80, 80, ui.TesterOptions{
		Preferences: ui.Preferences{ReduceMotion: true},
	})
	tt.Frame()
	restImg := cloneRGBA(tt.Image())
	tt.Move(20, 20)
	tt.Advance(140 * time.Millisecond)
	afterImg := cloneRGBA(tt.Image())
	if d := diffPixels(restImg, afterImg); d != 0 {
		t.Fatalf("expected zero motion under ReduceMotion, got %d differing pixels", d)
	}
}

func TestLoopingIconStopsCleanlyAfterHoverLeave(t *testing.T) {
	tt := ui.NewTester(func(c *ui.Context) {
		btn := ui.ButtonBase(c).Size(64, 64).AlignItems(ui.Center).Justify(ui.Center).Label("Server")
		btn.Children(func() {
			Icon(c, Server, 28, ui.RGB(20, 24, 30), btn)
		})
	}, 80, 80)
	tt.Frame()
	restImg := cloneRGBA(tt.Image())

	tt.Move(20, 20)
	tt.Advance(220 * time.Millisecond)
	activeImg := cloneRGBA(tt.Image())
	if diffPixels(restImg, activeImg) == 0 {
		t.Fatal("expected Server looping icon to animate while hovered")
	}

	// Leave hover and advance one full cycle: should settle back to rest.
	tt.Move(78, 78)
	tt.Advance(1200 * time.Millisecond)
	settledImg := cloneRGBA(tt.Image())
	if d := diffPixels(restImg, settledImg); d != 0 {
		t.Fatalf("expected looping Server icon to settle after leave, got %d differing pixels", d)
	}
}

func countNonTransparent(img *image.RGBA) int {
	b := img.Bounds()
	n := 0
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			if img.RGBAAt(x, y).A > 0 {
				n++
			}
		}
	}
	return n
}

func cloneRGBA(src *image.RGBA) *image.RGBA {
	dst := image.NewRGBA(src.Bounds())
	copy(dst.Pix, src.Pix)
	return dst
}

func diffPixels(a, b *image.RGBA) int {
	bounds := a.Bounds()
	diffs := 0
	for y := bounds.Min.Y; y < bounds.Max.Y; y++ {
		for x := bounds.Min.X; x < bounds.Max.X; x++ {
			if a.RGBAAt(x, y) != b.RGBAAt(x, y) {
				diffs++
			}
		}
	}
	return diffs
}
