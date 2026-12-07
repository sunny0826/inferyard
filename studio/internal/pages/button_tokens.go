package pages

import (
	"math"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/components"
)

type tactileShadowLayer struct {
	X, Y, Blur, Spread float32
	Color              ui.Color
}

func (l tactileShadowLayer) scaled(u float32) tactileShadowLayer {
	return tactileShadowLayer{X: l.X * u, Y: l.Y * u, Blur: l.Blur * u, Spread: l.Spread * u, Color: l.Color}
}

type tactileMaterialState struct {
	FaceFrom, FaceTo, Edge, Label ui.Color
	Inset, Drop                   [2]tactileShadowLayer
	PressY                        float32
}

type tactileVariantTokens struct {
	Rest, Hover, Pressed                        tactileMaterialState
	LabelShadow                                 ui.Color
	Underline, UnderlineHover, UnderlinePressed ui.Color
	IsText                                      bool
}

type tactileFilledPalette struct {
	restFrom, restTo, hovFrom, hovTo ui.Color
	restEdge, hovEdge, prsEdge       ui.Color
	restLabel, hovLabel, prsLabel    ui.Color
	labelShadow                      ui.Color
	topHi, topHiHov, botShade        ui.Color
	prsInset, prsPaperLine           ui.Color
	contact, contactHov, lift        ui.Color
	liftHov                          ui.Color
}

func buildFilledVariantTokens(p tactileFilledPalette) tactileVariantTokens {
	paperY := float32(0)
	if p.prsPaperLine.A > 0 {
		paperY = 1
	}
	return tactileVariantTokens{
		LabelShadow: p.labelShadow,
		Rest: tactileMaterialState{
			FaceFrom: p.restFrom, FaceTo: p.restTo, Edge: p.restEdge, Label: p.restLabel,
			Inset: [2]tactileShadowLayer{{Y: 1, Color: p.topHi}, {Y: -1, Color: p.botShade}},
			Drop:  [2]tactileShadowLayer{{Y: 1, Blur: 2, Color: p.contact}, {Y: 4, Blur: 10, Spread: -3, Color: p.lift}},
		},
		Hover: tactileMaterialState{
			FaceFrom: p.hovFrom, FaceTo: p.hovTo, Edge: p.hovEdge, Label: p.hovLabel,
			Inset: [2]tactileShadowLayer{{Y: 1, Color: p.topHiHov}, {Y: -1, Color: p.botShade}},
			Drop:  [2]tactileShadowLayer{{Y: 1, Blur: 2, Color: p.contactHov}, {Y: 8, Blur: 16, Spread: -5, Color: p.liftHov}},
		},
		Pressed: tactileMaterialState{
			FaceFrom: p.restTo, FaceTo: p.restFrom, Edge: p.prsEdge, Label: p.prsLabel,
			Inset:  [2]tactileShadowLayer{{Y: 1, Blur: 2, Color: p.prsInset}, {}},
			Drop:   [2]tactileShadowLayer{{Y: 1, Blur: 1, Color: p.contact}, {Y: paperY, Color: p.prsPaperLine}},
			PressY: 1,
		},
	}
}

func darkIdx(dark bool) int {
	if dark {
		return 1
	}
	return 0
}

var (
	tactilePrimaryTable = [2]tactileVariantTokens{
		buildFilledVariantTokens(tactileFilledPalette{
			ui.Hex("#404859"), ui.Hex("#273042"), ui.Hex("#495265"), ui.Hex("#303A4F"),
			ui.Hex("#12161F"), ui.Hex("#12161F"), ui.Hex("#12161F"),
			ui.Hex("#FFFFFF"), ui.Hex("#FFFFFF"), ui.Hex("#FFFFFF"), ui.RGBA(0, 0, 0, .28),
			ui.RGBA(255, 255, 255, .18), ui.RGBA(255, 255, 255, .20), ui.RGBA(0, 0, 0, .22),
			ui.RGBA(0, 0, 0, .40), ui.Color{},
			ui.RGBA(15, 23, 42, .18), ui.RGBA(15, 23, 42, .20), ui.RGBA(15, 23, 42, .28), ui.RGBA(15, 23, 42, .28),
		}),
		buildFilledVariantTokens(tactileFilledPalette{
			ui.Hex("#4B5569"), ui.Hex("#353E51"), ui.Hex("#556075"), ui.Hex("#3E485D"),
			ui.Hex("#12161F"), ui.Hex("#12161F"), ui.Hex("#12161F"),
			ui.Hex("#FFFFFF"), ui.Hex("#FFFFFF"), ui.Hex("#FFFFFF"), ui.RGBA(0, 0, 0, .28),
			ui.RGBA(255, 255, 255, .20), ui.RGBA(255, 255, 255, .22), ui.RGBA(0, 0, 0, .28),
			ui.RGBA(0, 0, 0, .42), ui.Color{},
			ui.RGBA(0, 0, 0, .26), ui.RGBA(0, 0, 0, .28), ui.RGBA(0, 0, 0, .38), ui.RGBA(0, 0, 0, .42),
		}),
	}
	tactileSecondaryTable = [2]tactileVariantTokens{
		buildFilledVariantTokens(tactileFilledPalette{
			ui.Hex("#FFFFFF"), ui.Hex("#F4F5F7"), ui.Hex("#FFFFFF"), ui.Hex("#F9FAFB"),
			ui.RGBA(15, 23, 42, .14), ui.RGBA(15, 23, 42, .16), ui.RGBA(15, 23, 42, .16),
			ui.Hex("#1F2937"), ui.Hex("#111827"), ui.Hex("#111827"), ui.Color{},
			ui.RGBA(255, 255, 255, 1.0), ui.RGBA(255, 255, 255, 1.0), ui.RGBA(0, 0, 0, .06),
			ui.RGBA(0, 0, 0, .14), ui.RGBA(255, 255, 255, .90),
			ui.RGBA(15, 23, 42, .06), ui.RGBA(15, 23, 42, .07), ui.RGBA(15, 23, 42, .09), ui.RGBA(15, 23, 42, .10),
		}),
		buildFilledVariantTokens(tactileFilledPalette{
			ui.Hex("#323844"), ui.Hex("#272C37"), ui.Hex("#3A414F"), ui.Hex("#2F3542"),
			ui.RGBA(0, 0, 0, .55), ui.RGBA(0, 0, 0, .58), ui.RGBA(0, 0, 0, .60),
			ui.Hex("#F3F4F6"), ui.Hex("#FFFFFF"), ui.Hex("#F3F4F6"), ui.Color{},
			ui.RGBA(255, 255, 255, .12), ui.RGBA(255, 255, 255, .14), ui.RGBA(0, 0, 0, .26),
			ui.RGBA(0, 0, 0, .40), ui.RGBA(255, 255, 255, .08),
			ui.RGBA(0, 0, 0, .20), ui.RGBA(0, 0, 0, .22), ui.RGBA(0, 0, 0, .30), ui.RGBA(0, 0, 0, .34),
		}),
	}
	tactileTertiaryTable = [2]tactileVariantTokens{
		buildFilledVariantTokens(tactileFilledPalette{
			ui.Hex("#F3F4F6"), ui.Hex("#E7E9EC"), ui.Hex("#F8F9FB"), ui.Hex("#EEF0F3"),
			ui.RGBA(15, 23, 42, .10), ui.RGBA(15, 23, 42, .12), ui.RGBA(15, 23, 42, .12),
			ui.Hex("#1F2937"), ui.Hex("#111827"), ui.Hex("#111827"), ui.Color{},
			ui.RGBA(255, 255, 255, .88), ui.RGBA(255, 255, 255, .92), ui.RGBA(0, 0, 0, .06),
			ui.RGBA(0, 0, 0, .15), ui.RGBA(255, 255, 255, .90),
			ui.RGBA(15, 23, 42, .06), ui.RGBA(15, 23, 42, .07), ui.RGBA(15, 23, 42, .09), ui.RGBA(15, 23, 42, .10),
		}),
		buildFilledVariantTokens(tactileFilledPalette{
			ui.Hex("#262B35"), ui.Hex("#1F232C"), ui.Hex("#2D333F"), ui.Hex("#252A35"),
			ui.RGBA(0, 0, 0, .42), ui.RGBA(0, 0, 0, .46), ui.RGBA(0, 0, 0, .48),
			ui.Hex("#D1D5DB"), ui.Hex("#F3F4F6"), ui.Hex("#F3F4F6"), ui.Color{},
			ui.RGBA(255, 255, 255, .08), ui.RGBA(255, 255, 255, .10), ui.RGBA(0, 0, 0, .22),
			ui.RGBA(0, 0, 0, .38), ui.RGBA(255, 255, 255, .07),
			ui.RGBA(0, 0, 0, .16), ui.RGBA(0, 0, 0, .18), ui.RGBA(0, 0, 0, .24), ui.RGBA(0, 0, 0, .28),
		}),
	}
	tactileGhostTable = [2]tactileVariantTokens{
		{
			Rest:  tactileMaterialState{Label: ui.Hex("#374151")},
			Hover: tactileMaterialState{FaceFrom: ui.RGBA(15, 23, 42, .05), FaceTo: ui.RGBA(15, 23, 42, .065), Label: ui.Hex("#111827")},
			Pressed: tactileMaterialState{
				FaceFrom: ui.RGBA(15, 23, 42, .10), FaceTo: ui.RGBA(15, 23, 42, .07), Edge: ui.RGBA(15, 23, 42, .10), Label: ui.Hex("#111827"),
				Inset: [2]tactileShadowLayer{{Y: 1, Blur: 2, Color: ui.RGBA(0, 0, 0, .14)}, {}},
				Drop:  [2]tactileShadowLayer{{}, {Y: 1, Color: ui.RGBA(255, 255, 255, .90)}}, PressY: 1,
			},
		},
		{
			Rest:  tactileMaterialState{Label: ui.Hex("#D1D5DB")},
			Hover: tactileMaterialState{FaceFrom: ui.RGBA(255, 255, 255, .07), FaceTo: ui.RGBA(255, 255, 255, .05), Label: ui.Hex("#F9FAFB")},
			Pressed: tactileMaterialState{
				FaceFrom: ui.RGBA(0, 0, 0, .28), FaceTo: ui.RGBA(0, 0, 0, .20), Edge: ui.RGBA(0, 0, 0, .35), Label: ui.Hex("#F3F4F6"),
				Inset: [2]tactileShadowLayer{{Y: 1, Blur: 2, Color: ui.RGBA(0, 0, 0, .42)}, {}},
				Drop:  [2]tactileShadowLayer{{}, {Y: 1, Color: ui.RGBA(255, 255, 255, .08)}}, PressY: 1,
			},
		},
	}
	tactileTextTable = [2]tactileVariantTokens{
		{
			IsText: true, Underline: ui.RGBA(75, 85, 99, .38), UnderlineHover: ui.RGBA(17, 24, 39, .75), UnderlinePressed: ui.RGBA(17, 24, 39, .90),
			Rest: tactileMaterialState{Label: ui.Hex("#4B5563")}, Hover: tactileMaterialState{Label: ui.Hex("#1F2937")}, Pressed: tactileMaterialState{Label: ui.Hex("#111827"), PressY: 1},
		},
		{
			IsText: true, Underline: ui.RGBA(209, 213, 219, .36), UnderlineHover: ui.RGBA(243, 244, 246, .75), UnderlinePressed: ui.RGBA(243, 244, 246, .90),
			Rest: tactileMaterialState{Label: ui.Hex("#B6BECB")}, Hover: tactileMaterialState{Label: ui.Hex("#F3F4F6")}, Pressed: tactileMaterialState{Label: ui.Hex("#FFFFFF"), PressY: 1},
		},
	}
)

func tactilePrimaryTokens(dark bool) tactileVariantTokens { return tactilePrimaryTable[darkIdx(dark)] }
func tactileSecondaryTokens(dark bool) tactileVariantTokens {
	return tactileSecondaryTable[darkIdx(dark)]
}
func tactileTertiaryTokens(dark bool) tactileVariantTokens {
	return tactileTertiaryTable[darkIdx(dark)]
}
func tactileGhostTokens(dark bool) tactileVariantTokens { return tactileGhostTable[darkIdx(dark)] }
func tactileTextTokens(dark bool) tactileVariantTokens  { return tactileTextTable[darkIdx(dark)] }

func tactileButtonTokensFor(variant components.ButtonVariant, dark bool) tactileVariantTokens {
	switch variant {
	case components.ButtonPrimary:
		return tactilePrimaryTokens(dark)
	case components.ButtonOutline:
		return tactileTertiaryTokens(dark)
	case components.ButtonGhost:
		return tactileGhostTokens(dark)
	case components.ButtonLink:
		return tactileTextTokens(dark)
	default:
		return tactileSecondaryTokens(dark)
	}
}

func tactileSolidVariantTokens(restBg, hoverBg, pressedBg, fg ui.Color, dark bool) tactileVariantTokens {
	mkGrad := func(base ui.Color) (ui.Color, ui.Color) {
		return base.Mix(ui.Hex("#FFFFFF"), .07), base.Mix(ui.Hex("#000000"), .07)
	}
	restFrom, restTo := mkGrad(restBg)
	hovFrom, hovTo := mkGrad(hoverBg)
	prsFrom, prsTo := mkGrad(pressedBg)
	contactA, liftA := float32(.18), float32(.28)
	if dark {
		contactA, liftA = .26, .38
	}
	vt := buildFilledVariantTokens(tactileFilledPalette{
		restFrom: restFrom, restTo: restTo, hovFrom: hovFrom, hovTo: hovTo,
		restEdge: restTo.Mix(ui.Hex("#000000"), .22), hovEdge: hovTo.Mix(ui.Hex("#000000"), .22), prsEdge: prsTo.Mix(ui.Hex("#000000"), .25),
		restLabel: fg, hovLabel: fg, prsLabel: fg, labelShadow: ui.RGBA(0, 0, 0, .28),
		topHi: ui.RGBA(255, 255, 255, .18), topHiHov: ui.RGBA(255, 255, 255, .20), botShade: ui.RGBA(0, 0, 0, .22),
		prsInset: ui.RGBA(0, 0, 0, .40),
		contact:  ui.RGBA(15, 23, 42, contactA), contactHov: ui.RGBA(15, 23, 42, contactA),
		lift: ui.RGBA(15, 23, 42, liftA), liftHov: ui.RGBA(15, 23, 42, liftA),
	})
	vt.Pressed.FaceFrom, vt.Pressed.FaceTo = prsTo, prsFrom
	return vt
}

func tactileLightTintedTokens(restBg, hoverBg, pressedBg, restEdge, hoverEdge, pressedEdge, fg ui.Color, dark bool) tactileVariantTokens {
	base := tactileSecondaryTokens(dark)
	mixFace := func(c ui.Color) (ui.Color, ui.Color) {
		if dark {
			return c.Mix(ui.Hex("#FFFFFF"), .05), c.Mix(ui.Hex("#000000"), .06)
		}
		return c.Mix(ui.Hex("#FFFFFF"), .35), c
	}
	rFrom, rTo := mixFace(restBg)
	hFrom, hTo := mixFace(hoverBg)
	pFrom, pTo := mixFace(pressedBg)
	base.Rest.FaceFrom, base.Rest.FaceTo, base.Rest.Edge, base.Rest.Label = rFrom, rTo, restEdge, fg
	base.Hover.FaceFrom, base.Hover.FaceTo, base.Hover.Edge, base.Hover.Label = hFrom, hTo, hoverEdge, fg
	base.Pressed.FaceFrom, base.Pressed.FaceTo, base.Pressed.Edge, base.Pressed.Label = pTo, pFrom, pressedEdge, fg
	return base
}

func highContrastVariantTokens(c *ui.Context, vt tactileVariantTokens) tactileVariantTokens {
	t := tokens(c)
	out := vt
	out.Rest.Inset, out.Rest.Drop = [2]tactileShadowLayer{}, [2]tactileShadowLayer{}
	out.Hover.Inset, out.Hover.Drop = [2]tactileShadowLayer{}, [2]tactileShadowLayer{}
	out.Pressed.Inset, out.Pressed.Drop = [2]tactileShadowLayer{}, [2]tactileShadowLayer{}
	if !out.IsText {
		if out.Rest.Edge.A == 0 {
			out.Rest.Edge = t.Color.BorderDefault
		}
		out.Hover.Edge, out.Pressed.Edge = t.Color.FgPrimary, t.Color.FgPrimary
	}
	return out
}

const tactileButtonMaterialRefHeight = float32(56)

type tactileButtonMetrics struct {
	LabelSize, U, Height, PaddingX, IconPaddingX, IconGap, Radius, Border, IconSize float32
	PressOffsetY, TextShadowY, ArrowSize, ArrowGap, ArrowNudgeX                     float32
	UnderlineThickness, UnderlineOffset                                             float32
}

func tactileButtonMetricsFor(c *ui.Context, size controlSize) tactileButtonMetrics {
	t := tokens(c)
	switch size {
	case sizeSM:
		labelSize := c.Theme().Rem(0.92)
		height := max(t.Control.XS, float32(math.Ceil(float64(labelSize+10))))
		return tactileButtonMetrics{
			LabelSize:          labelSize,
			U:                  height / tactileButtonMaterialRefHeight,
			Height:             height,
			PaddingX:           t.Density.Row,
			IconPaddingX:       t.Density.Row - 2,
			IconGap:            4,
			Radius:             t.Radius.SM,
			Border:             1,
			IconSize:           13,
			PressOffsetY:       1,
			TextShadowY:        -1,
			ArrowSize:          12,
			ArrowGap:           4,
			ArrowNudgeX:        2,
			UnderlineThickness: 1,
			UnderlineOffset:    2,
		}
	case sizeLG:
		labelSize := t.Type.Body
		height := max(t.Control.MD, float32(math.Ceil(float64(labelSize+16))))
		return tactileButtonMetrics{
			LabelSize:          labelSize,
			U:                  height / tactileButtonMaterialRefHeight,
			Height:             height,
			PaddingX:           t.Density.Stack + 2,
			IconPaddingX:       t.Density.Row + 2,
			IconGap:            6,
			Radius:             t.Radius.Control,
			Border:             1,
			IconSize:           14,
			PressOffsetY:       1,
			TextShadowY:        -1,
			ArrowSize:          14,
			ArrowGap:           5,
			ArrowNudgeX:        2.5,
			UnderlineThickness: 1,
			UnderlineOffset:    2,
		}
	default:
		labelSize := t.Type.Caption
		height := max(t.Control.SM, float32(math.Ceil(float64(labelSize+14))))
		return tactileButtonMetrics{
			LabelSize:          labelSize,
			U:                  height / tactileButtonMaterialRefHeight,
			Height:             height,
			PaddingX:           t.Density.Row + 2,
			IconPaddingX:       t.Density.Row,
			IconGap:            5,
			Radius:             t.Radius.SM,
			Border:             1,
			IconSize:           14,
			PressOffsetY:       1,
			TextShadowY:        -1,
			ArrowSize:          13,
			ArrowGap:           4,
			ArrowNudgeX:        2,
			UnderlineThickness: 1,
			UnderlineOffset:    2,
		}
	}
}

func buttonMotionScale() float64 {
	if motionPlayback <= 0 {
		return 1
	}
	return 1 / motionPlayback
}

func scaledButtonDuration(d time.Duration) time.Duration {
	if motionInstant {
		return time.Millisecond
	}
	return max(time.Duration(float64(d)*buttonMotionScale()), time.Millisecond)
}

func applyTactileButtonMaterial(c *ui.Context, b ui.Element, vt tactileVariantTokens, m tactileButtonMetrics) (labelColor, underlineColor ui.Color, hovered, pressed bool) {
	if c.Preferences().HighContrast {
		vt = highContrastVariantTokens(c, vt)
	}
	disabled := b.IsDisabled()
	pressed = !disabled && b.Pressed()
	hovered = !disabled && !pressed && b.Hovered()

	target, targetUnderline := vt.Rest, vt.Underline
	switch {
	case pressed:
		target, targetUnderline = vt.Pressed, vt.UnderlinePressed
	case hovered:
		target, targetUnderline = vt.Hover, vt.UnderlineHover
	}

	colorAnim := ui.Animation{Duration: scaledButtonDuration(buttonColorDuration), Ease: motionEaseOut}
	transformAnim := ui.Animation{Duration: scaledButtonDuration(buttonTransformDuration), Ease: motionEaseOut}

	gradFrom := b.AnimateColor("tactile-grad-from", target.FaceFrom, colorAnim)
	gradTo := b.AnimateColor("tactile-grad-to", target.FaceTo, colorAnim)
	edgeColor := b.AnimateColor("tactile-edge", target.Edge, colorAnim)
	labelColor = b.AnimateColor("tactile-label", target.Label, colorAnim)
	if vt.IsText {
		underlineColor = b.AnimateColor("tactile-underline", targetUnderline, colorAnim)
	}
	pressY := b.AnimateTo("tactile-press-y", target.PressY*m.PressOffsetY, transformAnim)

	b.Radius(m.Radius).TextColor(labelColor)
	if vt.LabelShadow.A > 0 && !c.Preferences().HighContrast {
		b.TextShadow(0, m.TextShadowY, 0, vt.LabelShadow)
	} else {
		b.TextShadow(0, 0, 0, ui.Color{})
	}
	if pressY != 0 {
		b.Translate(0, pressY)
	}

	if vt.IsText {
		b.Background(ui.Color{}).Border(0, ui.Color{}).NoShadow()
		return labelColor, underlineColor, hovered, pressed
	}

	b.LinearGradient(ui.LinearGradient{From: gradFrom, To: gradTo, Angle: 180})
	b.Border(m.Border, edgeColor)
	b.NoShadow()
	for _, in := range target.Inset {
		s := in.scaled(m.U)
		b.InsetShadow(s.X, s.Y, s.Blur, s.Spread, s.Color)
	}
	for _, dr := range target.Drop {
		s := dr.scaled(m.U)
		b.Shadow(s.X, s.Y, s.Blur, s.Spread, s.Color)
	}
	b.Transition(ui.ElementTransition{
		Duration: scaledButtonDuration(buttonShadowDuration),
		Ease:     motionEaseOut,
		Shadows:  true,
	})
	return labelColor, underlineColor, hovered, pressed
}

func applyDeferredButtonFace(b ui.Element, rad float32, hoverBg, pressedBg, hoverBorder, pressedBorder ui.Color) {
	var faceBg, faceBorder ui.Color
	resolved := false
	b.Draw(func(p *ui.Painter, r ui.Rect) {
		if !resolved {
			resolved = true
			if b.Valid() && !b.IsDisabled() {
				switch {
				case b.Pressed():
					faceBg, faceBorder = pressedBg, pressedBorder
				case b.Hovered():
					faceBg, faceBorder = hoverBg, hoverBorder
				}
			}
		}
		if faceBg.A > 0 {
			p.Fill(r, faceBg, rad)
		}
		if faceBorder.A > 0 {
			inset := ui.Rect{X: r.X + 0.5, Y: r.Y + 0.5, W: max(0, r.W-1), H: max(0, r.H-1)}
			p.Stroke(inset, faceBorder, max(0, rad-0.5), 1)
		}
	})
}
