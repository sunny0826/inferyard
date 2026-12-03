package pages

import (
	"math"

	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/components"
	"inferyard/studio/internal/icons/remixicon"
)

// studioSquareIconButton builds a Control.MD tactile square icon button with deferred paint-time
// shadow, bevel, and hover/press resolution so chained .Disabled(true) never shows elevation or hover tint.
func studioSquareIconButton(
	c *ui.Context,
	icon func() *ui.SVG,
	label string,
	face tactileButtonFaceSpec,
	fg ui.Color,
) ui.Element {
	t := tokens(c)
	b := ui.ButtonBase(c).
		Size(t.Control.MD, t.Control.MD).
		Shrink(0).
		Radius(face.radius).
		AlignSelf(ui.Start).
		AlignItems(ui.Center).
		Justify(ui.Center).
		TextColor(fg)
	if label != "" {
		b.Label(label)
		studioTooltip(c, b, label)
	}
	applyTactileButtonFace(b, face)
	b.Children(func() {
		components.Icon(c, icon).Size(15, 15).TextColor(fg).Role(ui.RoleNone)
	})
	return b
}

func neutralTactileIconFace(c *ui.Context) tactileButtonFaceSpec {
	t := tokens(c)
	dark := c.Theme().Dark
	bp := paletteFor(dark).buttons
	restBg, hovBg, prsBg := t.Color.Surface, t.Color.SurfaceHover, t.Color.SurfacePressed
	restBdr, hovBdr := t.Color.BorderDefault, t.Color.BorderStrong
	if bp.secondaryBg.A > 0 && !c.Preferences().HighContrast {
		restBg, hovBg, prsBg = bp.secondaryBg, bp.secondaryHover, bp.secondaryPressed
		restBdr = bp.secondaryBorder
		if bp.secondaryBorderHover.A > 0 {
			hovBdr = bp.secondaryBorderHover
		}
	}
	topHi, botLip, shCol, shY, shBlur := tactileNeutralDepth(dark)
	if c.Preferences().HighContrast {
		topHi, botLip, shCol = ui.Color{}, ui.Color{}, ui.Color{}
	}
	return tactileButtonFaceSpec{
		radius:         t.Radius.Control,
		restBg:         restBg,
		hoverBg:        hovBg,
		pressedBg:      prsBg,
		disabledBg:     t.Color.Canvas.Mix(t.Color.Surface, .5),
		restBorder:     restBdr,
		hoverBorder:    hovBdr,
		pressedBorder:  hovBdr,
		disabledBorder: t.Color.BorderSubtle,
		topHighlight:   topHi,
		bottomLip:      botLip,
		shadowColor:    shCol,
		shadowY:        shY,
		shadowBlur:     shBlur,
	}
}

// outlineIconButton renders a tactile bordered icon-only button with an accessible label and hover tooltip.
func outlineIconButton(c *ui.Context, icon func() *ui.SVG, label string) ui.Element {
	return studioSquareIconButton(c, icon, label, neutralTactileIconFace(c), tokens(c).Color.FgPrimary)
}

// primaryIconButton renders a machined accent icon-only button with an accessible label and hover tooltip.
func primaryIconButton(c *ui.Context, icon func() *ui.SVG, label string) ui.Element {
	t := tokens(c)
	dark := c.Theme().Dark
	restBdr, topHi, botLip := solidButtonRim(t.Color.Accent)
	hovBdr, _, _ := solidButtonRim(t.Color.AccentHover)
	prsBdr, _, _ := solidButtonRim(t.Color.AccentPressed)
	shCol, shY, shBlur := tactileSolidShadow(dark)
	return studioSquareIconButton(c, icon, label, tactileButtonFaceSpec{
		radius:         t.Radius.Control,
		restBg:         t.Color.Accent,
		hoverBg:        t.Color.AccentHover,
		pressedBg:      t.Color.AccentPressed,
		disabledBg:     t.Color.Accent,
		restBorder:     restBdr,
		hoverBorder:    hovBdr,
		pressedBorder:  prsBdr,
		disabledBorder: t.Color.Accent,
		topHighlight:   topHi,
		bottomLip:      botLip,
		shadowColor:    shCol,
		shadowY:        shY,
		shadowBlur:     shBlur,
	}, t.Color.FgOnAccent)
}

// dangerIconButton renders a quiet tactile icon-only danger button that reveals danger tint on hover/press.
func dangerIconButton(c *ui.Context, icon func() *ui.SVG, label string) ui.Element {
	theme := c.Theme()
	t := tokens(c)
	danger := t.State.Danger
	bp := paletteFor(theme.Dark).buttons
	face := neutralTactileIconFace(c)
	fg := danger.Mix(theme.Text, .18)
	face.hoverBg = theme.Surface.Mix(danger, .10)
	face.pressedBg = theme.Surface.Mix(danger, .18)
	face.hoverBorder = danger.Alpha(.45)
	face.pressedBorder = danger.Alpha(.62)
	if bp.dangerFg.A > 0 && !c.Preferences().HighContrast {
		fg = bp.dangerFg
		if bp.dangerBg.A > 0 {
			face.hoverBg = bp.dangerBg
		}
		if bp.dangerPressed.A > 0 {
			face.pressedBg = bp.dangerPressed
		}
		if bp.dangerBorder.A > 0 {
			face.hoverBorder = bp.dangerBorder
			face.pressedBorder = bp.dangerBorder
		}
	}
	if c.Preferences().HighContrast {
		face.restBorder = danger
		face.hoverBorder = danger
		face.pressedBorder = danger
	}
	return studioSquareIconButton(c, icon, label, face, fg)
}

func cardSquareIconButton(
	c *ui.Context,
	icon func() *ui.SVG,
	label string,
	size, iconSize float32,
	bg, hoverBg, pressedBg, border, hoverBorder, pressedBorder, fg, hoverFg ui.Color,
) ui.Element {
	t := tokens(c)
	rad := t.Radius.SM
	b := ui.ButtonBase(c).
		Size(size, size).
		Shrink(0).
		Radius(rad).
		AlignSelf(ui.Center).
		AlignItems(ui.Center).
		Justify(ui.Center).
		Background(bg).
		Border(1, border).
		TextColor(fg)
	if label != "" {
		b.Label(label)
		studioTooltip(c, b, label)
	}
	applyDeferredButtonFace(b, rad, hoverBg, pressedBg, hoverBorder, pressedBorder)
	iconColor := fg
	if !b.IsDisabled() && (b.Hovered() || b.Pressed()) && hoverFg.A > 0 {
		iconColor = hoverFg
	}
	b.Children(func() {
		components.Icon(c, icon).Size(iconSize, iconSize).TextColor(iconColor).Role(ui.RoleNone)
	})
	return b
}

// cardPrimaryIconButton renders a refined 28x28 accent-tinted icon button for card headers.
func cardPrimaryIconButton(c *ui.Context, icon func() *ui.SVG, label string) ui.Element {
	t := tokens(c)
	bg := t.Color.AccentSubtleBg
	border := t.Color.Accent.Alpha(.28)
	fg := t.Color.Accent
	if c.Theme().Dark {
		bg = t.Color.Accent.Alpha(.16)
		border = t.Color.Accent.Alpha(.42)
		fg = t.Color.Accent.Mix(t.Color.FgPrimary, .42)
	}
	hoverBg := t.Color.Accent
	pressedBg := t.Color.AccentPressed
	hoverBorder := t.Color.Accent
	if c.Preferences().HighContrast {
		border = t.Color.Accent
		fg = t.Color.FgPrimary
	}
	return cardSquareIconButton(
		c, icon, label, t.Control.SM, 14,
		bg, hoverBg, pressedBg,
		border, hoverBorder, pressedBg,
		fg, t.Color.FgOnAccent,
	)
}

// cardGhostIconButton renders a low-noise 28x28 borderless-at-rest icon button for secondary card actions.
func cardGhostIconButton(c *ui.Context, icon func() *ui.SVG, label string) ui.Element {
	t := tokens(c)
	transparent := ui.RGBA(0, 0, 0, 0)
	border := transparent
	if c.Preferences().HighContrast {
		border = t.Color.BorderDefault
	}
	return cardSquareIconButton(
		c, icon, label, 28, 14,
		transparent, t.Color.SurfaceHover, t.Color.SurfacePressed,
		border, t.Color.BorderDefault, t.Color.BorderStrong,
		t.Color.FgSecondary, t.Color.FgPrimary,
	)
}

// cardDangerIconButton stays quiet at rest and reveals danger tint only on hover/press.
func cardDangerIconButton(c *ui.Context, icon func() *ui.SVG, label string) ui.Element {
	t := tokens(c)
	theme := c.Theme()
	danger := t.State.Danger
	transparent := ui.RGBA(0, 0, 0, 0)
	hoverBg := theme.Surface.Mix(danger, .14)
	pressedBg := theme.Surface.Mix(danger, .24)
	hoverBorder := danger.Alpha(.42)
	pressedBorder := danger.Alpha(.65)
	fg := t.Color.FgSecondary
	hoverFg := danger
	border := transparent
	if c.Preferences().HighContrast {
		fg = danger
		border = danger
		hoverBorder = danger
	}
	return cardSquareIconButton(
		c, icon, label, 28, 14,
		transparent, hoverBg, pressedBg,
		border, hoverBorder, pressedBorder,
		fg, hoverFg,
	)
}

// cardActiveDangerIconButton renders a visible soft-danger 28x28 button for active stop actions.
func cardActiveDangerIconButton(c *ui.Context, icon func() *ui.SVG, label string) ui.Element {
	t := tokens(c)
	theme := c.Theme()
	danger := t.State.Danger
	bg := theme.Surface.Mix(danger, .10)
	hoverBg := danger
	pressedBg := danger.Mix(theme.Text, .14)
	border := danger.Alpha(.34)
	return cardSquareIconButton(
		c, icon, label, 28, 13,
		bg, hoverBg, pressedBg,
		border, danger, pressedBg,
		danger, t.Color.FgOnAccent,
	)
}

// compactPaginationIconButton matches the Control.SM height of pagination controls.
func compactPaginationIconButton(c *ui.Context, icon func() *ui.SVG, label string) ui.Element {
	t := tokens(c)
	return cardSquareIconButton(
		c, icon, label, t.Control.SM, 14,
		t.Color.Surface, t.Color.SurfaceHover, t.Color.SurfacePressed,
		t.Color.BorderDefault, t.Color.BorderStrong, t.Color.BorderStrong,
		t.Color.FgPrimary, t.Color.FgPrimary,
	)
}

func spinRefreshAngle(c *ui.Context, b ui.Element, active bool) float32 {
	state := ui.Local(b, "refresh-icon-spin", func() spinIconState { return spinIconState{} })
	now := c.Now()
	if active {
		if !state.spinning {
			state.spinning = true
			state.startedAt = now
			state.angle = 0
		}
		state.stopAt = 0
	} else if state.spinning && state.stopAt == 0 {
		turns := math.Max(1, math.Ceil(state.angle/360))
		state.stopAt = turns * 360
	}
	if !state.spinning {
		return 0
	}
	if c.Preferences().ReduceMotion {
		if !active {
			state.spinning = false
			state.angle = 0
		}
		return 0
	}
	elapsed := now.Sub(state.startedAt).Seconds()
	deg := elapsed * 600
	if elapsed < 0.64 && state.stopAt == 360 {
		p := elapsed / 0.64
		deg = float64(ui.EaseInOut(float32(p))) * 360
	}
	state.angle = deg
	if state.stopAt > 0 && state.angle >= state.stopAt {
		state.spinning = false
		state.angle = 0
		state.stopAt = 0
		return 0
	}
	c.AnimationFrame()
	return float32(math.Mod(state.angle, 360))
}

// refreshIconButton renders a tactile icon-only refresh button with spinning RefreshCw feedback,
// accessible label, and hover tooltip.
func refreshIconButton(c *ui.Context, label string, active bool) ui.Element {
	t := tokens(c)
	face := neutralTactileIconFace(c)
	b := ui.ButtonBase(c).
		Size(t.Control.MD, t.Control.MD).
		Shrink(0).
		Radius(face.radius).
		AlignSelf(ui.Start).
		AlignItems(ui.Center).
		Justify(ui.Center).
		TextColor(t.Color.FgPrimary).
		Label(label)
	applyTactileButtonFace(b, face)
	angle := spinRefreshAngle(c, b, active)
	b.Children(func() {
		icon := components.Icon(c, remixicon.RefreshCw).Size(15, 15).TextColor(t.Color.FgPrimary)
		if angle != 0 {
			icon.Rotate(angle)
		}
	})
	studioTooltip(c, b, label)
	return b
}

// iconButtonWithTooltip renders an icon button and attaches a custom tooltip (including when disabled).
func iconButtonWithTooltip(c *ui.Context, tip string, render func() ui.Element) ui.Element {
	return withDisabledTooltip(c, tip, render)
}
