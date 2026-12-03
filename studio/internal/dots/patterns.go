package dots

import "math"

// PatternName identifies one of the 34 built-in Dots Engine patterns.
type PatternName string

const (
	PatternOrbit        PatternName = "orbit"
	PatternSpinner      PatternName = "spinner"
	PatternPulse        PatternName = "pulse"
	PatternBreathe      PatternName = "breathe"
	PatternScan         PatternName = "scan"
	PatternRadar        PatternName = "radar"
	PatternSpiral       PatternName = "spiral"
	PatternBounce       PatternName = "bounce"
	PatternEqualizer    PatternName = "equalizer"
	PatternTyping       PatternName = "typing"
	PatternWave         PatternName = "wave"
	PatternRain         PatternName = "rain"
	PatternSparkle      PatternName = "sparkle"
	PatternPlasma       PatternName = "plasma"
	PatternMetaballs    PatternName = "metaballs"
	PatternForms        PatternName = "forms"
	PatternRipple       PatternName = "ripple"
	PatternSnake        PatternName = "snake"
	PatternHelix        PatternName = "helix"
	PatternHeartbeat    PatternName = "heartbeat"
	PatternFill         PatternName = "fill"
	PatternProgress     PatternName = "progress"
	PatternProgressRing PatternName = "progressRing"
	PatternVoice        PatternName = "voice"
	PatternMarquee      PatternName = "marquee"
	PatternLife         PatternName = "life"
	PatternSand         PatternName = "sand"
	PatternFlock        PatternName = "flock"
	PatternReaction     PatternName = "reaction"
	PatternSwell        PatternName = "swell"
	PatternConfetti     PatternName = "confetti"
	PatternSpectrum     PatternName = "spectrum"
	PatternCheck        PatternName = "check"
	PatternCross        PatternName = "cross"
)

// AllPatterns lists all 34 built-in patterns in canonical Dots Engine order.
var AllPatterns = []PatternName{
	PatternOrbit, PatternSpinner, PatternPulse, PatternBreathe, PatternScan,
	PatternRadar, PatternSpiral, PatternBounce, PatternEqualizer, PatternTyping,
	PatternWave, PatternRain, PatternSparkle, PatternPlasma, PatternMetaballs,
	PatternForms, PatternRipple, PatternSnake, PatternHelix, PatternHeartbeat,
	PatternFill, PatternProgress, PatternProgressRing, PatternVoice, PatternMarquee,
	PatternLife, PatternSand, PatternFlock, PatternReaction, PatternSwell,
	PatternConfetti, PatternSpectrum, PatternCheck, PatternCross,
}

func f64Ptr(v float64) *float64 { return &v }
func intPtr(v int) *int         { return &v }

var builtinPatterns = buildBuiltinPatterns()

func buildBuiltinPatterns() map[PatternName]*ScenePattern {
	t := vRef(RefT)
	unit := vRef(RefUnit)
	width := vRef(RefWidth)
	height := vRef(RefHeight)

	// spinner
	const growth = 3.9
	sweep := vKeys([]Stop{{0, 0.5}, {0.5, 0.5 + growth}, {1, 0.5}}, EaseInOut)
	tail := vAdd(vMul(t, vConst(tau*2-growth)), vKeys([]Stop{{0, 0}, {0.5, 0}, {1, growth}}, EaseInOut))

	// pulse helper
	ringAt := func(offset float64) SceneField {
		k := vMod(vAdd(t, vConst(offset)), vConst(1))
		arc := SceneForm{
			Form: "arc", Radius: vPtr(vAdd(vConst(0.08), vMul(k, vConst(0.92)))),
			Start: vPtr(vConst(0)), Sweep: vPtr(vConst(tau)), Width: vPtr(vConst(0.3)),
		}
		return SceneField{Op: "paint", Form: &arc, Light: vPtr(vPow(vSub(vConst(1), k), vConst(0.8)))}
	}

	// radar
	behind := vMod(vSub(vMul(t, vConst(tau)), vRef(RefAngle)), vConst(tau))

	// spiral
	wind := vEase(EaseInOut, vSub(vConst(1), vAbs(vSub(vMul(t, vConst(2)), vConst(1)))))

	// bounce
	squash := vAdd(vConst(1), vMul(vConst(0.35), vSmooth(vConst(0.12), vConst(0), vMin(t, vSub(vConst(1), t)))))

	// equalizer
	eqLevel := vAdd(vConst(0.12), vMul(vConst(0.78), vPow(vNoise(vMul(vRef(RefCol), vConst(1.7)), vConst(0.3), vMul(t, vConst(5)), 5), vConst(1.6))))

	// typing
	hop := vPow(vSin(vMul(vConst(math.Pi), vMin(vConst(1), vDiv(vMod(vSub(t, vMul(vRef(RefI), vConst(0.14))), vConst(1)), vConst(0.45))))), vConst(2))

	// rain
	drop := vMod(vAdd(vMul(t, vAdd(vConst(1), vFloor(vMul(vRef(RefSeed), vConst(2))))), vRef(RefSeed)), vConst(1))

	// metaballs
	ang := vMul(t, vConst(tau))

	// ripple / swell shared rings field
	ringsField := SceneField{
		Op: "fit",
		Of: &SceneField{
			Op: "light",
			Value: vPtr(vMul(
				vPow(vClamp(vSin(vSub(vMul(vRef(RefR), vConst(9)), vMul(t, vConst(tau*2))))), vConst(2)),
				vExp(vMul(vRef(RefR), vConst(-1.4))),
			)),
		},
	}

	// helix
	phase := vAdd(vMul(t, vConst(tau)), vMul(vRef(RefV), vConst(2.6)))
	strand := vMul(vSin(phase), vMin(vConst(0.7), vMul(width, vConst(0.8))))
	strandAt := func(x, depth SceneValue) SceneValue {
		return vMul(vCoverage(vSub(vAbs(vSub(vRef(RefU), x)), vMul(unit, vConst(0.3)))), depth)
	}

	// fill
	surface := vAdd(
		vMul(vConst(-1), vKeys([]Stop{{0, -1.15}, {0.45, 0.45}, {0.6, 0.45}, {1, -1.15}}, EaseInOut), vAdd(height, unit)),
		vMul(vConst(0.12), vSin(vAdd(vMul(vRef(RefU), vConst(3.5)), vMul(t, vConst(tau*2))))),
	)

	// progress
	filled := vSub(vMul(vRef(RefInput), vAdd(vMul(width, vConst(2)), unit)), vAdd(width, vMul(unit, vConst(0.5))))

	// voice
	loud := vMul(
		vAdd(height, unit),
		vAdd(vConst(0.08), vMul(vRef(RefInput), vAdd(vConst(0.35), vMul(vConst(0.65), vNoise(vMul(vRef(RefCol), vConst(1.3)), vConst(0), vMul(t, vConst(4)), 4))))),
	)

	// confetti
	flight := vMod(vAdd(t, vRef(RefSeed)), vConst(1))

	// cross
	late := vMax(vConst(0), vSub(t, vConst(0.6)))
	crossStroke := func(a, b Point, from, to float64) SceneForm {
		return SceneForm{
			Form: "polyline", Points: []Point{a, b},
			Width: vPtr(vConst(0.27)), UpTo: vPtr(vKeys([]Stop{{from, 0}, {to, 1}}, EaseOut)),
		}
	}

	orbitDot := fOrbiting(vConst(0.17), vConst(0.62), vAdd(vSpin(1), vMul(vRef(RefI), vConst(math.Pi))))
	orbitRepeat := SceneForm{Form: "repeat", Count: 2, Of: &orbitDot}

	scanBox := SceneForm{Form: "box", W: vPtr(vMul(unit, vConst(0.45))), H: vPtr(vAdd(height, unit))}
	scanPlace := SceneForm{Form: "place", Of: &scanBox, X: vPtr(vMul(vKeys([]Stop{{0, -1}, {0.5, 1}, {1, -1}}, EaseInOut), vAdd(width, unit)))}

	spiralForm := fOrbiting(vConst(0.15), vAdd(vConst(0.15), vMul(wind, vConst(0.62))), vMul(wind, vConst(tau*1.75)))

	bounceBox := SceneForm{Form: "box", W: vPtr(vMul(vConst(0.24), squash)), H: vPtr(vDiv(vConst(0.24), squash)), R: vPtr(vDiv(vConst(0.24), squash))}
	bouncePlace := SceneForm{
		Form: "place", Of: &bounceBox,
		Y: vPtr(vAdd(
			vSub(height, vConst(0.24)),
			vMul(vConst(-1), vPow(vSin(vMul(t, vConst(math.Pi))), vConst(0.8)), vAdd(vSub(height, vConst(0.24)), vConst(0.6))),
			vSub(vConst(0.24), vDiv(vConst(0.24), squash)),
		)),
	}

	typingDisc := fDisc(
		vConst(0.2),
		vMul(vSub(vRef(RefI), vConst(1)), vMin(vConst(0.55), vMul(width, vConst(0.55)))),
		vMul(vConst(-1), hop, vMin(vConst(0.42), vMul(height, vConst(0.9)))),
	)
	typingRepeat := SceneForm{Form: "repeat", Count: 3, Of: &typingDisc}

	triPoly := SceneForm{Form: "polygon", Sides: 3, Radius: vPtr(vConst(0.72))}
	formsCycle := SceneForm{
		Form: "cycle",
		List: []SceneForm{
			{Form: "circle", Radius: vPtr(vConst(0.6))},
			{Form: "box", W: vPtr(vConst(0.5)), H: vPtr(vConst(0.5)), R: vPtr(vConst(0.08))},
			{Form: "place", Of: &triPoly, Y: vPtr(vConst(0.12))},
			{Form: "star", Tips: 5, Radius: vPtr(vConst(0.75)), Depth: vPtr(vConst(0.48))},
		},
	}

	snakeForm := SceneForm{
		Form: "dot", Radius: vPtr(vMul(unit, vConst(0.45))),
		Points: []Point{{-1, -1}, {1, -1}, {1, 1}, {-1, 1}}, At: &t, Closed: true, Stretch: true,
	}
	heartbeatForm := SceneForm{
		Form: "dot", Radius: vPtr(vMul(unit, vConst(0.45))),
		Points: []Point{{-1, 0}, {-0.35, 0}, {-0.2, -0.25}, {-0.08, 0.75}, {0.06, -0.95}, {0.2, 0.3}, {0.32, 0}, {1, 0}},
		At:     &t, Stretch: true,
	}

	crossUnion := SceneForm{
		Form: "union",
		List: []SceneForm{
			crossStroke(Point{-0.5, -0.5}, Point{0.5, 0.5}, 0.05, 0.35),
			crossStroke(Point{0.5, -0.5}, Point{-0.5, 0.5}, 0.30, 0.60),
		},
	}

	m := map[PatternName]*ScenePattern{
		PatternOrbit: {
			Key: "orbit", DurationMs: 1400,
			Light: SceneField{Op: "fit", Of: ptrField(fieldTrail(SceneField{Op: "paint", Form: &orbitRepeat}, 0.3, 8))},
		},
		PatternSpinner: {
			Key: "spinner", DurationMs: 1600,
			Light: fieldFitted(SceneForm{
				Form: "arc", Radius: vPtr(vConst(0.62)),
				Start: vPtr(vAdd(tail, vMul(sweep, vConst(0.5)))), Sweep: &sweep, Width: vPtr(vConst(0.26)),
			}, nil, 0),
		},
		PatternPulse: {
			Key: "pulse", DurationMs: 1800,
			Light: SceneField{Op: "fit", Of: &SceneField{Op: "brightest", List: []SceneField{ringAt(0), ringAt(0.5)}}},
		},
		PatternBreathe: {
			Key: "breathe", DurationMs: 2400,
			Light: fieldFitted(
				SceneForm{Form: "circle", Radius: vPtr(vPulse(vConst(0.22), vConst(0.62), 1))},
				vPtr(vPulse(vConst(0.45), vConst(1), 1)), 1.2,
			),
		},
		PatternScan: {
			Key: "scan", DurationMs: 1800,
			Light: fieldTrail(SceneField{Op: "paint", Form: &scanPlace}, 0.14, 6),
		},
		PatternRadar: {
			Key: "radar", DurationMs: 2000,
			Light: SceneField{
				Op: "fit",
				Of: &SceneField{
					Op: "light",
					Value: vPtr(vMul(
						vClamp(vAdd(vConst(0.5), vDiv(vSub(vConst(0.95), vRef(RefR)), unit))),
						vMax(
							vCoverage(vMul(vMin(behind, vSub(vConst(tau), behind)), vRef(RefR))),
							vMul(vConst(0.7), vPow(vClamp(vSub(vConst(1), vDiv(behind, vConst(math.Pi*0.9)))), vConst(3))),
						),
					)),
				},
			},
		},
		PatternSpiral: {
			Key: "spiral", DurationMs: 2200,
			Light: SceneField{Op: "fit", Of: ptrField(fieldTrail(SceneField{Op: "paint", Form: &spiralForm}, 0.16, 8))},
		},
		PatternBounce: {
			Key: "bounce", DurationMs: 1100,
			Light: fieldFitted(bouncePlace, nil, 0),
		},
		PatternEqualizer: {
			Key: "equalizer", DurationMs: 1600,
			Light: SceneField{
				Op: "light",
				Value: vPtr(vAdd(vConst(0.5), vDiv(vSub(vRef(RefV), vSub(height, vMul(eqLevel, vConst(2), vAdd(height, vMul(unit, vConst(0.5)))))), unit))),
			},
		},
		PatternTyping: {
			Key: "typing", DurationMs: 1400,
			Light: SceneField{Op: "paint", Form: &typingRepeat},
		},
		PatternWave: {
			Key: "wave", DurationMs: 1800,
			Light: SceneField{
				Op: "light",
				Value: vPtr(vCoverage(vSub(
					vAbs(vSub(vRef(RefV), vMul(vMax(height, unit), vConst(0.7), vSin(vSub(vMul(vRef(RefU), vConst(2.6)), vMul(t, vConst(tau))))))),
					vMul(unit, vConst(0.45)),
				))),
			},
		},
		PatternRain: {
			Key: "rain", DurationMs: 1600,
			Light: fieldTrail(SceneField{
				Op: "particles", Count: 7,
				X:    vPtr(vSub(vMul(vFloor(vAdd(vConst(0.5), vMul(vDiv(vRef(RefI), vConst(6)), vConst(2), vDiv(width, unit)))), unit), width)),
				Y:    vPtr(vAdd(vSub(vConst(-0.5), height), vMul(drop, vAdd(vMul(height, vConst(2)), vConst(1))))),
				Size: vPtr(vMul(unit, vConst(0.4))),
			}, 0.08, 5),
		},
		PatternSparkle: {
			Key: "sparkle", DurationMs: 2400,
			Light: SceneField{Op: "sparkle", Density: 0.2, Rate: 2},
		},
		PatternPlasma: {
			Key: "plasma", DurationMs: 4000, Most: 13,
			Light: SceneField{
				Op: "light",
				Value: vPtr(vSmooth(vConst(0.38), vConst(0.82), vNoise(
					vAdd(vMul(vRef(RefU), vConst(2.2)), vConst(4)),
					vAdd(vMul(vRef(RefV), vConst(2.2)), vConst(4)),
					vMul(t, vConst(3)), 3,
				))),
			},
		},
		PatternMetaballs: {
			Key: "metaballs", DurationMs: 3200,
			Light: fieldFitted(SceneForm{
				Form: "smoothUnion", K: vPtr(vConst(0.42)),
				List: []SceneForm{
					fDisc(vConst(0.26), vMul(vSin(ang), vConst(0.45)), vMul(vCos(vMul(ang, vConst(2))), vConst(0.32))),
					fDisc(vConst(0.22), vMul(vCos(ang), vConst(0.5)), vMul(vSin(ang), vConst(0.45))),
					fDisc(vConst(0.20), vMul(vSin(vMul(ang, vConst(-2))), vConst(0.35)), vMul(vCos(vMul(ang, vConst(-1))), vConst(0.5))),
				},
			}, nil, 0.6),
		},
		PatternForms: {
			Key: "forms", DurationMs: 4800,
			Light: fieldFitted(SceneForm{Form: "place", Angle: vPtr(vMul(t, vConst(math.Pi))), Of: &formsCycle}, nil, 0),
		},
		PatternRipple: {Key: "ripple", DurationMs: 2000, Most: 13, Light: ringsField},
		PatternSnake: {
			Key: "snake", DurationMs: 2400,
			Light: fieldTrail(SceneField{Op: "paint", Form: &snakeForm}, 0.22, 10),
		},
		PatternHelix: {
			Key: "helix", DurationMs: 2000,
			Light: SceneField{
				Op: "light",
				Value: vPtr(vMax(
					strandAt(strand, vAdd(vConst(0.55), vMul(vConst(0.45), vCos(phase)))),
					strandAt(vMul(strand, vConst(-1)), vSub(vConst(0.55), vMul(vConst(0.45), vCos(phase)))),
				)),
			},
		},
		PatternHeartbeat: {
			Key: "heartbeat", DurationMs: 1800,
			Light: fieldTrail(SceneField{Op: "paint", Form: &heartbeatForm}, 0.3, 12),
		},
		PatternFill: {
			Key: "fill", DurationMs: 2800,
			Light: SceneField{Op: "light", Value: vPtr(vCoverage(vSub(surface, vRef(RefV))))},
		},
		PatternProgress: {
			Key: "progress", DurationMs: 1600, InputSteps: 33,
			Light: SceneField{
				Op: "brightest",
				List: []SceneField{
					{Op: "light", Value: vPtr(vCoverage(vSub(vRef(RefU), filled)))},
					{Op: "gain", Of: &SceneField{Op: "sparkle", Density: 0.12, Rate: 2}, By: vPtr(vConst(0.35))},
				},
			},
		},
		PatternProgressRing: {
			Key: "progressRing", DurationMs: 1600, InputSteps: 33,
			Light: fieldFitted(
				SceneForm{
					Form: "arc", Radius: vPtr(vConst(0.66)),
					Start: vPtr(vMul(vRef(RefInput), vConst(math.Pi))),
					Sweep: vPtr(vMul(vRef(RefInput), vConst(tau))),
					Width: vPtr(vConst(0.24)),
				},
				vPtr(vAdd(vConst(0.75), vMul(vConst(0.25), vPulse(vConst(0), vConst(1), 2)))), 0,
			),
		},
		PatternVoice: {
			Key: "voice", DurationMs: 1200, InputSteps: 9,
			Light: SceneField{Op: "light", Value: vPtr(vCoverage(vSub(vAbs(vRef(RefV)), loud)))},
		},
		PatternMarquee: {
			Key: "marquee", DurationMs: 4000,
			Light: SceneField{Op: "text", Text: "LOADING", Font: Font5x7, Scroll: 1},
		},
		PatternLife: {
			Key: "life", DurationMs: 4000, Most: 13,
			Light: SceneField{Op: "life", Sim: SimulationParams{Density: f64Ptr(0.35), Steps: intPtr(12)}},
		},
		PatternSand: {
			Key: "sand", DurationMs: 4000, Most: 13,
			Light: SceneField{Op: "sand", Sim: SimulationParams{Rate: f64Ptr(0.5)}},
		},
		PatternFlock: {
			Key: "flock", DurationMs: 4000, Most: 13,
			Light: SceneField{Op: "flock", Sim: SimulationParams{Count: intPtr(6)}},
		},
		PatternReaction: {
			Key: "reaction", DurationMs: 5000, Most: 13,
			Light: SceneField{Op: "reaction"},
		},
		PatternSwell: {
			Key: "swell", DurationMs: 2000,
			Light: ringsField, Scale: ptrField(ringsField),
		},
		PatternConfetti: {
			Key: "confetti", DurationMs: 2400,
			Light: fieldTrail(SceneField{
				Op: "particles", Count: 8,
				X:     vPtr(vMul(vSin(vMul(vRef(RefSeed), vConst(tau))), flight, vConst(1.1))),
				Y:     vPtr(vMul(vConst(-1), vCos(vMul(vRef(RefSeed), vConst(tau))), flight, vConst(1.1))),
				Size:  vPtr(vMul(unit, vConst(0.45))),
				Light: vPtr(vSub(vConst(1), flight)),
			}, 0.06, 4),
			Angle: &SceneField{Op: "light", Value: vPtr(vMod(vAdd(vMul(t, vConst(2)), vMul(vRef(RefIndex), vConst(0.13))), vConst(1)))},
		},
		PatternSpectrum: {
			Key: "spectrum", DurationMs: 3000,
			Light: SceneField{
				Op: "light",
				Value: vPtr(vAdd(vConst(0.35), vMul(vConst(0.65), vPow(vClamp(vSin(vAdd(vMul(vRef(RefU), vConst(3)), vMul(t, vConst(tau))))), vConst(1.5))))),
			},
			Tint: &SceneField{
				Op:    "light",
				Value: vPtr(vMod(vAdd(vMul(vRef(RefU), vConst(0.25)), vMul(vRef(RefV), vConst(0.15)), t), vConst(1))),
			},
		},
		PatternCheck: {
			Key: "check", DurationMs: 900, Once: true, Outcome: OutcomeSuccess,
			Light: fieldFitted(
				SceneForm{
					Form: "polyline", Points: []Point{{-0.58, 0.02}, {-0.16, 0.44}, {0.6, -0.42}},
					Width: vPtr(vConst(0.27)), UpTo: vPtr(vKeys([]Stop{{0.05, 0}, {0.55, 1}}, EaseOut)),
				},
				vPtr(vKeys([]Stop{{0, 0.75}, {0.55, 1}, {1, 0.92}}, EaseInOut)), 0.5,
			),
		},
		PatternCross: {
			Key: "cross", DurationMs: 900, Once: true, Outcome: OutcomeFailure,
			Light: fieldFitted(
				SceneForm{
					Form: "place",
					X:    vPtr(vMul(vSin(vMul(late, vConst(40))), vConst(0.12), vSub(vConst(1), vEase(EaseOut, vDiv(late, vConst(0.4)))))),
					Of:   &crossUnion,
				},
				nil, 0.5,
			),
		},
	}
	return m
}

func ptrField(f SceneField) *SceneField { return &f }

// PatternOf returns the ScenePattern for name, falling back to PatternOrbit if unknown.
func PatternOf(name PatternName) *ScenePattern {
	if p, ok := builtinPatterns[name]; ok {
		return p
	}
	return builtinPatterns[PatternOrbit]
}
