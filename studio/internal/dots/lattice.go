package dots

import (
	"fmt"
	"math"
	"sync"
)

type Mask string

const (
	MaskRect    Mask = "rect"
	MaskCircle  Mask = "circle"
	MaskRounded Mask = "rounded"
	MaskCapsule Mask = "capsule"
)

type LatticeName string

const (
	LatticeSquare  LatticeName = "square"
	LatticeCircle  LatticeName = "circle"
	LatticeRounded LatticeName = "rounded"
	LatticeCapsule LatticeName = "capsule"
	LatticeBar     LatticeName = "bar"
	LatticeHex     LatticeName = "hex"
)

var AllLattices = []LatticeName{
	LatticeSquare, LatticeCircle, LatticeRounded, LatticeCapsule, LatticeBar, LatticeHex,
}

type LatticeSpec struct {
	Cols, Rows int
	Mask       Mask
	Hex        bool
}

type Lattice struct {
	Cols, Rows                   int
	Hex                          bool
	Count                        int
	Xs                           []int16
	Us, Vs                       []float32
	Unit, Width, Height, RowStep float64
	Key                          string
}

type Box struct{ Width, Height float64 }

var (
	hexRowStep   = math.Sqrt(3) / 2
	latticeCache sync.Map
)

func maskContains(mask Mask, u, v, hu, hv, slack float64) bool {
	switch mask {
	case MaskCircle:
		return math.Hypot(u, v) <= min(hu, hv)+slack
	case MaskRounded, MaskCapsule:
		share := 0.55
		if mask == MaskCapsule {
			share = 1.0
		}
		corner := (min(hu, hv) + slack) * share
		return math.Hypot(max(math.Abs(u)-(hu+slack-corner), 0), max(math.Abs(v)-(hv+slack-corner), 0)) <= corner
	default:
		return true
	}
}

func LatticeOf(spec LatticeSpec) *Lattice {
	cols, rows, hex, mask := max(1, spec.Cols), max(1, spec.Rows), spec.Hex, spec.Mask
	if mask != MaskRect && mask != MaskCircle && mask != MaskRounded && mask != MaskCapsule {
		mask = MaskRect
	}
	suffix := ""
	if hex {
		suffix = ":hex"
	}
	key := fmt.Sprintf("%dx%d:%s%s", cols, rows, mask, suffix)
	if hit, ok := latticeCache.Load(key); ok {
		return hit.(*Lattice)
	}

	rowStep, center := 1.0, 0.0
	if hex {
		rowStep, center = hexRowStep, 0.25
	}
	unit := 2.0 / max(float64(cols-1)+center*2, float64(rows-1)*rowStep, 1.0)
	hu := (float64(cols-1)/2 + center) * unit
	hv := (float64(rows-1) / 2) * unit * rowStep

	xs := make([]int16, 0, cols*rows)
	us, vs := make([]float32, 0, cols*rows), make([]float32, 0, cols*rows)
	for y := 0; y < rows; y++ {
		shift := -center
		if hex && y%2 == 1 {
			shift += 0.5
		}
		v := (float64(y) - float64(rows-1)/2) * unit * rowStep
		for x := 0; x < cols; x++ {
			u := (float64(x) + shift - float64(cols-1)/2) * unit
			if maskContains(mask, u, v, hu, hv, unit*0.5) {
				xs, us, vs = append(xs, int16(x)), append(us, float32(u)), append(vs, float32(v))
			}
		}
	}

	lat := &Lattice{
		Cols: cols, Rows: rows, Hex: hex, Count: len(us),
		Xs: xs, Us: us, Vs: vs, Unit: unit, Width: hu, Height: hv, RowStep: rowStep, Key: key,
	}
	actual, _ := latticeCache.LoadOrStore(key, lat)
	return actual.(*Lattice)
}

func LatticeFor(name LatticeName, n int) *Lattice {
	n = max(1, n)
	spec := LatticeSpec{Cols: n, Rows: n, Mask: MaskRect}
	switch name {
	case LatticeCircle:
		spec.Mask = MaskCircle
	case LatticeRounded:
		spec.Mask = MaskRounded
	case LatticeCapsule:
		spec.Cols, spec.Mask = n*2+1, MaskCapsule
	case LatticeBar:
		spec.Cols = n * 3
	case LatticeHex:
		spec.Rows, spec.Mask, spec.Hex = n+2, MaskCircle, true
	}
	return LatticeOf(spec)
}

func DensityFor(size float64, most int) int {
	if most <= 0 {
		most = 9
	}
	if most%2 == 0 {
		most--
	}
	fit := int(math.Floor(size / 4.0))
	if fit%2 == 0 {
		fit--
	}
	return max(3, min(most, fit))
}

func PitchOf(l *Lattice, size float64) float64 { return size / (float64(l.Rows-1)*l.RowStep + 1) }

func BoxOf(l *Lattice, size float64) Box {
	extra := 0.0
	if l.Hex {
		extra = 0.5
	}
	return Box{Width: (float64(l.Cols) + extra) * PitchOf(l, size), Height: size}
}

func PlaceOf(l *Lattice, index int) (float64, float64) {
	spanU, spanV := l.Width+l.Unit/2, l.Height+l.Unit/2
	if spanU == 0 {
		spanU = 1
	}
	if spanV == 0 {
		spanV = 1
	}
	return (float64(l.Us[index]) + spanU) / (2 * spanU), (float64(l.Vs[index]) + spanV) / (2 * spanV)
}
