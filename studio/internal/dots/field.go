package dots

import "math"

type SampleContext struct {
	T       float64
	Input   float64
	U       float64
	V       float64
	Unit    float64
	Width   float64
	Height  float64
	Index   int
	Col     int
	Row     int
	I       int
	Count   int
	Seed    float64
	Lattice *Lattice
	Frames  int
}

func NewSampleContext() *SampleContext {
	return &SampleContext{
		Unit:   1,
		Width:  1,
		Height: 1,
		Count:  1,
		Frames: 1,
	}
}

func AtDot(ctx *SampleContext, l *Lattice, index int) {
	ctx.Lattice = l
	ctx.Index = index
	ctx.U = float64(l.Us[index])
	ctx.V = float64(l.Vs[index])
	ctx.Col = int(l.Xs[index])
	ctx.Row = int(l.Ys[index])
	ctx.Unit = l.Unit
	ctx.Width = l.Width
	ctx.Height = l.Height
}

func Clamp01(v float64) float64 {
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}

func SmoothStep(from, to, value float64) float64 {
	denom := to - from
	if denom == 0 {
		denom = 1
	}
	k := Clamp01((value - from) / denom)
	return k * k * (3 - 2*k)
}

func Wrap(value, size float64) float64 {
	if size == 0 {
		return 0
	}
	r := math.Mod(value, size)
	if r < 0 {
		r += size
	}
	return r
}

func Mix(from, to, k float64) float64 {
	return from + (to-from)*k
}

func Hash(n float64) float64 {
	x := math.Sin(n*127.1+311.7) * 43758.5453
	return x - math.Floor(x)
}

func noiseCorner(x, y, z float64) float64 {
	return Hash(x*57 + y*113 + z*199)
}

func noiseFade(k float64) float64 {
	return 0.5 - math.Cos(math.Pi*k)/2
}

func Noise(x, y, z, period float64) float64 {
	fx := math.Floor(x)
	fy := math.Floor(y)
	fz := math.Floor(z)
	sx := noiseFade(x - fx)
	sy := noiseFade(y - fy)
	z0 := fz
	z1 := fz + 1
	if period > 0 {
		z0 = Wrap(fz, period)
		z1 = Wrap(fz+1, period)
	}
	layer := func(w float64) float64 {
		top := Mix(noiseCorner(fx, fy, w), noiseCorner(fx+1, fy, w), sx)
		bottom := Mix(noiseCorner(fx, fy+1, w), noiseCorner(fx+1, fy+1, w), sx)
		return Mix(top, bottom, sy)
	}
	return Mix(layer(z0), layer(z1), noiseFade(z-fz))
}

type EaseName string

const (
	EaseLinear  EaseName = "linear"
	EaseIn      EaseName = "in"
	EaseOut     EaseName = "out"
	EaseInOut   EaseName = "inOut"
	EaseSine    EaseName = "sine"
	EaseOutBack EaseName = "outBack"
	EaseSpring  EaseName = "spring"
)

type EaseFunc func(k float64) float64

func EaseCurve(name EaseName) EaseFunc {
	switch name {
	case EaseLinear:
		return func(k float64) float64 { return k }
	case EaseIn:
		return func(k float64) float64 { return k * k * k }
	case EaseOut:
		return func(k float64) float64 {
			u := 1 - k
			return 1 - u*u*u
		}
	case EaseSine:
		return func(k float64) float64 { return 0.5 - math.Cos(math.Pi*k)/2 }
	case EaseOutBack:
		return func(k float64) float64 {
			u := k - 1
			return 1 + 2.70158*u*u*u + 1.70158*u*u
		}
	case EaseSpring:
		return func(k float64) float64 {
			return 1 - math.Cos(k*math.Pi*4.5)*math.Exp(-k*6)
		}
	default:
		return easeInOut
	}
}

func easeInOut(k float64) float64 {
	if k < 0.5 {
		return 4 * k * k * k
	}
	u := -2*k + 2
	return 1 - u*u*u/2
}

type Stop [2]float64

func ValueAtStops(stops []Stop, ease EaseFunc, t float64) float64 {
	if len(stops) == 0 {
		return 0
	}
	if t <= stops[0][0] {
		return stops[0][1]
	}
	for i := 1; i < len(stops); i++ {
		to := stops[i]
		from := stops[i-1]
		if t <= to[0] {
			span := to[0] - from[0]
			if span == 0 {
				span = 1
			}
			return from[1] + (to[1]-from[1])*ease((t-from[0])/span)
		}
	}
	return stops[len(stops)-1][1]
}
