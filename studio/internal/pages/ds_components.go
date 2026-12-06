package pages

import (
	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/components"
	"inferyard/studio/internal/dots"
	"inferyard/studio/internal/icons/remixicon"
)

type controlSize int

const (
	sizeMD controlSize = iota
	sizeSM
	sizeLG
)

type badgeStyle int

const (
	badgeSoft badgeStyle = iota
	badgeOutline
	badgeDot
)

type badgeOptions struct {
	Size        controlSize
	Style       badgeStyle
	Live        bool
	LivePattern dots.PatternName
}

type bannerSize int

const (
	bannerStandard bannerSize = iota
	bannerCompact
)

type noticeBannerOptions struct {
	Kind    stateKind
	Size    bannerSize
	Icon    func() *ui.SVG
	Title   string
	Message string
	Actions func()
	Details func()
}

type emptyStateSurface int

const (
	emptySunken emptyStateSurface = iota
	emptyCard
	emptyInline
)

type emptyStateOptions struct {
	Icon        func() *ui.SVG
	Title       string
	Description string
	Surface     emptyStateSurface
	Action      func()
}

func buttonRadiusForSize(t designTokens, size controlSize) float32 {
	if size == sizeSM {
		return t.Radius.SM
	}
	return t.Radius.Control
}

func styleButtonSize(c *ui.Context, b ui.Element, size controlSize) ui.Element {
	t := tokens(c)
	b.Shrink(0).Radius(buttonRadiusForSize(t, size)).MaxWidthPercent(100).AlignSelf(ui.Start).FontWeight(500)
	switch size {
	case sizeSM:
		return b.MinHeight(t.Control.SM).Padding(t.Density.Hairline, t.Density.Row+2).FontSize(t.Type.Caption)
	case sizeLG:
		return b.MinHeight(t.Control.LG).Padding(t.Density.Row, t.Density.Section+2).FontSize(t.Type.Body)
	default:
		return b.MinHeight(t.Control.MD).Padding(t.Density.Tight, t.Density.Stack+2)
	}
}

func applyButtonVariantStyle(c *ui.Context, b ui.Element, variant components.ButtonVariant, size controlSize) ui.Element {
	t := tokens(c)
	dark := c.Theme().Dark
	rad := buttonRadiusForSize(t, size)
	switch variant {
	case components.ButtonPrimary:
		restBdr, topHi, botLip := solidButtonRim(t.Color.Accent)
		hovBdr, _, _ := solidButtonRim(t.Color.AccentHover)
		prsBdr, _, _ := solidButtonRim(t.Color.AccentPressed)
		shCol, shY, shBlur := tactileSolidShadow(dark)
		b.TextColor(t.Color.FgOnAccent)
		applyTactileButtonFace(b, tactileButtonFaceSpec{
			radius:         rad,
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
		})
	case components.ButtonSecondary:
		applySecondaryButtonPalette(c, b, rad)
	case components.ButtonOutline:
		if !c.Preferences().HighContrast {
			b.TextColor(t.Color.FgPrimary)
			applyTactileButtonFace(b, tactileButtonFaceSpec{
				radius:         rad,
				restBg:         ui.Color{},
				hoverBg:        t.Color.SurfaceHover,
				pressedBg:      t.Color.SurfacePressed,
				disabledBg:     ui.Color{},
				restBorder:     t.Color.BorderDefault,
				hoverBorder:    t.Color.BorderStrong,
				pressedBorder:  t.Color.BorderStrong,
				disabledBorder: t.Color.BorderSubtle,
			})
		}
	case components.ButtonGhost:
		if !c.Preferences().HighContrast {
			b.TextColor(t.Color.FgPrimary)
			applyTactileButtonFace(b, tactileButtonFaceSpec{
				radius:    rad,
				hoverBg:   t.Color.SurfaceHover,
				pressedBg: t.Color.SurfacePressed,
			})
		}
	}
	return b
}

func outlineButton(c *ui.Context, label string) ui.Element {
	return sizedButton(c, components.ButtonOutline, sizeMD, label)
}

func ghostButton(c *ui.Context, label string) ui.Element {
	return sizedButton(c, components.ButtonGhost, sizeMD, label)
}

func iconButton(c *ui.Context, icon func() *ui.SVG, label string, style components.IconButtonStyle) ui.Element {
	t := tokens(c)
	rad := t.Radius.Control
	if style == components.IconButtonCompact {
		rad = t.Radius.SM
	}
	b := components.IconButton(c, icon(), "", style).Radius(rad)
	if style == components.IconButtonCompact {
		b.MinWidth(t.Control.XS).MinHeight(t.Control.XS)
	}
	if label != "" {
		b.Label(label)
		studioTooltip(c, b, label)
	}
	return b
}

func sizedButton(c *ui.Context, variant components.ButtonVariant, size controlSize, label string) ui.Element {
	b := styleButtonSize(c, components.Button(c, label, variant), size)
	return applyButtonVariantStyle(c, b, variant, size)
}

func badge(c *ui.Context, label string, kind stateKind, opts badgeOptions) ui.Element {
	t := tokens(c)
	scale := stateScale(c, kind)
	fontSize := t.Type.Caption
	padY, padX := t.Density.Tight, t.Density.Stack
	if opts.Size == sizeSM {
		fontSize = c.Theme().Rem(.86)
		padY, padX = t.Density.Tight, t.Density.Row
	}
	if opts.Style == badgeDot {
		slotSize := float32(14)
		if opts.Size == sizeSM {
			slotSize = 12
		}
		row := ui.Row(c).Shrink(0).AlignItems(ui.Center).Gap(t.Density.Tight).Label(label)
		row.Children(func() {
			ui.Box(c).Size(slotSize, slotSize).Shrink(0).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
				if opts.Live {
					pat := opts.LivePattern
					if pat == "" {
						pat = dots.PatternOrbit
					}
					dotLoader(c, pat, slotSize, scale.Solid, "")
				} else {
					dotSize := float32(6)
					if opts.Size == sizeSM {
						dotSize = 5
					}
					ui.Box(c).Size(dotSize, dotSize).Shrink(0).Radius(t.Radius.Full).Background(scale.Solid)
				}
			})
			ui.Text(c, label).FontSize(fontSize).FontFeatures("tnum").TextColor(t.Color.FgPrimary).SingleLine()
		})
		return row
	}
	el := ui.Box(c).Shrink(0).AlignSelf(ui.Start).AlignItems(ui.Center).Justify(ui.Center).
		Padding(padY, padX).Radius(t.Radius.Full).Label(label)
	switch {
	case opts.Style == badgeOutline || c.Preferences().HighContrast:
		el.Background(t.Color.Surface).Border(1, scale.Border)
	default:
		el.Background(scale.SubtleBg).Border(1, ui.Color{})
	}
	el.Children(func() {
		ui.Text(c, label).FontSize(fontSize).FontFeatures("tnum").TextColor(scale.Fg).SingleLine()
	})
	return el
}

func defaultStateIcon(kind stateKind) func() *ui.SVG {
	switch kind {
	case stateSuccess:
		return remixicon.CircleCheck
	case stateWarning:
		return remixicon.TriangleAlert
	case stateDanger:
		return remixicon.CircleAlert
	default:
		return remixicon.Info
	}
}

func semanticAccentColor(c *ui.Context, scale stateColorScale) ui.Color {
	if c.Preferences().HighContrast {
		return tokens(c).Color.FgPrimary
	}
	if c.Theme().Dark {
		return scale.Fg
	}
	return scale.Solid
}

func applyNeutralNoticeStrip(c *ui.Context, el ui.Element, scale stateColorScale, compact bool) ui.Element {
	t := tokens(c)
	padY, padX := t.Density.Stack, t.Density.Section
	if compact {
		padY, padX = t.Density.Row, t.Density.Stack
	}
	el.Padding(padY, padX).Radius(t.Radius.Inset)
	if c.Preferences().HighContrast {
		return el.Background(t.Color.Surface).Border(1.5, scale.Solid)
	}
	return el.Background(t.Color.Sunken).Border(1, t.Color.BorderSubtle)
}

func isQuietInlineNotice(opts noticeBannerOptions) bool {
	if opts.Actions != nil || opts.Details != nil {
		return false
	}
	switch opts.Kind {
	case stateWarning, stateDanger:
		return false
	default:
		return true
	}
}

func renderNoticeBodyText(c *ui.Context, opts noticeBannerOptions, compact, quietInfo bool) {
	t := tokens(c)
	if opts.Title != "" {
		size := t.Type.Body
		if compact {
			size = t.Type.Caption
		}
		balancedText(c, opts.Title).Bold().FontSize(size).TextColor(t.Color.FgPrimary)
	}
	if opts.Message != "" {
		size := t.Type.Body
		msgColor := t.Color.FgPrimary
		if opts.Title != "" {
			size = t.Type.Caption
			msgColor = t.Color.FgSecondary
		} else if quietInfo {
			size = t.Type.Caption
			msgColor = t.Color.FgSecondary
		} else if compact {
			size = t.Type.Caption
		}
		prettyText(c, opts.Message).FontSize(size).Role(ui.RoleStatus).TextColor(msgColor)
	}
}

func noticeBanner(c *ui.Context, opts noticeBannerOptions) {
	if opts.Title == "" && opts.Message == "" && opts.Actions == nil && opts.Details == nil {
		return
	}
	t := tokens(c)
	scale := stateScale(c, opts.Kind)
	icon := opts.Icon
	if icon == nil {
		icon = defaultStateIcon(opts.Kind)
	}
	compact := opts.Size == bannerCompact

	bannerCtx := c.Key("notice-banner-" + string(rune('0'+opts.Kind)) + "-" + opts.Title)
	if isQuietInlineNotice(opts) {
		align := ui.Center
		if opts.Title != "" {
			align = ui.Start
		}
		ui.Row(bannerCtx).FillWidth().AlignItems(align).Gap(t.Density.Row).Padding(2, 0).
			Transition(collapseTransition(c)).Children(func() {
			if opts.Kind == stateSuccess || opts.Icon != nil {
				topPad := float32(0)
				if opts.Title != "" {
					topPad = 2
				}
				ui.Box(c).Padding(topPad, 0, 0, 0).Shrink(0).Children(func() {
					components.Icon(c, icon).Size(14, 14).TextColor(semanticAccentColor(c, scale))
				})
			} else {
				topPad := float32(0)
				if opts.Title != "" {
					topPad = 5
				}
				ui.Box(c).Padding(topPad, 0, 0, 0).Shrink(0).Children(func() {
					ui.Box(c).Size(7, 7).Radius(t.Radius.Full).Background(scale.Solid)
				})
			}
			ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
				renderNoticeBodyText(c, opts, compact, opts.Kind != stateSuccess)
			})
		})
		return
	}

	strip := applyNeutralNoticeStrip(c, ui.Column(bannerCtx).FillWidth().Gap(t.Density.Row).Transition(collapseTransition(c)), scale, compact)
	strip.Children(func() {
		singleLineCompact := compact && opts.Title == "" && opts.Details == nil
		rowAlign := ui.Start
		if singleLineCompact || (opts.Actions != nil && opts.Details == nil) {
			rowAlign = ui.Center
		}
		gap := t.Density.Stack
		if compact {
			gap = t.Density.Row
		}
		inlineActions := opts.Actions != nil && opts.Details == nil
		ui.Row(c).FillWidth().AlignItems(rowAlign).Wrap().Gap(gap).Children(func() {
			iconTop := float32(0)
			if rowAlign == ui.Start {
				iconTop = 2
			}
			ui.Box(c).Padding(iconTop, 0, 0, 0).Shrink(0).Children(func() {
				components.Icon(c, icon).Size(15, 15).TextColor(semanticAccentColor(c, scale))
			})
			ui.Column(c).Grow(1).MinWidth(180).Gap(t.Density.Tight).Children(func() {
				renderNoticeBodyText(c, opts, compact, false)
				if !inlineActions && opts.Actions != nil {
					ui.Row(c).Wrap().AlignItems(ui.Center).Gap(t.Density.Row).Children(opts.Actions)
				}
				if opts.Details != nil {
					opts.Details()
				}
			})
			if inlineActions {
				ui.Row(c).Wrap().AlignItems(ui.Center).Gap(t.Density.Row).Children(opts.Actions)
			}
		})
	})
}

func infoBanner(c *ui.Context, message string) {
	if message == "" {
		return
	}
	noticeBanner(c, noticeBannerOptions{Kind: stateInfo, Message: message})
}

func emptyState(c *ui.Context, opts emptyStateOptions) {
	t := tokens(c)
	col := ui.Column(c).FillWidth().AlignItems(ui.Center).Justify(ui.Center).
		Gap(t.Density.Row).Padding(t.Card.EmptyPadding, t.Density.Section)
	switch opts.Surface {
	case emptyCard:
		applyMaterial(c, col, materialCard)
	case emptySunken:
		applyMaterial(c, col, materialSunken)
	}
	col.Children(func() {
		if opts.Icon != nil {
			components.Icon(c, opts.Icon).Size(28, 28).TextColor(t.Color.FgTertiary)
		}
		if opts.Title != "" {
			balancedText(c, opts.Title).Bold().FontSize(t.Type.Section).TextColor(t.Color.FgPrimary)
		}
		if opts.Description != "" {
			prettyText(c, opts.Description).FontSize(t.Type.Caption).TextColor(t.Color.FgSecondary)
		}
		if opts.Action != nil {
			ui.Row(c).Padding(t.Density.Tight, 0, 0, 0).Children(opts.Action)
		}
	})
}
