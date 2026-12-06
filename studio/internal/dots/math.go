package dots

import "math"

const tau = math.Pi * 2

func Clamp01(v float64) float64       { return max(0.0, min(1.0, v)) }
func quantize(v float64) uint8        { return uint8(math.Round(Clamp01(v) * 255)) }
func mix(from, to, k float64) float64 { return from + (to-from)*k }
func angleOf(u, v float64) float64    { return math.Atan2(u, -v) }
func easeOut(k float64) float64       { u := 1 - k; return 1 - u*u*u }
func hash(n float64) float64          { x := math.Sin(n*127.1+311.7) * 43758.5453; return x - math.Floor(x) }
func smoothStep(a, b, x float64) float64 {
	if b == a {
		b = a + 1
	}
	k := Clamp01((x - a) / (b - a))
	return k * k * (3 - 2*k)
}

func wrap(value, size float64) float64 {
	if size == 0 {
		return 0
	}
	if r := math.Mod(value, size); r < 0 {
		return r + size
	} else {
		return r
	}
}

func easeInOut(k float64) float64 {
	if k < 0.5 {
		return 4 * k * k * k
	}
	u := -2*k + 2
	return 1 - u*u*u/2
}

func noise3(x, y, z, period float64) float64 {
	fx, fy, fz := math.Floor(x), math.Floor(y), math.Floor(z)
	fade := func(k float64) float64 { return 0.5 - math.Cos(math.Pi*k)/2 }
	c := func(cx, cy, cz float64) float64 { return hash(cx*57 + cy*113 + cz*199) }
	sx, sy, z0, z1 := fade(x-fx), fade(y-fy), fz, fz+1
	if period > 0 {
		z0, z1 = wrap(fz, period), wrap(fz+1, period)
	}
	layer := func(w float64) float64 {
		return mix(mix(c(fx, fy, w), c(fx+1, fy, w), sx), mix(c(fx, fy+1, w), c(fx+1, fy+1, w), sx), sy)
	}
	return mix(layer(z0), layer(z1), fade(z-fz))
}

func sdBox(x, y, w, h float64) float64 {
	qx, qy := math.Abs(x)-w, math.Abs(y)-h
	return math.Hypot(max(qx, 0), max(qy, 0)) + min(max(qx, qy), 0)
}

func sdSegment(x, y float64, a, b Point) float64 {
	px, py, dx, dy := x-a[0], y-a[1], b[0]-a[0], b[1]-a[1]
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
		total += math.Hypot(points[i][0]-points[i-1][0], points[i][1]-points[i-1][1])
	}
	return total
}

func sdPolyline(x, y float64, points []Point, upTo float64) float64 {
	left, nearest := polylineLength(points)*Clamp01(upTo), math.Inf(1)
	for i := 1; i < len(points) && left > 0; i++ {
		a, b := points[i-1], points[i]
		segLen := math.Hypot(b[0]-a[0], b[1]-a[1])
		share := 1.0
		if segLen > 0 {
			share = min(1.0, left/segLen)
		}
		nearest = min(nearest, sdSegment(x, y, a, Point{a[0] + (b[0]-a[0])*share, a[1] + (b[1]-a[1])*share}))
		left -= segLen
	}
	return nearest
}

func pointAlong(points []Point, k float64) Point {
	if len(points) == 0 {
		return Point{}
	}
	left := polylineLength(points) * wrap(k, 1)
	for i := 1; i < len(points); i++ {
		a, b := points[i-1], points[i]
		if segLen := math.Hypot(b[0]-a[0], b[1]-a[1]); left <= segLen {
			share := left
			if segLen > 0 {
				share /= segLen
			}
			return Point{a[0] + (b[0]-a[0])*share, a[1] + (b[1]-a[1])*share}
		} else {
			left -= segLen
		}
	}
	return points[len(points)-1]
}

func sdArc(x, y, radius, start, sweep float64) float64 {
	half := min(math.Abs(sweep), tau) / 2
	angle := wrap(angleOf(x, y)-start+math.Pi, tau) - math.Pi
	if math.Abs(angle) <= half {
		return math.Abs(math.Hypot(x, y) - radius)
	}
	end := start
	if angle > 0 {
		end += half
	} else if angle < 0 {
		end -= half
	}
	return math.Hypot(x-math.Sin(end)*radius, y+math.Cos(end)*radius)
}
