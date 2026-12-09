package design

import (
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

func hoverAndAdvance(tt *ui.Tester, r ui.Rect, wait time.Duration) {
	tt.Move(r.X+r.W/2, r.Y+r.H/2)
	tt.Frame()
	if wait > 0 {
		tt.Advance(wait)
		tt.Frame()
	}
}

func tooltipOverlayActive(tt *ui.Tester, fullText string) bool {
	_, shown := tt.AccessByRole(ui.RoleTooltip, "")
	if !shown || fullText == "" {
		return shown
	}
	n := 0
	for _, s := range tt.Texts() {
		if s == fullText {
			n++
		}
	}
	return n >= 2
}

type tooltipFixture struct {
	tt                              *ui.Tester
	rectA, rectB, rectOK, rectWrap  ui.Rect
	truncA, truncB, truncOK, truncW bool
	truncPreCut                     bool
	longA, longB, shortOK, wrapText string
}

func newTruncatedTooltipFixture() *tooltipFixture {
	f := &tooltipFixture{
		longA:    "Qwen4-35B-Uncensored-AD-Q4_K_M.gguf",
		longB:    "Qwen4-35B-Uncensored-AD-Q8_0.gguf",
		shortOK:  "OK",
		wrapText: "Wrapped multi-line explanation that fits comfortably inside its box",
	}
	fullID := "sk-proj-1234-5678-9012-abcd"
	shortID := TruncateCodeGroups(fullID, 2, 1)
	opt := TooltipStyleOptions{FontSize: 13, AlignStart: true, ShowArrow: true}

	f.tt = ui.NewTester(func(c *ui.Context) {
		SetMotionInstant(c, true)
		ui.Column(c).Padding(16).Gap(10).Children(func() {
			elA := ui.Text(c, f.longA).FontSize(13).Width(70).SingleLine().TruncateMiddle()
			f.truncA, f.rectA = ElementTextTruncated(c, elA, f.longA, f.longA, 13, 400), elA.Bounds()
			TooltipIfTruncatedStyled(c, elA, f.longA, f.longA, opt)

			elB := ui.Text(c, f.longB).FontSize(13).Width(70).SingleLine().TruncateMiddle()
			f.truncB, f.rectB = ElementTextTruncated(c, elB, f.longB, f.longB, 13, 400), elB.Bounds()
			TooltipIfTruncatedStyled(c, elB, f.longB, f.longB, opt)

			elOK := ui.Text(c, f.shortOK).FontSize(13).Width(200).SingleLine()
			f.truncOK, f.rectOK = ElementTextTruncated(c, elOK, f.shortOK, f.shortOK, 13, 400), elOK.Bounds()
			TooltipIfTruncatedStyled(c, elOK, f.shortOK, f.shortOK, opt)

			elW := ui.Text(c, f.wrapText).FontSize(13).Width(200).Wrap()
			f.truncW, f.rectWrap = ElementTextTruncated(c, elW, f.wrapText, f.wrapText, 13, 400), elW.Bounds()
			TooltipIfTruncatedStyled(c, elW, f.wrapText, f.wrapText, opt)

			elID := ui.Text(c, shortID).FontSize(13).Width(200).SingleLine()
			f.truncPreCut = ElementTextTruncated(c, elID, shortID, fullID, 13, 400)
		})
	}, 480, 280)
	f.tt.Frame()
	f.tt.Frame()
	return f
}

func TestTooltipIfTruncatedHoverDelayWarmWindowAndWrapping(t *testing.T) {
	f := newTruncatedTooltipFixture()
	if !f.truncA || !f.truncB || f.truncOK || f.truncW || !f.truncPreCut {
		t.Fatalf("truncation flags: A=%v B=%v OK=%v wrap=%v preCut=%v", f.truncA, f.truncB, f.truncOK, f.truncW, f.truncPreCut)
	}
	for _, r := range []ui.Rect{f.rectOK, f.rectWrap} {
		hoverAndAdvance(f.tt, r, LabelOpenDelay+100*time.Millisecond)
		if tooltipOverlayActive(f.tt, "") {
			t.Fatalf("non-truncated element at %+v showed tooltip", r)
		}
	}

	hoverAndAdvance(f.tt, f.rectA, 200*time.Millisecond)
	if tooltipOverlayActive(f.tt, "") {
		t.Fatal("tooltip opened before LabelOpenDelay")
	}
	f.tt.Advance(LabelOpenDelay)
	f.tt.Frame()
	if !tooltipOverlayActive(f.tt, f.longA) {
		t.Fatalf("tooltip missing full text %q; texts=%v", f.longA, f.tt.Texts())
	}

	// Move immediately to second truncated item within LabelWarmWindow (no 500ms wait).
	f.tt.Move(f.rectB.X+f.rectB.W/2, f.rectB.Y+f.rectB.H/2)
	f.tt.Advance(20 * time.Millisecond)
	f.tt.Frame()
	if !tooltipOverlayActive(f.tt, f.longB) || tooltipOverlayActive(f.tt, f.longA) {
		t.Fatalf("warm-window tooltip failed to switch to %q; texts=%v", f.longB, f.tt.Texts())
	}
}

func TestTooltipIfTruncatedKeyboardFocusShowsImmediately(t *testing.T) {
	f := newTruncatedTooltipFixture()
	f.tt.Key(0, ui.KeyTab)
	f.tt.Frame()
	if !tooltipOverlayActive(f.tt, f.longA) {
		t.Fatalf("keyboard focus did not show tooltip immediately; texts=%v", f.tt.Texts())
	}
}

func TestTooltipOnParentIfTruncatedFocusAndHover(t *testing.T) {
	const longName = "recompute-20261205/gguf/Qwen4-35B-Uncensored-AD-Q4_K_M.gguf"
	var cutRect, fitRect ui.Rect
	tt := ui.NewTester(func(c *ui.Context) {
		SetMotionInstant(c, true)
		ui.Column(c).Padding(16).Gap(10).Children(func() {
			addRow := func(label, text string, w float32) ui.Rect {
				var txt ui.Element
				row := ui.Row(c).Width(w).Padding(4, 6).Role(ui.RoleButton).Label(label).Focusable().Children(func() {
					txt = ui.Text(c, text).FontSize(13).MinWidth(0).Grow(1).SingleLine().TruncateMiddle()
				})
				TooltipOnParentIfTruncated(c, row, txt, text, text, TooltipStyleOptions{FontSize: 13})
				return row.Bounds()
			}
			cutRect = addRow("Cut", longName, 76)
			fitRect = addRow("Fit", "OK", 200)
		})
	}, 420, 180)
	tt.Frame()
	tt.Frame()

	tt.Key(0, ui.KeyTab)
	tt.Frame()
	if !tooltipOverlayActive(tt, longName) {
		t.Fatalf("parent focus did not show tooltip; texts=%v", tt.Texts())
	}
	tt.Key(0, ui.KeyTab)
	tt.Frame()
	if info, ok := tt.AccessByRole(ui.RoleButton, "Fit"); !ok || !info.Focused || tooltipOverlayActive(tt, "") {
		t.Fatalf("second Tab should move straight to Fit without tooltip: ok=%v focused=%v", ok, info.Focused)
	}

	hoverAndAdvance(tt, fitRect, LabelOpenDelay+100*time.Millisecond)
	if tooltipOverlayActive(tt, "") {
		t.Fatal("hovering non-truncated parent showed tooltip")
	}
	hoverAndAdvance(tt, cutRect, LabelOpenDelay+100*time.Millisecond)
	if !tooltipOverlayActive(tt, longName) {
		t.Fatalf("hovering truncated parent did not show tooltip; texts=%v", tt.Texts())
	}
}
