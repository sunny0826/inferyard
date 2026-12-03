package dots

import (
	"math"
	"testing"
)

func TestAllLatticesAndSizing(t *testing.T) {
	if len(AllLattices) != 7 {
		t.Fatalf("expected 7 lattices, got %d", len(AllLattices))
	}
	for _, name := range AllLattices {
		l := LatticeFor(name, 7)
		if l.Count <= 0 {
			t.Fatalf("lattice %s produced 0 dots", name)
		}
		if len(l.Xs) != l.Count || len(l.Ys) != l.Count || len(l.Us) != l.Count || len(l.Vs) != l.Count {
			t.Fatalf("lattice %s array length mismatch", name)
		}
		box := BoxOf(l, 24)
		if box.Width <= 0 || math.Abs(box.Height-24) > 1e-6 {
			t.Fatalf("lattice %s unexpected box %+v", name, box)
		}
		for i := 0; i < l.Count; i++ {
			x, y := PlaceOf(l, i)
			if x < 0 || x > 1 || y < 0 || y > 1 {
				t.Fatalf("lattice %s dot %d out of normalized bounds: (%v, %v)", name, i, x, y)
			}
		}
	}
	if d := DensityFor(12, 9); d != 3 {
		t.Fatalf("DensityFor(12, 9) = %d, want 3", d)
	}
	if d := DensityFor(28, 9); d != 7 {
		t.Fatalf("DensityFor(28, 9) = %d, want 7", d)
	}
	if d := DensityFor(64, 9); d != 9 {
		t.Fatalf("DensityFor(64, 9) = %d, want 9", d)
	}
}

func TestAllDotShapesLookup(t *testing.T) {
	if len(AllDotShapes) != 9 {
		t.Fatalf("expected 9 dot shapes, got %d", len(AllDotShapes))
	}
	for _, shape := range AllDotShapes {
		got, spec := LookupDot(shape)
		if got != shape {
			t.Fatalf("LookupDot(%s) returned %s", shape, got)
		}
		if spec.Fill <= 0 || spec.Fill > 1 {
			t.Fatalf("LookupDot(%s) fill out of range: %v", shape, spec.Fill)
		}
		if spec.Form.Kind == DotFormPolygon && len(spec.Form.Points) < 3 {
			t.Fatalf("polygon dot %s has too few points", shape)
		}
	}
	got, _ := LookupDot("unknown-shape")
	if got != DotRound {
		t.Fatalf("unknown dot shape should fall back to round, got %s", got)
	}
}

func TestAll34PatternsBakeAndIlluminate(t *testing.T) {
	if len(AllPatterns) != 34 {
		t.Fatalf("expected 34 built-in patterns, got %d", len(AllPatterns))
	}
	lat := LatticeFor(LatticeCircle, 7)
	for _, name := range AllPatterns {
		p := PatternOf(name)
		if p.DurationMs <= 0 {
			t.Fatalf("pattern %s has invalid duration %v", name, p.DurationMs)
		}
		tr := BakeTrack(p, lat)
		if tr.Frames < 2 {
			t.Fatalf("pattern %s baked too few frames: %d", name, tr.Frames)
		}
		// Check that at least one dot lights up across sampled times (at input=0.75 for input-driven patterns).
		input := 0.0
		if tr.Steps > 1 {
			input = 0.75
		}
		maxLight := 0.0
		for _, sampleT := range []float64{0.0, 0.25, 0.5, 0.75, 1.0} {
			for dot := 0; dot < lat.Count; dot++ {
				if v := LevelAt(tr, dot, sampleT, input); v > maxLight {
					maxLight = v
				}
			}
		}
		if maxLight < 0.2 {
			t.Fatalf("pattern %s never illuminated meaningfully (max=%v)", name, maxLight)
		}
	}

	// Verify outcome semantics and unknown pattern fallback.
	if PatternOf(PatternCheck).Outcome != OutcomeSuccess || !PatternOf(PatternCheck).Once {
		t.Fatalf("check pattern must be once+success")
	}
	if PatternOf(PatternCross).Outcome != OutcomeFailure || !PatternOf(PatternCross).Once {
		t.Fatalf("cross pattern must be once+failure")
	}
	if PatternOf("does-not-exist").Key != "orbit" {
		t.Fatalf("unknown pattern must fall back to orbit")
	}
}

func TestProgressPatternsRespondToInput(t *testing.T) {
	bar := LatticeFor(LatticeBar, 5)
	prog := BakeTrack(PatternOf(PatternProgress), bar)
	sumAt := func(tr *Track, input float64) float64 {
		total := 0.0
		for i := 0; i < tr.Lattice.Count; i++ {
			total += LevelAt(tr, i, 0.2, input)
		}
		return total
	}
	low, mid, high := sumAt(prog, 0.05), sumAt(prog, 0.5), sumAt(prog, 0.95)
	if !(low < mid && mid < high) {
		t.Fatalf("progress light sum should increase with input: low=%v mid=%v high=%v", low, mid, high)
	}

	circle := LatticeFor(LatticeCircle, 7)
	ring := BakeTrack(PatternOf(PatternProgressRing), circle)
	rLow, rMid, rHigh := sumAt(ring, 0.1), sumAt(ring, 0.5), sumAt(ring, 0.95)
	if !(rLow < rMid && rMid < rHigh) {
		t.Fatalf("progressRing light sum should increase with input: low=%v mid=%v high=%v", rLow, rMid, rHigh)
	}
}

func TestAllMorphsSameAndDifferentLattice(t *testing.T) {
	if len(AllMorphs) != 6 {
		t.Fatalf("expected 6 morph kinds, got %d", len(AllMorphs))
	}
	c7 := LatticeFor(LatticeCircle, 7)
	s7 := LatticeFor(LatticeSquare, 7)
	spin := BakeTrack(PatternOf(PatternSpinner), c7)
	chk := BakeTrack(PatternOf(PatternCheck), c7)
	orbSq := BakeTrack(PatternOf(PatternOrbit), s7)

	for _, kind := range AllMorphs {
		tr := MorphTrack(
			Showing{Track: spin},
			chk,
			MorphOptions{NowMs: 420, Speed: 1, Kind: kind, DurationMs: DefaultMorphDurationMs},
		)
		if !tr.Once || tr.Frames < 2 || len(tr.Hue) != c7.Count*tr.Frames {
			t.Fatalf("morph %s produced invalid track: %+v", kind, tr)
		}
		// Final frame should converge to check's final frame with hue == 1.
		for dot := 0; dot < c7.Count; dot++ {
			got := LevelAt(tr, dot, 1.0, 0)
			want := LevelAt(chk, dot, 1.0, 0)
			if math.Abs(got-want) > 0.06 {
				t.Fatalf("morph %s dot %d end light=%v want=%v", kind, dot, got, want)
			}
			hue := ValueAt(tr, ChannelHue, dot, 1.0, 0)
			if hue < 0.95 {
				t.Fatalf("morph %s dot %d end hue=%v, want ~1", kind, dot, hue)
			}
		}

		// Cross-lattice morph should never panic.
		cross := MorphTrack(
			Showing{Track: spin},
			orbSq,
			MorphOptions{NowMs: 420, Speed: 1, Kind: kind, DurationMs: DefaultMorphDurationMs},
		)
		if cross.Lattice.Key != s7.Key || cross.Frames < 2 {
			t.Fatalf("cross-lattice morph %s failed", kind)
		}
	}
}

func TestBakeTrackCaching(t *testing.T) {
	l := LatticeFor(LatticeCircle, 5)
	a := BakeTrack(PatternOf(PatternRadar), l)
	b := BakeTrack(PatternOf(PatternRadar), l)
	if a != b {
		t.Fatalf("expected BakeTrack to return cached *Track pointer")
	}
}
