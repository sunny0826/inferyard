package dots

import (
	"fmt"
	"math"
	"sync"
)

// Mask defines which grid cells belong to a lattice.
type Mask string

const (
	MaskRect    Mask = "rect"
	MaskCircle  Mask = "circle"
	MaskRounded Mask = "rounded"
	MaskCapsule Mask = "capsule"
	MaskRing    Mask = "ring"
)

// LatticeName identifies one of the 7 built-in Dots Engine layouts.
type LatticeName string

const (
	LatticeSquare  LatticeName = "square"
	LatticeCircle  LatticeName = "circle"
	LatticeRounded LatticeName = "rounded"
	LatticeRing    LatticeName = "ring"
	LatticeCapsule LatticeName = "capsule"
	LatticeBar     LatticeName = "bar"
	LatticeHex     LatticeName = "hex"
)

// AllLattices lists every named layout in canonical Dots Engine order.
var AllLattices = []LatticeName{
	LatticeSquare,
	LatticeCircle,
	LatticeRounded,
	LatticeRing,
	LatticeCapsule,
	LatticeBar,
	LatticeHex,
}

// LatticeSpec describes a custom dot grid.
type LatticeSpec struct {
	Cols int
	Rows int
	Mask Mask
	Hex  bool
}

// Lattice holds the precomputed coordinates of every active dot in a grid.
type Lattice struct {
	Cols    int
	Rows    int
	Mask    Mask
	Hex     bool
	Count   int
	Xs      []int16
	Ys      []int16
	Us      []float32
	Vs      []float32
	Unit    float64
	Width   float64
	Height  float64
	RowStep float64
	Key     string
}

// Box is the rendered width and height of a lattice at a given height size.
type Box struct {
	Width  float64
	Height float64
}

var hexRowStep = math.Sqrt(3) / 2

const minPitch = 4.0

func roundedMask(share float64, u, v, hu, hv, slack float64) bool {
	corner := (min(hu, hv) + slack) * share
	dx := max(math.Abs(u)-(hu+slack-corner), 0)
	dy := max(math.Abs(v)-(hv+slack-corner), 0)
	return math.Hypot(dx, dy) <= corner
}

func maskContains(mask Mask, u, v, hu, hv, slack float64) bool {
	switch mask {
	case MaskCircle:
		return math.Hypot(u, v) <= min(hu, hv)+slack
	case MaskRing:
		radius := min(hu, hv) + slack
		r := math.Hypot(u, v)
		return r <= radius && r >= radius*0.5
	case MaskRounded:
		return roundedMask(0.55, u, v, hu, hv, slack)
	case MaskCapsule:
		return roundedMask(1.0, u, v, hu, hv, slack)
	default:
		return true
	}
}

func normalizeMask(mask Mask) Mask {
	switch mask {
	case MaskRect, MaskCircle, MaskRounded, MaskCapsule, MaskRing:
		return mask
	default:
		return MaskRect
	}
}

var (
	latticeMu    sync.RWMutex
	latticeCache = map[string]*Lattice{}
)

// LatticeOf returns a cached Lattice for spec.
func LatticeOf(spec LatticeSpec) *Lattice {
	cols := max(1, spec.Cols)
	rows := max(1, spec.Rows)
	mask := normalizeMask(spec.Mask)
	hex := spec.Hex
	suffix := ""
	if hex {
		suffix = ":hex"
	}
	key := fmt.Sprintf("%dx%d:%s%s", cols, rows, mask, suffix)

	latticeMu.RLock()
	if hit, ok := latticeCache[key]; ok {
		latticeMu.RUnlock()
		return hit
	}
	latticeMu.RUnlock()

	rowStep := 1.0
	center := 0.0
	if hex {
		rowStep = hexRowStep
		center = 0.25
	}
	span := max(float64(cols-1)+center*2, float64(rows-1)*rowStep, 1.0)
	unit := 2.0 / span
	hu := (float64(cols-1)/2 + center) * unit
	hv := (float64(rows-1) / 2) * unit * rowStep

	xs := make([]int16, 0, cols*rows)
	ys := make([]int16, 0, cols*rows)
	us := make([]float32, 0, cols*rows)
	vs := make([]float32, 0, cols*rows)
	for y := 0; y < rows; y++ {
		shift := -center
		if hex && y%2 == 1 {
			shift += 0.5
		}
		for x := 0; x < cols; x++ {
			u := (float64(x) + shift - float64(cols-1)/2) * unit
			v := (float64(y) - float64(rows-1)/2) * unit * rowStep
			if maskContains(mask, u, v, hu, hv, unit*0.5) {
				xs = append(xs, int16(x))
				ys = append(ys, int16(y))
				us = append(us, float32(u))
				vs = append(vs, float32(v))
			}
		}
	}

	lat := &Lattice{
		Cols:    cols,
		Rows:    rows,
		Mask:    mask,
		Hex:     hex,
		Count:   len(us),
		Xs:      xs,
		Ys:      ys,
		Us:      us,
		Vs:      vs,
		Unit:    unit,
		Width:   hu,
		Height:  hv,
		RowStep: rowStep,
		Key:     key,
	}

	latticeMu.Lock()
	if hit, ok := latticeCache[key]; ok {
		latticeMu.Unlock()
		return hit
	}
	latticeCache[key] = lat
	latticeMu.Unlock()
	return lat
}

// SpecForNamed resolves one of the 7 built-in layouts for grid density n.
// Unknown names fall back to LatticeSquare.
func SpecForNamed(name LatticeName, n int) LatticeSpec {
	n = max(1, n)
	switch name {
	case LatticeCircle:
		return LatticeSpec{Cols: n, Rows: n, Mask: MaskCircle}
	case LatticeRounded:
		return LatticeSpec{Cols: n, Rows: n, Mask: MaskRounded}
	case LatticeRing:
		return LatticeSpec{Cols: n, Rows: n, Mask: MaskRing}
	case LatticeCapsule:
		return LatticeSpec{Cols: n*2 + 1, Rows: n, Mask: MaskCapsule}
	case LatticeBar:
		return LatticeSpec{Cols: n * 3, Rows: n, Mask: MaskRect}
	case LatticeHex:
		return LatticeSpec{Cols: n, Rows: n + 2, Mask: MaskCircle, Hex: true}
	default:
		return LatticeSpec{Cols: n, Rows: n, Mask: MaskRect}
	}
}

// LatticeFor builds or retrieves the lattice for a named layout at density n.
func LatticeFor(name LatticeName, n int) *Lattice {
	return LatticeOf(SpecForNamed(name, n))
}

// DensityFor picks an odd grid density that keeps dot pitch >= 4 DIPs, capped by most.
func DensityFor(size float64, most int) int {
	if most <= 0 {
		most = 9
	}
	if most%2 == 0 {
		most--
	}
	fit := int(math.Floor(size / minPitch))
	if fit%2 == 0 {
		fit--
	}
	return max(3, min(most, fit))
}

// PitchOf returns the cell pitch in DIPs for a lattice rendered at height size.
func PitchOf(l *Lattice, size float64) float64 {
	return size / (float64(l.Rows-1)*l.RowStep + 1)
}

// BoxOf returns the DIP dimensions of lattice rendered at height size.
func BoxOf(l *Lattice, size float64) Box {
	pitch := PitchOf(l, size)
	extra := 0.0
	if l.Hex {
		extra = 0.5
	}
	return Box{
		Width:  (float64(l.Cols) + extra) * pitch,
		Height: size,
	}
}

// PlaceOf returns normalized [0..1] center coordinates for dot index inside BoxOf.
func PlaceOf(l *Lattice, index int) (float64, float64) {
	spanU := l.Width + l.Unit/2
	spanV := l.Height + l.Unit/2
	if spanU == 0 {
		spanU = 1
	}
	if spanV == 0 {
		spanV = 1
	}
	return (float64(l.Us[index]) + spanU) / (2 * spanU),
		(float64(l.Vs[index]) + spanV) / (2 * spanV)
}
