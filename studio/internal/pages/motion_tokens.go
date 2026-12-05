package pages

import (
	"math"
	"time"

	"github.com/egoist/mygo/ui"
)

// motionKind is one family of entrances; each reads its own token row.
type motionKind int

const (
	motionMenu      motionKind = iota // popover or dropdown above/below its trigger
	motionSubmenu                     // panel opening to the side of its trigger
	motionPanel                       // dialog centred on the window
	motionPreview                     // window opened by a click on content
	motionTooltip                     // tooltip or hover label
	motionAccordion                   // expanding section
	motionList                        // list items loading or changing
	motionToast                       // toast, notification or banner from an edge
	motionPage                        // tab panel or page change
	motionSheet                       // drawer sliding from a window edge
	motionKindCount
)

// motionTokenSet is every tunable number of one motion kind. Fields a kind
// does not use stay zero.
type motionTokenSet struct {
	Speed        float64       // factor on playback speed: 2 halves every duration
	Squash       float64       // start scale along the opening axis
	Offset       float64       // start offset in DIPs, toward the trigger or edge
	BounceY1     float64       // y1 of cubic-bezier(0.2, y1, 0.35, 1)
	StartScale   float64       // uniform start scale
	DampingRatio float64       // spring damping ratio (panel)
	Stiffness    float64       // spring stiffness, mass 1
	Damping      float64       // spring damping, mass 1
	Duration     time.Duration // transform duration for curve kinds
	Fade         time.Duration // opacity duration
	Exit         time.Duration // leaving duration
	Lag          time.Duration // content delay behind its container
	Stagger      time.Duration // delay between list items
}

func defaultMotionTokens() [motionKindCount]motionTokenSet {
	var m [motionKindCount]motionTokenSet
	m[motionMenu] = motionTokenSet{Speed: 1, Squash: 0.86, Offset: 6, BounceY1: 1.45,
		Duration: 360 * time.Millisecond, Fade: 170 * time.Millisecond, Exit: 150 * time.Millisecond, Lag: 25 * time.Millisecond}
	m[motionSubmenu] = motionTokenSet{Speed: 1, Squash: 0.88, Offset: 8, BounceY1: 1.45,
		Duration: 360 * time.Millisecond, Fade: 170 * time.Millisecond, Exit: 150 * time.Millisecond, Lag: 25 * time.Millisecond}
	m[motionPanel] = motionTokenSet{Speed: 1, StartScale: 0.94, Offset: 8, DampingRatio: 0.68,
		Duration: 180 * time.Millisecond, Fade: 80 * time.Millisecond, Exit: 150 * time.Millisecond, Lag: 25 * time.Millisecond}
	m[motionPreview] = motionTokenSet{Speed: 1, StartScale: 0.78, Stiffness: 600, Damping: 26,
		Fade: 110 * time.Millisecond, Exit: 160 * time.Millisecond, Lag: 60 * time.Millisecond}
	m[motionTooltip] = motionTokenSet{Speed: 1, Offset: 4, StartScale: 0.97,
		Duration: 140 * time.Millisecond, Fade: 100 * time.Millisecond, Exit: 80 * time.Millisecond}
	m[motionAccordion] = motionTokenSet{Speed: 1, Offset: 6,
		Duration: 280 * time.Millisecond, Fade: 160 * time.Millisecond, Exit: 200 * time.Millisecond, Lag: 40 * time.Millisecond}
	m[motionList] = motionTokenSet{Speed: 1, Offset: 8,
		Duration: 280 * time.Millisecond, Fade: 160 * time.Millisecond, Exit: 160 * time.Millisecond, Stagger: 30 * time.Millisecond}
	m[motionToast] = motionTokenSet{Speed: 1, Offset: 12, StartScale: 0.96, Stiffness: 600, Damping: 30,
		Fade: 120 * time.Millisecond, Exit: 160 * time.Millisecond, Lag: 30 * time.Millisecond}
	m[motionPage] = motionTokenSet{Speed: 1, Offset: 8,
		Duration: 240 * time.Millisecond, Fade: 160 * time.Millisecond, Exit: 120 * time.Millisecond}
	m[motionSheet] = motionTokenSet{Speed: 1,
		Duration: 240 * time.Millisecond, Fade: 120 * time.Millisecond, Exit: 160 * time.Millisecond, Lag: 30 * time.Millisecond}
	return m
}

// motionTokens is what every entrance reads; the debug tuner writes it.
var motionTokens = defaultMotionTokens()

// motionPlayback is the debug slow-motion factor (1 or 0.25); release
// builds never change it.
var motionPlayback = 1.0

// motionInstant disables entrance, recede, and transition animations during
// headless functional UI tests; production builds never enable it.
var motionInstant bool

// motionTuner draws the live tuning panel; only ui_debug builds set it.
var motionTuner func(c *ui.Context)

// motionEpochs restarts every visible entrance of a kind when bumped.
var motionEpochs [motionKindCount]int

func (k motionKind) tokens() motionTokenSet { return motionTokens[k] }

// timeScale is the factor applied to every duration of the kind.
func (k motionKind) timeScale() float64 {
	s := motionTokens[k].Speed * motionPlayback
	if s <= 0 {
		s = 1
	}
	return 1 / s
}

func (k motionKind) dur(d time.Duration) time.Duration {
	return time.Duration(float64(d) * k.timeScale())
}

func (k motionKind) curve(d time.Duration, ease ui.Easing) ui.Animation {
	return ui.Animation{Duration: max(k.dur(d), time.Millisecond), Ease: ease}
}

// spring returns a mass-1 spring, slowed with the kind's time scale.
func (k motionKind) spring(stiffness, damping float64) ui.Animation {
	m := k.timeScale()
	return ui.Animation{Spring: ui.SpringOptions{Stiffness: stiffness / (m * m), Damping: damping / m}}
}

// Shared curves.
var (
	motionEaseOut    = ui.CubicBezier(0.22, 1, 0.36, 1)
	motionEaseIn     = ui.CubicBezier(0.4, 0, 1, 1)
	motionEaseRecede = ui.CubicBezier(0.2, 0.9, 0.1, 1)
)

func motionBounceEase(y1 float64) ui.Easing {
	return ui.CubicBezier(0.2, float32(y1), 0.35, 1)
}

// springFromRatio returns the stiffness and damping of a mass-1 spring with
// the damping ratio that first reaches its target after land.
func springFromRatio(ratio float64, land time.Duration) (stiffness, damping float64) {
	ratio = min(max(ratio, 0.05), 0.999)
	root := math.Sqrt(1 - ratio*ratio)
	wd := (math.Pi - math.Atan(root/ratio)) / land.Seconds()
	w := wd / root
	return w * w, 2 * ratio * w
}

// bezierPeak returns the highest progress of cubic-bezier(x1, y1, x2, 1)
// and the time fraction at which it occurs.
func bezierPeak(x1, y1, x2 float64) (peak, at float64) {
	peak, at = 1, 1
	for i := 0; i <= 400; i++ {
		s := float64(i) / 400
		u := 1 - s
		x := 3*u*u*s*x1 + 3*u*s*s*x2 + s*s*s
		y := 3*u*u*s*y1 + 3*u*s*s + s*s*s
		if y > peak {
			peak, at = y, x
		}
	}
	return peak, at
}

// springPeak returns the highest progress of a mass-1 spring from rest and
// when it occurs.
func springPeak(stiffness, damping float64) (peak float64, at time.Duration) {
	o := ui.SpringOptions{Stiffness: stiffness, Damping: damping}
	peak = 1
	for t := time.Duration(0); t <= 1500*time.Millisecond; t += 2 * time.Millisecond {
		if v := o.Progress(t); v > peak {
			peak, at = v, t
		}
	}
	return peak, at
}

// panelSpring is the centred-panel spring for the current damping ratio.
func panelSpring() ui.Animation {
	tk := motionPanel.tokens()
	k, c := springFromRatio(tk.DampingRatio, tk.Duration)
	return motionPanel.spring(k, c)
}
