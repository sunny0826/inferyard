package pages

import (
	"image"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/components"
	"inferyard/studio/internal/icons/kubai"
)

func TestStudioIconButtonsPlayKubaiMotionOnHover(t *testing.T) {
	// First verify a static-icon control using identical tactile material produces 0 pixel diffs
	// between 200ms and 340ms (after the 160ms button hover color transition finishes).
	var ctrlBounds ui.Rect
	ttCtrl := ui.NewTester(func(c *ui.Context) {
		ui.Box(c).Fill().Padding(12).Children(func() {
			b := studioSquareIconButtonRender(c, "Static", neutralTactileIconFace(c), func(b ui.Element, fg ui.Color) {
				b.Children(func() { components.Icon(c, kubai.Settings).Size(14, 14).TextColor(fg).Role(ui.RoleNone) })
			})
			ctrlBounds = b.LayoutBounds()
		})
	}, 220, 80)
	ttCtrl.Frame()
	ttCtrl.Frame()
	ttCtrl.Move(ctrlBounds.X+ctrlBounds.W/2, ctrlBounds.Y+ctrlBounds.H/2)
	ttCtrl.Advance(200 * time.Millisecond)
	ctrlEarly := copyRGBA(ttCtrl.Image())
	ttCtrl.Advance(140 * time.Millisecond)
	if d := countPixelDiffs(ctrlEarly, ttCtrl.Image()); d != 0 {
		t.Fatalf("static-icon control should be settled by 200ms, got %d diff pixels", d)
	}

	cases := []struct {
		name  string
		build func(c *ui.Context) ui.Element
	}{
		{
			name:  "outlineIconButton",
			build: func(c *ui.Context) ui.Element { return outlineIconButton(c, kubai.Settings, "Settings") },
		},
		{
			name:  "leadingIconButton",
			build: func(c *ui.Context) ui.Element { return leadingIconButton(c, components.ButtonSecondary, kubai.RefreshCw, "Refresh") },
		},
		{
			name:  "headerPrimaryCTAButton",
			build: func(c *ui.Context) ui.Element { return headerPrimaryCTAButton(c, kubai.Plus, "Start", "") },
		},
		{
			name:  "tactileLabeledButton",
			build: func(c *ui.Context) ui.Element { return tactileLabeledButton(c, labeledActionSecondary, kubai.Copy, "Copy") },
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var bounds ui.Rect
			tt := ui.NewTester(func(c *ui.Context) {
				ui.Box(c).Fill().Padding(12).Children(func() {
					b := tc.build(c)
					bounds = b.LayoutBounds()
				})
			}, 220, 80)
			tt.Frame()
			tt.Frame()
			if bounds.W <= 0 || bounds.H <= 0 {
				t.Fatalf("empty button bounds: %+v", bounds)
			}

			// Hover inside the button and sample strictly after the 160ms button face transition
			// so pixel changes prove Kubai icon motion itself is running.
			hx, hy := bounds.X+bounds.W-4, bounds.Y+bounds.H/2
			tt.Move(hx, hy)
			tt.Advance(200 * time.Millisecond)
			afterFace := copyRGBA(tt.Image())
			tt.Advance(140 * time.Millisecond)
			later := copyRGBA(tt.Image())
			if countPixelDiffs(afterFace, later) == 0 {
				t.Fatalf("%s: expected Kubai icon pixels to animate after button face settled", tc.name)
			}

			// Move out and settle: button and icon must stop animating cleanly.
			tt.Move(215, 75)
			tt.Advance(1400 * time.Millisecond)
			settled1 := copyRGBA(tt.Image())
			tt.Advance(200 * time.Millisecond)
			if d := countPixelDiffs(settled1, tt.Image()); d != 0 {
				t.Fatalf("%s: expected settled icon to stay still, got %d diff pixels", tc.name, d)
			}
		})
	}
}

func TestDisabledOutlineIconButtonStaysStillOnHover(t *testing.T) {
	var bounds ui.Rect
	tt := ui.NewTester(func(c *ui.Context) {
		ui.Box(c).Fill().Padding(12).Children(func() {
			b := outlineIconButton(c, kubai.ArrowLeft, "Prev").Disabled(true)
			bounds = b.LayoutBounds()
		})
	}, 120, 80)
	tt.Frame()
	tt.Frame()
	tt.Move(bounds.X+bounds.W/2, bounds.Y+bounds.H/2)
	tt.Advance(200 * time.Millisecond)
	early := copyRGBA(tt.Image())
	tt.Advance(140 * time.Millisecond)
	if d := countPixelDiffs(early, tt.Image()); d != 0 {
		t.Fatalf("disabled outlineIconButton should not animate icon on hover, got %d diff pixels", d)
	}
}

func copyRGBA(src *image.RGBA) *image.RGBA {
	dst := image.NewRGBA(src.Bounds())
	copy(dst.Pix, src.Pix)
	return dst
}

func countPixelDiffs(a, b *image.RGBA) int {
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
