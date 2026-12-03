package pages

import "github.com/egoist/mygo/ui"

type tactileButtonFaceSpec struct {
	radius         float32
	restBg         ui.Color
	hoverBg        ui.Color
	pressedBg      ui.Color
	disabledBg     ui.Color
	restBorder     ui.Color
	hoverBorder    ui.Color
	pressedBorder  ui.Color
	disabledBorder ui.Color
	topHighlight   ui.Color
	bottomLip      ui.Color
	shadowColor    ui.Color
	shadowBlur     float32
	shadowY        float32
}

func solidButtonRim(fill ui.Color) (border, topHighlight, bottomLip ui.Color) {
	lum := 0.2126*float64(fill.R) + 0.7152*float64(fill.G) + 0.0722*float64(fill.B)
	if lum > 152 {
		return fill.Mix(ui.Hex("#000000"), .14), ui.RGBA(255, 255, 255, .45), ui.RGBA(0, 0, 0, .06)
	}
	return fill.Mix(ui.Hex("#000000"), .18), ui.RGBA(255, 255, 255, .20), ui.RGBA(0, 0, 0, .14)
}

func tactileNeutralDepth(dark bool) (topHighlight, bottomLip, shadowColor ui.Color, shadowY, shadowBlur float32) {
	if dark {
		return ui.RGBA(255, 255, 255, .09), ui.RGBA(0, 0, 0, .22), ui.RGBA(0, 0, 0, .38), 1, 2.5
	}
	return ui.RGBA(255, 255, 255, .85), ui.RGBA(15, 23, 42, .065), ui.RGBA(15, 23, 42, .095), 1.25, 2.6
}

func tactileSolidShadow(dark bool) (shadowColor ui.Color, shadowY, shadowBlur float32) {
	if dark {
		return ui.RGBA(0, 0, 0, .38), 1, 3
	}
	return ui.RGBA(15, 23, 42, .16), 1, 2.5
}

func applyTactileButtonFace(b ui.Element, spec tactileButtonFaceSpec) {
	// Reserve 1px border geometry cleanly while letting Draw own the full tactile face
	// (outer shadow, fill, inner 1px bevel, and crisp half-pixel border) at paint time
	// so chained .Disabled(true) always suppresses shadow, bevel, and hover states.
	b.Background(ui.Color{}).Border(1, ui.Color{}).NoShadow()
	var (
		resolved bool
		disabled bool
		pressed  bool
		bg       ui.Color
		border   ui.Color
	)
	b.Draw(func(p *ui.Painter, r ui.Rect) {
		if !resolved {
			resolved = true
			if b.Valid() {
				disabled = b.IsDisabled()
				if disabled {
					bg = spec.disabledBg
					if bg.A == 0 {
						bg = spec.restBg
					}
					border = spec.disabledBorder
					if border.A == 0 {
						border = spec.restBorder
					}
				} else if b.Pressed() {
					pressed = true
					bg, border = spec.pressedBg, spec.pressedBorder
				} else if b.Hovered() {
					bg, border = spec.hoverBg, spec.hoverBorder
				} else {
					bg, border = spec.restBg, spec.restBorder
				}
			}
		}
		rad := spec.radius
		if !disabled && !pressed && spec.shadowColor.A > 0 {
			p.Shadow(r, rad, 0, spec.shadowY, spec.shadowBlur, 0, spec.shadowColor)
			p.Shadow(r, rad, 0, 0.5, 0.75, 0, spec.shadowColor.Alpha(.65))
		}
		if bg.A > 0 {
			p.Fill(r, bg, rad)
		}
		if !disabled && !pressed && (spec.topHighlight.A > 0 || spec.bottomLip.A > 0) {
			inner := ui.Rect{X: r.X + 1, Y: r.Y + 1, W: max(0, r.W-2), H: max(0, r.H-2)}
			if inner.W > 0 && inner.H > 2 {
				p.Clip(inner, max(0, rad-1), func() {
					if spec.topHighlight.A > 0 {
						p.Fill(ui.Rect{X: inner.X, Y: inner.Y, W: inner.W, H: 1}, spec.topHighlight, 0)
					}
					if spec.bottomLip.A > 0 {
						p.Fill(ui.Rect{X: inner.X, Y: inner.Y + inner.H - 1, W: inner.W, H: 1}, spec.bottomLip, 0)
					}
				})
			}
		}
		if border.A > 0 {
			inset := ui.Rect{X: r.X + 0.5, Y: r.Y + 0.5, W: max(0, r.W-1), H: max(0, r.H-1)}
			p.Stroke(inset, border, max(0, rad-0.5), 1)
		}
	})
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
