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

			// Hover inside the button, wait for button hover face to stabilize,
			// then sample two points during Kubai icon motion to verify active animation.
			hx, hy := bounds.X+bounds.W-4, bounds.Y+bounds.H/2
			tt.Move(hx, hy)
			tt.Advance(40 * time.Millisecond)
			early := copyRGBA(tt.Image())
			tt.Advance(140 * time.Millisecond)
			mid := copyRGBA(tt.Image())
			if countPixelDiffs(early, mid) == 0 {
				t.Fatalf("%s: expected Kubai icon pixels to animate while hovered", tc.name)
			}

			// Move out and settle: button and icon must stop animating cleanly.
			tt.Move(215, 75)
			tt.Advance(1400 * time.Millisecond)
			settled1 := copyRGBA(tt.Image())
			tt.Advance(200 * time.Millisecond)
			settled2 := copyRGBA(tt.Image())
			if d := countPixelDiffs(settled1, settled2); d != 0 {
				t.Fatalf("%s: expected settled icon to stay still, got %d diff pixels", tc.name, d)
			}
		})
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
