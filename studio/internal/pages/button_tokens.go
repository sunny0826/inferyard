package pages

import (
	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/components"
)

type tactileShadowLayer struct {
	X, Y, Blur, Spread float32
	Color              ui.Color
}

func (l tactileShadowLayer) scaled(u float32) tactileShadowLayer {
	return tactileShadowLayer{
		X:      l.X * u,
		Y:      l.Y * u,
		Blur:   l.Blur * u,
		Spread: l.Spread * u,
		Color:  l.Color,
	}
}

type tactileMaterialState struct {
	FaceFrom ui.Color
	FaceTo   ui.Color
	Edge     ui.Color
	Label    ui.Color
	Inset    [2]tactileShadowLayer
	Drop     [2]tactileShadowLayer
	PressY   float32
}

type tactileVariantTokens struct {
	Rest             tactileMaterialState
	Hover            tactileMaterialState
	Pressed          tactileMaterialState
	LabelShadow      ui.Color
	Underline        ui.Color
	UnderlineHover   ui.Color
	UnderlinePressed ui.Color
	IsText           bool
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
	return tactileVariantTokens{
		LabelShadow: p.labelShadow,
		Rest: tactileMaterialState{
			FaceFrom: p.restFrom,
			FaceTo:   p.restTo,
			Edge:     p.restEdge,
			Label:    p.restLabel,
			Inset: [2]tactileShadowLayer{
				{Y: 1, Color: p.topHi},
				{Y: -1, Color: p.botShade},
			},
			Drop: [2]tactileShadowLayer{
				{Y: 1, Blur: 2, Color: p.contact},
				{Y: 4, Blur: 10, Spread: -3, Color: p.lift},
			},
		},
		Hover: tactileMaterialState{
			FaceFrom: p.hovFrom,
			FaceTo:   p.hovTo,
			Edge:     p.hovEdge,
			Label:    p.hovLabel,
			Inset: [2]tactileShadowLayer{
				{Y: 1, Color: p.topHiHov},
				{Y: -1, Color: p.botShade},
			},
			Drop: [2]tactileShadowLayer{
				{Y: 1, Blur: 2, Color: p.contactHov},
				{Y: 8, Blur: 16, Spread: -5, Color: p.liftHov},
			},
		},
		Pressed: tactileMaterialState{
			FaceFrom: p.restTo,
			FaceTo:   p.restFrom,
			Edge:     p.prsEdge,
			Label:    p.prsLabel,
			Inset: [2]tactileShadowLayer{
				{Y: 1, Blur: 2, Color: p.prsInset},
				{},
			},
			Drop: [2]tactileShadowLayer{
				{Y: 1, Blur: 1, Color: p.contact},
				{Y: boolY(p.prsPaperLine.A > 0), Color: p.prsPaperLine},
			},
			PressY: 1,
		},
	}
}

func boolY(ok bool) float32 {
	if ok {
		return 1
	}
	return 0
}

func tactilePrimaryTokens(dark bool) tactileVariantTokens {
	if dark {
		return buildFilledVariantTokens(tactileFilledPalette{
			restFrom: ui.Hex("#4B5569"), restTo: ui.Hex("#353E51"),
			hovFrom: ui.Hex("#556075"), hovTo: ui.Hex("#3E485D"),
			restEdge: ui.Hex("#12161F"), hovEdge: ui.Hex("#12161F"), prsEdge: ui.Hex("#12161F"),
			restLabel: ui.Hex("#FFFFFF"), hovLabel: ui.Hex("#FFFFFF"), prsLabel: ui.Hex("#FFFFFF"),
			labelShadow: ui.RGBA(0, 0, 0, .28),
			topHi:       ui.RGBA(255, 255, 255, .20), topHiHov: ui.RGBA(255, 255, 255, .22), botShade: ui.RGBA(0, 0, 0, .28),
			prsInset: ui.RGBA(0, 0, 0, .42),
			contact:  ui.RGBA(0, 0, 0, .26), contactHov: ui.RGBA(0, 0, 0, .28),
			lift: ui.RGBA(0, 0, 0, .38), liftHov: ui.RGBA(0, 0, 0, .42),
		})
	}
	return buildFilledVariantTokens(tactileFilledPalette{
		restFrom: ui.Hex("#404859"), restTo: ui.Hex("#273042"),
		hovFrom: ui.Hex("#495265"), hovTo: ui.Hex("#303A4F"),
		restEdge: ui.Hex("#12161F"), hovEdge: ui.Hex("#12161F"), prsEdge: ui.Hex("#12161F"),
		restLabel: ui.Hex("#FFFFFF"), hovLabel: ui.Hex("#FFFFFF"), prsLabel: ui.Hex("#FFFFFF"),
		labelShadow: ui.RGBA(0, 0, 0, .28),
		topHi:       ui.RGBA(255, 255, 255, .18), topHiHov: ui.RGBA(255, 255, 255, .20), botShade: ui.RGBA(0, 0, 0, .22),
		prsInset: ui.RGBA(0, 0, 0, .40),
		contact:  ui.RGBA(15, 23, 42, .18), contactHov: ui.RGBA(15, 23, 42, .20),
		lift: ui.RGBA(15, 23, 42, .28), liftHov: ui.RGBA(15, 23, 42, .28),
	})
}

func tactileSecondaryTokens(dark bool) tactileVariantTokens {
	if dark {
		return buildFilledVariantTokens(tactileFilledPalette{
			restFrom: ui.Hex("#323844"), restTo: ui.Hex("#272C37"),
			hovFrom: ui.Hex("#3A414F"), hovTo: ui.Hex("#2F3542"),
			restEdge: ui.RGBA(0, 0, 0, .55), hovEdge: ui.RGBA(0, 0, 0, .58), prsEdge: ui.RGBA(0, 0, 0, .60),
			restLabel: ui.Hex("#F3F4F6"), hovLabel: ui.Hex("#FFFFFF"), prsLabel: ui.Hex("#F3F4F6"),
			topHi: ui.RGBA(255, 255, 255, .12), topHiHov: ui.RGBA(255, 255, 255, .14), botShade: ui.RGBA(0, 0, 0, .26),
			prsInset: ui.RGBA(0, 0, 0, .40), prsPaperLine: ui.RGBA(255, 255, 255, .08),
			contact: ui.RGBA(0, 0, 0, .20), contactHov: ui.RGBA(0, 0, 0, .22),
			lift: ui.RGBA(0, 0, 0, .30), liftHov: ui.RGBA(0, 0, 0, .34),
		})
	}
	return buildFilledVariantTokens(tactileFilledPalette{
		restFrom: ui.Hex("#FFFFFF"), restTo: ui.Hex("#F4F5F7"),
		hovFrom: ui.Hex("#FFFFFF"), hovTo: ui.Hex("#F9FAFB"),
		restEdge: ui.RGBA(15, 23, 42, .14), hovEdge: ui.RGBA(15, 23, 42, .16), prsEdge: ui.RGBA(15, 23, 42, .16),
		restLabel: ui.Hex("#1F2937"), hovLabel: ui.Hex("#111827"), prsLabel: ui.Hex("#111827"),
		topHi: ui.RGBA(255, 255, 255, 1.0), topHiHov: ui.RGBA(255, 255, 255, 1.0), botShade: ui.RGBA(0, 0, 0, .06),
		prsInset: ui.RGBA(0, 0, 0, .14), prsPaperLine: ui.RGBA(255, 255, 255, .90),
		contact: ui.RGBA(15, 23, 42, .06), contactHov: ui.RGBA(15, 23, 42, .07),
		lift: ui.RGBA(15, 23, 42, .09), liftHov: ui.RGBA(15, 23, 42, .10),
	})
}

func tactileTertiaryTokens(dark bool) tactileVariantTokens {
	if dark {
		return buildFilledVariantTokens(tactileFilledPalette{
			restFrom: ui.Hex("#262B35"), restTo: ui.Hex("#1F232C"),
			hovFrom: ui.Hex("#2D333F"), hovTo: ui.Hex("#252A35"),
			restEdge: ui.RGBA(0, 0, 0, .42), hovEdge: ui.RGBA(0, 0, 0, .46), prsEdge: ui.RGBA(0, 0, 0, .48),
			restLabel: ui.Hex("#D1D5DB"), hovLabel: ui.Hex("#F3F4F6"), prsLabel: ui.Hex("#F3F4F6"),
			topHi: ui.RGBA(255, 255, 255, .08), topHiHov: ui.RGBA(255, 255, 255, .10), botShade: ui.RGBA(0, 0, 0, .22),
			prsInset: ui.RGBA(0, 0, 0, .38), prsPaperLine: ui.RGBA(255, 255, 255, .07),
			contact: ui.RGBA(0, 0, 0, .16), contactHov: ui.RGBA(0, 0, 0, .18),
			lift: ui.RGBA(0, 0, 0, .24), liftHov: ui.RGBA(0, 0, 0, .28),
		})
	}
	return buildFilledVariantTokens(tactileFilledPalette{
		restFrom: ui.Hex("#F3F4F6"), restTo: ui.Hex("#E7E9EC"),
		hovFrom: ui.Hex("#F8F9FB"), hovTo: ui.Hex("#EEF0F3"),
		restEdge: ui.RGBA(15, 23, 42, .10), hovEdge: ui.RGBA(15, 23, 42, .12), prsEdge: ui.RGBA(15, 23, 42, .12),
		restLabel: ui.Hex("#1F2937"), hovLabel: ui.Hex("#111827"), prsLabel: ui.Hex("#111827"),
		topHi: ui.RGBA(255, 255, 255, .88), topHiHov: ui.RGBA(255, 255, 255, .92), botShade: ui.RGBA(0, 0, 0, .06),
		prsInset: ui.RGBA(0, 0, 0, .15), prsPaperLine: ui.RGBA(255, 255, 255, .90),
		contact: ui.RGBA(15, 23, 42, .06), contactHov: ui.RGBA(15, 23, 42, .07),
		lift: ui.RGBA(15, 23, 42, .09), liftHov: ui.RGBA(15, 23, 42, .10),
	})
}

func tactileGhostTokens(dark bool) tactileVariantTokens {
	if dark {
		return tactileVariantTokens{
			Rest: tactileMaterialState{Label: ui.Hex("#D1D5DB")},
			Hover: tactileMaterialState{
				FaceFrom: ui.RGBA(255, 255, 255, .07),
				FaceTo:   ui.RGBA(255, 255, 255, .05),
				Label:    ui.Hex("#F9FAFB"),
			},
			Pressed: tactileMaterialState{
				FaceFrom: ui.RGBA(0, 0, 0, .28),
				FaceTo:   ui.RGBA(0, 0, 0, .20),
				Edge:     ui.RGBA(0, 0, 0, .35),
				Label:    ui.Hex("#F3F4F6"),
				Inset:    [2]tactileShadowLayer{{Y: 1, Blur: 2, Color: ui.RGBA(0, 0, 0, .42)}, {}},
				Drop:     [2]tactileShadowLayer{{}, {Y: 1, Color: ui.RGBA(255, 255, 255, .08)}},
				PressY:   1,
			},
		}
	}
	return tactileVariantTokens{
		Rest: tactileMaterialState{Label: ui.Hex("#374151")},
		Hover: tactileMaterialState{
			FaceFrom: ui.RGBA(15, 23, 42, .05),
			FaceTo:   ui.RGBA(15, 23, 42, .065),
			Label:    ui.Hex("#111827"),
		},
		Pressed: tactileMaterialState{
			FaceFrom: ui.RGBA(15, 23, 42, .10),
			FaceTo:   ui.RGBA(15, 23, 42, .07),
			Edge:     ui.RGBA(15, 23, 42, .10),
			Label:    ui.Hex("#111827"),
			Inset:    [2]tactileShadowLayer{{Y: 1, Blur: 2, Color: ui.RGBA(0, 0, 0, .14)}, {}},
			Drop:     [2]tactileShadowLayer{{}, {Y: 1, Color: ui.RGBA(255, 255, 255, .90)}},
			PressY:   1,
		},
	}
}

func tactileTextTokens(dark bool) tactileVariantTokens {
	if dark {
		return tactileVariantTokens{
			IsText:           true,
			Underline:        ui.RGBA(209, 213, 219, .36),
			UnderlineHover:   ui.RGBA(243, 244, 246, .75),
			UnderlinePressed: ui.RGBA(243, 244, 246, .90),
			Rest:             tactileMaterialState{Label: ui.Hex("#B6BECB")},
			Hover:            tactileMaterialState{Label: ui.Hex("#F3F4F6")},
			Pressed:          tactileMaterialState{Label: ui.Hex("#FFFFFF"), PressY: 1},
		}
	}
	return tactileVariantTokens{
		IsText:           true,
		Underline:        ui.RGBA(75, 85, 99, .38),
		UnderlineHover:   ui.RGBA(17, 24, 39, .75),
		UnderlinePressed: ui.RGBA(17, 24, 39, .90),
		Rest:             tactileMaterialState{Label: ui.Hex("#4B5563")},
		Hover:            tactileMaterialState{Label: ui.Hex("#1F2937")},
		Pressed:          tactileMaterialState{Label: ui.Hex("#111827"), PressY: 1},
	}
}

func tactileButtonTokensFor(variant components.ButtonVariant, dark bool) tactileVariantTokens {
	switch variant {
	case components.ButtonPrimary:
		return tactilePrimaryTokens(dark)
	case components.ButtonSecondary:
		return tactileSecondaryTokens(dark)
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
		restFrom: restFrom, restTo: restTo,
		hovFrom: hovFrom, hovTo: hovTo,
		restEdge: restTo.Mix(ui.Hex("#000000"), .22),
		hovEdge:  hovTo.Mix(ui.Hex("#000000"), .22),
		prsEdge:  prsTo.Mix(ui.Hex("#000000"), .25),
		restLabel: fg, hovLabel: fg, prsLabel: fg,
		labelShadow: ui.RGBA(0, 0, 0, .28),
		topHi:       ui.RGBA(255, 255, 255, .18), topHiHov: ui.RGBA(255, 255, 255, .20), botShade: ui.RGBA(0, 0, 0, .22),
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
		out.Hover.Edge = t.Color.FgPrimary
		out.Pressed.Edge = t.Color.FgPrimary
	}
	return out
}
