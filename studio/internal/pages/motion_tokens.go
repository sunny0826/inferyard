package pages

import (
	"math"
	"time"

	"github.com/egoist/mygo/ui"
)

type motionKind int

const (
	motionMenu motionKind = iota
	motionSubmenu
	motionPanel
	motionPreview
	motionTooltip
	motionAccordion
	motionList
	motionToast
	motionPage
	motionSheet
	motionKindCount
)

type motionTokenSet struct {
	Speed        float64
	Squash       float64
	Offset       float64
	BounceY1     float64
	StartScale   float64
	DampingRatio float64
	Stiffness    float64
	Damping      float64
	Duration     time.Duration
	Fade         time.Duration
	Exit         time.Duration
	Lag          time.Duration
	Stagger      time.Duration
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

var motionTokens = defaultMotionTokens()

var motionPlayback = 1.0

var motionInstant bool

var motionTuner func(c *ui.Context)

var motionEpochs [motionKindCount]int

func (k motionKind) tokens() motionTokenSet { return motionTokens[k] }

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

func (k motionKind) spring(stiffness, damping float64) ui.Animation {
	m := k.timeScale()
	return ui.Animation{Spring: ui.SpringOptions{Stiffness: stiffness / (m * m), Damping: damping / m}}
}

var (
	motionEaseOut    = ui.CubicBezier(0.22, 1, 0.36, 1)
	motionEaseIn     = ui.CubicBezier(0.4, 0, 1, 1)
	motionEaseRecede = ui.CubicBezier(0.2, 0.9, 0.1, 1)

	buttonTransformDuration = 120 * time.Millisecond
	buttonShadowDuration    = 140 * time.Millisecond
	buttonColorDuration     = 160 * time.Millisecond
)

func motionBounceEase(y1 float64) ui.Easing {
	return ui.CubicBezier(0.2, float32(y1), 0.35, 1)
}

func springFromRatio(ratio float64, land time.Duration) (stiffness, damping float64) {
	ratio = min(max(ratio, 0.05), 0.999)
	root := math.Sqrt(1 - ratio*ratio)
	wd := (math.Pi - math.Atan(root/ratio)) / land.Seconds()
	w := wd / root
	return w * w, 2 * ratio * w
}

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

func panelSpring() ui.Animation {
	tk := motionPanel.tokens()
	k, c := springFromRatio(tk.DampingRatio, tk.Duration)
	return motionPanel.spring(k, c)
}
