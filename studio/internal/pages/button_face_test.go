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
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/icons/remixicon"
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

func TestTactileButtonMetricsScaleWithLabelSize(t *testing.T) {
	md := tactileButtonMetricsForLabel(14)
	if !almostEq(md.U, 1.0, 1e-5) || !almostEq(md.Height, 40, 1e-4) || !almostEq(md.PaddingX, 18, 1e-4) ||
		!almostEq(md.Radius, 10, 1e-4) || !almostEq(md.Border, 1, 1e-4) || !almostEq(md.IconSize, 16, 1e-4) || !almostEq(md.PressOffsetY, 1, 1e-4) {
		t.Fatalf("unexpected md metrics: %+v", md)
	}
	lg := tactileButtonMetricsForLabel(16)
	wantU := float32(16.0 / 14.0)
	if !almostEq(lg.U, wantU, 1e-5) || !almostEq(lg.Height, 45.714287, 0.05) || !almostEq(lg.Radius, 11.428572, 0.05) ||
		!almostEq(lg.Border, wantU, 1e-4) || !almostEq(lg.PressOffsetY, wantU, 1e-4) {
		t.Fatalf("unexpected lg metrics: %+v", lg)
	}
	if liftLG := tactilePrimaryTokens(false).Rest.Drop[1].Scaled(lg.U); !almostEq(liftLG.Y, 4.571, 0.06) || !almostEq(liftLG.Blur, 11.429, 0.06) || !almostEq(liftLG.Spread, -3.429, 0.06) {
		t.Fatalf("lg rest lift shadow = %+v", liftLG)
	}
}

func TestTactileButtonScalesAcrossFiveFontSizeSteps(t *testing.T) {
	prev := activeFontSize()
	t.Cleanup(func() { setActiveFontSize(prev) })

	steps := []string{
		core.FontSizeSmaller,
		core.FontSizeSmall,
		core.FontSizeDefault,
		core.FontSizeLarge,
		core.FontSizeLarger,
	}
	var prevLabel, prevHeight float32
	for _, step := range steps {
		setActiveFontSize(step)
		var labelSize, height float32
		tt := ui.NewTester(func(c *ui.Context) {
			labelSize = tactileButtonLabelSize(c, sizeMD)
			m := tactileButtonMetricsFor(c, sizeMD)
			height = m.Height
			primaryButton(c, "Action")
		}, 320, 120)
		tt.Frame()
		wantLabel := tactileButtonBaseLabelSize * studioFontSizeSpecFor(step).Scale
		if !almostEq(labelSize, wantLabel, 1e-4) {
			t.Fatalf("step %q labelSize = %.4f, want %.4f", step, labelSize, wantLabel)
		}
		if prevLabel > 0 && (labelSize <= prevLabel || height <= prevHeight) {
			t.Fatalf("step %q did not increase button metrics: label %.3f<=%.3f height %.3f<=%.3f", step, labelSize, prevLabel, height, prevHeight)
		}
		prevLabel, prevHeight = labelSize, height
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

	for _, tc := range []struct{ label, key string }{
		{"Primary MD", "primary"}, {"Secondary MD", "secondary"}, {"Tertiary MD", "tertiary"}, {"Ghost MD", "ghost"}, {"Text MD", "text"},
	} {
		info := requireRole(t, tt, ui.RoleButton, tc.label)
		if !almostEq(info.Bounds.H, 40, 1.0) {
			t.Fatalf("%q height = %.2f, want ~40", tc.label, info.Bounds.H)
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
		if info := requireRole(t, tt, ui.RoleButton, label); !almostEq(info.Bounds.H, 45.7, 1.0) {
			t.Fatalf("%q height = %.2f, want ~45.7", label, info.Bounds.H)
		}
	}
	if iconBtn := requireRole(t, tt, ui.RoleButton, "Leading Icon"); !almostEq(iconBtn.Bounds.H, 40, 1.0) {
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

func TestTactileButtonRenderedPixelsAndSpecimen(t *testing.T) {
	renderSpecimen := func(dark bool) (*ui.Tester, func(string) ui.Rect) {
		tt := ui.NewTester(func(c *ui.Context) {
			c.Theme().Dark = dark
			th := studioThemeFor(c, dark)
			c.SetTheme(th)
			bg, cardBg, titleFg, subFg := ui.Hex("#F7F8FA"), ui.Hex("#FFFFFF"), ui.Hex("#111827"), ui.Hex("#6B7280")
			if dark {
				bg, cardBg, titleFg, subFg = ui.Hex("#13161C"), ui.Hex("#1C2028"), ui.Hex("#F3F4F6"), ui.Hex("#9CA3AF")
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
		return tt, func(label string) ui.Rect { return requireRole(t, tt, ui.RoleButton, label).Bounds }
	}

	tt, bounds := renderSpecimen(false)
	priRect := bounds("Press Primary")
	restImg := tt.Image()
	px, topY, botY := int((priRect.X+12)*2), int((priRect.Y+5)*2), int((priRect.Y+priRect.H-5)*2)
	restTop, restBot := restImg.RGBAAt(px, topY), restImg.RGBAAt(px, botY)
	if testLuminance(ui.RGBA(restTop.R, restTop.G, restTop.B, 1)) <= testLuminance(ui.RGBA(restBot.R, restBot.G, restBot.B, 1)) {
		t.Fatalf("primary rest top (%+v) should be lighter than bottom (%+v)", restTop, restBot)
	}
	tt.Press(priRect.X+priRect.W/2, priRect.Y+priRect.H/2)
	tt.Advance(220 * time.Millisecond)
	tt.Frame()
	pressImg := tt.Image()
	prsTop, prsBot := pressImg.RGBAAt(px, topY+2), pressImg.RGBAAt(px, botY+2)
	if testLuminance(ui.RGBA(prsTop.R, prsTop.G, prsTop.B, 1)) >= testLuminance(ui.RGBA(prsBot.R, prsBot.G, prsBot.B, 1)) {
		t.Fatalf("primary pressed top (%+v) should be darker than bottom (%+v)", prsTop, prsBot)
	}

	dir := os.Getenv("INFERYARD_BUTTON_SNAPSHOT_DIR")
	if dir == "" {
		return
	}
	savePNG := func(name string, src *ui.Tester) {
		f, err := os.Create(filepath.Join(dir, name))
		if err != nil {
			t.Fatalf("create %s: %v", name, err)
		}
		defer f.Close()
		if err := png.Encode(f, src.Image()); err != nil {
			t.Fatalf("encode %s: %v", name, err)
		}
	}
	savePNG("buttons-light-press-primary.png", tt)
	for _, snap := range []struct {
		name, target string
		dark, hover  bool
	}{
		{"buttons-light-rest.png", "", false, false},
		{"buttons-light-press-secondary.png", "Press Secondary", false, false},
		{"buttons-light-press-ghost.png", "Press Ghost", false, false},
		{"buttons-light-hover-text.png", "Hover Text", false, true},
		{"buttons-dark-rest.png", "", true, false},
	} {
		sTT, sBounds := renderSpecimen(snap.dark)
		if snap.target != "" {
			r := sBounds(snap.target)
			if snap.hover {
				sTT.Move(r.X+r.W/2, r.Y+r.H/2)
			} else {
				sTT.Press(r.X+r.W/2, r.Y+r.H/2)
			}
			sTT.Advance(220 * time.Millisecond)
			sTT.Frame()
		}
		savePNG(snap.name, sTT)
	}
}
