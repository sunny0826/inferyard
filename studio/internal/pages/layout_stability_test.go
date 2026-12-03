package pages

import (
	"math"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/components"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/l10n"
)

func almostEq(a, b, tol float32) bool {
	return float32(math.Abs(float64(a-b))) <= tol
}

func TestLayoutStabilityActionButtonHoldsWidthWhileBusy(t *testing.T) {
	busy := false
	var btnRect, sibRect ui.Rect
	tt := ui.NewTester(func(c *ui.Context) {
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
			b := primaryActionButton(c, "Save Settings", busy)
			btnRect = b.LayoutBounds()
			sib := outlineButton(c, "Reset")
			sibRect = sib.LayoutBounds()
		})
	}, 640, 200)
	tt.Frame()
	idleBtn := btnRect
	idleSib := sibRect
	if idleBtn.W <= 0 || idleSib.W <= 0 {
		t.Fatalf("expected measured bounds, got btn=%+v sib=%+v", idleBtn, idleSib)
	}

	busy = true
	tt.Frame()
	tt.Advance(400 * time.Millisecond)
	tt.Frame()
	if !almostEq(btnRect.W, idleBtn.W, 1.5) || !almostEq(btnRect.H, idleBtn.H, 1.0) {
		t.Fatalf("busy actionButton changed size: idle=(%.1f×%.1f) busy=(%.1f×%.1f)", idleBtn.W, idleBtn.H, btnRect.W, btnRect.H)
	}
	if !almostEq(sibRect.X, idleSib.X, 1.5) {
		t.Fatalf("sibling button shifted horizontally when actionButton became busy: idleX=%.1f busyX=%.1f", idleSib.X, sibRect.X)
	}

	busy = false
	tt.Advance(600 * time.Millisecond)
	tt.Frame()
	if !almostEq(sibRect.X, idleSib.X, 1.5) {
		t.Fatalf("sibling button shifted after busy cleared: idleX=%.1f afterX=%.1f", idleSib.X, sibRect.X)
	}
}

func TestLayoutStabilityMorphingButtonEasesAndRespectsReduceMotion(t *testing.T) {
	label := "Save"
	var btnRect ui.Rect
	tt := ui.NewTester(func(c *ui.Context) {
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
			b := morphingLabelButton(c, "morph-test", components.ButtonPrimary, sizeMD, label)
			btnRect = b.LayoutBounds()
		})
	}, 640, 200)
	tt.Frame()
	shortW := btnRect.W

	label = "Confirm overwrite preset"
	tt.Frame()
	tt.Advance(100 * time.Millisecond)
	tt.Frame()
	midW := btnRect.W

	tt.Advance(300 * time.Millisecond)
	tt.Frame()
	longW := btnRect.W

	if !(longW > shortW+20) {
		t.Fatalf("expected longer label to widen button: short=%.1f long=%.1f", shortW, longW)
	}
	if !(midW > shortW && midW < longW) {
		t.Fatalf("expected smooth ease between short and long widths: short=%.1f mid=%.1f long=%.1f", shortW, midW, longW)
	}

	// Verify ReduceMotion snaps immediately on the very first frame after label change.
	rmLabel := "Save"
	ttRM := ui.NewTesterWith(func(c *ui.Context) {
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
			morphingLabelButton(c, "morph-rm", components.ButtonPrimary, sizeMD, rmLabel)
		})
	}, 640, 200, ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: true}})
	rmShortBtn, ok := ttRM.AccessByRole(ui.RoleButton, rmLabel)
	if !ok {
		t.Fatal("expected initial ReduceMotion button")
	}
	rmShortW := rmShortBtn.Bounds.W

	rmLabel = "Confirm overwrite preset"
	ttRM.Frame()
	rmLongBtn, ok := ttRM.AccessByRole(ui.RoleButton, rmLabel)
	if !ok {
		t.Fatal("expected updated ReduceMotion button")
	}
	rmImmediateW := rmLongBtn.Bounds.W
	if !almostEq(rmImmediateW, longW, 1.0) || !(rmImmediateW > rmShortW+20) {
		t.Fatalf("ReduceMotion did not snap morphingLabelButton immediately: short=%.1f immediate=%.1f expected=%.1f", rmShortW, rmImmediateW, longW)
	}
}

func TestLayoutStabilityValidatedFieldReservesErrorLine(t *testing.T) {
	val := "http://127.0.0.1:8080"
	errMsg := ""
	var belowRect ui.Rect
	tt := ui.NewTester(func(c *ui.Context) {
		ui.Column(c).FillWidth().Gap(8).Children(func() {
			monoField(c, "Endpoint", "Enter URL", "", errMsg, &val)
			below := ui.Box(c).Height(24).FillWidth()
			belowRect = below.LayoutBounds()
		})
	}, 640, 300)
	tt.Frame()
	yIdle := belowRect.Y
	inputIdle, ok := tt.AccessByRole(ui.RoleTextField, "Endpoint")
	if !ok {
		t.Fatal("expected Endpoint text input")
	}
	if inputIdle.Invalid {
		t.Fatal("expected input to be valid when errMsg is empty")
	}
	if inputIdle.Description != "Enter URL" {
		t.Fatalf("expected input description %q, got %q", "Enter URL", inputIdle.Description)
	}

	errMsg = "Invalid URL"
	tt.Frame()
	tt.Advance(400 * time.Millisecond)
	tt.Frame()
	yErr := belowRect.Y
	inputErr, ok := tt.AccessByRole(ui.RoleTextField, "Endpoint")
	if !ok {
		t.Fatal("expected Endpoint text input in error state")
	}
	if !inputErr.Invalid {
		t.Fatal("expected validatedField to mark input control Invalid when error is set")
	}
	if inputErr.Description != "Invalid URL" {
		t.Fatalf("expected input error description %q, got %q", "Invalid URL", inputErr.Description)
	}

	if !almostEq(yIdle, yErr, 1.0) {
		t.Fatalf("content below validatedField shifted when error appeared: idleY=%.1f errY=%.1f", yIdle, yErr)
	}
}

func TestLayoutStabilityBadgeSoftMatchesOutlineDimensions(t *testing.T) {
	var softRect, outRect ui.Rect
	tt := ui.NewTester(func(c *ui.Context) {
		ui.Row(c).AlignItems(ui.Center).Gap(8).Children(func() {
			softRect = badge(c, "Running", stateActive, badgeOptions{Size: sizeSM, Style: badgeSoft}).LayoutBounds()
			outRect = badge(c, "Running", stateActive, badgeOptions{Size: sizeSM, Style: badgeOutline}).LayoutBounds()
		})
	}, 640, 120)
	tt.Frame()
	if !almostEq(softRect.W, outRect.W, 0.5) || !almostEq(softRect.H, outRect.H, 0.5) {
		t.Fatalf("badgeSoft and badgeOutline differ in size: soft=(%.1f×%.1f) outline=(%.1f×%.1f)", softRect.W, softRect.H, outRect.W, outRect.H)
	}
}

func TestLayoutStabilityPageTableFillsViewportOnFrameOne(t *testing.T) {
	sel := 0
	var st pageTableState
	st.Selected = &sel
	st.Key = func(i int) any { return i }
	var viewW float32
	tt := ui.NewTester(func(c *ui.Context) {
		cols := []ui.TableColumn{
			{Title: "Case", MinWidth: 160},
			{Title: "Status", MinWidth: 100},
			{Title: "Score", MinWidth: 100},
		}
		vp := pageTable(c, &st, "cases", cols, 3, func(row, col int) {
			ui.Text(c, "item").SingleLine()
		})
		viewW = vp.LayoutBounds().W
	}, 900, 400)
	tt.Frame()
	tbl1, ok := tt.AccessByRole(ui.RoleTable, "cases")
	if !ok {
		t.Fatal("expected table on Frame 1")
	}
	frame1W := tbl1.Bounds.W
	tt.Frame()
	tbl2, ok := tt.AccessByRole(ui.RoleTable, "cases")
	if !ok {
		t.Fatal("expected table on Frame 2")
	}
	frame2W := tbl2.Bounds.W
	if frame1W < viewW-2 {
		t.Fatalf("expected pageTable to fill viewport on Frame 1: frame1W=%.1f viewW=%.1f", frame1W, viewW)
	}
	if !almostEq(frame1W, frame2W, 1.0) {
		t.Fatalf("pageTable width jumped between Frame 1 and Frame 2: f1=%.1f f2=%.1f", frame1W, frame2W)
	}
}

func TestLayoutStabilityPageTableNarrowViewportActivatesHorizontalScroll(t *testing.T) {
	sel := 0
	var st pageTableState
	st.Selected = &sel
	st.Key = func(i int) any { return i }
	// 800px window with a 232px sidebar leaves ~520px content width for a 672px min-width table.
	tt := ui.NewTester(func(c *ui.Context) {
		cols := []ui.TableColumn{
			{Title: "Case", MinWidth: 160},
			{Title: "Status", MinWidth: 108},
			{Title: "Category", MinWidth: 96},
			{Title: "Quality", MinWidth: 88},
			{Title: "Duration", MinWidth: 88},
			{Title: "Error", MinWidth: 132},
		}
		ui.Row(c).Fill().Children(func() {
			ui.Box(c).Width(232).Shrink(0)
			ui.Column(c).Grow(1).MinWidth(0).Padding(0, 24).Children(func() {
				pageTable(c, &st, "narrow-cases", cols, 2, func(row, col int) {
					ui.Text(c, "item").SingleLine()
				})
			})
		})
	}, 800, 400)
	// Advance 10ms without any click so cold-start viewport measurement settles automatically.
	tt.Advance(10 * time.Millisecond)
	tbl, ok := tt.AccessByRole(ui.RoleTable, "narrow-cases")
	if !ok {
		t.Fatal("expected narrow-cases table")
	}
	if tbl.Bounds.W < 670 {
		t.Fatalf("expected narrow pageTable to expand to least width (>=672) inside ScrollBoth, got %.1f", tbl.Bounds.W)
	}
	if st.scroll.MaxX <= 0 {
		t.Fatalf("expected narrow pageTable ScrollBoth to expose horizontal scroll room (MaxX > 0) without user click, got MaxX=%.1f", st.scroll.MaxX)
	}
}

func TestLayoutStabilityKVViewPreservesNativeTreeRoles(t *testing.T) {
	data := map[string]any{
		"exit_code": 1,
		"nested":    map[string]any{"gpu": "Metal"},
	}
	tt := ui.NewTester(func(c *ui.Context) {
		kvview(c, "kv-test", data)
	}, 500, 300)
	tt.Frame()
	if _, ok := tt.AccessByRole(ui.RoleTree, ""); !ok {
		t.Fatal("expected kvview to render native ui.RoleTree")
	}
	if _, ok := tt.AccessByRole(ui.RoleTreeItem, "nested"); !ok {
		t.Fatal("expected kvview branch to render native ui.RoleTreeItem")
	}
}

func TestLayoutStabilityModelCardSearchControlNoShiftOnFirstChar(t *testing.T) {
	query := ""
	var boxRect ui.Rect
	tt := ui.NewTester(func(c *ui.Context) {
		ui.Row(c).FillWidth().AlignItems(ui.Center).Children(func() {
			modelCardSearchControl(c, "search-test", &query, "Search models")
			sib := ui.Box(c).Size(32, 32)
			boxRect = sib.LayoutBounds()
		})
	}, 640, 120)
	tt.Frame()
	r0 := boxRect

	query = "q"
	tt.Frame()
	r1 := boxRect
	if !almostEq(r0.X, r1.X, 0.5) || !almostEq(r0.Y, r1.Y, 0.5) {
		t.Fatalf("modelCardSearchControl shifted sibling on first character: before=%+v after=%+v", r0, r1)
	}
}

func TestLayoutStabilityLibraryTabBarNoShiftOnSelectOrDigitRollover(t *testing.T) {
	s := readyState("library")
	s.libraryTab = libraryTabRecommended
	modelCount := 9
	tt := ui.NewTester(func(c *ui.Context) {
		reg := core.Registry{
			Models:  make([]core.ModelAsset, modelCount),
			Engines: make([]core.EngineAsset, 4),
		}
		s.libraryTabBar(c, reg)
	}, 800, 120)
	tt.Frame()
	eng0, ok := tt.AccessByRole(ui.RoleTab, l10n.TR("library.tab.engines"))
	if !ok {
		t.Fatal("expected engines tab")
	}

	s.libraryTab = libraryTabModels
	modelCount = 10
	tt.Frame()
	eng1, ok := tt.AccessByRole(ui.RoleTab, l10n.TR("library.tab.engines"))
	if !ok {
		t.Fatal("expected engines tab after switch")
	}
	if !almostEq(eng0.Bounds.X, eng1.Bounds.X, 1.0) {
		t.Fatalf("engines tab shifted on tab switch + count 9->10: beforeX=%.1f afterX=%.1f", eng0.Bounds.X, eng1.Bounds.X)
	}
}

func TestLayoutStabilityPhaseProgressAndSweepOptionChipDoNotShiftSiblings(t *testing.T) {
	cur := 0
	checked := false
	var chipAfterRect, phaseEndRect ui.Rect
	tt := ui.NewTester(func(c *ui.Context) {
		ui.Column(c).FillWidth().Gap(12).Children(func() {
			ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
				sweepOptionChip(c, "chip-a", "q8_0", &checked)
				sib := ui.Box(c).Size(40, 24)
				chipAfterRect = sib.LayoutBounds()
			})
			ui.Row(c).FillWidth().AlignItems(ui.Center).Children(func() {
				phaseProgress(c, phaseProgressOptions{
					Labels:   []string{"Download", "Extract", "Verify"},
					Current:  cur,
					RowLabel: "steps",
				})
			})
			tail := ui.Box(c).Height(20).FillWidth()
			phaseEndRect = tail.LayoutBounds()
		})
	}, 720, 240)
	tt.Frame()
	sibX0 := chipAfterRect.X
	phaseY0 := phaseEndRect.Y

	checked = true
	cur = 1
	tt.Frame()
	if !almostEq(chipAfterRect.X, sibX0, 1.0) {
		t.Fatalf("sweepOptionChip shifted sibling on toggle: beforeX=%.1f afterX=%.1f", sibX0, chipAfterRect.X)
	}
	if !almostEq(phaseEndRect.Y, phaseY0, 1.0) {
		t.Fatalf("phaseProgress shifted content below on step advance: beforeY=%.1f afterY=%.1f", phaseY0, phaseEndRect.Y)
	}
}

func TestLayoutStabilityElapsedDurationIncludesZeroSecondsAtMinuteRollover(t *testing.T) {
	for _, loc := range []string{l10n.LanguageEn, l10n.LanguageZhHans} {
		at60 := formatElapsedDurationFor(loc, 60*time.Second)
		at61 := formatElapsedDurationFor(loc, 61*time.Second)
		if len([]rune(at60)) != len([]rune(at61)) {
			t.Fatalf("locale %s elapsed length pulsed at minute rollover: 60s=%q vs 61s=%q", loc, at60, at61)
		}
	}
}

func TestLayoutStabilityModelCardGridColumnsMonotonic(t *testing.T) {
	tt := ui.NewTester(func(c *ui.Context) {
		c3 := modelCardGridColumns(c, 3)
		c4 := modelCardGridColumns(c, 4)
		c5 := modelCardGridColumns(c, 5)
		c1 := modelCardGridColumns(c, 1)
		if !(c1 == c3 && c3 == c4 && c4 == c5 && c5 == 3) {
			t.Fatalf("expected constant 3 columns at 1440px width regardless of count, got c1=%d c3=%d c4=%d c5=%d", c1, c3, c4, c5)
		}
	}, 1440, 800)
	tt.Frame()
}

func TestLayoutStabilityCaseDetailModalPinnedAcrossPrevNext(t *testing.T) {
	s := readyState("benchmarks")
	open := true
	idx := 0
	items := []caseDetailItem{
		{Index: 0, Total: 100, CaseID: "C-01", Prompt: "Short prompt"},
		{Index: 9, Total: 100, CaseID: "C-10", Category: "math", DurationText: "1.2s", Prompt: "Longer prompt", Response: "Full model response text"},
	}
	tt := ui.NewTester(func(c *ui.Context) {
		item := items[idx]
		item.OnPrev = func() {}
		item.OnNext = func() {}
		s.caseDetailDrawer(c, "case-detail-test", &open, item)
	}, 1120, 800)
	tt.Frame()
	settleMotion(tt)
	dlg0, ok := tt.AccessByRole(ui.RoleDialog, l10n.TR("detail.case_drawer.title"))
	if !ok {
		t.Fatal("expected case detail dialog")
	}

	idx = 1
	tt.Frame()
	settleMotion(tt)
	dlg1, ok := tt.AccessByRole(ui.RoleDialog, l10n.TR("detail.case_drawer.title"))
	if !ok {
		t.Fatal("expected case detail dialog after navigation")
	}
	if !almostEq(dlg0.Bounds.W, dlg1.Bounds.W, 1.0) || !almostEq(dlg0.Bounds.H, dlg1.Bounds.H, 1.0) ||
		!almostEq(dlg0.Bounds.X, dlg1.Bounds.X, 1.0) || !almostEq(dlg0.Bounds.Y, dlg1.Bounds.Y, 1.0) {
		t.Fatalf("caseDetailDrawer moved/resized on Prev/Next: before=%+v after=%+v", dlg0.Bounds, dlg1.Bounds)
	}
}

func TestLayoutStabilitySettingsFormSectionAndKVLabelAcrossLocales(t *testing.T) {
	for _, loc := range []string{l10n.LanguageEn, l10n.LanguageZhHans} {
		restore := l10n.SetTestLocale(loc)
		dirty := false
		var bodyRect ui.Rect
		tt := ui.NewTester(func(c *ui.Context) {
			settingsFormSection(c, settingsFormOptions{
				Title: "Download Proxy & Network Configuration",
				Dirty: dirty,
				Fields: func() {
					b := ui.Box(c).Height(32).FillWidth()
					bodyRect = b.LayoutBounds()
					keyValueRow(c, "Recommended Context", "32768", true)
				},
			})
		}, 420, 300)
		tt.Frame()
		y0 := bodyRect.Y

		dirty = true
		tt.Frame()
		y1 := bodyRect.Y
		restore()
		if !almostEq(y0, y1, 1.0) {
			t.Fatalf("locale %s: settingsFormSection dirty badge shifted fields vertically: beforeY=%.1f afterY=%.1f", loc, y0, y1)
		}
	}
}
