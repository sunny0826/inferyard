package dots

import (
	"math"
	"sync"
)

// Sampler evaluates a compiled value or field at ctx.
type Sampler func(ctx *SampleContext) float64

type formSampler func(ctx *SampleContext, x, y float64) float64

// Program is the compiled executable form of a ScenePattern.
type Program struct {
	Light   Sampler
	Scale   Sampler
	Angle   Sampler
	Tint    Sampler
	Prepare func(l *Lattice, frames int)
}

type compileKit struct {
	prepares []func(l *Lattice, frames int)
}

const tau = math.Pi * 2

func refSampler(name SceneRef) Sampler {
	switch name {
	case RefT:
		return func(c *SampleContext) float64 { return c.T }
	case RefInput:
		return func(c *SampleContext) float64 { return c.Input }
	case RefU:
		return func(c *SampleContext) float64 { return c.U }
	case RefV:
		return func(c *SampleContext) float64 { return c.V }
	case RefR:
		return func(c *SampleContext) float64 { return math.Hypot(c.U, c.V) }
	case RefAngle:
		return func(c *SampleContext) float64 { return Wrap(AngleOf(c.U, c.V), tau) }
	case RefWidth:
		return func(c *SampleContext) float64 { return c.Width }
	case RefHeight:
		return func(c *SampleContext) float64 { return c.Height }
	case RefUnit:
		return func(c *SampleContext) float64 { return c.Unit }
	case RefIndex:
		return func(c *SampleContext) float64 { return float64(c.Index) }
	case RefSeed:
		return func(c *SampleContext) float64 { return c.Seed }
	case RefI:
		return func(c *SampleContext) float64 { return float64(c.I) }
	case RefCount:
		return func(c *SampleContext) float64 { return float64(c.Count) }
	case RefCol:
		return func(c *SampleContext) float64 { return float64(c.Col) }
	case RefRow:
		return func(c *SampleContext) float64 { return float64(c.Row) }
	default:
		return func(*SampleContext) float64 { return 0 }
	}
}

func foldSamplers(list []Sampler, start float64, join func(a, b float64) float64) Sampler {
	return func(c *SampleContext) float64 {
		total := start
		for _, s := range list {
			total = join(total, s(c))
		}
		return total
	}
}

func (k *compileKit) optValue(v *SceneValue, fallback float64) Sampler {
	if v == nil {
		return func(*SampleContext) float64 { return fallback }
	}
	return k.value(*v)
}

func (k *compileKit) values(list []SceneValue) []Sampler {
	out := make([]Sampler, len(list))
	for i := range list {
		out[i] = k.value(list[i])
	}
	return out
}

func (k *compileKit) firstOf(list []SceneValue) Sampler {
	if len(list) == 0 {
		return func(*SampleContext) float64 { return 0 }
	}
	return k.value(list[0])
}

func (k *compileKit) value(node SceneValue) Sampler {
	switch node.Fn {
	case "", "const":
		val := node.Const
		return func(*SampleContext) float64 { return val }
	case "ref":
		return refSampler(node.Ref)
	case "keys":
		ease := EaseCurve(node.Ease)
		stops := node.Stops
		return func(c *SampleContext) float64 { return ValueAtStops(stops, ease, c.T) }
	case "spin":
		turns := node.Turns
		offset := k.optValue(node.Offset, 0)
		return func(c *SampleContext) float64 { return c.T*tau*turns + offset(c) }
	case "pulse":
		low := k.optValue(node.Low, 0)
		high := k.optValue(node.High, 1)
		phase := k.optValue(node.Phase, 0)
		beats := node.Beats
		if beats == 0 {
			beats = 1
		}
		return func(c *SampleContext) float64 {
			t := 0.5 - math.Cos(tau*(c.T*beats+phase(c)))/2
			return Mix(low(c), high(c), t)
		}
	case "add":
		return foldSamplers(k.values(node.Of), 0, func(a, b float64) float64 { return a + b })
	case "mul":
		return foldSamplers(k.values(node.Of), 1, func(a, b float64) float64 { return a * b })
	case "min":
		return foldSamplers(k.values(node.Of), math.Inf(1), math.Min)
	case "max":
		return foldSamplers(k.values(node.Of), math.Inf(-1), math.Max)
	case "sub":
		a, b := k.optValue(node.A, 0), k.optValue(node.B, 0)
		return func(c *SampleContext) float64 { return a(c) - b(c) }
	case "div":
		a, b := k.optValue(node.A, 0), k.optValue(node.B, 1)
		return func(c *SampleContext) float64 {
			d := b(c)
			if d == 0 {
				return 0
			}
			return a(c) / d
		}
	case "pow":
		a, b := k.optValue(node.A, 0), k.optValue(node.B, 1)
		return func(c *SampleContext) float64 { return math.Pow(math.Abs(a(c)), b(c)) }
	case "mod":
		a, b := k.optValue(node.A, 0), k.optValue(node.B, 1)
		return func(c *SampleContext) float64 {
			d := b(c)
			if d == 0 {
				return 0
			}
			return Wrap(a(c), d)
		}
	case "sin":
		of := k.firstOf(node.Of)
		return func(c *SampleContext) float64 { return math.Sin(of(c)) }
	case "cos":
		of := k.firstOf(node.Of)
		return func(c *SampleContext) float64 { return math.Cos(of(c)) }
	case "abs":
		of := k.firstOf(node.Of)
		return func(c *SampleContext) float64 { return math.Abs(of(c)) }
	case "exp":
		of := k.firstOf(node.Of)
		return func(c *SampleContext) float64 { return math.Exp(of(c)) }
	case "floor":
		of := k.firstOf(node.Of)
		return func(c *SampleContext) float64 { return math.Floor(of(c)) }
	case "clamp":
		of := k.firstOf(node.Of)
		return func(c *SampleContext) float64 { return Clamp01(of(c)) }
	case "hash":
		of := k.firstOf(node.Of)
		return func(c *SampleContext) float64 { return Hash(of(c)) }
	case "mix":
		from, to, blend := k.optValue(node.From, 0), k.optValue(node.To, 1), k.optValue(node.K, 0)
		return func(c *SampleContext) float64 { return Mix(from(c), to(c), blend(c)) }
	case "smooth":
		from, to, of := k.optValue(node.From, 0), k.optValue(node.To, 1), k.firstOf(node.Of)
		return func(c *SampleContext) float64 { return SmoothStep(from(c), to(c), of(c)) }
	case "ease":
		curve := EaseCurve(node.Ease)
		of := k.firstOf(node.Of)
		return func(c *SampleContext) float64 { return curve(Clamp01(of(c))) }
	case "noise":
		x, y, z := k.optValue(node.X, 0), k.optValue(node.Y, 0), k.optValue(node.Z, 0)
		period := node.Period
		return func(c *SampleContext) float64 { return Noise(x(c), y(c), z(c), period) }
	default:
		return func(*SampleContext) float64 { return 0 }
	}
}

var (
	progMu    sync.RWMutex
	progCache = map[*ScenePattern]*Program{}
)

// Compile compiles a ScenePattern into a cached executable Program.
func Compile(scene *ScenePattern) *Program {
	progMu.RLock()
	if hit, ok := progCache[scene]; ok {
		progMu.RUnlock()
		return hit
	}
	progMu.RUnlock()

	kit := &compileKit{}
	optField := func(f *SceneField) Sampler {
		if f == nil {
			return nil
		}
		return kit.field(*f)
	}
	prepares := func(l *Lattice, frames int) {
		for _, fn := range kit.prepares {
			fn(l, frames)
		}
	}
	prog := &Program{
		Light:   kit.field(scene.Light),
		Scale:   optField(scene.Scale),
		Angle:   optField(scene.Angle),
		Tint:    optField(scene.Tint),
		Prepare: prepares,
	}

	progMu.Lock()
	if hit, ok := progCache[scene]; ok {
		progMu.Unlock()
		return hit
	}
	progCache[scene] = prog
	progMu.Unlock()
	return prog
}
