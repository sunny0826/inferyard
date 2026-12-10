package main

import (
	"fmt"
	"math"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/components"
	"inferyard/studio/internal/design"
)

func writeTactileButtons(b *strings.Builder) {
	for _, dark := range []bool{false, true} {
		sel := `:root, :root[data-theme="light"]`
		if dark {
			sel = `:root[data-theme="dark"]`
		}
		fmt.Fprintf(b, "%s {\n", sel)
		variants := []struct {
			name string
			v    components.ButtonVariant
		}{
			{"primary", components.ButtonPrimary},
			{"secondary", components.ButtonSecondary},
			{"tertiary", components.ButtonOutline},
			{"ghost", components.ButtonGhost},
			{"link", components.ButtonLink},
		}
		for _, item := range variants {
			writeButtonVariantVars(b, item.name, design.TactileButtonTokensFor(item.v, dark))
		}
		b.WriteString("}\n\n")
	}
}

func writeDangerButtonVars(b *strings.Builder, accent string, dark bool, c design.ColorTokens) {
	bp := design.PaletteForAccent(accent, dark).Buttons
	danger := c.Danger.Solid
	baseSec := design.TactileSecondaryTokens(dark)

	dRest, dHov, dPrs, dBdr, dFg := bp.DangerBg, bp.DangerHover, bp.DangerPressed, bp.DangerBorder, bp.DangerFg
	if dRest.A == 0 {
		dRest, dHov, dPrs = c.Surface.Mix(danger, .10), c.Surface.Mix(danger, .18), c.Surface.Mix(danger, .28)
		dBdr, dFg = danger.Alpha(.70), danger.Mix(c.FgPrimary, .20)
	}
	dangerVT := design.TactileLightTintedTokens(dRest, dHov, dPrs, dBdr, dBdr, dBdr, dFg, dark)
	writeButtonVariantVars(b, "danger", dangerVT)

	qHov, qPrs, qHovBdr, qPrsBdr := c.Surface.Mix(danger, .08), c.Surface.Mix(danger, .16), danger.Alpha(.42), danger.Alpha(.58)
	qFg := danger.Mix(c.FgPrimary, .18)
	if bp.DangerFg.A > 0 {
		qFg = bp.DangerFg
	}
	if bp.DangerBg.A > 0 {
		qHov, qHovBdr = bp.DangerBg, bp.DangerBorder
	}
	if bp.DangerPressed.A > 0 {
		qPrs, qPrsBdr = bp.DangerPressed, bp.DangerBorder
	}
	quietVT := design.TactileLightTintedTokens(baseSec.Rest.FaceTo, qHov, qPrs, baseSec.Rest.Edge, qHovBdr, qPrsBdr, qFg, dark)
	quietVT.Rest.FaceFrom, quietVT.Rest.FaceTo = baseSec.Rest.FaceFrom, baseSec.Rest.FaceTo
	writeButtonVariantVars(b, "quiet-danger", quietVT)

	solidBg := bp.DangerSolid
	if solidBg.A == 0 {
		solidBg = danger
	}
	solidHov := bp.DangerSolidHover
	if solidHov.A == 0 {
		solidHov = solidBg
	}
	solidPrs := bp.DangerSolidPressed
	if solidPrs.A == 0 {
		solidPrs = solidBg
	}
	solidVT := design.TactileSolidVariantTokens(solidBg, solidHov, solidPrs, ui.Hex("#ffffff"), dark)
	writeButtonVariantVars(b, "solid-danger", solidVT)
}

func writeButtonVariantVars(b *strings.Builder, name string, vt design.TactileVariantTokens) {
	if vt.IsText {
		fmt.Fprintf(b, "  --btn-%s-fg: %s;\n", name, cssColor(vt.Rest.Label))
		fmt.Fprintf(b, "  --btn-%s-hover-fg: %s;\n", name, cssColor(vt.Hover.Label))
		fmt.Fprintf(b, "  --btn-%s-active-fg: %s;\n", name, cssColor(vt.Pressed.Label))
		fmt.Fprintf(b, "  --btn-%s-underline: %s;\n", name, cssColor(vt.Underline))
		fmt.Fprintf(b, "  --btn-%s-hover-underline: %s;\n", name, cssColor(vt.UnderlineHover))
		fmt.Fprintf(b, "  --btn-%s-active-underline: %s;\n", name, cssColor(vt.UnderlinePressed))
		return
	}
	writeButtonStateVars(b, name, "", vt.Rest)
	writeButtonStateVars(b, name, "hover-", vt.Hover)
	writeButtonStateVars(b, name, "active-", vt.Pressed)
	if vt.LabelShadow.A > 0 {
		fmt.Fprintf(b, "  --btn-%s-text-shadow: 0 -1px 0 %s;\n", name, cssColor(vt.LabelShadow))
	} else {
		fmt.Fprintf(b, "  --btn-%s-text-shadow: none;\n", name)
	}
}

func writeButtonStateVars(b *strings.Builder, name, statePrefix string, st design.TactileMaterialState) {
	fmt.Fprintf(b, "  --btn-%s-%sfrom: %s;\n", name, statePrefix, cssColor(st.FaceFrom))
	fmt.Fprintf(b, "  --btn-%s-%sto: %s;\n", name, statePrefix, cssColor(st.FaceTo))
	fmt.Fprintf(b, "  --btn-%s-%sborder: %s;\n", name, statePrefix, cssColor(st.Edge))
	fmt.Fprintf(b, "  --btn-%s-%sfg: %s;\n", name, statePrefix, cssColor(st.Label))
	fmt.Fprintf(b, "  --btn-%s-%sshadow: %s;\n", name, statePrefix, cssButtonShadows(st))
}

func cssButtonShadows(st design.TactileMaterialState) string {
	parts := []string{
		cssShadowLayer(st.Inset[0], true),
		cssShadowLayer(st.Inset[1], true),
		cssShadowLayer(st.Drop[0], false),
		cssShadowLayer(st.Drop[1], false),
	}
	return strings.Join(parts, ", ")
}

func cssShadowLayer(s design.TactileShadowLayer, inset bool) string {
	prefix := ""
	if inset {
		prefix = "inset "
	}
	if s.Color.A == 0 {
		return prefix + "0 0 0 0 transparent"
	}
	return fmt.Sprintf("%s%s %s %s %s %s", prefix, scaledPx(s.X), scaledPx(s.Y), scaledPx(s.Blur), scaledPx(s.Spread), cssColor(s.Color))
}

func scaledPx(v float32) string {
	if math.Abs(float64(v)) < 1e-6 {
		return "0"
	}
	return fmt.Sprintf("calc(%s * var(--btn-u))", px(v))
}
