package pages

import (
	"math"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

func TestMotionCurvesMatchPresets(t *testing.T) {
	peak, _ := bezierPeak(0.2, 1.45, 0.35)
	if math.Abs((peak-1)*100-6.6) > 0.3 {
		t.Fatalf("menu curve overshoot = %.2f%%, want about 6.6%%", (peak-1)*100)
	}
	k, c := springFromRatio(0.68, 180*time.Millisecond)
	if p, _ := springPeak(k, c); p < 1.04 || p > 1.065 {
		t.Fatalf("panel spring overshoot = %.3f, want about 5%%", p-1)
	}
	if v := (ui.SpringOptions{Stiffness: k, Damping: c}).Progress(180 * time.Millisecond); math.Abs(v-1) > 0.01 {
		t.Fatalf("panel spring at 180ms = %.3f, want it landing at 1", v)
	}
	p, _ := springPeak(600, 26)
	if size := (1 - 0.78) * (p - 1); size < 0.02 || size > 0.04 {
		t.Fatalf("preview size overshoot = %.3f, want about 3%%", size)
	}
	if bounceForWidth(1.45, 600) >= 1.45 || bounceForWidth(1.45, 200) != 1.45 {
		t.Fatal("larger surfaces must bounce less, small ones fully")
	}
}

// motionScene shows a box that comes in with an entrance while open.
func motionScene(open *bool) func(c *ui.Context) {
	return func(c *ui.Context) {
		ui.Column(c).Fill().AlignItems(ui.Center).Justify(ui.Center).Children(func() {
			if !*open {
				return
			}
			el := ui.Box(c.Key("motion-box")).Size(200, 100).Label("motion-box").
				Transition(exitTransition(motionMenu, ui.Motion{Opacity: 0, Scale: 0.96}))
			entrance{kind: motionMenu, y: -6, sx: 0.96, sy: 0.86,
				move: motionMenu.curve(360*time.Millisecond, motionBounceEase(1.45))}.play(c, el)
		})
	}
}

func TestEntranceSettlesFromSquashedStart(t *testing.T) {
	open := true
	tt := ui.NewTester(motionScene(&open), 400, 300)
	tt.Frame()
	start, ok := tt.Find("motion-box")
	if !ok {
		t.Fatal("box missing")
	}
	if start.H >= 100 || start.W >= 200 || start.H/100 >= start.W/200 {
		t.Fatalf("entrance must start squashed along its opening axis: %+v", start)
	}
	tt.Advance(time.Second)
	end, _ := tt.Find("motion-box")
	if end.W != 200 || end.H != 100 || end.X != 100 || end.Y != 100 {
		t.Fatalf("entrance must land in place: %+v", end)
	}
}

func TestRapidOpenCloseNeverLeavesPartialState(t *testing.T) {
	open := true
	tt := ui.NewTester(motionScene(&open), 400, 300)
	tt.Frame()
	for range 6 {
		tt.Advance(40 * time.Millisecond)
		open = !open
		tt.Frame()
	}
	open = true
	tt.Frame()
	tt.Advance(2 * time.Second)
	r, ok := tt.Find("motion-box")
	if !ok || r.W != 200 || r.H != 100 || r.X != 100 || r.Y != 100 {
		t.Fatalf("after rapid toggling the box must rest in place: %+v ok=%v", r, ok)
	}
	open = false
	tt.Frame()
	tt.Advance(2 * time.Second)
	if _, ok := tt.Find("motion-box"); ok {
		t.Fatal("a closed box must be gone once its exit ends")
	}
}

func TestReducedMotionEntranceOnlyFades(t *testing.T) {
	open := true
	tt := ui.NewTester(motionScene(&open), 400, 300)
	tt.SetPreferences(ui.Preferences{ReduceMotion: true})
	tt.Frame()
	r, ok := tt.Find("motion-box")
	if !ok || r.W != 200 || r.H != 100 || r.X != 100 || r.Y != 100 {
		t.Fatalf("reduced motion must not move or squash: %+v", r)
	}
}
