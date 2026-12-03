package dots

// SceneRef identifies a runtime variable available to scene expressions.
type SceneRef string

const (
	RefT      SceneRef = "t"
	RefInput  SceneRef = "input"
	RefU      SceneRef = "u"
	RefV      SceneRef = "v"
	RefR      SceneRef = "r"
	RefAngle  SceneRef = "angle"
	RefWidth  SceneRef = "width"
	RefHeight SceneRef = "height"
	RefUnit   SceneRef = "unit"
	RefIndex  SceneRef = "index"
	RefSeed   SceneRef = "seed"
	RefI      SceneRef = "i"
	RefCount  SceneRef = "count"
	RefCol    SceneRef = "col"
	RefRow    SceneRef = "row"
)

// Outcome classifies a one-shot result pattern for accessibility announcements.
type Outcome string

const (
	OutcomeNone    Outcome = ""
	OutcomeSuccess Outcome = "success"
	OutcomeFailure Outcome = "failure"
)

// SceneValue is a declarative scalar expression evaluated per dot/frame.
type SceneValue struct {
	Fn     string
	Const  float64
	Ref    SceneRef
	Of     []SceneValue
	A, B   *SceneValue
	From   *SceneValue
	To     *SceneValue
	K      *SceneValue
	Low    *SceneValue
	High   *SceneValue
	Phase  *SceneValue
	Offset *SceneValue
	X, Y, Z *SceneValue
	Stops  []Stop
	Ease   EaseName
	Turns  float64
	Beats  float64
	Period float64
}

// SceneForm is a declarative 2D signed distance field expression.
type SceneForm struct {
	Form    string
	Radius  *SceneValue
	W, H, R *SceneValue
	X1, Y1  *SceneValue
	X2, Y2  *SceneValue
	Width   *SceneValue
	UpTo    *SceneValue
	Start   *SceneValue
	Sweep   *SceneValue
	Depth   *SceneValue
	Size    *SceneValue
	At      *SceneValue
	X, Y    *SceneValue
	Angle   *SceneValue
	Scale   *SceneValue
	K       *SceneValue
	Points  []Point
	Sides   int
	Tips    int
	Count   int
	Hold    *float64
	Closed  bool
	Stretch bool
	Of      *SceneForm
	List    []SceneForm
	A, B    *SceneForm
}

// SceneField is a declarative per-dot light/channel field expression.
type SceneField struct {
	Op      string
	Form    *SceneForm
	Light   *SceneValue
	Value   *SceneValue
	By      *SceneValue
	Speed   *SceneValue
	Offset  *SceneValue
	X, Y    *SceneValue
	Size    *SceneValue
	Glow    float64
	Bold    *float64
	Length  float64
	Samples int
	Count   int
	Blend   *float64
	Density float64
	Rate    float64
	Text    string
	Font    FontName
	Scroll  float64
	Sim     SimulationParams
	Of      *SceneField
	List    []SceneField
}

// ScenePattern is a complete declarative Dots Engine pattern definition.
type ScenePattern struct {
	Key        string
	DurationMs float64
	Once       bool
	Most       int
	Outcome    Outcome
	InputSteps int
	Light      SceneField
	Scale      *SceneField
	Angle      *SceneField
	Tint       *SceneField
}

// Concise expression builders used by patterns.go and custom scenes.

func vConst(n float64) SceneValue           { return SceneValue{Fn: "const", Const: n} }
func vPtr(v SceneValue) *SceneValue         { return &v }
func vRef(name SceneRef) SceneValue         { return SceneValue{Fn: "ref", Ref: name} }
func vAdd(of ...SceneValue) SceneValue      { return SceneValue{Fn: "add", Of: of} }
func vMul(of ...SceneValue) SceneValue      { return SceneValue{Fn: "mul", Of: of} }
func vMin(of ...SceneValue) SceneValue      { return SceneValue{Fn: "min", Of: of} }
func vMax(of ...SceneValue) SceneValue      { return SceneValue{Fn: "max", Of: of} }
func vSub(a, b SceneValue) SceneValue       { return SceneValue{Fn: "sub", A: &a, B: &b} }
func vDiv(a, b SceneValue) SceneValue       { return SceneValue{Fn: "div", A: &a, B: &b} }
func vPow(a, b SceneValue) SceneValue       { return SceneValue{Fn: "pow", A: &a, B: &b} }
func vMod(a, b SceneValue) SceneValue       { return SceneValue{Fn: "mod", A: &a, B: &b} }
func vSin(of SceneValue) SceneValue         { return SceneValue{Fn: "sin", Of: []SceneValue{of}} }
func vCos(of SceneValue) SceneValue         { return SceneValue{Fn: "cos", Of: []SceneValue{of}} }
func vAbs(of SceneValue) SceneValue         { return SceneValue{Fn: "abs", Of: []SceneValue{of}} }
func vExp(of SceneValue) SceneValue         { return SceneValue{Fn: "exp", Of: []SceneValue{of}} }
func vFloor(of SceneValue) SceneValue       { return SceneValue{Fn: "floor", Of: []SceneValue{of}} }
func vClamp(of SceneValue) SceneValue       { return SceneValue{Fn: "clamp", Of: []SceneValue{of}} }
func vEase(name EaseName, of SceneValue) SceneValue {
	return SceneValue{Fn: "ease", Ease: name, Of: []SceneValue{of}}
}
func vSmooth(from, to, of SceneValue) SceneValue {
	return SceneValue{Fn: "smooth", From: &from, To: &to, Of: []SceneValue{of}}
}
func vNoise(x, y, z SceneValue, period float64) SceneValue {
	return SceneValue{Fn: "noise", X: &x, Y: &y, Z: &z, Period: period}
}
func vKeys(stops []Stop, ease EaseName) SceneValue {
	if ease == "" {
		ease = EaseInOut
	}
	return SceneValue{Fn: "keys", Stops: stops, Ease: ease}
}
func vSpin(turns float64) SceneValue { return SceneValue{Fn: "spin", Turns: turns} }
func vPulse(low, high SceneValue, beats float64) SceneValue {
	if beats == 0 {
		beats = 1
	}
	return SceneValue{Fn: "pulse", Low: &low, High: &high, Beats: beats}
}

func fDisc(radius, x, y SceneValue) SceneForm {
	c := SceneForm{Form: "circle", Radius: &radius}
	return SceneForm{Form: "place", Of: &c, X: &x, Y: &y}
}

func fOrbiting(size, radius, angle SceneValue) SceneForm {
	return fDisc(size, vMul(vSin(angle), radius), vMul(vConst(-1), vCos(angle), radius))
}

func fieldFitted(form SceneForm, light *SceneValue, glow float64) SceneField {
	p := SceneField{Op: "paint", Form: &form, Light: light, Glow: glow}
	return SceneField{Op: "fit", Of: &p}
}

func fieldTrail(of SceneField, length float64, samples int) SceneField {
	return SceneField{Op: "trail", Of: &of, Length: length, Samples: samples}
}

func vCoverage(d SceneValue) SceneValue {
	return vClamp(vSub(vConst(0.75), vDiv(d, vRef(RefUnit))))
}
