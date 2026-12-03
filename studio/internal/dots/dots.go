package dots

import "math"

// DotShape identifies one of the 9 built-in dot shapes.
type DotShape string

const (
	DotRound    DotShape = "round"
	DotSquare   DotShape = "square"
	DotPixel    DotShape = "pixel"
	DotTriangle DotShape = "triangle"
	DotDiamond  DotShape = "diamond"
	DotStar     DotShape = "star"
	DotPlus     DotShape = "plus"
	DotRing     DotShape = "ring"
	DotDash     DotShape = "dash"
)

// AllDotShapes lists every supported dot shape in canonical Dots Engine order.
var AllDotShapes = []DotShape{
	DotRound,
	DotSquare,
	DotPixel,
	DotTriangle,
	DotDiamond,
	DotStar,
	DotPlus,
	DotRing,
	DotDash,
}

// DotFormKind classifies how a dot shape is rasterized.
type DotFormKind int

const (
	DotFormBox DotFormKind = iota
	DotFormRing
	DotFormPolygon
)

// DotForm describes the normalized [0..1] geometry of a dot.
type DotForm struct {
	Kind   DotFormKind
	Corner float64
	Soft   bool
	Width  float64
	Points []Point
}

// DotSpec pairs a DotForm with its cell fill ratio.
type DotSpec struct {
	Form DotForm
	Fill float64
}

func starPoints(tips int, depth float64) []Point {
	pts := make([]Point, tips*2)
	for i := 0; i < tips*2; i++ {
		angle := float64(i) * math.Pi / float64(tips)
		r := 0.5
		if i%2 == 1 {
			r = 0.5 * depth
		}
		pts[i] = Point{0.5 + math.Sin(angle)*r, 0.52 - math.Cos(angle)*r}
	}
	return pts
}

var dotSpecs = map[DotShape]DotSpec{
	DotRound:  {Form: DotForm{Kind: DotFormBox, Corner: 0.5}, Fill: 0.70},
	DotSquare: {Form: DotForm{Kind: DotFormBox, Corner: 0.28}, Fill: 0.78},
	DotPixel:  {Form: DotForm{Kind: DotFormBox, Corner: 0.12, Soft: true}, Fill: 0.86},
	DotTriangle: {
		Form: DotForm{
			Kind:   DotFormPolygon,
			Points: []Point{{0.5, 0.06}, {0.98, 0.9}, {0.02, 0.9}},
		},
		Fill: 0.90,
	},
	DotDiamond: {
		Form: DotForm{
			Kind:   DotFormPolygon,
			Points: []Point{{0.5, 0}, {1, 0.5}, {0.5, 1}, {0, 0.5}},
		},
		Fill: 0.86,
	},
	DotStar: {
		Form: DotForm{Kind: DotFormPolygon, Points: starPoints(5, 0.46)},
		Fill: 0.98,
	},
	DotPlus: {
		Form: DotForm{
			Kind: DotFormPolygon,
			Points: []Point{
				{0.34, 0}, {0.66, 0}, {0.66, 0.34}, {1, 0.34},
				{1, 0.66}, {0.66, 0.66}, {0.66, 1}, {0.34, 1},
				{0.34, 0.66}, {0, 0.66}, {0, 0.34}, {0.34, 0.34},
			},
		},
		Fill: 0.82,
	},
	DotRing: {Form: DotForm{Kind: DotFormRing, Width: 0.30}, Fill: 0.78},
	DotDash: {
		Form: DotForm{
			Kind:   DotFormPolygon,
			Points: []Point{{0, 0.34}, {1, 0.34}, {1, 0.66}, {0, 0.66}},
		},
		Fill: 0.84,
	},
}

// LookupDot resolves shape to its DotSpec, falling back to DotRound.
func LookupDot(shape DotShape) (DotShape, DotSpec) {
	if spec, ok := dotSpecs[shape]; ok {
		return shape, spec
	}
	return DotRound, dotSpecs[DotRound]
}

// Visual look constants mirroring dot-matrix-look.ts.
const (
	FloorLight      = 0.12
	FloorDark       = 0.14
	FloorSmallLight = 0.08
	FloorSmallDark  = 0.10
	FloorSmallPitch = 5.0

	CoreColorLight = 0.70
	CoreColorDark  = 0.25
	CoreFrom       = 0.62

	HaloTightReach = 0.35
	HaloTightLight = 0.30
	HaloTightDark  = 0.90

	HaloWideReach = 1.10
	HaloWideLight = 0.15
	HaloWideDark  = 0.55

	BlurShare = 0.08
	BlurMax   = 3.0
)

// FloorOf returns the base unlit-dot alpha for pitch and theme darkness.
func FloorOf(pitch float64, dark bool) float64 {
	small := pitch < FloorSmallPitch
	if dark {
		if small {
			return FloorSmallDark
		}
		return FloorDark
	}
	if small {
		return FloorSmallLight
	}
	return FloorLight
}

// SoftenOf returns optional pixel softening radius in DIPs.
func SoftenOf(shape DotShape, pitch float64) float64 {
	_, spec := LookupDot(shape)
	if spec.Form.Kind == DotFormBox && spec.Form.Soft {
		return min(pitch*BlurShare, BlurMax)
	}
	return 0
}

// CoreOf returns the hot-core intensity [0..1] for a dot light level.
func CoreOf(light float64) float64 {
	if light <= CoreFrom {
		return 0
	}
	return (light - CoreFrom) / (1 - CoreFrom)
}

// HaloOf returns the outer glow radius in DIPs.
func HaloOf(shape DotShape, glow, pitch float64) float64 {
	return pitch*HaloWideReach*glow*1.5 + SoftenOf(shape, pitch)*3
}

// PaletteWeight returns the contribution [0..1] of palette entry index at tint.
func PaletteWeight(count, index int, tint float64) float64 {
	if count <= 1 {
		if index == 0 {
			return 1
		}
		return 0
	}
	return max(0, 1-math.Abs(tint*float64(count-1)-float64(index)))
}
