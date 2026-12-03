package dots

import "math"

// Point is a 2D coordinate [x, y].
type Point [2]float64

// AngleOf returns the clockwise angle from 12 o'clock (0, -1).
func AngleOf(u, v float64) float64 {
	return math.Atan2(u, -v)
}

// SdBox evaluates the signed distance to a rounded box of half-extents (w, h) and corner radius r.
func SdBox(x, y, w, h, r float64) float64 {
	qx := math.Abs(x) - w + r
	qy := math.Abs(y) - h + r
	return math.Hypot(max(qx, 0), max(qy, 0)) + min(max(qx, qy), 0) - r
}

// SdSegment evaluates the unsigned distance to segment a-b.
func SdSegment(x, y float64, a, b Point) float64 {
	px := x - a[0]
	py := y - a[1]
	dx := b[0] - a[0]
	dy := b[1] - a[1]
	denom := dx*dx + dy*dy
	if denom == 0 {
		denom = 1
	}
	along := Clamp01((px*dx + py*dy) / denom)
	return math.Hypot(px-dx*along, py-dy*along)
}

func polylineLength(points []Point) float64 {
	total := 0.0
	for i := 1; i < len(points); i++ {
		a, b := points[i-1], points[i]
		total += math.Hypot(b[0]-a[0], b[1]-a[1])
	}
	return total
}

// SdPolyline evaluates distance to the partial polyline up to fraction upTo in [0, 1].
func SdPolyline(x, y float64, points []Point, upTo float64) float64 {
	left := polylineLength(points) * Clamp01(upTo)
	nearest := math.Inf(1)
	for i := 1; i < len(points) && left > 0; i++ {
		a, b := points[i-1], points[i]
		segLen := math.Hypot(b[0]-a[0], b[1]-a[1])
		denom := segLen
		if denom == 0 {
			denom = 1
		}
		share := min(1.0, left/denom)
		end := Point{a[0] + (b[0]-a[0])*share, a[1] + (b[1]-a[1])*share}
		nearest = min(nearest, SdSegment(x, y, a, end))
		left -= segLen
	}
	return nearest
}

// PointAlong samples a point at normalized distance k along points.
func PointAlong(points []Point, k float64, closed bool) Point {
	if len(points) == 0 {
		return Point{}
	}
	path := points
	if closed {
		path = make([]Point, len(points)+1)
		copy(path, points)
		path[len(points)] = points[0]
	}
	left := polylineLength(path) * Wrap(k, 1)
	for i := 1; i < len(path); i++ {
		a, b := path[i-1], path[i]
		segLen := math.Hypot(b[0]-a[0], b[1]-a[1])
		if left <= segLen {
			denom := segLen
			if denom == 0 {
				denom = 1
			}
			share := left / denom
			return Point{a[0] + (b[0]-a[0])*share, a[1] + (b[1]-a[1])*share}
		}
		left -= segLen
	}
	return path[len(path)-1]
}

// SdArc evaluates distance to a circular arc centered at start with angular sweep.
func SdArc(x, y, radius, start, sweep float64) float64 {
	tau := math.Pi * 2
	half := min(math.Abs(sweep), tau) / 2
	angle := Wrap(AngleOf(x, y)-start+math.Pi, tau) - math.Pi
	if math.Abs(angle) <= half {
		return math.Abs(math.Hypot(x, y) - radius)
	}
	sign := 1.0
	if angle < 0 {
		sign = -1.0
	} else if angle == 0 {
		sign = 0
	}
	end := start + sign*half
	return math.Hypot(x-math.Sin(end)*radius, y+math.Cos(end)*radius)
}

// SdPolygon evaluates signed distance to a regular polygon.
func SdPolygon(x, y float64, sides int, radius float64) float64 {
	n := max(3, sides)
	wedge := (math.Pi * 2) / float64(n)
	angle := Wrap(AngleOf(x, y), wedge) - wedge/2
	return math.Hypot(x, y)*math.Cos(angle) - radius*math.Cos(wedge/2)
}

// SdStar evaluates signed distance to a regular star with tips and inner depth ratio.
func SdStar(x, y float64, tips int, radius, depth float64) float64 {
	n := max(2, tips)
	wedge := (math.Pi * 2) / float64(n)
	angle := math.Abs(Wrap(AngleOf(x, y)+wedge/2, wedge) - wedge/2)
	r := math.Hypot(x, y)
	px := math.Sin(angle) * r
	py := math.Cos(angle) * r
	notch := Point{math.Sin(wedge/2) * radius * depth, math.Cos(wedge/2) * radius * depth}
	d := SdSegment(px, py, Point{0, radius}, notch)
	side := px*(notch[1]-radius) - (py-radius)*notch[0]
	if side > 0 {
		return -d
	}
	return d
}

// SmoothMin computes polynomial smooth minimum of a and b with smoothness k.
func SmoothMin(a, b, k float64) float64 {
	denom := k
	if denom == 0 {
		denom = 1e-6
	}
	h := Clamp01(0.5 + 0.5*(b-a)/denom)
	return b + (a-b)*h - k*h*(1-h)
}
