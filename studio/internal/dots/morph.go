package dots

import (
	"math"
	"sort"
)

type MorphName string

const (
	MorphWave     MorphName = "wave"
	MorphSweep    MorphName = "sweep"
	MorphDissolve MorphName = "dissolve"
	MorphFly      MorphName = "fly"
	MorphNone     MorphName = "none"

	morphCrossfade MorphName = "_crossfade"

	DefaultMorphDurationMs = 560.0
	morphSpread            = 0.55
)

var AllMorphs = []MorphName{MorphWave, MorphSweep, MorphDissolve, MorphFly}

type Showing struct {
	Track          *Track
	HasStart       bool
	StartMs, Input float64
}

type MorphOptions struct {
	NowMs, Speed, DurationMs, Input float64
	Kind                            MorphName
}

func showingProgress(sh Showing, nowMs, speed float64) float64 {
	if sh.Track == nil || sh.Track.DurationMs <= 0 {
		return 0
	}
	if sh.HasStart {
		return Clamp01(((nowMs - sh.StartMs) * speed) / sh.Track.DurationMs)
	}
	at := (nowMs * speed) / sh.Track.DurationMs
	return at - math.Floor(at)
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
		u, v, nearest, best := float64(to.Us[i]), float64(to.Vs[i]), -1, reach
		for j := 0; j < from.Count; j++ {
			if d := math.Hypot(float64(from.Us[j])-u, float64(from.Vs[j])-v); d < best {
				best, nearest = d, j
			}
		}
		m[i] = nearest
	}
	return m
}

type spark struct{ u, v, light float64 }

func sparksOf(l *Lattice, lightOf func(dot int) float64) []spark {
	out := make([]spark, 0, l.Count)
	for dot := 0; dot < l.Count; dot++ {
		if light := lightOf(dot); light > 0.12 {
			out = append(out, spark{float64(l.Us[dot]), float64(l.Vs[dot]), light})
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if ai, aj := angleOf(out[i].u, out[i].v), angleOf(out[j].u, out[j].v); ai != aj {
			return ai < aj
		}
		return math.Hypot(out[i].u, out[i].v) < math.Hypot(out[j].u, out[j].v)
	})
	return out
}

func morphOrderAndFlash(kind MorphName, u, v float64, l *Lattice, index int) (float64, float64) {
	switch kind {
	case MorphSweep:
		return (u + l.Width) / max(2*l.Width, 1e-9), 0.4
	case MorphDissolve:
		return hash(float64(index) + 0.5), 0.3
	case morphCrossfade:
		return 0, 0
	default:
		reach := math.Hypot(l.Width, l.Height)
		if reach == 0 {
			reach = 1
		}
		return math.Hypot(u, v) / reach, 0.45
	}
}

func MorphTrack(from Showing, to *Track, opts MorphOptions) *Track {
	speed, dur := opts.Speed, opts.DurationMs
	if speed <= 0 {
		speed = 1
	}
	if dur <= 0 {
		dur = DefaultMorphDurationMs
	}
	span, total := dur*speed, dur*speed
	if to.Once && to.DurationMs > total {
		total = to.DurationMs
	}
	frames := max(2, int(math.Round((total/1000.0)*bakeFPS))+1)
	times := func(frame int) (oldT, nextT, prog float64) {
		ms := (float64(frame) / float64(frames-1)) * total
		oldT = showingProgress(from, opts.NowMs+ms/speed, speed)
		if to.Once {
			nextT = Clamp01(ms / to.DurationMs)
		} else {
			nextT = (opts.NowMs*speed + ms) / to.DurationMs
		}
		return oldT, nextT, Clamp01(ms / span)
	}

	l, kind := to.Lattice, opts.Kind
	var before, after []spark
	if kind == MorphFly {
		t0, _, _ := times(0)
		_, tEnd, _ := times(frames - 1)
		before = sparksOf(from.Track.Lattice, func(dot int) float64 { return ValueAt(from.Track, ChannelLight, dot, t0, from.Input) })
		after = sparksOf(l, func(dot int) float64 { return ValueAt(to, ChannelLight, dot, tEnd, opts.Input) })
		if len(before) == 0 || len(after) == 0 {
			kind = morphCrossfade
		}
	}

	size := l.Count * frames
	tr := &Track{
		Lattice: l, Frames: frames, DurationMs: total, Once: true, Steps: 1,
		Light: make([]uint8, size), Hue: make([]uint8, size),
	}
	if from.Track.Tint != nil || to.Tint != nil {
		tr.Tint = make([]uint8, size)
	}
	mapping := latticeMapping(from.Track.Lattice, l)
	pairs, radius := max(len(before), len(after)), l.Unit*0.55

	for frame := 0; frame < frames; frame++ {
		oldT, nextT, prog := times(frame)
		flyK, settle := easeInOut(prog), smoothStep(0.8, 1, prog)
		for dot := 0; dot < l.Count; dot++ {
			u, v := float64(l.Us[dot]), float64(l.Vs[dot])
			var k, light float64
			if kind == MorphFly {
				k = flyK
				for pair := 0; pair < pairs; pair++ {
					a, b := before[(pair*len(before))/pairs], after[(pair*len(after))/pairs]
					d := (math.Hypot(u-mix(a.u, b.u, k), v-mix(a.v, b.v, k)) - radius) / l.Unit
					light = max(light, Clamp01(0.5-d)*mix(a.light, b.light, k))
				}
				light = mix(light, ValueAt(to, ChannelLight, dot, nextT, opts.Input), settle)
			} else {
				order, flash := morphOrderAndFlash(kind, u, v, l, dot)
				k = easeInOut(Clamp01((prog - order*morphSpread) / (1 - morphSpread)))
				a := 0.0
				if src := mapping[dot]; src >= 0 {
					a = ValueAt(from.Track, ChannelLight, src, oldT, from.Input)
				}
				light = mix(a, ValueAt(to, ChannelLight, dot, nextT, opts.Input), k) + flash*4*k*(1-k)
			}
			idx := dot*frames + frame
			tr.Light[idx] = quantize(light)
			tr.Hue[idx] = quantize(smoothStep(0.3, 0.7, k))
			if tr.Tint != nil {
				a := 0.0
				if src := mapping[dot]; src >= 0 {
					a = ValueAt(from.Track, ChannelTint, src, oldT, from.Input)
				}
				tr.Tint[idx] = quantize(mix(a, ValueAt(to, ChannelTint, dot, nextT, opts.Input), k))
			}
		}
	}
	return tr
}
