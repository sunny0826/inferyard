package dots

import (
	"fmt"
	"math"
	"sync"
)

func (k *compileKit) forms(list []SceneForm) []formSampler {
	out := make([]formSampler, len(list))
	for i := range list {
		out[i] = k.form(list[i])
	}
	return out
}

func (k *compileKit) form(node SceneForm) formSampler {
	switch node.Form {
	case "circle":
		radius := k.optValue(node.Radius, 0.5)
		return func(c *SampleContext, x, y float64) float64 { return math.Hypot(x, y) - radius(c) }
	case "box":
		w, h, r := k.optValue(node.W, 0.5), k.optValue(node.H, 0.5), k.optValue(node.R, 0)
		return func(c *SampleContext, x, y float64) float64 { return SdBox(x, y, w(c), h(c), r(c)) }
	case "segment":
		x1, y1 := k.optValue(node.X1, 0), k.optValue(node.Y1, 0)
		x2, y2 := k.optValue(node.X2, 0), k.optValue(node.Y2, 0)
		w := k.optValue(node.Width, 0.1)
		return func(c *SampleContext, x, y float64) float64 {
			return SdSegment(x, y, Point{x1(c), y1(c)}, Point{x2(c), y2(c)}) - w(c)/2
		}
	case "polyline":
		w := k.optValue(node.Width, 0.2)
		upTo := k.optValue(node.UpTo, 1)
		pts := node.Points
		return func(c *SampleContext, x, y float64) float64 { return SdPolyline(x, y, pts, upTo(c)) - w(c)/2 }
	case "dot":
		radius := k.optValue(node.Radius, 0.1)
		at := k.optValue(node.At, 0)
		pts, closed, stretch := node.Points, node.Closed, node.Stretch
		return func(c *SampleContext, x, y float64) float64 {
			pt := PointAlong(pts, at(c), closed)
			sx, sy := pt[0], pt[1]
			if stretch {
				sx *= c.Width
				sy *= c.Height
			}
			return math.Hypot(x-sx, y-sy) - radius(c)
		}
	case "arc":
		radius, start := k.optValue(node.Radius, 0.5), k.optValue(node.Start, 0)
		sweep, width := k.optValue(node.Sweep, math.Pi), k.optValue(node.Width, 0.2)
		return func(c *SampleContext, x, y float64) float64 {
			return SdArc(x, y, radius(c), start(c), sweep(c)) - width(c)/2
		}
	case "polygon":
		sides := node.Sides
		radius := k.optValue(node.Radius, 0.5)
		return func(c *SampleContext, x, y float64) float64 { return SdPolygon(x, y, sides, radius(c)) }
	case "star":
		tips := node.Tips
		radius, depth := k.optValue(node.Radius, 0.5), k.optValue(node.Depth, 0.45)
		return func(c *SampleContext, x, y float64) float64 { return SdStar(x, y, tips, radius(c), depth(c)) }
	case "cross":
		size, width := k.optValue(node.Size, 0.5), k.optValue(node.Width, 0.2)
		return func(c *SampleContext, x, y float64) float64 {
			arm, half := size(c), width(c)/2
			return min(SdBox(x, y, arm, half, half), SdBox(x, y, half, arm, half))
		}
	case "union":
		list := k.forms(node.List)
		return func(c *SampleContext, x, y float64) float64 {
			d := math.Inf(1)
			for _, f := range list {
				d = min(d, f(c, x, y))
			}
			return d
		}
	case "smoothUnion":
		list := k.forms(node.List)
		soft := k.optValue(node.K, 0.2)
		return func(c *SampleContext, x, y float64) float64 {
			sk := soft(c)
			d := math.Inf(1)
			for _, f := range list {
				next := f(c, x, y)
				if math.IsInf(d, 1) {
					d = next
				} else {
					d = SmoothMin(d, next, sk)
				}
			}
			return d
		}
	case "subtract":
		a, b := k.form(*node.A), k.form(*node.B)
		return func(c *SampleContext, x, y float64) float64 { return max(a(c, x, y), -b(c, x, y)) }
	case "morph":
		a, b, blend := k.form(*node.A), k.form(*node.B), k.optValue(node.K, 0)
		return func(c *SampleContext, x, y float64) float64 { return Mix(a(c, x, y), b(c, x, y), blend(c)) }
	case "cycle":
		list := k.forms(node.List)
		hold := 0.45
		if node.Hold != nil {
			hold = *node.Hold
		}
		return func(c *SampleContext, x, y float64) float64 {
			if len(list) == 0 {
				return 1
			}
			stage := c.T * float64(len(list))
			from := int(math.Floor(stage))
			blend := easeInOut(SmoothStep(hold, 1, stage-float64(from)))
			a := list[((from%len(list))+len(list))%len(list)]
			b := list[(((from+1)%len(list))+len(list))%len(list)]
			return Mix(a(c, x, y), b(c, x, y), blend)
		}
	case "outline":
		of, w := k.form(*node.Of), k.optValue(node.Width, 0.1)
		return func(c *SampleContext, x, y float64) float64 { return math.Abs(of(c, x, y)) - w(c)/2 }
	case "place":
		of := k.form(*node.Of)
		px, py := k.optValue(node.X, 0), k.optValue(node.Y, 0)
		ang, sc := k.optValue(node.Angle, 0), k.optValue(node.Scale, 1)
		return func(c *SampleContext, x, y float64) float64 {
			s := sc(c)
			if s == 0 {
				s = 1
			}
			turn := ang(c)
			dx := (x - px(c)) / s
			dy := (y - py(c)) / s
			cosA, sinA := math.Cos(turn), math.Sin(turn)
			return of(c, dx*cosA+dy*sinA, -dx*sinA+dy*cosA) * s
		}
	case "repeat":
		of := k.form(*node.Of)
		count := node.Count
		return func(c *SampleContext, x, y float64) float64 {
			si, sc, ss := c.I, c.Count, c.Seed
			d := math.Inf(1)
			for copyIdx := 0; copyIdx < count; copyIdx++ {
				c.I = copyIdx
				c.Count = count
				c.Seed = Hash(float64(copyIdx + 1))
				d = min(d, of(c, x, y))
			}
			c.I, c.Count, c.Seed = si, sc, ss
			return d
		}
	default:
		return func(*SampleContext, float64, float64) float64 { return 1 }
	}
}

func atTime(c *SampleContext, t float64, sample Sampler) float64 {
	saved := c.T
	c.T = t
	v := sample(c)
	c.T = saved
	return v
}

func (k *compileKit) simField(kind SimulationKind, params SimulationParams) Sampler {
	var mu sync.RWMutex
	baked := map[string][]float32{}
	k.prepares = append(k.prepares, func(l *Lattice, frames int) {
		key := fmt.Sprintf("%s:%d", l.Key, frames)
		mu.RLock()
		_, ok := baked[key]
		mu.RUnlock()
		if ok {
			return
		}
		data := Simulate(kind, l, frames, params)
		mu.Lock()
		baked[key] = data
		mu.Unlock()
	})
	return func(c *SampleContext) float64 {
		if c.Lattice == nil || c.Frames <= 0 {
			return 0
		}
		key := fmt.Sprintf("%s:%d", c.Lattice.Key, c.Frames)
		mu.RLock()
		data := baked[key]
		mu.RUnlock()
		if len(data) == 0 {
			return 0
		}
		frame := int(math.Round(Wrap(c.T, 1)*float64(c.Frames))) % c.Frames
		idx := c.Index*c.Frames + frame
		if idx < 0 || idx >= len(data) {
			return 0
		}
		return float64(data[idx])
	}
}

func (k *compileKit) field(node SceneField) Sampler {
	switch node.Op {
	case "paint":
		form := k.form(*node.Form)
		light := k.optValue(node.Light, 1)
		glow := node.Glow
		bold := 0.25
		if node.Bold != nil {
			bold = *node.Bold
		}
		return func(c *SampleContext) float64 {
			d := form(c, c.U, c.V)/c.Unit - bold
			fill := Clamp01(0.5 - d)
			halo := 0.0
			if glow > 0 && d > 0 {
				halo = math.Exp(-d/glow) * 0.45
			}
			return max(fill, halo) * light(c)
		}
	case "light":
		val := k.optValue(node.Value, 0)
		return func(c *SampleContext) float64 { return Clamp01(val(c)) }
	case "trail":
		of := k.field(*node.Of)
		length := node.Length
		if length == 0 {
			length = 0.12
		}
		samples := max(1, node.Samples)
		return func(c *SampleContext) float64 {
			light := of(c)
			for step := 1; step <= samples; step++ {
				back := atTime(c, Wrap(c.T-(length*float64(step))/float64(samples), 1), of)
				decay := math.Pow(1-float64(step)/float64(samples+1), 1.6)
				light = max(light, back*decay)
			}
			return light
		}
	case "brightest":
		list := make([]Sampler, len(node.List))
		for i := range node.List {
			list[i] = k.field(node.List[i])
		}
		return foldSamplers(list, 0, math.Max)
	case "sum":
		list := make([]Sampler, len(node.List))
		for i := range node.List {
			list[i] = k.field(node.List[i])
		}
		total := foldSamplers(list, 0, func(a, b float64) float64 { return a + b })
		return func(c *SampleContext) float64 { return Clamp01(total(c)) }
	case "gain":
		of, by := k.field(*node.Of), k.optValue(node.By, 1)
		return func(c *SampleContext) float64 { return Clamp01(of(c) * by(c)) }
	case "fit":
		of := k.field(*node.Of)
		return func(c *SampleContext) float64 {
			scale := min(c.Width, c.Height)
			if scale == 0 {
				scale = 1
			}
			su, sv, sunit, sw, sh := c.U, c.V, c.Unit, c.Width, c.Height
			c.U /= scale
			c.V /= scale
			c.Unit /= scale
			c.Width /= scale
			c.Height /= scale
			v := of(c)
			c.U, c.V, c.Unit, c.Width, c.Height = su, sv, sunit, sw, sh
			return v
		}
	case "time":
		of := k.field(*node.Of)
		spd, off := k.optValue(node.Speed, 1), k.optValue(node.Offset, 0)
		return func(c *SampleContext) float64 { return atTime(c, Wrap(c.T*spd(c)+off(c), 1), of) }
	case "sequence":
		list := make([]Sampler, len(node.List))
		for i := range node.List {
			list[i] = k.field(node.List[i])
		}
		blend := 0.15
		if node.Blend != nil {
			blend = *node.Blend
		}
		return func(c *SampleContext) float64 {
			if len(list) == 0 {
				return 0
			}
			stage := Wrap(c.T, 1) * float64(len(list))
			from := int(math.Floor(stage)) % len(list)
			local := stage - math.Floor(stage)
			now := atTime(c, local, list[from])
			if blend <= 0 || local < 1-blend {
				return now
			}
			next := atTime(c, 0, list[(from+1)%len(list)])
			return Mix(now, next, SmoothStep(1-blend, 1, local))
		}
	case "particles":
		pxFn, pyFn := k.optValue(node.X, 0), k.optValue(node.Y, 0)
		szFn, lFn := k.optValue(node.Size, 0.1), k.optValue(node.Light, 1)
		count := node.Count
		return func(c *SampleContext) float64 {
			si, sc, ss := c.I, c.Count, c.Seed
			total := 0.0
			for copyIdx := 0; copyIdx < count; copyIdx++ {
				c.I = copyIdx
				c.Count = count
				c.Seed = Hash(float64(copyIdx + 1))
				d := (math.Hypot(c.U-pxFn(c), c.V-pyFn(c)) - szFn(c)) / c.Unit
				total = max(total, Clamp01(0.5-d)*lFn(c))
			}
			c.I, c.Count, c.Seed = si, sc, ss
			return total
		}
	case "sparkle":
		density := node.Density
		if density == 0 {
			density = 0.15
		}
		speed := max(1, int(math.Round(node.Rate)))
		if node.Rate == 0 {
			speed = 2
		}
		return func(c *SampleContext) float64 {
			beat := c.T*float64(speed) + Hash(float64(c.Index+7))
			round := math.Floor(beat)
			if Hash(float64(c.Index*3)+Wrap(round, float64(speed))) < density {
				s := math.Sin((beat - round) * math.Pi)
				return s * s
			}
			return 0
		}
	case "text":
		return k.textField(node)
	case "life":
		return k.simField(SimLife, node.Sim)
	case "sand":
		return k.simField(SimSand, node.Sim)
	case "flock":
		return k.simField(SimFlock, node.Sim)
	case "reaction":
		return k.simField(SimReaction, node.Sim)
	default:
		return func(*SampleContext) float64 { return 0 }
	}
}

func (k *compileKit) textField(node SceneField) Sampler {
	font := FontOf(node.Font)
	chars := []rune(node.Text)
	advance := font.Width + 1
	span := max(0, len(chars)*advance-1)
	xFn, yFn := k.optValue(node.X, 0), k.optValue(node.Y, 0)
	scroll := node.Scroll
	litAt := func(gx, gy int) float64 {
		if gx < 0 || gy < 0 || gy >= font.Height || gx >= span {
			return 0
		}
		charIdx := gx / advance
		if charIdx < 0 || charIdx >= len(chars) {
			return 0
		}
		glyph := GlyphOf(font, chars[charIdx])
		col := gx % advance
		if col >= len(glyph[gy]) || glyph[gy][col] != '1' {
			return 0
		}
		return 1
	}
	return func(c *SampleContext) float64 {
		cols, rows := 1, 1
		if c.Lattice != nil {
			cols, rows = c.Lattice.Cols, c.Lattice.Rows
		}
		left := float64(cols-span) / 2
		if scroll > 0 {
			left = float64(cols) - Wrap(c.T*scroll, 1)*float64(span+cols)
		}
		gx := float64(c.Col) - left - xFn(c)
		gy := int(math.Round(float64(c.Row) - float64(rows-font.Height)/2 - yFn(c)))
		base := int(math.Floor(gx))
		return Mix(litAt(base, gy), litAt(base+1, gy), gx-float64(base))
	}
}
