package pages

import (
	"math"

	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/components"
	"inferyard/studio/internal/icons/remixicon"
)

func studioSquareIconMetrics(t designTokens) tactileButtonMetrics {
	return tactileButtonMetricsForLabel(t.Control.MD * tactileButtonBaseLabelSize / 40)
}

func studioSquareIconButton(
	c *ui.Context,
	icon func() *ui.SVG,
	label string,
	vt tactileVariantTokens,
) ui.Element {
	t := tokens(c)
	m := studioSquareIconMetrics(t)
	b := ui.ButtonBase(c).
		Size(t.Control.MD, t.Control.MD).
		Shrink(0).
		AlignSelf(ui.Start).
		AlignItems(ui.Center).
		Justify(ui.Center)
	if label != "" {
		b.Label(label)
		studioTooltip(c, b, label)
	}
	fg, _, _, _ := applyTactileButtonMaterial(c, b, vt, m)
	b.Children(func() {
		components.Icon(c, icon).Size(15, 15).TextColor(fg).Role(ui.RoleNone)
	})
	return b
}

func neutralTactileIconFace(c *ui.Context) tactileVariantTokens {
	return tactileSecondaryTokens(c.Theme().Dark)
}

func outlineIconButton(c *ui.Context, icon func() *ui.SVG, label string) ui.Element {
	return studioSquareIconButton(c, icon, label, neutralTactileIconFace(c))
}

func primaryIconButton(c *ui.Context, icon func() *ui.SVG, label string) ui.Element {
	return studioSquareIconButton(c, icon, label, tactilePrimaryTokens(c.Theme().Dark))
}

func dangerIconButton(c *ui.Context, icon func() *ui.SVG, label string) ui.Element {
	theme := c.Theme()
	t := tokens(c)
	danger := t.State.Danger
	bp := paletteFor(theme.Dark).buttons
	baseSec := tactileSecondaryTokens(theme.Dark)
	fg := danger.Mix(theme.Text, .18)
	hovBg := theme.Surface.Mix(danger, .10)
	prsBg := theme.Surface.Mix(danger, .18)
	hovBorder := danger.Alpha(.45)
	prsBorder := danger.Alpha(.62)
	if bp.dangerFg.A > 0 && !c.Preferences().HighContrast {
		fg = bp.dangerFg
		if bp.dangerBg.A > 0 {
			hovBg = bp.dangerBg
		}
		if bp.dangerPressed.A > 0 {
			prsBg = bp.dangerPressed
		}
		if bp.dangerBorder.A > 0 {
			hovBorder = bp.dangerBorder
			prsBorder = bp.dangerBorder
		}
	}
	vt := tactileLightTintedTokens(baseSec.Rest.FaceTo, hovBg, prsBg, baseSec.Rest.Edge, hovBorder, prsBorder, fg, theme.Dark)
	vt.Rest.FaceFrom = baseSec.Rest.FaceFrom
	vt.Rest.FaceTo = baseSec.Rest.FaceTo
	if c.Preferences().HighContrast {
		vt.Rest.Edge, vt.Hover.Edge, vt.Pressed.Edge = danger, danger, danger
	}
	return studioSquareIconButton(c, icon, label, vt)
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

func refreshIconButton(c *ui.Context, label string, active bool) ui.Element {
	t := tokens(c)
	m := studioSquareIconMetrics(t)
	b := ui.ButtonBase(c).
		Size(t.Control.MD, t.Control.MD).
		Shrink(0).
		AlignSelf(ui.Start).
		AlignItems(ui.Center).
		Justify(ui.Center).
		Label(label)
	fg, _, _, _ := applyTactileButtonMaterial(c, b, neutralTactileIconFace(c), m)
	angle := spinRefreshAngle(c, b, active)
	b.Children(func() {
		icon := components.Icon(c, remixicon.RefreshCw).Size(15, 15).TextColor(fg)
		if angle != 0 {
			icon.Rotate(angle)
		}
	})
	studioTooltip(c, b, label)
	return b
}

func iconButtonWithTooltip(c *ui.Context, tip string, render func() ui.Element) ui.Element {
	return withDisabledTooltip(c, tip, render)
}
