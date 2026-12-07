package pages

import (
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/components"
)

func TestLayoutStabilityActionButtonAndMorphingButton(t *testing.T) {
	busy := false
	var btnRect, sibRect ui.Rect
	tt := ui.NewTester(func(c *ui.Context) {
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
			btnRect = primaryActionButton(c, "Save Settings", busy).LayoutBounds()
			sibRect = outlineButton(c, "Reset").LayoutBounds()
		})
	}, 640, 200)
	tt.Frame()
	idleBtn, idleSib := btnRect, sibRect
	if idleBtn.W <= 0 || idleSib.W <= 0 {
		t.Fatalf("expected measured bounds, got btn=%+v sib=%+v", idleBtn, idleSib)
	}
	busy = true
	tt.Frame()
	tt.Advance(400 * time.Millisecond)
	tt.Frame()
	if !almostEq(btnRect.W, idleBtn.W, 1.5) || !almostEq(btnRect.H, idleBtn.H, 1.0) || !almostEq(sibRect.X, idleSib.X, 1.5) {
		t.Fatalf("busy actionButton shifted layout: idle=%+v/%+v busy=%+v/%+v", idleBtn, idleSib, btnRect, sibRect)
	}
	busy = false
	tt.Advance(600 * time.Millisecond)
	tt.Frame()
	if !almostEq(sibRect.X, idleSib.X, 1.5) {
		t.Fatalf("sibling shifted after busy cleared: idleX=%.1f afterX=%.1f", idleSib.X, sibRect.X)
	}

	label := "Save"
	var mRect ui.Rect
	ttM := ui.NewTester(func(c *ui.Context) {
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
			mRect = morphingLabelButton(c, "morph-test", components.ButtonPrimary, sizeMD, label).LayoutBounds()
		})
	}, 640, 200)
	ttM.Frame()
	shortW := mRect.W
	label = "Confirm overwrite preset"
	ttM.Frame()
	ttM.Advance(100 * time.Millisecond)
	ttM.Frame()
	midW := mRect.W
	ttM.Advance(300 * time.Millisecond)
	ttM.Frame()
	longW := mRect.W
	if !(longW > shortW+20) || !(midW > shortW && midW < longW) {
		t.Fatalf("morphingLabelButton did not ease smoothly: short=%.1f mid=%.1f long=%.1f", shortW, midW, longW)
	}

	rmLabel := "Save"
	ttRM := ui.NewTesterWith(func(c *ui.Context) {
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
			morphingLabelButton(c, "morph-rm", components.ButtonPrimary, sizeMD, rmLabel)
		})
	}, 640, 200, ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: true}})
	rmShortW := requireRole(t, ttRM, ui.RoleButton, rmLabel).Bounds.W
	rmLabel = "Confirm overwrite preset"
	ttRM.Frame()
	if rmW := requireRole(t, ttRM, ui.RoleButton, rmLabel).Bounds.W; !almostEq(rmW, longW, 1.0) || !(rmW > rmShortW+20) {
		t.Fatalf("ReduceMotion did not snap immediately: short=%.1f immediate=%.1f expected=%.1f", rmShortW, rmW, longW)
	}
}

func TestLayoutStabilityValidatedFieldBadgeAndSelectHint(t *testing.T) {
	val, errMsg := "http://127.0.0.1:8080", ""
	var belowRect ui.Rect
	tt := ui.NewTester(func(c *ui.Context) {
		ui.Column(c).FillWidth().Gap(8).Children(func() {
			monoField(c, "Endpoint", "Enter URL", "", errMsg, &val)
			belowRect = ui.Box(c).Height(24).FillWidth().LayoutBounds()
		})
	}, 640, 300)
	tt.Frame()
	yIdle := belowRect.Y
	if in := requireRole(t, tt, ui.RoleTextField, "Endpoint"); in.Invalid || in.Description != "Enter URL" {
		t.Fatalf("idle input invalid state: %+v", in)
	}
	errMsg = "Invalid URL"
	tt.Frame()
	tt.Advance(400 * time.Millisecond)
	tt.Frame()
	if in := requireRole(t, tt, ui.RoleTextField, "Endpoint"); !in.Invalid || in.Description != "Invalid URL" {
		t.Fatalf("error input state wrong: %+v", in)
	}
	if !almostEq(yIdle, belowRect.Y, 1.0) {
		t.Fatalf("validatedField shifted content below: %.1f -> %.1f", yIdle, belowRect.Y)
	}

	var softRect, outRect ui.Rect
	ui.NewTester(func(c *ui.Context) {
		ui.Row(c).AlignItems(ui.Center).Gap(8).Children(func() {
			softRect = badge(c, "Running", stateActive, badgeOptions{Size: sizeSM, Style: badgeSoft}).LayoutBounds()
			outRect = badge(c, "Running", stateActive, badgeOptions{Size: sizeSM, Style: badgeOutline}).LayoutBounds()
		})
	}, 640, 120).Frame()
	if !almostEq(softRect.W, outRect.W, 0.5) || !almostEq(softRect.H, outRect.H, 0.5) {
		t.Fatalf("badgeSoft %+v != badgeOutline %+v", softRect, outRect)
	}

	for _, sz := range []controlSize{sizeSM, sizeMD} {
		live := false
		var bRect, sRect ui.Rect
		ttB := ui.NewTester(func(c *ui.Context) {
			ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
				bRect = badge(c, "Running", stateActive, badgeOptions{Size: sz, Style: badgeDot, Live: live}).LayoutBounds()
				sRect = ui.Box(c).Size(40, 20).LayoutBounds()
			})
		}, 480, 120)
		ttB.Frame()
		b0, s0 := bRect, sRect
		live = true
		ttB.Frame()
		if !almostEq(b0.W, bRect.W, 0.5) || !almostEq(b0.H, bRect.H, 0.5) || !almostEq(s0.X, sRect.X, 0.5) {
			t.Fatalf("badgeDot size=%d shifted on Live toggle: %+v -> %+v", sz, b0, bRect)
		}
	}

	selVal, hint := "a", ""
	opts := []components.NativeSelectOption[string]{{Label: "Option A", Value: "a"}, {Label: "Option B", Value: "b"}}
	var hintBelow ui.Rect
	ttH := ui.NewTester(func(c *ui.Context) {
		ui.Column(c).FillWidth().Gap(8).Children(func() {
			selectFieldStableHint(c, "Context", hint, &selVal, opts)
			hintBelow = ui.Box(c).FillWidth().Height(20).LayoutBounds()
		})
	}, 520, 220)
	ttH.Frame()
	hy0 := hintBelow.Y
	hint = "Recommended: 32K"
	ttH.Frame()
	if !almostEq(hy0, hintBelow.Y, 0.5) {
		t.Fatalf("selectFieldStableHint shifted below: %.1f -> %.1f", hy0, hintBelow.Y)
	}
}

func TestLayoutStabilityPageTableAndKVView(t *testing.T) {
	sel := 0
	st := pageTableState{Selected: &sel, Key: func(i int) any { return i }}
	var viewW float32
	tt := ui.NewTester(func(c *ui.Context) {
		cols := []ui.TableColumn{{Title: "Case", MinWidth: 160}, {Title: "Status", MinWidth: 100}, {Title: "Score", MinWidth: 100}}
		viewW = pageTable(c, &st, "cases", cols, 3, func(int, int) { ui.Text(c, "item").SingleLine() }).LayoutBounds().W
	}, 900, 400)
	tt.Frame()
	f1W := requireRole(t, tt, ui.RoleTable, "cases").Bounds.W
	tt.Frame()
	f2W := requireRole(t, tt, ui.RoleTable, "cases").Bounds.W
	if f1W < viewW-2 || !almostEq(f1W, f2W, 1.0) {
		t.Fatalf("pageTable Frame1/Frame2 mismatch: f1=%.1f f2=%.1f viewW=%.1f", f1W, f2W, viewW)
	}

	stN := pageTableState{Selected: &sel, Key: func(i int) any { return i }}
	ttN := ui.NewTester(func(c *ui.Context) {
		cols := []ui.TableColumn{{Title: "Case", MinWidth: 160}, {Title: "Status", MinWidth: 108}, {Title: "Category", MinWidth: 96}, {Title: "Quality", MinWidth: 88}, {Title: "Duration", MinWidth: 88}, {Title: "Error", MinWidth: 132}}
		ui.Row(c).Fill().Children(func() {
			ui.Box(c).Width(232).Shrink(0)
			ui.Column(c).Grow(1).MinWidth(0).Padding(0, 24).Children(func() {
				pageTable(c, &stN, "narrow-cases", cols, 2, func(int, int) { ui.Text(c, "item").SingleLine() })
			})
		})
	}, 800, 400)
	ttN.Advance(10 * time.Millisecond)
	if tbl := requireRole(t, ttN, ui.RoleTable, "narrow-cases"); tbl.Bounds.W <= 0 || stN.scroll.MaxX <= 0 || tbl.Bounds.W+stN.scroll.MaxX < 670 {
		t.Fatalf("narrow pageTable failed: visibleW=%.1f MaxX=%.1f totalW=%.1f", tbl.Bounds.W, stN.scroll.MaxX, tbl.Bounds.W+stN.scroll.MaxX)
	}

	ttKV := ui.NewTester(func(c *ui.Context) {
		kvview(c, "kv-test", map[string]any{"exit_code": 1, "nested": map[string]any{"gpu": "Metal"}})
	}, 500, 300)
	ttKV.Frame()
	requireRole(t, ttKV, ui.RoleTree, "")
	requireRole(t, ttKV, ui.RoleTreeItem, "nested")
}
