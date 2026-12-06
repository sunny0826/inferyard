package pages

import (
	"image/png"
	"math"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/components"
	"inferyard/studio/internal/icons/remixicon"
)

func almostEqual(a, b, eps float32) bool {
	return float32(math.Abs(float64(a-b))) <= eps
}

func testLuminance(c ui.Color) float64 {
	lin := func(v uint8) float64 {
		s := float64(v) / 255.0
		if s <= 0.03928 {
			return s / 12.92
		}
		return math.Pow((s+0.055)/1.055, 2.4)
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

func TestTactileButtonMetricsScaleWithLabelSize(t *testing.T) {
	md := tactileButtonMetricsForLabel(14)
	if !almostEqual(md.U, 1.0, 1e-5) {
		t.Fatalf("md U = %v, want 1.0", md.U)
	}
	if !almostEqual(md.Height, 40, 1e-4) || !almostEqual(md.PaddingX, 18, 1e-4) ||
		!almostEqual(md.Radius, 10, 1e-4) || !almostEqual(md.Border, 1, 1e-4) ||
		!almostEqual(md.IconSize, 16, 1e-4) || !almostEqual(md.PressOffsetY, 1, 1e-4) {
		t.Fatalf("unexpected md metrics: %+v", md)
	}

	lg := tactileButtonMetricsForLabel(16)
	wantU := float32(16.0 / 14.0)
	if !almostEqual(lg.U, wantU, 1e-5) {
		t.Fatalf("lg U = %v, want %v", lg.U, wantU)
	}
	if !almostEqual(lg.Height, 45.714287, 0.05) {
		t.Fatalf("lg Height = %.3f, want ~45.7", lg.Height)
	}
	if !almostEqual(lg.Radius, 11.428572, 0.05) {
		t.Fatalf("lg Radius = %.3f, want ~11.4", lg.Radius)
	}
	if !almostEqual(lg.Border, wantU, 1e-4) || !almostEqual(lg.PressOffsetY, wantU, 1e-4) {
		t.Fatalf("lg border/press should scale with u: %+v", lg)
	}

	pri := tactilePrimaryTokens(false)
	liftLG := pri.Rest.Drop[1].scaled(lg.U)
	if !almostEqual(liftLG.Y, 4.571, 0.06) || !almostEqual(liftLG.Blur, 11.429, 0.06) || !almostEqual(liftLG.Spread, -3.429, 0.06) {
		t.Fatalf("lg rest lift shadow = %+v, want ~(0, 4.6, 11.4, -3.4)", liftLG)
	}
}

func TestTactileButtonMaterialTokensAndTiming(t *testing.T) {
	if buttonTransformDuration != 120*time.Millisecond ||
		buttonShadowDuration != 140*time.Millisecond ||
		buttonColorDuration != 160*time.Millisecond {
		t.Fatalf("timing tokens = (%v, %v, %v), want (120ms, 140ms, 160ms)",
			buttonTransformDuration, buttonShadowDuration, buttonColorDuration)
	}

	pri := tactilePrimaryTokens(false)
	if pri.Rest.FaceFrom != ui.Hex("#404859") || pri.Rest.FaceTo != ui.Hex("#273042") || pri.Rest.Edge != ui.Hex("#12161F") {
		t.Fatalf("primary light face/edge mismatch: %+v", pri.Rest)
	}
	if pri.LabelShadow.A == 0 {
		t.Fatal("primary slate face must include label text-shadow")
	}

	sec := tactileSecondaryTokens(false)
	if sec.Rest.FaceFrom != ui.Hex("#FFFFFF") || sec.Rest.FaceTo != ui.Hex("#F4F5F7") || sec.Rest.Edge != ui.RGBA(15, 23, 42, .14) {
		t.Fatalf("secondary light face/edge mismatch: %+v", sec.Rest)
	}
	if sec.Pressed.Drop[1].Color != ui.RGBA(255, 255, 255, .90) || sec.Pressed.Drop[1].Y != 1 {
		t.Fatalf("secondary pressed must keep 1px white paper line below: %+v", sec.Pressed.Drop[1])
	}

	ter := tactileTertiaryTokens(false)
	if ter.Rest.FaceFrom != ui.Hex("#F3F4F6") || ter.Rest.FaceTo != ui.Hex("#E7E9EC") || ter.Rest.Edge != ui.RGBA(15, 23, 42, .10) {
		t.Fatalf("tertiary light face/edge mismatch: %+v", ter.Rest)
	}
	if ter.Pressed.Drop[1].Color != ui.RGBA(255, 255, 255, .90) || ter.Pressed.Drop[1].Y != 1 {
		t.Fatalf("tertiary pressed must keep 1px white paper line below: %+v", ter.Pressed.Drop[1])
	}

	for _, dark := range []bool{false, true} {
		for _, v := range []components.ButtonVariant{
			components.ButtonPrimary,
			components.ButtonSecondary,
			components.ButtonOutline,
		} {
			tok := tactileButtonTokensFor(v, dark)
			if tok.Pressed.FaceFrom != tok.Rest.FaceTo || tok.Pressed.FaceTo != tok.Rest.FaceFrom {
				t.Fatalf("dark=%v variant=%v pressed gradient did not flip rest gradient", dark, v)
			}
			if tok.Pressed.PressY != 1 {
				t.Fatalf("dark=%v variant=%v pressed PressY = %v, want 1", dark, v, tok.Pressed.PressY)
			}
			if tok.Hover.Drop[1].Y != 8 || tok.Hover.Drop[1].Blur != 16 || tok.Hover.Drop[1].Spread != -5 {
				t.Fatalf("dark=%v variant=%v hover lift = %+v, want (0, 8, 16, -5)", dark, v, tok.Hover.Drop[1])
			}
			if tok.Pressed.Drop[0].Y != 1 || tok.Pressed.Drop[0].Blur != 1 {
				t.Fatalf("dark=%v variant=%v pressed drop[0] = %+v, want (0, 1, 1, 0)", dark, v, tok.Pressed.Drop[0])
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

		ghost := tactileGhostTokens(dark)
		if ghost.Rest.FaceFrom.A != 0 || ghost.Rest.FaceTo.A != 0 || ghost.Rest.Edge.A != 0 {
			t.Fatalf("dark=%v ghost must have no face at rest: %+v", dark, ghost.Rest)
		}
		if ghost.Hover.FaceFrom.A == 0 {
			t.Fatalf("dark=%v ghost must show faint fill on hover", dark)
		}
		if ghost.Pressed.Inset[0].Color.A == 0 || ghost.Pressed.PressY != 1 {
			t.Fatalf("dark=%v ghost must show recessed inner shadow when pressed", dark)
		}

		txt := tactileTextTokens(dark)
		if !txt.IsText || txt.Underline.A == 0 || txt.UnderlineHover.A <= txt.Underline.A {
			t.Fatalf("dark=%v text variant underline tokens invalid: %+v", dark, txt)
		}
	}
}

func TestTactileButtonVariantsRenderSizesInteractionsAndAccessibility(t *testing.T) {
	clicked := map[string]int{}
	tt := ui.NewTester(func(c *ui.Context) {
		ui.Column(c).Lang("en").Padding(16).Gap(12).Children(func() {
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
	}, 960, 320)
	tt.Frame()
	tt.Frame()

	for _, tc := range []struct {
		label string
		key   string
		wantH float32
	}{
		{"Primary MD", "primary", 40},
		{"Secondary MD", "secondary", 40},
		{"Tertiary MD", "tertiary", 40},
		{"Ghost MD", "ghost", 40},
		{"Text MD", "text", 40},
	} {
		info, ok := tt.AccessByRole(ui.RoleButton, tc.label)
		if !ok {
			t.Fatalf("missing RoleButton for %q", tc.label)
		}
		if !almostEqual(info.Bounds.H, tc.wantH, 1.0) {
			t.Fatalf("%q height = %.2f, want ~%.1f", tc.label, info.Bounds.H, tc.wantH)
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

	for _, label := range []string{"Primary LG", "Secondary LG", "Tertiary LG", "Ghost LG", "Text LG"} {
		info, ok := tt.AccessByRole(ui.RoleButton, label)
		if !ok {
			t.Fatalf("missing RoleButton for %q", label)
		}
		if !almostEqual(info.Bounds.H, 45.7, 1.0) {
			t.Fatalf("%q height = %.2f, want ~45.7", label, info.Bounds.H)
		}
	}

	iconBtn, ok := tt.AccessByRole(ui.RoleButton, "Leading Icon")
	if !ok || !almostEqual(iconBtn.Bounds.H, 40, 1.0) {
		t.Fatalf("leading icon button invalid: ok=%v bounds=%+v", ok, iconBtn.Bounds)
	}

	disBtn, ok := tt.AccessByRole(ui.RoleButton, "Disabled MD")
	if !ok || !disBtn.Disabled {
		t.Fatalf("disabled button must expose Disabled=true: ok=%v info=%+v", ok, disBtn)
	}
	tt.ClickAt(disBtn.Bounds.X+disBtn.Bounds.W/2, disBtn.Bounds.Y+disBtn.Bounds.H/2)
	tt.Frame()
	if clicked["disabled"] != 0 {
		t.Fatalf("disabled button fired click: %d", clicked["disabled"])
	}
}

func TestTactileButtonRenderedPixelsAndSpecimen(t *testing.T) {
	renderSpecimen := func(dark bool) (*ui.Tester, func(string) ui.Rect) {
		var tt *ui.Tester
		tt = ui.NewTester(func(c *ui.Context) {
			c.Theme().Dark = dark
			th := studioThemeFor(c, dark)
			c.SetTheme(th)
			bg := ui.Hex("#F7F8FA")
			cardBg := ui.Hex("#FFFFFF")
			titleFg := ui.Hex("#111827")
			subFg := ui.Hex("#6B7280")
			if dark {
				bg = ui.Hex("#13161C")
				cardBg = ui.Hex("#1C2028")
				titleFg = ui.Hex("#F3F4F6")
				subFg = ui.Hex("#9CA3AF")
			}
			ui.Column(c).Lang("en").Fill().Background(bg).Padding(24).Gap(18).Children(func() {
				ui.Column(c).FillWidth().Background(cardBg).Radius(14).Border(1, th.Border).Padding(22).Gap(16).Children(func() {
					ui.Text(c, "MD · 14px (u = 1px)").FontSize(12).FontWeight(600).TextColor(subFg)
					ui.Row(c).AlignItems(ui.Center).Gap(14).Children(func() {
						primaryButton(c, "Primary")
						button(c, "Secondary")
						tertiaryButton(c, "Tertiary")
						ghostButton(c, "Ghost")
						textButton(c, "Learn more")
					})
					ui.Text(c, "LG · 16px (u = 16/14 px)").FontSize(12).FontWeight(600).TextColor(subFg)
					ui.Row(c).AlignItems(ui.Center).Gap(16).Children(func() {
						sizedButton(c, components.ButtonPrimary, sizeLG, "Primary")
						sizedButton(c, components.ButtonSecondary, sizeLG, "Secondary")
						sizedButton(c, components.ButtonOutline, sizeLG, "Tertiary")
						sizedButton(c, components.ButtonGhost, sizeLG, "Ghost")
						sizedButton(c, components.ButtonLink, sizeLG, "Learn more")
					})
					ui.Text(c, "Icons & Disabled").FontSize(12).FontWeight(600).TextColor(subFg)
					ui.Row(c).AlignItems(ui.Center).Gap(14).Children(func() {
						leadingIconButton(c, components.ButtonPrimary, remixicon.Play, "Deploy")
						leadingIconButton(c, components.ButtonSecondary, remixicon.RefreshCw, "Refresh")
						leadingIconButton(c, components.ButtonOutline, remixicon.SlidersHorizontal, "Configure")
						primaryButton(c, "Disabled").Disabled(true)
						button(c, "Disabled Sec").Disabled(true)
					})
					ui.Text(c, "Interactive Target Row (Hover / Press)").FontSize(12).FontWeight(600).TextColor(titleFg)
					ui.Row(c).AlignItems(ui.Center).Gap(14).Children(func() {
						primaryButton(c, "Press Primary")
						button(c, "Press Secondary")
						tertiaryButton(c, "Press Tertiary")
						ghostButton(c, "Press Ghost")
						textButton(c, "Hover Text")
					})
				})
			})
		}, 780, 420)
		tt.SetScale(2)
		tt.Frame()
		tt.Frame()
		bounds := func(label string) ui.Rect {
			info, ok := tt.AccessByRole(ui.RoleButton, label)
			if !ok {
				t.Fatalf("missing button %q", label)
			}
			return info.Bounds
		}
		return tt, bounds
	}

	tt, bounds := renderSpecimen(false)
	priRect := bounds("Press Primary")
	restImg := tt.Image()

	// Sample primary gradient inside box (avoid border & text center: x = left+12, top = y+5, bot = y+H-5)
	px := int((priRect.X + 12) * 2)
	topY := int((priRect.Y + 5) * 2)
	botY := int((priRect.Y + priRect.H - 5) * 2)
	restTop := restImg.RGBAAt(px, topY)
	restBot := restImg.RGBAAt(px, botY)
	if testLuminance(ui.RGBA(restTop.R, restTop.G, restTop.B, 1)) <= testLuminance(ui.RGBA(restBot.R, restBot.G, restBot.B, 1)) {
		t.Fatalf("primary rest top (%+v) should be lighter than bottom (%+v)", restTop, restBot)
	}

	// Press primary and verify gradient flips darker on top after color transition settles.
	tt.Press(priRect.X+priRect.W/2, priRect.Y+priRect.H/2)
	tt.Advance(220 * time.Millisecond)
	tt.Frame()
	pressImg := tt.Image()
	prsTop := pressImg.RGBAAt(px, topY+2)
	prsBot := pressImg.RGBAAt(px, botY+2)
	if testLuminance(ui.RGBA(prsTop.R, prsTop.G, prsTop.B, 1)) >= testLuminance(ui.RGBA(prsBot.R, prsBot.G, prsBot.B, 1)) {
		t.Fatalf("primary pressed top (%+v) should be darker than bottom (%+v)", prsTop, prsBot)
	}

	dir := os.Getenv("INFERYARD_BUTTON_SNAPSHOT_DIR")
	if dir == "" {
		return
	}
	savePNG := func(name string, img *ui.Tester) {
		f, err := os.Create(filepath.Join(dir, name))
		if err != nil {
			t.Fatalf("create %s: %v", name, err)
		}
		defer f.Close()
		if err := png.Encode(f, img.Image()); err != nil {
			t.Fatalf("encode %s: %v", name, err)
		}
	}
	savePNG("buttons-light-press-primary.png", tt)

	ttLight, bLight := renderSpecimen(false)
	savePNG("buttons-light-rest.png", ttLight)
	secR := bLight("Press Secondary")
	ttLight.Press(secR.X+secR.W/2, secR.Y+secR.H/2)
	ttLight.Advance(220 * time.Millisecond)
	ttLight.Frame()
	savePNG("buttons-light-press-secondary.png", ttLight)

	ttGhost, bGhost := renderSpecimen(false)
	ghR := bGhost("Press Ghost")
	ttGhost.Press(ghR.X+ghR.W/2, ghR.Y+ghR.H/2)
	ttGhost.Advance(220 * time.Millisecond)
	ttGhost.Frame()
	savePNG("buttons-light-press-ghost.png", ttGhost)

	ttText, bText := renderSpecimen(false)
	txtR := bText("Hover Text")
	ttText.Move(txtR.X+txtR.W/2, txtR.Y+txtR.H/2)
	ttText.Advance(220 * time.Millisecond)
	ttText.Frame()
	savePNG("buttons-light-hover-text.png", ttText)

	ttDark, _ := renderSpecimen(true)
	savePNG("buttons-dark-rest.png", ttDark)
}
