package dots

import "math"

const (
	reactionScale = 3
	reactionWarm  = 250
	reactionDrops = 3
	eraserRadius  = 2.2
	eraserSpeed   = 0.12
	eraserBite    = 0.25
	lightBins     = 256
	lightLowQ     = 0.35
	lightHighQ    = 0.985
)

type reactionState struct {
	cols, rows         int
	a, b, nextA, nextB []float32
	left, right        []int
	up, down           []int
	feed, kill         float64
}

func reactionStep(st *reactionState) {
	for y := 0; y < st.rows; y++ {
		up, mid, down := st.up[y], y*st.cols, st.down[y]
		for x := 0; x < st.cols; x++ {
			l, r := st.left[x], st.right[x]
			ca, cb := float64(st.a[mid+x]), float64(st.b[mid+x])
			lapA := (float64(st.a[up+x])+float64(st.a[down+x])+float64(st.a[mid+l])+float64(st.a[mid+r]))*0.2 +
				(float64(st.a[up+l])+float64(st.a[up+r])+float64(st.a[down+l])+float64(st.a[down+r]))*0.05 - ca
			lapB := (float64(st.b[up+x])+float64(st.b[down+x])+float64(st.b[mid+l])+float64(st.b[mid+r]))*0.2 +
				(float64(st.b[up+l])+float64(st.b[up+r])+float64(st.b[down+l])+float64(st.b[down+r]))*0.05 - cb
			react := ca * cb * cb
			st.nextA[mid+x] = float32(Clamp01(ca + lapA - react + st.feed*(1-ca)))
			st.nextB[mid+x] = float32(Clamp01(cb + lapB*0.5 + react - (st.kill+st.feed)*cb))
		}
	}
	st.a, st.nextA = st.nextA, st.a
	st.b, st.nextB = st.nextB, st.b
}

func reactionDrop(st *reactionState, seed float64, n, size int) {
	x0 := int(math.Floor(simRand(seed, n*2) * float64(st.cols)))
	y0 := int(math.Floor(simRand(seed, n*2+1) * float64(st.rows)))
	for y := 0; y < size; y++ {
		for x := 0; x < size; x++ {
			at := ((y0+y)%st.rows)*st.cols + ((x0 + x) % st.cols)
			st.a[at] = 0
			st.b[at] = 1
		}
	}
}

func reactionErase(st *reactionState, cx, cy, radius float64) {
	reach := int(math.Ceil(radius))
	fx, fy := int(math.Floor(cx)), int(math.Floor(cy))
	for dy := -reach; dy <= reach; dy++ {
		for dx := -reach; dx <= reach; dx++ {
			x, y := fx+dx, fy+dy
			fall := 1 - SmoothStep(radius*0.5, radius, math.Hypot(float64(x)-cx, float64(y)-cy))
			if fall <= 0 {
				continue
			}
			wy := ((y % st.rows) + st.rows) % st.rows
			wx := ((x % st.cols) + st.cols) % st.cols
			at := wy*st.cols + wx
			k := eraserBite * fall
			st.b[at] = float32(float64(st.b[at]) * (1 - k))
			st.a[at] = float32(Mix(float64(st.a[at]), 1, k))
		}
	}
}

func simNeighbors(size, step, stride int) []int {
	tbl := make([]int, size)
	for i := 0; i < size; i++ {
		tbl[i] = ((i + step + size) % size) * stride
	}
	return tbl
}

func stretchLight(light []float32, low, high float64) {
	span := high - low
	if span == 0 {
		span = 1
	}
	var bins [lightBins]uint32
	for _, v := range light {
		bin := int(math.Floor(((float64(v) - low) / span) * (lightBins - 1)))
		bin = max(0, min(lightBins-1, bin))
		bins[bin]++
	}
	seen := 0.0
	from, to := -1, lightBins-1
	total := float64(len(light))
	for bin := 0; bin < lightBins; bin++ {
		seen += float64(bins[bin])
		if from < 0 && seen >= total*lightLowQ {
			from = bin
		}
		if seen >= total*lightHighQ {
			to = bin
			break
		}
	}
	lo := low + (float64(max(from, 0))/(lightBins-1))*span
	hi := max(low+(float64(to)/(lightBins-1))*span, lo+span*0.05)
	for i, v := range light {
		light[i] = float32(SmoothStep(lo, hi, float64(v)))
	}
}

func reactionLight(b *simBoard, params SimulationParams) {
	steps := simWhole(params.Steps, 8, 1)
	w, h := b.cols*reactionScale, b.rows*reactionScale
	places := w * h
	a := make([]float32, places)
	for i := range a {
		a[i] = 1
	}
	st := &reactionState{
		cols: w, rows: h,
		a: a, b: make([]float32, places),
		nextA: make([]float32, places), nextB: make([]float32, places),
		left: simNeighbors(w, -1, 1), right: simNeighbors(w, 1, 1),
		up: simNeighbors(h, -1, w), down: simNeighbors(h, 1, w),
		feed: simRatio(params.Feed, 0.037),
		kill: simRatio(params.Kill, 0.06),
	}
	for n := 0; n < reactionDrops; n++ {
		reactionDrop(st, b.seed, n, 3)
	}
	for i := 0; i < reactionWarm; i++ {
		reactionStep(st)
	}
	heading := simRand(b.seed, reactionDrops*2+1) * math.Pi * 2
	speed := eraserSpeed * reactionScale
	startX := simRand(b.seed, reactionDrops*2+2) * float64(w)
	startY := simRand(b.seed, reactionDrops*2+3) * float64(h)
	share := 1.0 / (reactionScale * reactionScale)
	low, high, alive := 1.0, 0.0, 1.0
	for f := 0; f < b.total; f++ {
		cx := startX + math.Cos(heading)*speed*float64(f)
		cy := startY + math.Sin(heading)*speed*float64(f)
		if alive < 0.01 {
			reactionDrop(st, b.seed, reactionDrops+f, reactionScale*2)
		}
		reactionErase(st, Wrap(cx, float64(w)), Wrap(cy, float64(h)), eraserRadius*reactionScale)
		for i := 0; i < steps; i++ {
			reactionStep(st)
		}
		alive = 0
		out := f * b.cells
		for y := 0; y < b.rows; y++ {
			for x := 0; x < b.cols; x++ {
				sum := 0.0
				for sy := 0; sy < reactionScale; sy++ {
					row := (y*reactionScale+sy)*w + x*reactionScale
					for sx := 0; sx < reactionScale; sx++ {
						sum += float64(st.b[row+sx])
					}
				}
				mean := sum * share
				b.light[out+y*b.cols+x] = float32(mean)
				alive = max(alive, mean)
				low = min(low, mean)
				high = max(high, mean)
			}
		}
	}
	stretchLight(b.light, low, high)
}
