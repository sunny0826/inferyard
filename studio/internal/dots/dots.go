package dots

import "math"

type Point [2]float64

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

var AllDotShapes = []DotShape{
	DotRound, DotSquare, DotPixel, DotTriangle, DotDiamond,
	DotStar, DotPlus, DotRing, DotDash,
}

type DotFormKind int

const (
	DotFormBox DotFormKind = iota
	DotFormRing
	DotFormPolygon
)

type DotForm struct {
	Kind          DotFormKind
	Corner, Width float64
	Points        []Point
}

type DotSpec struct {
	Form DotForm
	Fill float64
}

func starPoints(tips int, depth float64) []Point {
	pts := make([]Point, tips*2)
	for i := range pts {
		a, r := float64(i)*math.Pi/float64(tips), 0.5
		if i%2 == 1 {
			r *= depth
		}
		pts[i] = Point{0.5 + math.Sin(a)*r, 0.52 - math.Cos(a)*r}
	}
	return pts
}

var dotSpecs = map[DotShape]DotSpec{
	DotRound:    {Form: DotForm{Kind: DotFormBox, Corner: 0.5}, Fill: 0.70},
	DotSquare:   {Form: DotForm{Kind: DotFormBox, Corner: 0.28}, Fill: 0.78},
	DotPixel:    {Form: DotForm{Kind: DotFormBox, Corner: 0.12}, Fill: 0.86},
	DotTriangle: {Form: DotForm{Kind: DotFormPolygon, Points: []Point{{0.5, 0.06}, {0.98, 0.9}, {0.02, 0.9}}}, Fill: 0.90},
	DotDiamond:  {Form: DotForm{Kind: DotFormPolygon, Points: []Point{{0.5, 0}, {1, 0.5}, {0.5, 1}, {0, 0.5}}}, Fill: 0.86},
	DotStar:     {Form: DotForm{Kind: DotFormPolygon, Points: starPoints(5, 0.46)}, Fill: 0.98},
	DotPlus: {
		Form: DotForm{Kind: DotFormPolygon, Points: []Point{
			{0.34, 0}, {0.66, 0}, {0.66, 0.34}, {1, 0.34}, {1, 0.66}, {0.66, 0.66},
			{0.66, 1}, {0.34, 1}, {0.34, 0.66}, {0, 0.66}, {0, 0.34}, {0.34, 0.34},
		}},
		Fill: 0.82,
	},
	DotRing: {Form: DotForm{Kind: DotFormRing, Width: 0.30}, Fill: 0.78},
	DotDash: {Form: DotForm{Kind: DotFormPolygon, Points: []Point{{0, 0.34}, {1, 0.34}, {1, 0.66}, {0, 0.66}}}, Fill: 0.84},
}

func LookupDot(shape DotShape) (DotShape, DotSpec) {
	if spec, ok := dotSpecs[shape]; ok {
		return shape, spec
	}
	return DotRound, dotSpecs[DotRound]
}

const (
	CoreColorLight = 0.70
	CoreColorDark  = 0.25
	HaloTightReach = 0.35
	HaloTightLight = 0.30
	HaloTightDark  = 0.90
	HaloWideReach  = 1.10
	HaloWideLight  = 0.15
	HaloWideDark   = 0.55
)

func FloorOf(pitch float64, dark bool) float64 {
	if dark {
		if pitch < 5.0 {
			return 0.10
		}
		return 0.14
	}
	if pitch < 5.0 {
		return 0.08
	}
	return 0.12
}

func CoreOf(light float64) float64 {
	if light <= 0.62 {
		return 0
	}
	return (light - 0.62) / 0.38
}
