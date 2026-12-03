package pages

import (
	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/components"
	"inferyard/studio/internal/icons/remixicon"
)

func headerControlSize(c *ui.Context) float32 {
	return max(float32(28), c.Theme().Rem(2))
}

func headerIconSize(c *ui.Context) float32 {
	return max(float32(15), c.Theme().Rem(1.25))
}

func headerHeading(c *ui.Context, title string) ui.Element {
	t := tokens(c)
	return ui.Text(c, title).
		FontWeight(600).
		FontSize(t.Type.HeaderTitle).
		TextColor(t.Color.FgPrimary).
		Role(ui.RoleHeading).Level(1).
		SingleLine().MinWidth(0)
}

func headerActionDivider(c *ui.Context) {
	ui.Box(c).Width(1).Height(16).Shrink(0).AlignSelf(ui.Center).
		Background(tokens(c).Color.BorderSubtle).Margin(0, 4, 0, 4)
}

func headerPlainIconButtonBase(c *ui.Context, label string) (ui.Element, float32) {
	t := tokens(c)
	sz := headerControlSize(c)
	glyph := headerIconSize(c)
	rad := max(t.Radius.SM, t.Radius.Control-2)
	transparent := ui.RGBA(0, 0, 0, 0)
	border := transparent
	hoverBorder := transparent
	if c.Preferences().HighContrast {
		border = t.Color.BorderDefault
		hoverBorder = t.Color.BorderStrong
	}
	b := ui.ButtonBase(c).
		Size(sz, sz).
		Shrink(0).
		Radius(rad).
		AlignSelf(ui.Center).
		AlignItems(ui.Center).
		Justify(ui.Center).
		Background(transparent).
		Border(1, border).
		TextColor(t.Color.FgSecondary)
	if label != "" {
		b.Label(label)
		studioTooltip(c, b, label)
	}
	applyDeferredButtonFace(b, rad, t.Color.FgPrimary.Alpha(0.08), t.Color.FgPrimary.Alpha(0.14), hoverBorder, hoverBorder)
	return b, glyph
}

// headerPlainIconButton renders a borderless toolbar icon button matching the left
// sidebar header's plain chrome language, with deferred hover/press tinting.
func headerPlainIconButton(c *ui.Context, icon func() *ui.SVG, label string) ui.Element {
	t := tokens(c)
	b, glyph := headerPlainIconButtonBase(c, label)
	b.Children(func() {
		components.Icon(c, icon).Size(glyph, glyph).TextColor(t.Color.FgSecondary).Role(ui.RoleNone)
	})
	return b
}

func headerRefreshIconButton(c *ui.Context, label string, active bool) ui.Element {
	t := tokens(c)
	b, glyph := headerPlainIconButtonBase(c, label)
	angle := spinRefreshAngle(c, b, active)
	b.Children(func() {
		icon := components.Icon(c, remixicon.RefreshCw).Size(glyph, glyph).TextColor(t.Color.FgSecondary).Role(ui.RoleNone)
		if angle != 0 {
			icon.Rotate(angle)
		}
	})
	return b
}

func headerDangerIconButton(c *ui.Context, icon func() *ui.SVG, label string) ui.Element {
	t := tokens(c)
	theme := c.Theme()
	sz := headerControlSize(c)
	rad := max(t.Radius.SM, t.Radius.Control-2)
	danger := t.State.Danger
	bg := theme.Surface.Mix(danger, .10)
	hoverBg := theme.Surface.Mix(danger, .18)
	pressedBg := theme.Surface.Mix(danger, .26)
	border := danger.Alpha(.30)
	hoverBorder := danger.Alpha(.55)
	if c.Preferences().HighContrast {
		border = danger
		hoverBorder = danger
	}
	b := ui.ButtonBase(c).
		Size(sz, sz).
		Shrink(0).
		Radius(rad).
		AlignSelf(ui.Center).
		AlignItems(ui.Center).
		Justify(ui.Center).
		Background(bg).
		Border(1, border).
		TextColor(danger)
	if label != "" {
		b.Label(label)
		studioTooltip(c, b, label)
	}
	applyDeferredButtonFace(b, rad, hoverBg, pressedBg, hoverBorder, danger)
	b.Children(func() {
		components.Icon(c, icon).Size(13, 13).TextColor(danger).Role(ui.RoleNone)
	})
	return b
}

// headerPrimaryCTAButton renders a compact toolbar primary action with an optional
// leading Remix icon and concise label, keeping full accessible naming and tooltip.
func headerPrimaryCTAButton(
	c *ui.Context,
	icon func() *ui.SVG,
	visibleLabel string,
	accessibleLabel string,
) ui.Element {
	t := tokens(c)
	sz := headerControlSize(c)
	rad := max(t.Radius.SM, t.Radius.Control-1)
	padLeft := float32(10)
	if icon != nil {
		padLeft = 8
	}
	a11y := accessibleLabel
	if a11y == "" {
		a11y = visibleLabel
	}
	b := ui.ButtonBase(c).
		Height(sz).
		Shrink(0).
		Radius(rad).
		Padding(0, 10, 0, padLeft).
		AlignSelf(ui.Center).
		AlignItems(ui.Center).
		Justify(ui.Center).
		Background(t.Color.Accent).
		TextColor(t.Color.FgOnAccent).
		Label(a11y)
	applyDeferredButtonFace(b, rad, t.Color.AccentHover, t.Color.AccentPressed, ui.Color{}, ui.Color{})
	b.Children(func() {
		ui.Row(c).AlignItems(ui.Center).Gap(5).Children(func() {
			if icon != nil {
				components.Icon(c, icon).Size(14, 14).TextColor(t.Color.FgOnAccent).Role(ui.RoleNone)
			}
			ui.Text(c, visibleLabel).FontSize(t.Type.Caption).FontWeight(500).SingleLine().TextColor(t.Color.FgOnAccent)
		})
	})
	if accessibleLabel != "" && accessibleLabel != visibleLabel {
		studioTooltip(c, b, accessibleLabel)
	}
	return b
}
