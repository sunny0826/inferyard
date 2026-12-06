package pages

import (
	"time"

	"github.com/egoist/mygo/ui"
)

const tactileButtonBaseLabelSize = float32(14)

type tactileButtonMetrics struct {
	LabelSize          float32
	U                  float32
	Height             float32
	PaddingX           float32
	IconPaddingX       float32
	IconGap            float32
	Radius             float32
	Border             float32
	IconSize           float32
	PressOffsetY       float32
	TextShadowY        float32
	ArrowSize          float32
	ArrowGap           float32
	ArrowNudgeX        float32
	UnderlineThickness float32
	UnderlineOffset    float32
}

func tactileButtonMetricsForLabel(labelSize float32) tactileButtonMetrics {
	if labelSize <= 0 {
		labelSize = tactileButtonBaseLabelSize
	}
	u := labelSize / tactileButtonBaseLabelSize
	return tactileButtonMetrics{
		LabelSize:          labelSize,
		U:                  u,
		Height:             40 * u,
		PaddingX:           18 * u,
		IconPaddingX:       15 * u,
		IconGap:            8 * u,
		Radius:             10 * u,
		Border:             1 * u,
		IconSize:           16 * u,
		PressOffsetY:       1 * u,
		TextShadowY:        -1 * u,
		ArrowSize:          15 * u,
		ArrowGap:           6 * u,
		ArrowNudgeX:        3 * u,
		UnderlineThickness: 1 * u,
		UnderlineOffset:    2 * u,
	}
}

func tactileButtonLabelSize(c *ui.Context, size controlSize) float32 {
	base := tactileButtonBaseLabelSize
	switch size {
	case sizeSM:
		base = 12
	case sizeLG:
		base = 16
	}
	if s := c.Preferences().TextScale; s > 0 && s != 1 {
		base *= s
	}
	return base
}

func tactileButtonMetricsFor(c *ui.Context, size controlSize) tactileButtonMetrics {
	return tactileButtonMetricsForLabel(tactileButtonLabelSize(c, size))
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

	target := vt.Rest
	targetUnderline := vt.Underline
	switch {
	case pressed:
		target = vt.Pressed
		targetUnderline = vt.UnderlinePressed
	case hovered:
		target = vt.Hover
		targetUnderline = vt.UnderlineHover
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
