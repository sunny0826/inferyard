package dots

import (
	"fmt"
	"math"
	"sync"
)

// Channel identifies a baked per-dot byte channel.
type Channel int

const (
	ChannelLight Channel = iota
	ChannelScale
	ChannelAngle
	ChannelTint
	ChannelHue
)

const (
	// BakeFPS is Dots Engine's track baking frame rate.
	BakeFPS = 30.0
	// ScaleMax is the maximum scale factor represented by byte 255 in the scale channel.
	ScaleMax = 1.6
)

// ChannelRest returns the neutral value when an optional channel is absent.
func ChannelRest(ch Channel) float64 {
	switch ch {
	case ChannelScale:
		return 1.0 / ScaleMax
	case ChannelHue:
		return 1.0
	default:
		return 0.0
	}
}

// Track stores a pre-baked dot-matrix loop or one-shot animation as compact bytes.
type Track struct {
	Lattice    *Lattice
	Frames     int
	DurationMs float64
	Once       bool
	Steps      int
	Light      []uint8
	Scale      []uint8
	Angle      []uint8
	Tint       []uint8
	Hue        []uint8
}

func (tr *Track) channelData(ch Channel) []uint8 {
	switch ch {
	case ChannelLight:
		return tr.Light
	case ChannelScale:
		return tr.Scale
	case ChannelAngle:
		return tr.Angle
	case ChannelTint:
		return tr.Tint
	case ChannelHue:
		return tr.Hue
	default:
		return nil
	}
}

func framesForScene(scene *ScenePattern) int {
	return max(2, int(math.Round((scene.DurationMs/1000.0)*BakeFPS)))
}

type trackCacheKey struct {
	scene   *ScenePattern
	lattice string
}

var (
	trackMu    sync.RWMutex
	trackCache = map[trackCacheKey]*Track{}
)

// BakeTrack bakes scene onto lattice at 30 fps and caches the immutable Track.
func BakeTrack(scene *ScenePattern, l *Lattice) *Track {
	if scene == nil {
		scene = PatternOf(PatternOrbit)
	}
	ck := trackCacheKey{scene: scene, lattice: l.Key}
	trackMu.RLock()
	if hit, ok := trackCache[ck]; ok {
		trackMu.RUnlock()
		return hit
	}
	trackMu.RUnlock()

	tr := bakeTrackUncached(scene, l)

	trackMu.Lock()
	if hit, ok := trackCache[ck]; ok {
		trackMu.Unlock()
		return hit
	}
	trackCache[ck] = tr
	trackMu.Unlock()
	return tr
}

func bakeTrackUncached(scene *ScenePattern, l *Lattice) *Track {
	prog := Compile(scene)
	frames := framesForScene(scene)
	steps := max(1, scene.InputSteps)
	size := steps * l.Count * frames

	type fillPair struct {
		sampler Sampler
		data    []uint8
	}
	fills := make([]fillPair, 0, 4)
	light := make([]uint8, size)
	fills = append(fills, fillPair{prog.Light, light})

	var scale, angle, tint []uint8
	if prog.Scale != nil {
		scale = make([]uint8, size)
		fills = append(fills, fillPair{prog.Scale, scale})
	}
	if prog.Angle != nil {
		angle = make([]uint8, size)
		fills = append(fills, fillPair{prog.Angle, angle})
	}
	if prog.Tint != nil {
		tint = make([]uint8, size)
		fills = append(fills, fillPair{prog.Tint, tint})
	}

	prog.Prepare(l, frames)
	ctx := NewSampleContext()
	ctx.Frames = frames

	totalUnits := steps * l.Count
	for unit := 0; unit < totalUnits; unit++ {
		step := unit / l.Count
		dot := unit % l.Count
		AtDot(ctx, l, dot)
		if steps > 1 {
			ctx.Input = float64(step) / float64(steps-1)
		} else {
			ctx.Input = 0
		}
		base := unit * frames
		for frame := 0; frame < frames; frame++ {
			if scene.Once {
				ctx.T = float64(frame) / float64(frames-1)
			} else {
				ctx.T = float64(frame) / float64(frames)
			}
			for _, fp := range fills {
				fp.data[base+frame] = uint8(math.Round(Clamp01(fp.sampler(ctx)) * 255))
			}
		}
	}

	return &Track{
		Lattice:    l,
		Frames:     frames,
		DurationMs: scene.DurationMs,
		Once:       scene.Once,
		Steps:      steps,
		Light:      light,
		Scale:      scale,
		Angle:      angle,
		Tint:       tint,
	}
}

// StillTrack creates a static 2-frame track representing frame 0 of scene.
func StillTrack(scene *ScenePattern, l *Lattice, input float64) *Track {
	if scene == nil {
		scene = PatternOf(PatternOrbit)
	}
	prog := Compile(scene)
	frames := framesForScene(scene)
	prog.Prepare(l, frames)
	light := make([]uint8, l.Count*2)
	ctx := NewSampleContext()
	ctx.Frames = frames
	ctx.T = 0
	ctx.Input = Clamp01(input)
	for dot := 0; dot < l.Count; dot++ {
		AtDot(ctx, l, dot)
		v := uint8(math.Round(Clamp01(prog.Light(ctx)) * 255))
		light[dot*2] = v
		light[dot*2+1] = v
	}
	return &Track{
		Lattice:    l,
		Frames:     2,
		DurationMs: scene.DurationMs,
		Once:       true,
		Steps:      1,
		Light:      light,
	}
}

// DarkTrack creates an all-dark track used for enter and exit morphs.
func DarkTrack(l *Lattice, durationMs float64) *Track {
	if durationMs <= 0 {
		durationMs = 1000
	}
	return &Track{
		Lattice:    l,
		Frames:     2,
		DurationMs: durationMs,
		Once:       true,
		Steps:      1,
		Light:      make([]uint8, l.Count*2),
	}
}

func framePlace(tr *Track, t float64) (a, b int, share float64) {
	frames := tr.Frames
	if frames <= 1 {
		return 0, 0, 0
	}
	var at float64
	if tr.Once {
		at = Clamp01(t) * float64(frames-1)
		from := int(math.Floor(at))
		return min(from, frames-1), min(from+1, frames-1), at - float64(from)
	}
	frac := t - math.Floor(t)
	at = frac * float64(frames)
	from := int(math.Floor(at))
	return from % frames, (from + 1) % frames, at - float64(from)
}

// ValueAt interpolates channel for dot at normalized time t and input in [0, 1].
func ValueAt(tr *Track, ch Channel, dot int, t, input float64) float64 {
	data := tr.channelData(ch)
	if len(data) == 0 {
		return ChannelRest(ch)
	}
	frames := tr.Frames
	steps := tr.Steps
	count := tr.Lattice.Count
	a, b, share := framePlace(tr, t)
	if steps <= 1 {
		base := dot * frames
		from := float64(data[base+a])
		return (from + (float64(data[base+b])-from)*share) / 255.0
	}
	at := Clamp01(input) * float64(steps-1)
	low := int(math.Floor(at))
	high := min(low+1, steps-1)
	sample := func(step int) float64 {
		base := (step*count + dot) * frames
		from := float64(data[base+a])
		return from + (float64(data[base+b])-from)*share
	}
	lv := sample(low)
	if low == high {
		return lv / 255.0
	}
	return (lv + (sample(high)-lv)*(at-float64(low))) / 255.0
}

// LevelAt returns the light channel level [0..1] for dot at time t and input.
func LevelAt(tr *Track, dot int, t, input float64) float64 {
	return ValueAt(tr, ChannelLight, dot, t, input)
}

// FrameAt samples every dot's light value at time t and input.
func FrameAt(tr *Track, t, input float64) []float64 {
	out := make([]float64, tr.Lattice.Count)
	for dot := 0; dot < tr.Lattice.Count; dot++ {
		out[dot] = LevelAt(tr, dot, t, input)
	}
	return out
}

// TrackStats returns a human-readable cache key summary for diagnostics.
func (tr *Track) String() string {
	return fmt.Sprintf("Track(%s, %df, %dsteps, %.0fms)", tr.Lattice.Key, tr.Frames, tr.Steps, tr.DurationMs)
}
