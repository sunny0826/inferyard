package dots

import (
	"bytes"
	"math"
	"testing"
)

func TestAllLatticesAndSizing(t *testing.T) {
	if len(AllLattices) != 6 {
		t.Fatalf("expected 6 lattices, got %d", len(AllLattices))
	}
	for _, name := range AllLattices {
		l := LatticeFor(name, 7)
		if l.Count <= 0 || len(l.Xs) != l.Count || len(l.Us) != l.Count || len(l.Vs) != l.Count {
			t.Fatalf("lattice %s invalid counts: %d", name, l.Count)
		}
		if box := BoxOf(l, 24); box.Width <= 0 || math.Abs(box.Height-24) > 1e-6 {
			t.Fatalf("lattice %s unexpected box %+v", name, box)
		}
		for i := 0; i < l.Count; i++ {
			if x, y := PlaceOf(l, i); x < 0 || x > 1 || y < 0 || y > 1 {
				t.Fatalf("lattice %s dot %d out of bounds: (%v, %v)", name, i, x, y)
			}
		}
	}
	if LatticeOf(LatticeSpec{Cols: 5, Rows: 5, Mask: MaskCircle}) != LatticeFor(LatticeCircle, 5) {
		t.Fatal("expected LatticeOf to reuse cached *Lattice")
	}
	if l := LatticeOf(LatticeSpec{Cols: 0, Rows: 0, Mask: "invalid"}); l.Count != 1 {
		t.Fatalf("expected clamped 1x1 lattice for invalid spec, got %d", l.Count)
	}
	for _, tc := range [][3]int{{12, 9, 3}, {28, 9, 7}, {64, 9, 9}, {64, 8, 7}} {
		if got := DensityFor(float64(tc[0]), tc[1]); got != tc[2] {
			t.Fatalf("DensityFor(%d, %d) = %d, want %d", tc[0], tc[1], got, tc[2])
		}
	}
}

func TestAllDotShapesAndLighting(t *testing.T) {
	if len(AllDotShapes) != 9 {
		t.Fatalf("expected 9 dot shapes, got %d", len(AllDotShapes))
	}
	for _, shape := range AllDotShapes {
		got, spec := LookupDot(shape)
		if got != shape || spec.Fill <= 0 || spec.Fill > 1 {
			t.Fatalf("LookupDot(%s) = (%s, %+v)", shape, got, spec)
		}
		if spec.Form.Kind == DotFormPolygon && len(spec.Form.Points) < 3 {
			t.Fatalf("polygon dot %s has too few points", shape)
		}
	}
	if got, _ := LookupDot("unknown-shape"); got != DotRound {
		t.Fatalf("unknown dot shape fell back to %s, want round", got)
	}
	if FloorOf(4, false) >= FloorOf(6, false) || FloorOf(4, true) >= FloorOf(6, true) {
		t.Fatal("expected smaller pitch to use dimmer floor")
	}
	if CoreOf(0.5) != 0 || math.Abs(CoreOf(1.0)-1.0) > 1e-9 {
		t.Fatalf("unexpected CoreOf bounds: %v, %v", CoreOf(0.5), CoreOf(1.0))
	}
}

func TestActivePatternsBakeDeterminismAndBounds(t *testing.T) {
	if len(AllPatterns) != 15 {
		t.Fatalf("expected 15 built-in patterns, got %d", len(AllPatterns))
	}
	lat := LatticeFor(LatticeCircle, 7)
	for _, name := range AllPatterns {
		p := PatternOf(name)
		tr := BakeTrack(p, lat)
		if again := bakeTrack(p, lat); !bytes.Equal(tr.Light, again.Light) || !bytes.Equal(tr.Tint, again.Tint) {
			t.Fatalf("pattern %s baking is not deterministic", name)
		}
		if p.DurationMs <= 0 || tr.Frames < 2 {
			t.Fatalf("pattern %s invalid duration/frames: %v/%d", name, p.DurationMs, tr.Frames)
		}
		input := 0.0
		if tr.Steps > 1 {
			input = 0.75
		}
		maxLight := 0.0
		for _, sampleT := range []float64{0.0, 0.25, 0.5, 0.75, 1.0} {
			for dot := 0; dot < lat.Count; dot++ {
				v := LevelAt(tr, dot, sampleT, input)
				if v < 0 || v > 1 {
					t.Fatalf("pattern %s out of [0,1] bounds: %v", name, v)
				}
				maxLight = max(maxLight, v)
			}
		}
		if maxLight < 0.2 {
			t.Fatalf("pattern %s never illuminated meaningfully (max=%v)", name, maxLight)
		}
	}
	if len(BakeTrack(PatternOf(PatternSpectrum), lat).Tint) == 0 {
		t.Fatal("expected spectrum pattern to bake Tint channel")
	}
	if PatternOf(PatternCheck).Outcome != OutcomeSuccess || !PatternOf(PatternCheck).Once {
		t.Fatal("check pattern must be once+success")
	}
	if PatternOf(PatternCross).Outcome != OutcomeFailure || !PatternOf(PatternCross).Once {
		t.Fatal("cross pattern must be once+failure")
	}
	if PatternOf("does-not-exist").Key != "orbit" || BakeTrack(nil, lat) != BakeTrack(PatternOf(PatternOrbit), lat) {
		t.Fatal("unknown/nil pattern must fall back to orbit")
	}
	if dark := DarkTrack(lat, 0); dark.DurationMs <= 0 || LevelAt(dark, 0, 0.5, 0) != 0 {
		t.Fatalf("unexpected DarkTrack: %+v", dark)
	}
}

func TestProgressPatternsRespondToInput(t *testing.T) {
	sumAt := func(tr *Track, input float64) float64 {
		total := 0.0
		for i := 0; i < tr.Lattice.Count; i++ {
			total += LevelAt(tr, i, 0.2, input)
		}
		return total
	}
	prog := BakeTrack(PatternOf(PatternProgress), LatticeFor(LatticeBar, 5))
	if lo, mid, hi := sumAt(prog, 0.05), sumAt(prog, 0.5), sumAt(prog, 0.95); !(lo < mid && mid < hi) {
		t.Fatalf("progress light sum should increase with input: %v, %v, %v", lo, mid, hi)
	}
	ring := BakeTrack(PatternOf(PatternProgressRing), LatticeFor(LatticeCircle, 7))
	if lo, mid, hi := sumAt(ring, 0.1), sumAt(ring, 0.5), sumAt(ring, 0.95); !(lo < mid && mid < hi) {
		t.Fatalf("progressRing light sum should increase with input: %v, %v, %v", lo, mid, hi)
	}
	if sumAt(ring, -1) != sumAt(ring, 0) || sumAt(ring, 2) != sumAt(ring, 1) {
		t.Fatal("expected out-of-range input to clamp cleanly")
	}
}

func TestAllMorphsSameCrossAndDarkFallback(t *testing.T) {
	if len(AllMorphs) != 4 {
		t.Fatalf("expected 4 morph kinds, got %d", len(AllMorphs))
	}
	c7, s7 := LatticeFor(LatticeCircle, 7), LatticeFor(LatticeSquare, 7)
	spin := BakeTrack(PatternOf(PatternSpinner), c7)
	chk := BakeTrack(PatternOf(PatternCheck), c7)
	orbSq := BakeTrack(PatternOf(PatternOrbit), s7)

	for _, kind := range AllMorphs {
		tr := MorphTrack(Showing{Track: spin}, chk, MorphOptions{NowMs: 420, Speed: 1, Kind: kind, DurationMs: DefaultMorphDurationMs})
		if !tr.Once || tr.Frames < 2 || len(tr.Hue) != c7.Count*tr.Frames {
			t.Fatalf("morph %s produced invalid track", kind)
		}
		for dot := 0; dot < c7.Count; dot++ {
			if got, want := LevelAt(tr, dot, 1.0, 0), LevelAt(chk, dot, 1.0, 0); math.Abs(got-want) > 0.06 {
				t.Fatalf("morph %s dot %d end light=%v want=%v", kind, dot, got, want)
			}
			if hue := ValueAt(tr, ChannelHue, dot, 1.0, 0); hue < 0.95 {
				t.Fatalf("morph %s dot %d end hue=%v, want ~1", kind, dot, hue)
			}
		}
		if cross := MorphTrack(Showing{Track: spin}, orbSq, MorphOptions{NowMs: 420, Speed: 1, Kind: kind}); cross.Lattice.Key != s7.Key || cross.Frames < 2 {
			t.Fatalf("cross-lattice morph %s failed", kind)
		}
	}
	fromDark := MorphTrack(Showing{Track: DarkTrack(c7, chk.DurationMs), HasStart: true, StartMs: 100}, chk, MorphOptions{NowMs: 100, Speed: 1, Kind: MorphFly})
	for dot := 0; dot < c7.Count; dot++ {
		if got, want := LevelAt(fromDark, dot, 1.0, 0), LevelAt(chk, dot, 1.0, 0); math.Abs(got-want) > 0.06 {
			t.Fatalf("fly morph from dark dot %d end light=%v want=%v", dot, got, want)
		}
	}
}

func TestBakeTrackCaching(t *testing.T) {
	l5, l7 := LatticeFor(LatticeCircle, 5), LatticeFor(LatticeCircle, 7)
	a := BakeTrack(PatternOf(PatternRadar), l5)
	if a != BakeTrack(PatternOf(PatternRadar), l5) || a == BakeTrack(PatternOf(PatternRadar), l7) {
		t.Fatal("unexpected BakeTrack cache behavior")
	}
}
