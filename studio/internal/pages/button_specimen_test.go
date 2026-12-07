package pages

import (
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/components"
	remixicon "inferyard/studio/internal/icons/kubai"
)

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
				ui.Column(c).FillWidth().Background(cardBg).Radius(14).Border(1, th.Border).Padding(22).Gap(14).Children(func() {
					ui.Text(c, "SM · 24px (Inline)").FontSize(12).FontWeight(600).TextColor(subFg)
					ui.Row(c).AlignItems(ui.Center).Gap(10).Children(func() {
						sizedButton(c, components.ButtonPrimary, sizeSM, "Primary SM")
						sizedButton(c, components.ButtonSecondary, sizeSM, "Secondary SM")
						sizedButton(c, components.ButtonOutline, sizeSM, "Tertiary SM")
						inlineButton(c, components.ButtonGhost, "Inline Ghost")
					})
					ui.Text(c, "MD · 28px (Unified Standard)").FontSize(12).FontWeight(600).TextColor(subFg)
					ui.Row(c).AlignItems(ui.Center).Gap(10).Children(func() {
						headerPrimaryCTAButton(c, remixicon.Plus, "Start Model", "")
						primaryButton(c, "Primary")
						button(c, "Secondary")
						tertiaryButton(c, "Tertiary")
						ghostButton(c, "Ghost")
						tactileLabeledButton(c, labeledActionQuietDanger, remixicon.Square, "Stop")
						textButton(c, "Learn more")
					})
					ui.Text(c, "LG · 32px (Body)").FontSize(12).FontWeight(600).TextColor(subFg)
					ui.Row(c).AlignItems(ui.Center).Gap(12).Children(func() {
						sizedButton(c, components.ButtonPrimary, sizeLG, "Primary LG")
						sizedButton(c, components.ButtonSecondary, sizeLG, "Secondary LG")
						sizedButton(c, components.ButtonOutline, sizeLG, "Tertiary LG")
						sizedButton(c, components.ButtonGhost, sizeLG, "Ghost LG")
						sizedButton(c, components.ButtonLink, sizeLG, "Learn more LG")
					})
					ui.Text(c, "Icons & Disabled").FontSize(12).FontWeight(600).TextColor(subFg)
					ui.Row(c).AlignItems(ui.Center).Gap(12).Children(func() {
						leadingIconButton(c, components.ButtonPrimary, remixicon.Play, "Deploy")
						leadingIconButton(c, components.ButtonSecondary, remixicon.RefreshCw, "Refresh")
						trailingIconButton(c, components.ButtonOutline, "Hardware Details", remixicon.ChevronDown)
						primaryButton(c, "Disabled").Disabled(true)
						button(c, "Disabled Sec").Disabled(true)
					})
					ui.Text(c, "Interactive Target Row (Hover / Press)").FontSize(12).FontWeight(600).TextColor(titleFg)
					ui.Row(c).AlignItems(ui.Center).Gap(12).Children(func() {
						primaryButton(c, "Press Primary")
						button(c, "Press Secondary")
						tertiaryButton(c, "Press Tertiary")
						ghostButton(c, "Press Ghost")
						textButton(c, "Hover Text")
					})
				})
			})
		}, 780, 460)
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
