package main

import (
	"fmt"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/components"
	"inferyard/studio/internal/design"
)

func writeTactileButtons(b *strings.Builder) {
	_, metrics := resolveTokens(design.AccentCobalt, false, design.FontSizeDefault)
	u := metrics[1].U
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
			writeButtonVariantVars(b, item.name, design.TactileButtonTokensFor(item.v, dark), u)
		}
		b.WriteString("}\n\n")
	}
}

func writeDangerButtonVars(b *strings.Builder, accent string, dark bool, c design.ColorTokens, u float32) {
	bp := design.PaletteForAccent(accent, dark).Buttons
	danger := c.Danger.Solid
	baseSec := design.TactileSecondaryTokens(dark)

	dRest, dHov, dPrs, dBdr, dFg := bp.DangerBg, bp.DangerHover, bp.DangerPressed, bp.DangerBorder, bp.DangerFg
	if dRest.A == 0 {
		dRest, dHov, dPrs = c.Surface.Mix(danger, .10), c.Surface.Mix(danger, .18), c.Surface.Mix(danger, .28)
		dBdr, dFg = danger.Alpha(.70), danger.Mix(c.FgPrimary, .20)
	}
	dangerVT := design.TactileLightTintedTokens(dRest, dHov, dPrs, dBdr, dBdr, dBdr, dFg, dark)
	writeButtonVariantVars(b, "danger", dangerVT, u)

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
	writeButtonVariantVars(b, "quiet-danger", quietVT, u)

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
	writeButtonVariantVars(b, "solid-danger", solidVT, u)
}

func writeButtonVariantVars(b *strings.Builder, name string, vt design.TactileVariantTokens, u float32) {
	if vt.IsText {
		fmt.Fprintf(b, "  --btn-%s-fg: %s;\n", name, cssColor(vt.Rest.Label))
		fmt.Fprintf(b, "  --btn-%s-hover-fg: %s;\n", name, cssColor(vt.Hover.Label))
		fmt.Fprintf(b, "  --btn-%s-active-fg: %s;\n", name, cssColor(vt.Pressed.Label))
		fmt.Fprintf(b, "  --btn-%s-underline: %s;\n", name, cssColor(vt.Underline))
		fmt.Fprintf(b, "  --btn-%s-hover-underline: %s;\n", name, cssColor(vt.UnderlineHover))
		fmt.Fprintf(b, "  --btn-%s-active-underline: %s;\n", name, cssColor(vt.UnderlinePressed))
		return
	}
	writeButtonStateVars(b, name, "", vt.Rest, u)
	writeButtonStateVars(b, name, "hover-", vt.Hover, u)
	writeButtonStateVars(b, name, "active-", vt.Pressed, u)
	if vt.LabelShadow.A > 0 {
		fmt.Fprintf(b, "  --btn-%s-text-shadow: 0 -1px 0 %s;\n", name, cssColor(vt.LabelShadow))
	} else {
		fmt.Fprintf(b, "  --btn-%s-text-shadow: none;\n", name)
	}
}

func writeButtonStateVars(b *strings.Builder, name, statePrefix string, st design.TactileMaterialState, u float32) {
	fmt.Fprintf(b, "  --btn-%s-%sbg: %s;\n", name, statePrefix, cssGradient(st.FaceFrom, st.FaceTo))
	fmt.Fprintf(b, "  --btn-%s-%sborder: %s;\n", name, statePrefix, cssColor(st.Edge))
	fmt.Fprintf(b, "  --btn-%s-%sfg: %s;\n", name, statePrefix, cssColor(st.Label))
	fmt.Fprintf(b, "  --btn-%s-%sshadow: %s;\n", name, statePrefix, cssButtonShadows(st, u))
}

func writeUtilityStyles(b *strings.Builder) {
	b.WriteString(utilityCSS)
}

func cssGradient(from, to ui.Color) string {
	if from.A == 0 && to.A == 0 {
		return "none"
	}
	return fmt.Sprintf("linear-gradient(180deg, %s, %s)", cssColor(from), cssColor(to))
}

func cssButtonShadows(st design.TactileMaterialState, u float32) string {
	var parts []string
	for _, in := range st.Inset {
		if in.Color.A == 0 {
			continue
		}
		s := in.Scaled(u)
		parts = append(parts, fmt.Sprintf("inset %s %s %s %s %s", px(s.X), px(s.Y), px(s.Blur), px(s.Spread), cssColor(s.Color)))
	}
	for _, dr := range st.Drop {
		if dr.Color.A == 0 {
			continue
		}
		s := dr.Scaled(u)
		parts = append(parts, fmt.Sprintf("%s %s %s %s %s", px(s.X), px(s.Y), px(s.Blur), px(s.Spread), cssColor(s.Color)))
	}
	if len(parts) == 0 {
		return "none"
	}
	return strings.Join(parts, ", ")
}

const utilityCSS = `*, *::before, *::after { box-sizing: border-box; }

body {
  margin: 0;
  font-family: var(--font-sans);
  font-size: var(--font-size-base);
  line-height: 1.45;
  color: var(--color-fg-primary);
  background: var(--color-canvas);
  -webkit-font-smoothing: antialiased;
}

.iy-tnum { font-variant-numeric: tabular-nums; }
.iy-canvas { background: var(--color-canvas); }
.iy-sunken {
  background: var(--color-sunken);
  border: 1px solid var(--color-border-subtle);
  border-radius: var(--radius-inset);
}
.iy-card {
  background: var(--color-surface);
  border: 1px solid var(--color-border-default);
  border-radius: var(--radius-surface);
  box-shadow: var(--shadow-xs);
  padding: var(--card-padding-y) var(--card-padding-x);
}
.iy-inset {
  background: var(--color-surface);
  border: 1px solid var(--color-border-subtle);
  border-radius: var(--radius-inset);
}
.iy-floating {
  background: var(--color-elevated);
  border: 1px solid var(--color-border-default);
  border-radius: var(--radius-floating);
  box-shadow: var(--shadow-md);
}
.iy-modal {
  background: var(--color-elevated);
  border: 1px solid var(--color-border-default);
  border-radius: var(--radius-modal);
  box-shadow: var(--shadow-lg);
}
.iy-danger-section {
  background: var(--color-surface);
  border: 1px solid var(--state-danger-border);
  border-radius: var(--radius-surface);
  padding: var(--card-padding-y) var(--card-padding-x);
}
.iy-divider { height: 1px; background: var(--color-border-subtle); border: 0; margin: 0; }

.iy-badge {
  display: inline-flex;
  align-items: center;
  gap: 5px;
  padding: 2px 8px;
  border-radius: var(--radius-full);
  font-size: var(--type-shell-label);
  font-weight: 600;
  line-height: 1.4;
  border: 1px solid var(--state-neutral-border);
  background: var(--state-neutral-subtle-bg);
  color: var(--state-neutral-fg);
}
.iy-badge-active { border-color: var(--state-active-border); background: var(--state-active-subtle-bg); color: var(--state-active-fg); }
.iy-badge-info { border-color: var(--state-info-border); background: var(--state-info-subtle-bg); color: var(--state-info-fg); }
.iy-badge-success { border-color: var(--state-success-border); background: var(--state-success-subtle-bg); color: var(--state-success-fg); }
.iy-badge-warning { border-color: var(--state-warning-border); background: var(--state-warning-subtle-bg); color: var(--state-warning-fg); }
.iy-badge-danger { border-color: var(--state-danger-border); background: var(--state-danger-subtle-bg); color: var(--state-danger-fg); }

.iy-btn {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  gap: var(--btn-md-gap);
  height: var(--btn-md-height);
  padding: 0 var(--btn-md-padding-x);
  border-radius: var(--btn-md-radius);
  font-family: inherit;
  font-size: var(--btn-md-font-size);
  font-weight: 600;
  line-height: 1;
  cursor: pointer;
  user-select: none;
  border: 1px solid transparent;
  background-color: transparent;
  transition:
    transform var(--motion-btn-transform) var(--motion-ease-out),
    box-shadow var(--motion-btn-shadow) var(--motion-ease-out),
    background var(--motion-btn-color) var(--motion-ease-out),
    border-color var(--motion-btn-color) var(--motion-ease-out),
    color var(--motion-btn-color) var(--motion-ease-out);
}
.iy-btn:focus-visible { outline: 2px solid var(--color-border-focus); outline-offset: 1px; }
.iy-btn:disabled { opacity: 0.45; cursor: not-allowed; pointer-events: none; }
.iy-btn-sm { height: var(--btn-sm-height); padding: 0 var(--btn-sm-padding-x); gap: var(--btn-sm-gap); font-size: var(--btn-sm-font-size); border-radius: var(--btn-sm-radius); }
.iy-btn-lg { height: var(--btn-lg-height); padding: 0 var(--btn-lg-padding-x); gap: var(--btn-lg-gap); font-size: var(--btn-lg-font-size); border-radius: var(--btn-lg-radius); }
.iy-btn-icon { width: var(--btn-md-height); height: var(--btn-md-height); padding: 0; }

.iy-btn-primary { background-image: var(--btn-primary-bg); border-color: var(--btn-primary-border); color: var(--btn-primary-fg); box-shadow: var(--btn-primary-shadow); text-shadow: var(--btn-primary-text-shadow); }
.iy-btn-primary:hover { background-image: var(--btn-primary-hover-bg); border-color: var(--btn-primary-hover-border); color: var(--btn-primary-hover-fg); box-shadow: var(--btn-primary-hover-shadow); }
.iy-btn-primary:active { background-image: var(--btn-primary-active-bg); border-color: var(--btn-primary-active-border); color: var(--btn-primary-active-fg); box-shadow: var(--btn-primary-active-shadow); transform: translateY(1px); }

.iy-btn-secondary { background-image: var(--btn-secondary-bg); border-color: var(--btn-secondary-border); color: var(--btn-secondary-fg); box-shadow: var(--btn-secondary-shadow); text-shadow: var(--btn-secondary-text-shadow); }
.iy-btn-secondary:hover { background-image: var(--btn-secondary-hover-bg); border-color: var(--btn-secondary-hover-border); color: var(--btn-secondary-hover-fg); box-shadow: var(--btn-secondary-hover-shadow); }
.iy-btn-secondary:active { background-image: var(--btn-secondary-active-bg); border-color: var(--btn-secondary-active-border); color: var(--btn-secondary-active-fg); box-shadow: var(--btn-secondary-active-shadow); transform: translateY(1px); }

.iy-btn-tertiary { background-image: var(--btn-tertiary-bg); border-color: var(--btn-tertiary-border); color: var(--btn-tertiary-fg); box-shadow: var(--btn-tertiary-shadow); text-shadow: var(--btn-tertiary-text-shadow); }
.iy-btn-tertiary:hover { background-image: var(--btn-tertiary-hover-bg); border-color: var(--btn-tertiary-hover-border); color: var(--btn-tertiary-hover-fg); box-shadow: var(--btn-tertiary-hover-shadow); }
.iy-btn-tertiary:active { background-image: var(--btn-tertiary-active-bg); border-color: var(--btn-tertiary-active-border); color: var(--btn-tertiary-active-fg); box-shadow: var(--btn-tertiary-active-shadow); transform: translateY(1px); }

.iy-btn-ghost { background-image: var(--btn-ghost-bg); border-color: var(--btn-ghost-border); color: var(--btn-ghost-fg); box-shadow: var(--btn-ghost-shadow); }
.iy-btn-ghost:hover { background-image: var(--btn-ghost-hover-bg); border-color: var(--btn-ghost-hover-border); color: var(--btn-ghost-hover-fg); box-shadow: var(--btn-ghost-hover-shadow); }
.iy-btn-ghost:active { background-image: var(--btn-ghost-active-bg); border-color: var(--btn-ghost-active-border); color: var(--btn-ghost-active-fg); box-shadow: var(--btn-ghost-active-shadow); transform: translateY(1px); }

.iy-btn-link { background: transparent; border-color: transparent; box-shadow: none; padding: 0 2px; color: var(--btn-link-fg); text-decoration: underline; text-decoration-color: var(--btn-link-underline); text-underline-offset: 2px; }
.iy-btn-link:hover { color: var(--btn-link-hover-fg); text-decoration-color: var(--btn-link-hover-underline); }
.iy-btn-link:active { color: var(--btn-link-active-fg); text-decoration-color: var(--btn-link-active-underline); transform: translateY(1px); }

.iy-btn-danger { background-image: var(--btn-danger-bg); border-color: var(--btn-danger-border); color: var(--btn-danger-fg); box-shadow: var(--btn-danger-shadow); text-shadow: var(--btn-danger-text-shadow); }
.iy-btn-danger:hover { background-image: var(--btn-danger-hover-bg); border-color: var(--btn-danger-hover-border); color: var(--btn-danger-hover-fg); box-shadow: var(--btn-danger-hover-shadow); }
.iy-btn-danger:active { background-image: var(--btn-danger-active-bg); border-color: var(--btn-danger-active-border); color: var(--btn-danger-active-fg); box-shadow: var(--btn-danger-active-shadow); transform: translateY(1px); }

.iy-btn-quiet-danger { background-image: var(--btn-quiet-danger-bg); border-color: var(--btn-quiet-danger-border); color: var(--btn-quiet-danger-fg); box-shadow: var(--btn-quiet-danger-shadow); text-shadow: var(--btn-quiet-danger-text-shadow); }
.iy-btn-quiet-danger:hover { background-image: var(--btn-quiet-danger-hover-bg); border-color: var(--btn-quiet-danger-hover-border); color: var(--btn-quiet-danger-hover-fg); box-shadow: var(--btn-quiet-danger-hover-shadow); }
.iy-btn-quiet-danger:active { background-image: var(--btn-quiet-danger-active-bg); border-color: var(--btn-quiet-danger-active-border); color: var(--btn-quiet-danger-active-fg); box-shadow: var(--btn-quiet-danger-active-shadow); transform: translateY(1px); }

.iy-btn-solid-danger { background-image: var(--btn-solid-danger-bg); border-color: var(--btn-solid-danger-border); color: var(--btn-solid-danger-fg); box-shadow: var(--btn-solid-danger-shadow); text-shadow: var(--btn-solid-danger-text-shadow); }
.iy-btn-solid-danger:hover { background-image: var(--btn-solid-danger-hover-bg); border-color: var(--btn-solid-danger-hover-border); color: var(--btn-solid-danger-hover-fg); box-shadow: var(--btn-solid-danger-hover-shadow); }
.iy-btn-solid-danger:active { background-image: var(--btn-solid-danger-active-bg); border-color: var(--btn-solid-danger-active-border); color: var(--btn-solid-danger-active-fg); box-shadow: var(--btn-solid-danger-active-shadow); transform: translateY(1px); }
`
