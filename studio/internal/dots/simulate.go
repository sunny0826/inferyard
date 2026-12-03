package dots

import "math"

// SimulationKind identifies one of the 4 generative simulation fields.
type SimulationKind string

const (
	SimLife     SimulationKind = "life"
	SimSand     SimulationKind = "sand"
	SimFlock    SimulationKind = "flock"
	SimReaction SimulationKind = "reaction"
)

// SimulationParams holds optional parameters for simulation fields.
type SimulationParams struct {
	Seed    *float64
	Density *float64
	Steps   *int
	Rate    *float64
	Count   *int
	Feed    *float64
	Kill    *float64
}

type simBoard struct {
	cols, rows, cells, frames, total int
	seed                             float64
	light                            []float32
}

const joinShare = 0.25

func simRand(seed float64, n int) float64 {
	return Hash(float64(n)*1.618034 + seed*1013.7)
}

func simWhole(p *int, fallback, least int) int {
	if p == nil {
		return max(least, fallback)
	}
	return max(least, *p)
}

func simRatio(p *float64, fallback float64) float64 {
	if p == nil || math.IsNaN(*p) || math.IsInf(*p, 0) {
		return fallback
	}
	return *p
}

func lifeStep(boards []uint8, from, to, cols, rows int) {
	for y := 0; y < rows; y++ {
		up := ((y + rows - 1) % rows) * cols
		mid := y * cols
		down := ((y + 1) % rows) * cols
		for x := 0; x < cols; x++ {
			left := (x + cols - 1) % cols
			right := (x + 1) % cols
			near := int(boards[from+up+left]) + int(boards[from+up+x]) + int(boards[from+up+right]) +
				int(boards[from+mid+left]) + int(boards[from+mid+right]) +
				int(boards[from+down+left]) + int(boards[from+down+x]) + int(boards[from+down+right])
			alive := boards[from+mid+x] == 1
			if near == 3 || (alive && near == 2) {
				boards[to+mid+x] = 1
			} else {
				boards[to+mid+x] = 0
			}
		}
	}
}

func sameBoard(boards []uint8, a, b, cells int) bool {
	for c := 0; c < cells; c++ {
		if boards[a+c] != boards[b+c] {
			return false
		}
	}
	return true
}

func lifeLight(b *simBoard, params SimulationParams) {
	density := Clamp01(simRatio(params.Density, 0.35))
	steps := simWhole(params.Steps, 12, 1)
	perGen := float64(b.frames) / float64(steps)
	gens := int(math.Ceil(float64(b.total)/perGen)) + 2
	boards := make([]uint8, b.cells*gens)
	for c := 0; c < b.cells; c++ {
		if simRand(b.seed, c) < density {
			boards[c] = 1
		}
	}
	fewest := max(3, int(math.Round(float64(b.cells)*0.04)))
	for g := 1; g < gens; g++ {
		to := g * b.cells
		lifeStep(boards, to-b.cells, to, b.cols, b.rows)
		alive := 0
		for c := 0; c < b.cells; c++ {
			alive += int(boards[to+c])
		}
		still := sameBoard(boards, to, to-b.cells, b.cells)
		blinks := g >= 2 && sameBoard(boards, to, to-b.cells*2, b.cells)
		if alive < fewest || still || blinks {
			for c := 0; c < b.cells; c++ {
				if simRand(b.seed, g*7919+c) < density*0.4 {
					boards[to+c] = 1
				}
			}
		}
	}
	for f := 0; f < b.total; f++ {
		at := float64(f) / perGen
		g := int(math.Floor(at))
		k := SmoothStep(0, 1, at-float64(g))
		from := g * b.cells
		out := f * b.cells
		for c := 0; c < b.cells; c++ {
			b.light[out+c] = float32(Mix(float64(boards[from+c]), float64(boards[from+b.cells+c]), k))
		}
	}
}

const (
	sandPour  = 0.55
	sandDrain = 0.68
	sandTrail = 0.45
	sandTick  = 2
)

func sandSlide(sand []uint8, cols, here, x, side int) bool {
	to := here + cols + side
	if x+side < 0 || x+side >= cols || sand[to] != 0 {
		return false
	}
	sand[here] = 0
	sand[to] = 1
	return true
}

func sandStep(sand []uint8, cols, rows, tick int) {
	flip := tick%2 == 1
	for y := rows - 2; y >= 0; y-- {
		for i := 0; i < cols; i++ {
			x := i
			if flip {
				x = cols - 1 - i
			}
			here := y*cols + x
			if sand[here] != 1 {
				continue
			}
			below := here + cols
			if sand[below] == 0 {
				sand[here] = 0
				sand[below] = 1
				continue
			}
			side := -1
			if (x+y+tick)%2 == 0 {
				side = 1
			}
			if !sandSlide(sand, cols, here, x, side) {
				sandSlide(sand, cols, here, x, -side)
			}
		}
	}
}

func sandLight(b *simBoard, params SimulationParams) {
	rate := max(0.0, simRatio(params.Rate, 0.5))
	pour := max(1, int(math.Round(float64(b.frames)*sandPour)))
	drain := int(math.Round(float64(b.frames) * sandDrain))
	chance := Clamp01((rate * float64(b.rows) * sandTick) / float64(pour))
	sand := make([]uint8, b.cells)
	past := make([]uint8, b.cells)
	floor := (b.rows - 1) * b.cols
	for f := 0; f < b.total; f++ {
		sub := f % sandTick
		if sub == 0 {
			copy(past, sand)
			phase := f % b.frames
			if phase >= drain {
				clear(sand[floor:])
			}
			sandStep(sand, b.cols, b.rows, f/sandTick)
			if phase < pour {
				for x := 0; x < b.cols; x++ {
					if sand[x] == 0 && simRand(b.seed, f*b.cols+x) < chance {
						sand[x] = 1
					}
				}
			}
		}
		k := float64(sub+1) / sandTick
		out := f * b.cells
		for c := 0; c < b.cells; c++ {
			before := 0.0
			if f > 0 {
				before = float64(b.light[out-b.cells+c]) * sandTrail
			}
			b.light[out+c] = float32(max(Mix(float64(past[c]), float64(sand[c]), k), before))
		}
	}
}

type flockState struct {
	count              int
	px, py, vx, vy     []float64
	spanU, spanV, unit float64
}

func wrapOffset(delta, span float64) float64 {
	return delta - span*math.Round(delta/span)
}

const (
	boidSee      = 4.0
	boidAvoid    = 1.6
	boidFastest  = 0.3
	boidSlowest  = 0.14
	boidAlign    = 0.06
	boidCohere   = 0.01
	boidSeparate = 0.05
	boidWander   = 0.025
	flockWarm    = 60
	boidRadius   = 0.8
	boidEdge     = 0.5
	flockTrail   = 0.6
)

func flockStep(fl *flockState, seed float64, tick int) {
	see := boidSee * fl.unit
	avoid := boidAvoid * fl.unit
	for i := 0; i < fl.count; i++ {
		x, y := fl.px[i], fl.py[i]
		near := 0
		var alignX, alignY, centerX, centerY, awayX, awayY float64
		for j := 0; j < fl.count; j++ {
			if j == i {
				continue
			}
			dx := wrapOffset(fl.px[j]-x, fl.spanU)
			dy := wrapOffset(fl.py[j]-y, fl.spanV)
			d := math.Hypot(dx, dy)
			if d < see {
				near++
				alignX += fl.vx[j]
				alignY += fl.vy[j]
				centerX += dx
				centerY += dy
			}
			if d < avoid && d > 0 {
				push := (avoid - d) / (avoid * d)
				awayX -= dx * push
				awayY -= dy * push
			}
		}
		ax := awayX * boidSeparate * fl.unit
		ay := awayY * boidSeparate * fl.unit
		if near > 0 {
			fn := float64(near)
			ax += (alignX/fn-fl.vx[i])*boidAlign + (centerX/fn)*boidCohere
			ay += (alignY/fn-fl.vy[i])*boidAlign + (centerY/fn)*boidCohere
		}
		turn := (simRand(seed, tick*97+i) - 0.5) * math.Pi * 2
		ax += math.Cos(turn) * boidWander * fl.unit
		ay += math.Sin(turn) * boidWander * fl.unit
		nx, ny := fl.vx[i]+ax, fl.vy[i]+ay
		spd := math.Hypot(nx, ny)
		if spd == 0 {
			spd = 1
		}
		fit := min(boidFastest*fl.unit, max(boidSlowest*fl.unit, spd)) / spd
		fl.vx[i] = nx * fit
		fl.vy[i] = ny * fit
	}
	for i := 0; i < fl.count; i++ {
		fl.px[i] = Wrap(fl.px[i]+fl.vx[i]+fl.spanU/2, fl.spanU) - fl.spanU/2
		fl.py[i] = Wrap(fl.py[i]+fl.vy[i]+fl.spanV/2, fl.spanV) - fl.spanV/2
	}
}

func flockLight(b *simBoard, l *Lattice, params SimulationParams) {
	count := simWhole(params.Count, 6, 1)
	fl := &flockState{
		count: count,
		px:    make([]float64, count),
		py:    make([]float64, count),
		vx:    make([]float64, count),
		vy:    make([]float64, count),
		spanU: l.Width*2 + l.Unit,
		spanV: l.Height*2 + l.Unit*l.RowStep,
		unit:  l.Unit,
	}
	for i := 0; i < count; i++ {
		fl.px[i] = (simRand(b.seed, i*4) - 0.5) * fl.spanU
		fl.py[i] = (simRand(b.seed, i*4+1) - 0.5) * fl.spanV
		angle := simRand(b.seed, i*4+2) * math.Pi * 2
		fl.vx[i] = math.Cos(angle) * boidFastest * l.Unit
		fl.vy[i] = math.Sin(angle) * boidFastest * l.Unit
	}
	for tick := 0; tick < flockWarm; tick++ {
		flockStep(fl, b.seed, tick-flockWarm)
	}
	inner := (boidRadius - boidEdge) * l.Unit
	outer := (boidRadius + boidEdge) * l.Unit
	for f := 0; f < b.total; f++ {
		flockStep(fl, b.seed, f)
		out := f * b.cells
		for dot := 0; dot < l.Count; dot++ {
			c := int(l.Ys[dot])*b.cols + int(l.Xs[dot])
			u, v := float64(l.Us[dot]), float64(l.Vs[dot])
			lit := 0.0
			if f > 0 {
				lit = float64(b.light[out-b.cells+c]) * flockTrail
			}
			for i := 0; i < count; i++ {
				dx := wrapOffset(u-fl.px[i], fl.spanU)
				dy := wrapOffset(v-fl.py[i], fl.spanV)
				lit = max(lit, 1-SmoothStep(inner, outer, math.Hypot(dx, dy)))
			}
			b.light[out+c] = float32(lit)
		}
	}
}

// Simulate runs a deterministic simulation and returns a seamless [dot*frames+frame] light buffer.
func Simulate(kind SimulationKind, l *Lattice, frames int, params SimulationParams) []float32 {
	loop := max(1, frames)
	join := max(1, int(math.Round(float64(loop)*joinShare)))
	cells := l.Cols * l.Rows
	board := &simBoard{
		cols:   l.Cols,
		rows:   l.Rows,
		cells:  cells,
		frames: loop,
		total:  loop + join,
		seed:   simRatio(params.Seed, 1),
		light:  make([]float32, cells*(loop+join)),
	}
	switch kind {
	case SimLife:
		lifeLight(board, params)
	case SimSand:
		sandLight(board, params)
	case SimFlock:
		flockLight(board, l, params)
	default:
		reactionLight(board, params)
	}
	data := make([]float32, l.Count*loop)
	for dot := 0; dot < l.Count; dot++ {
		c := int(l.Ys[dot])*l.Cols + int(l.Xs[dot])
		row := dot * loop
		for f := 0; f < loop; f++ {
			head := float64(board.light[f*cells+c])
			if f < join {
				tail := float64(board.light[(loop+f)*cells+c])
				data[row+f] = float32(Clamp01(Mix(tail, head, SmoothStep(0, 1, float64(f+1)/float64(join+1)))))
			} else {
				data[row+f] = float32(Clamp01(head))
			}
		}
	}
	return data
}
