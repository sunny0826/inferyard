package pages

import (
	"math"

	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/components"
	"inferyard/studio/internal/icons/remixicon"
)

func hoverPressColor(el ui.Element, rest, hover, pressed ui.Color, disabled bool) ui.Color {
	if !disabled {
		if el.Pressed() {
			return pressed
		}
		if el.Hovered() {
			return hover
		}
	}
	return rest
}

func applyHoverPressBg(el ui.Element, rest, hover, pressed ui.Color, disabled bool) ui.Element {
	if bg := hoverPressColor(el, rest, hover, pressed, disabled); bg.A > 0 {
		el.Background(bg)
	}
	return el
}

func studioSquareIconMetrics(t designTokens) tactileButtonMetrics {
	return tactileButtonMetricsForLabel(t.Control.MD * tactileButtonBaseLabelSize / 40)
}

func studioSquareIconButtonRender(c *ui.Context, label string, vt tactileVariantTokens, renderIcon func(b ui.Element, fg ui.Color)) ui.Element {
	t := tokens(c)
	b := ui.ButtonBase(c).Size(t.Control.MD, t.Control.MD).Shrink(0).AlignSelf(ui.Start).AlignItems(ui.Center).Justify(ui.Center)
	if label != "" {
		b.Label(label)
		studioTooltip(c, b, label)
	}
	fg, _, _, _ := applyTactileButtonMaterial(c, b, vt, studioSquareIconMetrics(t))
	renderIcon(b, fg)
	return b
}

func studioSquareIconButton(c *ui.Context, icon func() *ui.SVG, label string, vt tactileVariantTokens) ui.Element {
	return studioSquareIconButtonRender(c, label, vt, func(b ui.Element, fg ui.Color) {
		b.Children(func() { components.Icon(c, icon).Size(15, 15).TextColor(fg).Role(ui.RoleNone) })
	})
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
	return studioSquareIconButton(c, icon, label, quietDangerButtonTokens(c, .10, .18, .45, .62))
}

func cardSquareIconButtonR(
	c *ui.Context,
	icon func() *ui.SVG,
	label string,
	size, rad, iconSize float32,
	bg, hoverBg, pressedBg, border, hoverBorder, pressedBorder, fg, hoverFg ui.Color,
) ui.Element {
	b := ui.ButtonBase(c).
		Size(size, size).Shrink(0).Radius(rad).
		AlignSelf(ui.Center).AlignItems(ui.Center).Justify(ui.Center).
		Background(bg).Border(1, border).TextColor(fg)
	if label != "" {
		b.Label(label)
		studioTooltip(c, b, label)
	}
	applyDeferredButtonFace(b, rad, hoverBg, pressedBg, hoverBorder, pressedBorder)
	iconColor := fg
	if !b.IsDisabled() && (b.Hovered() || b.Pressed()) && hoverFg.A > 0 {
		iconColor = hoverFg
	}
	if icon != nil {
		b.Children(func() { components.Icon(c, icon).Size(iconSize, iconSize).TextColor(iconColor).Role(ui.RoleNone) })
	}
	return b
}

func cardSquareIconButton(
	c *ui.Context,
	icon func() *ui.SVG,
	label string,
	size, iconSize float32,
	bg, hoverBg, pressedBg, border, hoverBorder, pressedBorder, fg, hoverFg ui.Color,
) ui.Element {
	return cardSquareIconButtonR(c, icon, label, size, tokens(c).Radius.SM, iconSize, bg, hoverBg, pressedBg, border, hoverBorder, pressedBorder, fg, hoverFg)
}

func cardPrimaryIconButton(c *ui.Context, icon func() *ui.SVG, label string) ui.Element {
	t := tokens(c)
	bg, border, fg := t.Color.AccentSubtleBg, t.Color.Accent.Alpha(.28), t.Color.Accent
	if c.Theme().Dark {
		bg, border, fg = t.Color.Accent.Alpha(.16), t.Color.Accent.Alpha(.42), t.Color.Accent.Mix(t.Color.FgPrimary, .42)
	}
	if c.Preferences().HighContrast {
		border, fg = t.Color.Accent, t.Color.FgPrimary
	}
	return cardSquareIconButton(c, icon, label, t.Control.SM, 14, bg, t.Color.Accent, t.Color.AccentPressed, border, t.Color.Accent, t.Color.AccentPressed, fg, t.Color.FgOnAccent)
}

func cardGhostIconButton(c *ui.Context, icon func() *ui.SVG, label string) ui.Element {
	t := tokens(c)
	transparent := ui.RGBA(0, 0, 0, 0)
	border := transparent
	if c.Preferences().HighContrast {
		border = t.Color.BorderDefault
	}
	return cardSquareIconButton(c, icon, label, t.Control.SM, 14, transparent, t.Color.SurfaceHover, t.Color.SurfacePressed, border, t.Color.BorderDefault, t.Color.BorderStrong, t.Color.FgSecondary, t.Color.FgPrimary)
}

func cardDangerIconButton(c *ui.Context, icon func() *ui.SVG, label string) ui.Element {
	t, theme := tokens(c), c.Theme()
	danger := t.State.Danger
	transparent := ui.RGBA(0, 0, 0, 0)
	fg, border, hoverBorder := t.Color.FgSecondary, transparent, danger.Alpha(.42)
	if c.Preferences().HighContrast {
		fg, border, hoverBorder = danger, danger, danger
	}
	return cardSquareIconButton(c, icon, label, t.Control.SM, 14, transparent, theme.Surface.Mix(danger, .14), theme.Surface.Mix(danger, .24), border, hoverBorder, danger.Alpha(.65), fg, danger)
}

func cardActiveDangerIconButton(c *ui.Context, icon func() *ui.SVG, label string) ui.Element {
	t, theme := tokens(c), c.Theme()
	danger := t.State.Danger
	pressedBg := danger.Mix(theme.Text, .14)
	return cardSquareIconButton(c, icon, label, t.Control.SM, 13, theme.Surface.Mix(danger, .10), danger, pressedBg, danger.Alpha(.34), danger, pressedBg, danger, solidContrastFg(danger))
}

func compactPaginationIconButton(c *ui.Context, icon func() *ui.SVG, label string) ui.Element {
	t := tokens(c)
	return cardSquareIconButton(c, icon, label, t.Control.SM, 14, t.Color.Surface, t.Color.SurfaceHover, t.Color.SurfacePressed, t.Color.BorderDefault, t.Color.BorderStrong, t.Color.BorderStrong, t.Color.FgPrimary, t.Color.FgPrimary)
}

func spinRefreshAngle(c *ui.Context, b ui.Element, active bool) float32 {
	state := ui.Local(b, "refresh-icon-spin", func() spinIconState { return spinIconState{} })
	now := c.Now()
	if active {
		if !state.spinning {
			state.spinning, state.startedAt, state.angle = true, now, 0
		}
		state.stopAt = 0
	} else if state.spinning && state.stopAt == 0 {
		state.stopAt = math.Max(1, math.Ceil(state.angle/360)) * 360
	}
	if !state.spinning {
		return 0
	}
	if c.Preferences().ReduceMotion {
		if !active {
			state.spinning, state.angle = false, 0
		}
		return 0
	}
	elapsed := now.Sub(state.startedAt).Seconds()
	deg := elapsed * 600
	if elapsed < 0.64 && state.stopAt == 360 {
		deg = float64(ui.EaseInOut(float32(elapsed/0.64))) * 360
	}
	state.angle = deg
	if state.stopAt > 0 && state.angle >= state.stopAt {
		state.spinning, state.angle, state.stopAt = false, 0, 0
		return 0
	}
	c.AnimationFrame()
	return float32(math.Mod(state.angle, 360))
}

func refreshIconButton(c *ui.Context, label string, active bool) ui.Element {
	return studioSquareIconButtonRender(c, label, neutralTactileIconFace(c), func(b ui.Element, fg ui.Color) {
		angle := spinRefreshAngle(c, b, active)
		b.Children(func() {
			icon := components.Icon(c, remixicon.RefreshCw).Size(15, 15).TextColor(fg)
			if angle != 0 {
				icon.Rotate(angle)
			}
		})
	})
}

func iconButtonWithTooltip(c *ui.Context, tip string, render func() ui.Element) ui.Element {
	return withDisabledTooltip(c, tip, render)
}

func headerControlSize(c *ui.Context) float32 { return max(float32(28), c.Theme().Rem(2)) }
func headerIconSize(c *ui.Context) float32    { return max(float32(15), c.Theme().Rem(1.25)) }

func headerHeading(c *ui.Context, title string) ui.Element {
	t := tokens(c)
	el := ui.Text(c, title).FontWeight(600).FontSize(t.Type.HeaderTitle).TextColor(t.Color.FgPrimary).
		Role(ui.RoleHeading).Level(1).SingleLine().MinWidth(0)
	studioTooltipIfTruncated(c, el, title, title, t.Type.HeaderTitle, true)
	return el
}

func headerActionDivider(c *ui.Context) {
	ui.Box(c).Width(1).Height(16).Shrink(0).AlignSelf(ui.Center).Background(tokens(c).Color.BorderSubtle).Margin(0, 4, 0, 4)
}

func headerPlainIconButtonBase(c *ui.Context, label string) (ui.Element, float32) {
	t := tokens(c)
	sz, glyph, rad := headerControlSize(c), headerIconSize(c), max(t.Radius.SM, t.Radius.Control-2)
	transparent := ui.RGBA(0, 0, 0, 0)
	border, hoverBorder := transparent, transparent
	if c.Preferences().HighContrast {
		border, hoverBorder = t.Color.BorderDefault, t.Color.BorderStrong
	}
	b := cardSquareIconButtonR(c, nil, label, sz, rad, glyph, transparent, t.Color.FgPrimary.Alpha(0.08), t.Color.FgPrimary.Alpha(0.14), border, hoverBorder, hoverBorder, t.Color.FgSecondary, ui.Color{})
	return b, glyph
}

func headerPlainIconButton(c *ui.Context, icon func() *ui.SVG, label string) ui.Element {
	b, glyph := headerPlainIconButtonBase(c, label)
	b.Children(func() {
		components.Icon(c, icon).Size(glyph, glyph).TextColor(tokens(c).Color.FgSecondary).Role(ui.RoleNone)
	})
	return b
}

func headerRefreshIconButton(c *ui.Context, label string, active bool) ui.Element {
	b, glyph := headerPlainIconButtonBase(c, label)
	angle := spinRefreshAngle(c, b, active)
	b.Children(func() {
		icon := components.Icon(c, remixicon.RefreshCw).Size(glyph, glyph).TextColor(tokens(c).Color.FgSecondary).Role(ui.RoleNone)
		if angle != 0 {
			icon.Rotate(angle)
		}
	})
	return b
}

func headerDangerIconButton(c *ui.Context, icon func() *ui.SVG, label string) ui.Element {
	t, theme := tokens(c), c.Theme()
	sz, rad, danger := headerControlSize(c), max(t.Radius.SM, t.Radius.Control-2), t.State.Danger
	border, hoverBorder := danger.Alpha(.30), danger.Alpha(.55)
	if c.Preferences().HighContrast {
		border, hoverBorder = danger, danger
	}
	return cardSquareIconButtonR(c, icon, label, sz, rad, 13, theme.Surface.Mix(danger, .10), theme.Surface.Mix(danger, .18), theme.Surface.Mix(danger, .26), border, hoverBorder, danger, danger, danger)
}

func headerPrimaryCTAButton(c *ui.Context, icon func() *ui.SVG, visibleLabel, accessibleLabel string) ui.Element {
	t := tokens(c)
	sz := headerControlSize(c)
	m := tactileButtonMetricsForLabel(sz * tactileButtonBaseLabelSize / 40)
	padLeft := float32(10)
	if icon != nil {
		padLeft = 8
	}
	a11y := accessibleLabel
	if a11y == "" {
		a11y = visibleLabel
	}
	b := ui.ButtonBase(c).Height(sz).Shrink(0).Padding(0, 10, 0, padLeft).
		AlignSelf(ui.Center).AlignItems(ui.Center).Justify(ui.Center).Label(a11y)
	fg, _, _, _ := applyTactileButtonMaterial(c, b, tactilePrimaryTokens(c.Theme().Dark), m)
	b.Children(func() {
		ui.Row(c).AlignItems(ui.Center).Gap(5).Children(func() {
			if icon != nil {
				components.Icon(c, icon).Size(14, 14).TextColor(fg).Role(ui.RoleNone)
			}
			ui.Text(c, visibleLabel).FontSize(t.Type.Caption).FontWeight(600).SingleLine().TextColor(fg)
		})
	})
	if accessibleLabel != "" && accessibleLabel != visibleLabel {
		studioTooltip(c, b, accessibleLabel)
	}
	return b
}
