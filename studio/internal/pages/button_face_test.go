package pages

import (
	"math"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/components"
	"inferyard/studio/internal/core"
	remixicon "inferyard/studio/internal/icons/kubai"
)

func testLuminance(c ui.Color) float64 {
	lin := func(v uint8) float64 {
		if s := float64(v) / 255.0; s <= 0.03928 {
			return s / 12.92
		} else {
			return math.Pow((s+0.055)/1.055, 2.4)
		}
	}
	return 0.2126*lin(c.R) + 0.7152*lin(c.G) + 0.0722*lin(c.B)
}

func testContrastRatio(a, b ui.Color) float64 {
	la, lb := testLuminance(a), testLuminance(b)
	if la < lb {
		la, lb = lb, la
	}
	return (la + 0.05) / (lb + 0.05)
}

func TestTactileButtonMetricsAlignWithDesktopControlTokens(t *testing.T) {
	prevFont := activeFontSize()
	t.Cleanup(func() { setActiveFontSize(prevFont) })

	setActiveFontSize(core.FontSizeDefault)
	var sm, md, lg tactileButtonMetrics
	var ctrl controlTokens
	var rad radiusTokens
	var typ typeTokens
	tt := renderThemed(func(c *ui.Context) {
		tok := tokens(c)
		ctrl, rad, typ = tok.Control, tok.Radius, tok.Type
		sm = tactileButtonMetricsFor(c, sizeSM)
		md = tactileButtonMetricsFor(c, sizeMD)
		lg = tactileButtonMetricsFor(c, sizeLG)
	}, 400, 160)
	tt.Frame()

	if !almostEq(sm.Height, ctrl.XS, 1e-4) || !almostEq(sm.Radius, rad.SM, 1e-4) ||
		!almostEq(sm.PaddingX, 8, 1e-4) || !almostEq(sm.IconPaddingX, 6, 1e-4) ||
		!almostEq(sm.Border, 1, 1e-4) || !almostEq(sm.U, 24.0/56.0, 1e-4) {
		t.Fatalf("unexpected sm metrics: %+v", sm)
	}
	if !almostEq(md.Height, ctrl.SM, 1e-4) || !almostEq(md.LabelSize, typ.Caption, 1e-4) ||
		!almostEq(md.Radius, rad.SM, 1e-4) || !almostEq(md.PaddingX, 10, 1e-4) || !almostEq(md.IconPaddingX, 8, 1e-4) ||
		!almostEq(md.Border, 1, 1e-4) || !almostEq(md.U, 28.0/56.0, 1e-4) {
		t.Fatalf("unexpected md metrics: %+v", md)
	}
	if !almostEq(lg.Height, ctrl.MD, 1e-4) || !almostEq(lg.LabelSize, typ.Body, 1e-4) ||
		!almostEq(lg.Radius, rad.Control, 1e-4) || !almostEq(lg.PaddingX, 14, 1e-4) || !almostEq(lg.IconPaddingX, 10, 1e-4) ||
		!almostEq(lg.Border, 1, 1e-4) || !almostEq(lg.U, 32.0/56.0, 1e-4) {
		t.Fatalf("unexpected lg metrics: %+v", lg)
	}
	if !(sm.Height < md.Height && md.Height < lg.Height) || !(sm.LabelSize < md.LabelSize && md.LabelSize < lg.LabelSize) {
		t.Fatalf("expected strictly ascending SM < MD < LG metrics: sm=%+v md=%+v lg=%+v", sm, md, lg)
	}
	if liftMD := tactilePrimaryTokens(false).Rest.Drop[1].Scaled(md.U); !almostEq(liftMD.Y, 2.0, 0.05) || !almostEq(liftMD.Blur, 5.0, 0.05) || !almostEq(liftMD.Spread, -1.5, 0.05) {
		t.Fatalf("md rest lift shadow = %+v", liftMD)
	}

	var prevLabel float32
	for _, spec := range studioFontSizeSpecs() {
		setActiveFontSize(spec.ID)
		var cur tactileButtonMetrics
		fTT := renderThemed(func(c *ui.Context) { cur = tactileButtonMetricsFor(c, sizeMD) }, 400, 120)
		fTT.Frame()
		if prevLabel > 0 && cur.LabelSize <= prevLabel {
			t.Fatalf("font=%s: md label %.2f did not increase above %.2f", spec.ID, cur.LabelSize, prevLabel)
		}
		wantHeight := max(ctrl.SM, float32(math.Ceil(float64(cur.LabelSize+14))))
		if !almostEq(cur.Height, wantHeight, 1e-4) {
			t.Fatalf("font=%s: md height = %.2f, want %.2f (label=%.2f)", spec.ID, cur.Height, wantHeight, cur.LabelSize)
		}
		prevLabel = cur.LabelSize
	}

	setActiveFontSize(core.FontSizeDefault)
	var scaled tactileButtonMetrics
	var scaledSlot, scaledHeader float32
	scaleTT := ui.NewTesterWith(func(c *ui.Context) {
		ui.Themed(c, studioTheme(c)).Fill().Children(func() {
			scaled = tactileButtonMetricsFor(c, sizeMD)
			scaledSlot = squareIconButtonSize(c)
			scaledHeader = headerControlSize(c)
			ui.Row(c).Gap(8).Children(func() {
				primaryButton(c, "Scaled Primary")
				headerPrimaryCTAButton(c, remixicon.Plus, "Scaled Header CTA", "")
				headerPlainIconButton(c, remixicon.RefreshCw, "Scaled Header Icon")
				outlineIconButton(c, remixicon.RefreshCw, "Scaled Square Icon")
				cardGhostIconButton(c, remixicon.SlidersHorizontal, "Scaled Card Icon")
			})
		})
	}, 640, 120, ui.TesterOptions{Preferences: ui.Preferences{TextScale: 1.5, ReduceMotion: true}})
	scaleTT.Frame()
	scaleTT.Frame()
	if scaled.Height <= 28 || scaled.Height < scaled.LabelSize+14 {
		t.Fatalf("expected TextScale=1.5 button height to grow cleanly with label: %+v", scaled)
	}
	if !almostEq(scaledSlot, scaled.Height, 1e-4) || !almostEq(scaledHeader, scaled.Height, 1e-4) {
		t.Fatalf("TextScale=1.5 slot=%.2f header=%.2f want=%.2f", scaledSlot, scaledHeader, scaled.Height)
	}
	for _, label := range []string{"Scaled Primary", "Scaled Header CTA"} {
		info := requireRole(t, scaleTT, ui.RoleButton, label)
		if !almostEq(info.Bounds.H, scaled.Height, 1.0) {
			t.Fatalf("TextScale=1.5 %q height=%.2f, want ~%.2f", label, info.Bounds.H, scaled.Height)
		}
	}
	for _, label := range []string{"Scaled Header Icon", "Scaled Square Icon", "Scaled Card Icon"} {
		info := requireRole(t, scaleTT, ui.RoleButton, label)
		if !almostEq(info.Bounds.W, scaled.Height, 1.0) || !almostEq(info.Bounds.H, scaled.Height, 1.0) {
			t.Fatalf("TextScale=1.5 %q bounds=%+v, want ~%.2fx%.2f", label, info.Bounds, scaled.Height, scaled.Height)
		}
	}
}

func TestDarkModeCountBadgeContrastPassesWCAG(t *testing.T) {
	prevAccent := activeAccent()
	t.Cleanup(func() { setActiveAccent(prevAccent) })

	for _, spec := range studioAccentSpecs() {
		setActiveAccent(spec.ID)
		tt := ui.NewTester(func(c *ui.Context) {
			c.SetTheme(studioThemeFor(c, true))
			tok := tokens(c)
			for _, tc := range []struct {
				name string
				bg   ui.Color
			}{
				{"success", tok.Color.Success.Solid},
				{"warning", tok.Color.Warning.Solid},
				{"info", tok.Color.Info.Solid},
				{"dangerSolid", firstColor(paletteFor(c, true).Buttons.DangerSolid, tok.Color.Danger.Solid)},
			} {
				fg := solidContrastFg(tc.bg)
				if ratio := testContrastRatio(fg, tc.bg); ratio < 4.5 {
					t.Errorf("accent=%s dark %s badge contrast %.2f < 4.5 (fg=%+v bg=%+v)", spec.ID, tc.name, ratio, fg, tc.bg)
				}
			}
			ui.Box(c).Fill()
		}, 200, 100)
		tt.Frame()
	}
}

func TestTactileButtonMaterialTokensAndTiming(t *testing.T) {
	if buttonTransformDuration != 120*time.Millisecond || buttonShadowDuration != 140*time.Millisecond || buttonColorDuration != 160*time.Millisecond {
		t.Fatalf("timing tokens = (%v, %v, %v)", buttonTransformDuration, buttonShadowDuration, buttonColorDuration)
	}
	pri := tactilePrimaryTokens(false)
	if pri.Rest.FaceFrom != ui.Hex("#404859") || pri.Rest.FaceTo != ui.Hex("#273042") || pri.Rest.Edge != ui.Hex("#12161F") || pri.LabelShadow.A == 0 {
		t.Fatalf("primary light tokens mismatch: %+v", pri)
	}
	sec := tactileSecondaryTokens(false)
	if sec.Rest.FaceFrom != ui.Hex("#FFFFFF") || sec.Rest.FaceTo != ui.Hex("#F4F5F7") || sec.Rest.Edge != ui.RGBA(15, 23, 42, .14) || sec.Pressed.Drop[1].Color != ui.RGBA(255, 255, 255, .90) || sec.Pressed.Drop[1].Y != 1 {
		t.Fatalf("secondary light tokens mismatch: %+v", sec)
	}
	ter := tactileTertiaryTokens(false)
	if ter.Rest.FaceFrom != ui.Hex("#F3F4F6") || ter.Rest.FaceTo != ui.Hex("#E7E9EC") || ter.Rest.Edge != ui.RGBA(15, 23, 42, .10) || ter.Pressed.Drop[1].Color != ui.RGBA(255, 255, 255, .90) || ter.Pressed.Drop[1].Y != 1 {
		t.Fatalf("tertiary light tokens mismatch: %+v", ter)
	}

	for _, dark := range []bool{false, true} {
		for _, v := range []components.ButtonVariant{components.ButtonPrimary, components.ButtonSecondary, components.ButtonOutline} {
			tok := tactileButtonTokensFor(v, dark)
			if tok.Pressed.FaceFrom != tok.Rest.FaceTo || tok.Pressed.FaceTo != tok.Rest.FaceFrom || tok.Pressed.PressY != 1 {
				t.Fatalf("dark=%v variant=%v pressed gradient/PressY mismatch", dark, v)
			}
			if tok.Hover.Drop[1].Y != 8 || tok.Hover.Drop[1].Blur != 16 || tok.Hover.Drop[1].Spread != -5 || tok.Pressed.Drop[0].Y != 1 || tok.Pressed.Drop[0].Blur != 1 {
				t.Fatalf("dark=%v variant=%v shadow tokens mismatch", dark, v)
			}
			if tok.Pressed.Inset[1].Color.A != 0 || tok.Pressed.Inset[1].Y != 0 || tok.Pressed.Inset[1].Blur != 0 {
				t.Fatalf("dark=%v variant=%v pressed inset[1] must be padded transparent: %+v", dark, v, tok.Pressed.Inset[1])
			}
			if testLuminance(tok.Hover.FaceTo) < testLuminance(tok.Rest.FaceTo) {
				t.Fatalf("dark=%v variant=%v hover face should be lighter than rest", dark, v)
			}
			bg := tok.Rest.FaceTo
			if v == components.ButtonPrimary {
				bg = tok.Rest.FaceFrom
			}
			if ratio := testContrastRatio(tok.Rest.Label, bg); ratio < 4.5 {
				t.Fatalf("dark=%v variant=%v contrast %.2f < 4.5 AA", dark, v, ratio)
			}
		}
		if ghost := tactileGhostTokens(dark); ghost.Rest.FaceFrom.A != 0 || ghost.Rest.FaceTo.A != 0 || ghost.Rest.Edge.A != 0 || ghost.Hover.FaceFrom.A == 0 || ghost.Pressed.Inset[0].Color.A == 0 || ghost.Pressed.PressY != 1 {
			t.Fatalf("dark=%v ghost tokens invalid: %+v", dark, ghost)
		}
		if txt := tactileTextTokens(dark); !txt.IsText || txt.Underline.A == 0 || txt.UnderlineHover.A <= txt.Underline.A {
			t.Fatalf("dark=%v text tokens invalid: %+v", dark, txt)
		}
	}
}

func TestTactileButtonVariantsRenderSizesInteractionsAndAccessibility(t *testing.T) {
	clicked := map[string]int{}
	tt := ui.NewTester(func(c *ui.Context) {
		ui.Themed(c, studioThemeFor(c, false)).Fill().Children(func() {
			ui.Column(c).Lang("en").Padding(16).Gap(12).Children(func() {
				ui.Row(c).Gap(10).Children(func() {
					sizedButton(c, components.ButtonPrimary, sizeSM, "Primary SM")
					inlineButton(c, components.ButtonGhost, "Inline SM")
				})
				ui.Row(c).Gap(10).Children(func() {
					if primaryButton(c, "Primary MD").Clicked() {
						clicked["primary"]++
					}
					if button(c, "Secondary MD").Clicked() {
						clicked["secondary"]++
					}
					if tertiaryButton(c, "Tertiary MD").Clicked() {
						clicked["tertiary"]++
					}
					if ghostButton(c, "Ghost MD").Clicked() {
						clicked["ghost"]++
					}
					if textButton(c, "Text MD").Clicked() {
						clicked["text"]++
					}
					tactileLabeledButton(c, labeledActionSecondary, remixicon.Code, "Labeled MD")
					tactileLabeledButton(c, labeledActionQuietDanger, remixicon.Square, "Stop MD")
					headerPrimaryCTAButton(c, remixicon.Plus, "Header CTA", "")
					outlineIconButton(c, remixicon.RefreshCw, "Square MD")
				})
				ui.Row(c).Gap(10).Children(func() {
					sizedButton(c, components.ButtonPrimary, sizeLG, "Primary LG")
					sizedButton(c, components.ButtonSecondary, sizeLG, "Secondary LG")
					sizedButton(c, components.ButtonOutline, sizeLG, "Tertiary LG")
					sizedButton(c, components.ButtonGhost, sizeLG, "Ghost LG")
					sizedButton(c, components.ButtonLink, sizeLG, "Text LG")
				})
				ui.Row(c).Gap(10).Children(func() {
					leadingIconButton(c, components.ButtonPrimary, remixicon.Play, "Leading Icon")
					if primaryButton(c, "Disabled MD").Disabled(true).Clicked() {
						clicked["disabled"]++
					}
				})
			})
		})
	}, 960, 360)
	tt.Frame()
	tt.Frame()

	for _, label := range []string{"Primary SM", "Inline SM"} {
		if info := requireRole(t, tt, ui.RoleButton, label); !almostEq(info.Bounds.H, 24, 1.0) {
			t.Fatalf("%q height = %.2f, want ~24", label, info.Bounds.H)
		}
	}
	for _, label := range []string{"Labeled MD", "Stop MD", "Header CTA"} {
		if info := requireRole(t, tt, ui.RoleButton, label); !almostEq(info.Bounds.H, 28, 1.0) {
			t.Fatalf("%q height = %.2f, want ~28", label, info.Bounds.H)
		}
	}
	for _, tc := range []struct{ label, key string }{
		{"Primary MD", "primary"}, {"Secondary MD", "secondary"}, {"Tertiary MD", "tertiary"}, {"Ghost MD", "ghost"}, {"Text MD", "text"},
	} {
		info := requireRole(t, tt, ui.RoleButton, tc.label)
		if !almostEq(info.Bounds.H, 28, 1.0) {
			t.Fatalf("%q height = %.2f, want ~28", tc.label, info.Bounds.H)
		}
		cx, cy := info.Bounds.X+info.Bounds.W/2, info.Bounds.Y+info.Bounds.H/2
		tt.Move(cx, cy)
		tt.Advance(60 * time.Millisecond)
		tt.Frame()
		tt.Advance(140 * time.Millisecond)
		tt.Frame()
		tt.Press(cx, cy)
		tt.Advance(60 * time.Millisecond)
		tt.Frame()
		tt.CancelPress()
		tt.Advance(160 * time.Millisecond)
		tt.Frame()
		tt.ClickAt(cx, cy)
		tt.Frame()
		if clicked[tc.key] != 1 {
			t.Fatalf("%q click count = %d, want 1", tc.label, clicked[tc.key])
		}
	}
	if sq := requireRole(t, tt, ui.RoleButton, "Square MD"); !almostEq(sq.Bounds.W, 28, 1.0) || !almostEq(sq.Bounds.H, 28, 1.0) {
		t.Fatalf("square MD icon button bounds=%+v, want ~28x28", sq.Bounds)
	}
	for _, label := range []string{"Primary LG", "Secondary LG", "Tertiary LG", "Ghost LG", "Text LG"} {
		if info := requireRole(t, tt, ui.RoleButton, label); !almostEq(info.Bounds.H, 32, 1.0) {
			t.Fatalf("%q height = %.2f, want ~32", label, info.Bounds.H)
		}
	}
	if iconBtn := requireRole(t, tt, ui.RoleButton, "Leading Icon"); !almostEq(iconBtn.Bounds.H, 28, 1.0) {
		t.Fatalf("leading icon button bounds=%+v", iconBtn.Bounds)
	}
	disBtn := requireRole(t, tt, ui.RoleButton, "Disabled MD")
	if !disBtn.Disabled {
		t.Fatalf("disabled button must expose Disabled=true: %+v", disBtn)
	}
	tt.ClickAt(disBtn.Bounds.X+disBtn.Bounds.W/2, disBtn.Bounds.Y+disBtn.Bounds.H/2)
	tt.Frame()
	if clicked["disabled"] != 0 {
		t.Fatalf("disabled button fired click: %d", clicked["disabled"])
	}
}
