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
	blank := ui.Render(func(c *ui.Context) {
		ui.Box(c).Size(48, 48)
	}, 48, 48, 2)
	for _, entry := range allIcons {
		svg := entry.fn()
		name, ok := NameOf(svg)
		if !ok || name != entry.file {
			t.Fatalf("%s: NameOf=%q,%v want %q", entry.name, name, ok, entry.file)
		}
		sp := SpecFor(svg)
		if sp == nil || !sp.HasMotion() || len(sp.Layers) == 0 {
			t.Fatalf("%s: invalid motion spec %+v", entry.name, sp)
		}
		mid := sp.DurationMs() * 0.35
		img := ui.Render(func(c *ui.Context) {
			ui.Box(c).Size(48, 48).Draw(func(p *ui.Painter, r ui.Rect) {
				sp.Paint(p, r, mid, ui.RGB(20, 24, 30))
			})
		}, 48, 48, 2)
		if diffPixels(blank, img) == 0 {
			t.Fatalf("%s: mid-motion frame at %.1fms matches blank background", entry.name, mid)
		}
	}
}

func TestMotionMathKeyEffects(t *testing.T) {
	// Bell wiggle: clapper has 50ms delay relative to body.
	bell := SpecByName("bell")
	pEarly := bell.Eval(30)
	if math.Abs(pEarly["body"].R) < 0.5 || pEarly["clapper"].R != 0 {
		t.Fatalf("bell early wiggle unexpected: body=%.3f clapper=%.3f", pEarly["body"].R, pEarly["clapper"].R)
	}
	if pLater := bell.Eval(120); math.Abs(pLater["clapper"].R) < 0.5 {
		t.Fatalf("bell clapper should wiggle after delay, got R=%.3f", pLater["clapper"].R)
	}

	// Check draw: progress climbs smoothly from 0 to 1.
	chk := SpecByName("check")
	p0, pMid, pEnd := chk.Eval(0)["check"], chk.Eval(190)["check"], chk.Eval(400)["check"]
	if !p0.HasW || p0.W != 0 || pMid.W <= 0.4 || pMid.W >= 0.99 || pEnd.W < 0.999 {
		t.Fatalf("check draw progress unexpected: 0ms=%.3f 190ms=%.3f 400ms=%.3f", p0.W, pMid.W, pEnd.W)
	}

	// Folder-plus oBadge: origin resolves near the badge rather than default (12, 12).
	fp := SpecByName("folder-plus")
	pBadge := fp.Eval(100)["badge"]
	if !pBadge.HasOrigin || (pBadge.Origin[0] == 12 && pBadge.Origin[1] == 12) {
		t.Fatalf("folder-plus badge origin should come from badge bounds, got %+v", pBadge.Origin)
	}

	// Globe turn: zero-crossing meridian (t=450ms -> q=0 for west) must draw along center vertical axis.
	globe := SpecByName("globe")
	if !globe.Loops() {
		t.Fatalf("globe should report Loops=true")
	}
	blank := ui.Render(func(c *ui.Context) { ui.Box(c).Size(48, 48) }, 48, 48, 2)
	img := ui.Render(func(c *ui.Context) {
		ui.Box(c).Size(48, 48).Draw(func(p *ui.Painter, r ui.Rect) {
			globe.Paint(p, r, 450, ui.RGB(20, 24, 30))
		})
	}, 48, 48, 2)
	// Sample center meridian at x=48 (96x96 @2x), y in [24..36] (strictly inside ring, above equator y=48).
	meridianHits := 0
	for y := 24; y <= 36; y++ {
		if img.RGBAAt(48, y) != blank.RGBAAt(48, y) {
			meridianHits++
		}
	}
	if meridianHits == 0 {
		t.Fatal("globe zero-crossing meridian did not draw along central vertical axis")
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

func TestLazySpecCompilationAtRestAndReduceMotion(t *testing.T) {
	resetSpecCache()
	tt := ui.NewTester(func(c *ui.Context) {
		btn := ui.ButtonBase(c).Size(64, 64).AlignItems(ui.Center).Justify(ui.Center).Label("Bell")
		btn.Children(func() {
			Icon(c, Bell, 28, ui.RGB(20, 24, 30), btn)
		})
	}, 80, 80)
	tt.Frame()
	if n := cachedSpecCount(); n != 0 {
		t.Fatalf("expected 0 compiled specs at rest, got %d", n)
	}

	ttReduced := ui.NewTesterWith(func(c *ui.Context) {
		btn := ui.ButtonBase(c).Size(64, 64).AlignItems(ui.Center).Justify(ui.Center).Label("Settings")
		btn.Children(func() {
			Icon(c, Settings, 28, ui.RGB(20, 24, 30), btn)
		})
	}, 80, 80, ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: true}})
	ttReduced.Frame()
	ttReduced.Move(20, 20)
	ttReduced.Advance(140 * time.Millisecond)
	if n := cachedSpecCount(); n != 0 {
		t.Fatalf("expected 0 compiled specs under ReduceMotion hover, got %d", n)
	}

	// Now hover the enabled non-reduced button: only Bell's spec should compile.
	tt.Move(20, 20)
	tt.Advance(60 * time.Millisecond)
	if n := cachedSpecCount(); n != 1 {
		t.Fatalf("expected exactly 1 compiled spec after hover, got %d", n)
	}
}

func TestChainedDisabledTriggerDoesNotAnimate(t *testing.T) {
	resetSpecCache()
	tt := ui.NewTester(func(c *ui.Context) {
		btn := ui.ButtonBase(c).Size(64, 64).AlignItems(ui.Center).Justify(ui.Center).Label("Prev")
		btn.Children(func() {
			Icon(c, ArrowLeft, 28, ui.RGB(20, 24, 30), btn)
		})
		// Mirrors callers like outlineIconButton(...).Disabled(true) where Disabled is chained after Children.
		btn.Disabled(true)
	}, 80, 80)
	tt.Frame()
	restImg := cloneRGBA(tt.Image())

	tt.Move(20, 20)
	tt.Advance(140 * time.Millisecond)
	afterImg := cloneRGBA(tt.Image())
	if d := diffPixels(restImg, afterImg); d != 0 {
		t.Fatalf("expected chained-disabled button icon to stay still on hover, got %d differing pixels", d)
	}
	if n := cachedSpecCount(); n != 0 {
		t.Fatalf("expected 0 compiled specs when hovering disabled button, got %d", n)
	}
}

func TestPlayingDrawIconBecomingDisabledMatchesStaticDisabledFrame(t *testing.T) {
	col := ui.RGB(20, 24, 30)
	// Reference: Download button disabled from the very first frame (renders static *ui.SVG).
	ttRef := ui.NewTester(func(c *ui.Context) {
		btn := ui.ButtonBase(c).Size(64, 64).AlignItems(ui.Center).Justify(ui.Center).Label("Download")
		btn.Children(func() {
			Icon(c, Download, 28, col, btn)
		})
		btn.Disabled(true)
	}, 80, 80)
	ttRef.Frame()
	refDisabled := cloneRGBA(ttRef.Image())

	// Live: start enabled, hover so Download's draw animation is playing, then chain Disabled(true)
	// mid-flight (mirrors clicking Download and setting s.busy). The first disabled frame must match
	// the static disabled glyph pixel-for-pixel instead of dropping the arrow layers at t=0.
	disabled := false
	tt := ui.NewTester(func(c *ui.Context) {
		btn := ui.ButtonBase(c).Size(64, 64).AlignItems(ui.Center).Justify(ui.Center).Label("Download")
		btn.Children(func() {
			Icon(c, Download, 28, col, btn)
		})
		btn.Disabled(disabled)
	}, 80, 80)
	tt.Frame()
	tt.Move(20, 20)
	tt.Advance(120 * time.Millisecond)

	disabled = true
	tt.Frame()
	if d := diffPixels(refDisabled, tt.Image()); d != 0 {
		t.Fatalf("first disabled frame mid-draw differed from static disabled glyph by %d pixels", d)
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

	tt.Move(6, 6)
	tt.Advance(140 * time.Millisecond)
	midImg := cloneRGBA(tt.Image())
	if diffPixels(restImg, midImg) == 0 {
		t.Fatal("expected hovered RefreshCw icon to differ visually during motion")
	}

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

func TestLoopingIconStopsWhenFrameStepsPastCycleBoundary(t *testing.T) {
	// Direct boundary test: leaving at 500ms locks stopAtMs=900ms, so a frame jump
	// from 880ms straight to 913ms (skipping [884, 900]) still stops instead of rolling to 1800ms.
	globe := SpecByName("globe")
	var st iconMotionState
	if motionFinished(globe, &st, false, 500) {
		t.Fatal("globe should not stop at 500ms")
	}
	if motionFinished(globe, &st, false, 880) {
		t.Fatal("globe should not stop at 880ms")
	}
	if !motionFinished(globe, &st, false, 913) {
		t.Fatal("globe must stop on first frame stepping past locked 900ms boundary (913ms)")
	}

	// End-to-end visual verification in Tester.
	tt := ui.NewTester(func(c *ui.Context) {
		btn := ui.ButtonBase(c).Size(64, 64).AlignItems(ui.Center).Justify(ui.Center).Label("Globe")
		btn.Children(func() {
			Icon(c, Globe, 28, ui.RGB(20, 24, 30), btn)
		})
	}, 80, 80)
	tt.Frame()
	restImg := cloneRGBA(tt.Image())

	tt.Move(20, 20)
	tt.Advance(500 * time.Millisecond)
	tt.Move(78, 78)
	tt.Advance(380 * time.Millisecond) // t = 880ms: still inside first 900ms cycle
	if diffPixels(restImg, tt.Image()) == 0 {
		t.Fatal("expected Globe to still animate at 880ms")
	}

	tt.Advance(33 * time.Millisecond) // t = 913ms: stepped past locked 900ms boundary
	settled1 := cloneRGBA(tt.Image())
	if d := diffPixels(restImg, settled1); d != 0 {
		t.Fatalf("expected Globe to stop on first frame past 900ms boundary, got %d differing pixels", d)
	}
	tt.Advance(200 * time.Millisecond)
	if d := diffPixels(restImg, tt.Image()); d != 0 {
		t.Fatalf("expected Globe to stay settled after stopping, got %d differing pixels", d)
	}
}

func TestIconInExitingSubtreeDoesNotPanicAcrossPasses(t *testing.T) {
	for _, playing := range []bool{false, true} {
		name := "static"
		if playing {
			name = "playing"
		}
		t.Run(name, func(t *testing.T) {
			page := 0
			tt := ui.NewTester(func(c *ui.Context) {
				host := ui.Column(c.Key("page-host")).Size(120, 120)
				host.ChildExit(ui.Motion{Opacity: 0})
				host.Children(func() {
					if page == 0 {
						panel := ui.Column(c.Key("page-0")).Size(120, 120)
						panel.Transition(ui.ElementTransition{Duration: 200 * time.Millisecond, Exit: &ui.Motion{Opacity: 0}})
						panel.Children(func() {
							btn := ui.ButtonBase(c).Size(64, 64).AlignItems(ui.Center).Justify(ui.Center).Label("Refresh")
							btn.Children(func() {
								Icon(c, RefreshCw, 28, ui.RGB(20, 24, 30), btn)
							})
						})
					} else {
						ui.Box(c.Key("page-1")).Size(120, 120)
					}
				})
			}, 120, 120)

			tt.Frame()
			restImg := cloneRGBA(tt.Image())
			if playing {
				tt.Move(20, 20)
				tt.Advance(60 * time.Millisecond)
				if diffPixels(restImg, tt.Image()) == 0 {
					t.Fatal("expected hovered icon to be playing before page exit")
				}
			}
			// Switch pages so page-0 becomes a leaving ghost painted in subsequent passes.
			page = 1
			tt.Frame()
			exitingImg := cloneRGBA(tt.Image())
			tt.Advance(32 * time.Millisecond)
			tt.Advance(250 * time.Millisecond)
			settledImg := cloneRGBA(tt.Image())
			if diffPixels(exitingImg, settledImg) == 0 {
				t.Fatalf("expected exiting %s icon ghost to fade out across passes", name)
			}
		})
	}
}

func resetSpecCache() {
	specMu.Lock()
	defer specMu.Unlock()
	clear(specCache)
}

func cachedSpecCount() int {
	specMu.Lock()
	defer specMu.Unlock()
	return len(specCache)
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
