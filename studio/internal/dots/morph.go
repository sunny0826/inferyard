package dots

import (
	"math"
	"sort"
)

// MorphName identifies how a dot-matrix transitions between patterns or states.
type MorphName string

const (
	MorphWave     MorphName = "wave"
	MorphImplode  MorphName = "implode"
	MorphSweep    MorphName = "sweep"
	MorphDissolve MorphName = "dissolve"
	MorphFlow     MorphName = "flow"
	MorphFly      MorphName = "fly"
	MorphNone     MorphName = "none"
)

// DefaultMorphDurationMs is Dots Engine's standard morph transition length.
const DefaultMorphDurationMs = 560.0

// AllMorphs lists the 6 animated morph kinds in canonical order.
var AllMorphs = []MorphName{
	MorphWave,
	MorphImplode,
	MorphSweep,
	MorphDissolve,
	MorphFlow,
	MorphFly,
}

// Showing captures what a dot-matrix is currently displaying at a moment in time.
type Showing struct {
	Track    *Track
	HasStart bool
	StartMs  float64
	Input    float64
}

// MorphOptions configures a dot-to-dot morph bake.
type MorphOptions struct {
	NowMs      float64
	Speed      float64
	Kind       MorphName
	DurationMs float64
	Input      float64
}

const morphSpread = 0.55

func showingProgress(sh Showing, nowMs, speed float64) float64 {
	if sh.Track == nil || sh.Track.DurationMs <= 0 {
		return 0
	}
	if !sh.HasStart {
		at := (nowMs * speed) / sh.Track.DurationMs
		return at - math.Floor(at)
	}
	return Clamp01(((nowMs - sh.StartMs) * speed) / sh.Track.DurationMs)
}

func latticeMapping(from, to *Lattice) []int {
	m := make([]int, to.Count)
	if from.Key == to.Key {
		for i := range m {
			m[i] = i
		}
		return m
	}
	reach := max(from.Unit, to.Unit) * 0.75
	for i := 0; i < to.Count; i++ {
		u, v := float64(to.Us[i]), float64(to.Vs[i])
		nearest := -1
		best := reach
		for j := 0; j < from.Count; j++ {
			d := math.Hypot(float64(from.Us[j])-u, float64(from.Vs[j])-v)
			if d < best {
				best = d
				nearest = j
			}
		}
		m[i] = nearest
	}
	return m
}

func morphShell(from, to *Track, frames int, totalMs float64) *Track {
	size := to.Lattice.Count * frames
	tr := &Track{
		Lattice:    to.Lattice,
		Frames:     frames,
		DurationMs: totalMs,
		Once:       true,
		Steps:      1,
		Light:      make([]uint8, size),
		Hue:        make([]uint8, size),
	}
	if from.Scale != nil || to.Scale != nil {
		tr.Scale = make([]uint8, size)
	}
	if from.Angle != nil || to.Angle != nil {
		tr.Angle = make([]uint8, size)
	}
	if from.Tint != nil || to.Tint != nil {
		tr.Tint = make([]uint8, size)
	}
	return tr
}

type morphClock struct {
	frames int
	total  float64
	span   float64
	nowMs  float64
	speed  float64
	from   Showing
	to     *Track
}

func newMorphClock(from Showing, to *Track, opts MorphOptions) morphClock {
	speed := opts.Speed
	if speed <= 0 {
		speed = 1
	}
	dur := opts.DurationMs
	if dur <= 0 {
		dur = DefaultMorphDurationMs
	}
	span := dur * speed
	total := span
	if to.Once && to.DurationMs > total {
		total = to.DurationMs
	}
	frames := max(2, int(math.Round((total/1000.0)*BakeFPS))+1)
	return morphClock{
		frames: frames,
		total:  total,
		span:   span,
		nowMs:  opts.NowMs,
		speed:  speed,
		from:   from,
		to:     to,
	}
}

func (mc morphClock) msOf(frame int) float64 {
	return (float64(frame) / float64(mc.frames-1)) * mc.total
}

func (mc morphClock) oldT(frame int) float64 {
	return showingProgress(mc.from, mc.nowMs+mc.msOf(frame)/mc.speed, mc.speed)
}

func (mc morphClock) nextT(frame int) float64 {
	if mc.to.Once {
		return Clamp01(mc.msOf(frame) / mc.to.DurationMs)
	}
	return (mc.nowMs*mc.speed + mc.msOf(frame)) / mc.to.DurationMs
}

func (mc morphClock) progress(frame int) float64 {
	return Clamp01(mc.msOf(frame) / mc.span)
}

func mixLookChannels(tr *Track, from Showing, to *Track, mapping []int, frame int, oldT, nextT, input float64, dot int, k float64) {
	blendChannel := func(ch Channel, dst []uint8) {
		if dst == nil {
			return
		}
		src := mapping[dot]
		a := ChannelRest(ch)
		if src >= 0 {
			a = ValueAt(from.Track, ch, src, oldT, from.Input)
		}
		b := ValueAt(to, ch, dot, nextT, input)
		dst[dot*tr.Frames+frame] = uint8(math.Round(Clamp01(Mix(a, b, k)) * 255))
	}
	blendChannel(ChannelScale, tr.Scale)
	blendChannel(ChannelAngle, tr.Angle)
	blendChannel(ChannelTint, tr.Tint)
}

func morphOrderAndFlash(kind MorphName, u, v float64, l *Lattice, index int) (order, flash float64) {
	reach := math.Hypot(l.Width, l.Height)
	if reach == 0 {
		reach = 1
	}
	switch kind {
	case MorphImplode:
		return 1 - math.Hypot(u, v)/reach, 0.4
	case MorphSweep:
		denom := 2 * l.Width
		if denom == 0 {
			denom = 1
		}
		return (u + l.Width) / denom, 0.4
	case MorphDissolve:
		return Hash(float64(index) + 0.5), 0.3
	case MorphFlow:
		return 0, 0
	default: // MorphWave
		return math.Hypot(u, v) / reach, 0.45
	}
}

func fadeMorph(from Showing, to *Track, opts MorphOptions, kind MorphName) *Track {
	mc := newMorphClock(from, to, opts)
	tr := morphShell(from.Track, to, mc.frames, mc.total)
	l := to.Lattice
	mapping := latticeMapping(from.Track.Lattice, l)
	for frame := 0; frame < mc.frames; frame++ {
		oldT, nextT := mc.oldT(frame), mc.nextT(frame)
		prog := mc.progress(frame)
		for dot := 0; dot < l.Count; dot++ {
			order, flash := morphOrderAndFlash(kind, float64(l.Us[dot]), float64(l.Vs[dot]), l, dot)
			k := easeInOut(Clamp01((prog - order*morphSpread) / (1 - morphSpread)))
			src := mapping[dot]
			a := 0.0
			if src >= 0 {
				a = ValueAt(from.Track, ChannelLight, src, oldT, from.Input)
			}
			b := ValueAt(to, ChannelLight, dot, nextT, opts.Input)
			front := flash * 4 * k * (1 - k)
			idx := dot*mc.frames + frame
			tr.Light[idx] = uint8(math.Round(Clamp01(Mix(a, b, k)+front) * 255))
			tr.Hue[idx] = uint8(math.Round(SmoothStep(0.3, 0.7, k) * 255))
			mixLookChannels(tr, from, to, mapping, frame, oldT, nextT, opts.Input, dot, k)
		}
	}
	return tr
}

type spark struct {
	u, v, light float64
}

func sparksOf(l *Lattice, lightOf func(dot int) float64) []spark {
	out := make([]spark, 0, l.Count)
	for dot := 0; dot < l.Count; dot++ {
		light := lightOf(dot)
		if light > 0.12 {
			out = append(out, spark{u: float64(l.Us[dot]), v: float64(l.Vs[dot]), light: light})
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		ai, aj := AngleOf(out[i].u, out[i].v), AngleOf(out[j].u, out[j].v)
		if ai != aj {
			return ai < aj
		}
		return math.Hypot(out[i].u, out[i].v) < math.Hypot(out[j].u, out[j].v)
	})
	return out
}

func flyMorph(from Showing, to *Track, opts MorphOptions) *Track {
	mc := newMorphClock(from, to, opts)
	l := to.Lattice
	t0 := mc.oldT(0)
	tEnd := mc.nextT(mc.frames - 1)
	before := sparksOf(from.Track.Lattice, func(dot int) float64 {
		return ValueAt(from.Track, ChannelLight, dot, t0, from.Input)
	})
	after := sparksOf(l, func(dot int) float64 {
		return ValueAt(to, ChannelLight, dot, tEnd, opts.Input)
	})
	if len(before) == 0 || len(after) == 0 {
		return fadeMorph(from, to, opts, MorphFlow)
	}
	tr := morphShell(from.Track, to, mc.frames, mc.total)
	mapping := latticeMapping(from.Track.Lattice, l)
	pairs := max(len(before), len(after))
	radius := l.Unit * 0.55
	for frame := 0; frame < mc.frames; frame++ {
		prog := mc.progress(frame)
		k := easeInOut(prog)
		oldT, nextT := mc.oldT(frame), mc.nextT(frame)
		settle := SmoothStep(0.8, 1, prog)
		for dot := 0; dot < l.Count; dot++ {
			u, v := float64(l.Us[dot]), float64(l.Vs[dot])
			light := 0.0
			for pair := 0; pair < pairs; pair++ {
				a := before[(pair*len(before))/pairs]
				b := after[(pair*len(after))/pairs]
				d := (math.Hypot(u-Mix(a.u, b.u, k), v-Mix(a.v, b.v, k)) - radius) / l.Unit
				light = max(light, Clamp01(0.5-d)*Mix(a.light, b.light, k))
			}
			live := ValueAt(to, ChannelLight, dot, nextT, opts.Input)
			idx := dot*mc.frames + frame
			tr.Light[idx] = uint8(math.Round(Clamp01(Mix(light, live, settle)) * 255))
			tr.Hue[idx] = uint8(math.Round(SmoothStep(0.3, 0.7, k) * 255))
			mixLookChannels(tr, from, to, mapping, frame, oldT, nextT, opts.Input, dot, k)
		}
	}
	return tr
}

// MorphTrack bakes a one-shot transition track from an active Showing to target to.
func MorphTrack(from Showing, to *Track, opts MorphOptions) *Track {
	if opts.Kind == MorphFly {
		return flyMorph(from, to, opts)
	}
	return fadeMorph(from, to, opts, opts.Kind)
}
