package pages

import (
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/components"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/design"
	"inferyard/studio/internal/l10n"
)

const (
	resilModelQ4      = "recompute-20261205/gguf/Qwen4-35B-A3B-Uncensored-AD-Q4_K_M.gguf"
	resilModelQ8      = "recompute-20261205/gguf/Qwen4-35B-A3B-Uncensored-AD-Q8_0.gguf"
	resilModelStrata  = "lethalbeats/Qwen4-35B-A3B-GSQ-RCO-IQ3_XXS-Strata-GGUF"
	resilRunID        = "20261209T114500Z-a1b2c3d4e5f67890abcdef1234567890"
	resilBuildID      = "engine-upstream-b12973-linux-cuda-x64"
	resilGitSHA       = "a1b2c3d4e5f67890abcdef1234567890deadbeef"
	resilTimestamp    = "2026-12-09T11:45:00Z"
	resilTimestampEnd = "2026-12-09T12:15:30Z"
)

func withResilienceEnv(t *testing.T, loc, fontSize string) {
	t.Helper()
	t.Cleanup(l10n.SetTestLocale(loc))
	setTestFontSize(t, fontSize)
}

func newResilienceTester(loc, fontSize string, view func(*ui.Context), w, h int) *ui.Tester {
	tt := ui.NewTesterWith(func(c *ui.Context) {
		design.SetMotionInstant(c, true)
		design.SetWindowFontSize(c, fontSize)
		c.SetTheme(studioTheme(c))
		view(c)
	}, w, h, ui.TesterOptions{
		Preferences: ui.Preferences{ReduceMotion: true},
		Now:         time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC),
	})
	tt.SetLocale(loc)
	tt.Frame()
	tt.Frame()
	return tt
}

func enResilTester(view func(*ui.Context), w, h int) *ui.Tester {
	return newResilienceTester(l10n.LanguageEn, core.FontSizeDefault, view, w, h)
}

func settleFrames(tt *ui.Tester) {
	settleMotion(tt)
	tt.Frame()
}

func assertRectInViewport(t *testing.T, label string, r ui.Rect, winW, winH float32, checkY bool) {
	t.Helper()
	if r.W <= 0 || r.H <= 0 {
		t.Fatalf("%s non-positive bounds: %+v", label, r)
	}
	if r.X < -1 || r.X+r.W > winW+2 {
		t.Fatalf("%s overflows width %.0f: %+v", label, winW, r)
	}
	if checkY && (r.Y < -1 || r.Y+r.H > winH+2) {
		t.Fatalf("%s overflows height %.0f: %+v", label, winH, r)
	}
}

func assertAccessWithinViewport(t *testing.T, tt *ui.Tester, winW float32, labels ...string) {
	t.Helper()
	for _, label := range labels {
		assertRectInViewport(t, label, requireFind(t, tt, label), winW, 0, false)
	}
}

func isInteractiveResilRole(r ui.Role) bool {
	switch r {
	case ui.RoleButton, ui.RolePopUpButton, ui.RoleCheckBox, ui.RoleSwitch, ui.RoleTab, ui.RoleRadio:
		return true
	}
	return false
}

func assertNoVisibleControlOverflowsWidth(t *testing.T, tt *ui.Tester, winW float32) {
	t.Helper()
	for _, info := range tt.AccessAll() {
		if info.Offscreen || !isInteractiveResilRole(info.Role) || info.Bounds.W <= 0 || info.Bounds.H <= 0 {
			continue
		}
		if info.Bounds.X < -2 || info.Bounds.X+info.Bounds.W > winW+2 {
			t.Fatalf("%v %q overflows width %.0f: %+v", info.Role, info.Name, winW, info.Bounds)
		}
	}
}

func findAccessMatching(tt *ui.Tester, needle string) (ui.AccessInfo, bool) {
	for _, info := range tt.AccessAll() {
		if strings.Contains(info.Name, needle) || strings.Contains(info.Description, needle) || strings.Contains(info.Value, needle) {
			return info, true
		}
	}
	return ui.AccessInfo{}, false
}

func hasTooltipContaining(tt *ui.Tester, needle string) bool {
	for _, info := range tt.AccessAll() {
		if info.Role == ui.RoleTooltip && (needle == "" || strings.Contains(info.Name, needle) || strings.Contains(info.Description, needle)) {
			return true
		}
	}
	return false
}

func hoverAndWaitTooltip(tt *ui.Tester, r ui.Rect, wait time.Duration) {
	tt.Move(r.X+r.W/2, r.Y+r.H/2)
	tt.Frame()
	tt.Advance(wait)
	tt.Frame()
}

func assertHoverTooltipState(t *testing.T, tt *ui.Tester, r ui.Rect, want string, expectShown bool) {
	t.Helper()
	hoverAndWaitTooltip(tt, r, labelOpenDelay+100*time.Millisecond)
	if expectShown && !hasTooltipContaining(tt, want) {
		t.Fatalf("missing tooltip %q; texts=%v", want, tt.Texts())
	}
	if !expectShown && hasTooltipContaining(tt, "") {
		t.Fatalf("unexpected tooltip for fitting %q", want)
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
}

func assertTruncTextHoverWarmFocus(t *testing.T) {
	renderTrunc := func(boxW float32, labels ...string) *ui.Tester {
		return enResilTester(func(c *ui.Context) {
			tok := tokens(c)
			ui.Column(c).Width(boxW).Padding(12).Gap(10).Children(func() {
				for _, lbl := range labels {
					truncTextMiddle(c, lbl, tok.Type.Body, 600, tok.Color.FgPrimary, false)
				}
			})
		}, 420, 180)
	}
	tt := renderTrunc(200, resilModelQ4, resilModelQ8)
	r1, r2 := requireFind(t, tt, resilModelQ4), requireFind(t, tt, resilModelQ8)

	hoverAndWaitTooltip(tt, r1, 200*time.Millisecond)
	if hasTooltipContaining(tt, resilModelQ4) {
		t.Fatal("tooltip appeared before labelOpenDelay")
	}
	tt.Advance(labelOpenDelay)
	tt.Frame()
	if !hasTooltipContaining(tt, resilModelQ4) {
		t.Fatal("tooltip did not open after labelOpenDelay")
	}
	hoverAndWaitTooltip(tt, r2, 20*time.Millisecond)
	if !hasTooltipContaining(tt, resilModelQ8) {
		t.Fatal("warm-up tooltip did not open immediately")
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if hasTooltipContaining(tt, "") {
		t.Fatal("Escape did not dismiss tooltip")
	}

	ttFocus := renderTrunc(200, resilModelQ4)
	ttFocus.Key(0, ui.KeyTab)
	ttFocus.Frame()
	if !hasTooltipContaining(ttFocus, resilModelQ4) {
		t.Fatal("keyboard focus did not open truncated tooltip immediately")
	}

	ttFit := renderTrunc(360, "Short fit")
	assertHoverTooltipState(t, ttFit, requireFind(t, ttFit, "Short fit"), "Short fit", false)
}

func assertInteractiveTruncatedTooltips(t *testing.T) {
	ttRow := enResilTester(func(c *ui.Context) {
		ui.Column(c).Width(220).Padding(8).Gap(8).Children(func() {
			listRow(c, listRowOptions{Title: resilModelQ4, MiddleTruncate: true, OnClick: func() {}})
			listRow(c, listRowOptions{Title: "Short row", OnClick: func() {}})
		})
	}, 360, 200)
	ttRow.Key(0, ui.KeyTab)
	ttRow.Frame()
	if !hasTooltipContaining(ttRow, resilModelQ4) {
		t.Fatal("focus on truncated listRow did not open tooltip")
	}
	ttRow.Key(0, ui.KeyTab)
	ttRow.Frame()
	if hasTooltipContaining(ttRow, "") {
		t.Fatal("focus on fitting listRow showed tooltip")
	}
	assertHoverTooltipState(t, ttRow, requireRole(t, ttRow, ui.RoleButton, resilModelQ4).Bounds, resilModelQ4, true)
	assertHoverTooltipState(t, ttRow, requireRole(t, ttRow, ui.RoleButton, "Short row").Bounds, "Short row", false)

	longBtn, longOut := "Configure "+resilBuildID, "Inspect "+resilBuildID
	longPill, longDot := "Active "+resilBuildID, "Running "+resilBuildID
	ttCtrl := enResilTester(func(c *ui.Context) {
		ui.Column(c).Width(130).Padding(8).Gap(6).Children(func() {
			tactileLabeledButton(c, labeledActionSecondary, nil, longBtn)
			tactileLabeledButton(c, labeledActionSecondary, nil, "Run")
			outlineButton(c, longOut)
			outlineButton(c, "Edit")
			statusBadge(c, longPill, stateColor(c, stateInfo))
			statusBadge(c, "Ready", stateColor(c, stateSuccess))
			smBadge(c, longDot, stateActive, badgeDot)
			smBadge(c, "Idle", stateNeutral, badgeDot)
		})
	}, 300, 380)
	for _, tc := range []struct {
		label string
		btn   bool
		show  bool
	}{
		{longBtn, true, true}, {"Run", true, false},
		{longOut, true, true}, {"Edit", true, false},
		{longPill, false, true}, {"Ready", false, false},
		{longDot, false, true}, {"Idle", false, false},
	} {
		r := requireFind(t, ttCtrl, tc.label)
		if tc.btn {
			r = requireRole(t, ttCtrl, ui.RoleButton, tc.label).Bounds
		}
		assertHoverTooltipState(t, ttCtrl, r, tc.label, tc.show)
	}
}

func assertSelectConditionalTooltip(t *testing.T) {
	selLong, selShort := resilModelQ4, "Short"
	longOpts := []components.NativeSelectOption[string]{{Value: resilModelQ4, Label: resilModelQ4}}
	shortOpts := []components.NativeSelectOption[string]{{Value: "Short", Label: "Short"}}
	ttSel := enResilTester(func(c *ui.Context) {
		ui.Column(c).Width(180).Padding(8).Gap(10).Children(func() {
			studioSelectField(c, studioSelectFieldSpec[string]{Key: "sel-l", Name: "Long Model", Selected: &selLong, Options: longOpts})
			studioSelectField(c, studioSelectFieldSpec[string]{Key: "sel-s", Name: "Short Model", Selected: &selShort, Options: shortOpts})
		})
	}, 320, 260)
	longInfo := requireRole(t, ttSel, ui.RolePopUpButton, "Long Model")
	shortInfo := requireRole(t, ttSel, ui.RolePopUpButton, "Short Model")
	if longInfo.Value != resilModelQ4 || !strings.Contains(longInfo.Description, resilModelQ4) {
		t.Fatalf("truncated select lost full a11y text: val=%q desc=%q", longInfo.Value, longInfo.Description)
	}
	assertHoverTooltipState(t, ttSel, longInfo.Bounds, resilModelQ4, true)
	assertHoverTooltipState(t, ttSel, shortInfo.Bounds, "Short", false)
}

func TestOverflowResilienceConditionalTooltipsHoverWarmAndFocus(t *testing.T) {
	withResilienceEnv(t, l10n.LanguageEn, core.FontSizeDefault)
	t.Run("truncText_hover_warm_focus", assertTruncTextHoverWarmFocus)
	t.Run("listRow_button_pill", assertInteractiveTruncatedTooltips)
	t.Run("select_trigger", assertSelectConditionalTooltip)
}

func assertScrollArrowsState(t *testing.T, tt *ui.Tester, wantLeft, wantRight bool) {
	t.Helper()
	left, right := l10n.T(l10n.LanguageEn, "common.scroll_left"), l10n.T(l10n.LanguageEn, "common.scroll_right")
	if wantLeft {
		requireRole(t, tt, ui.RoleButton, left)
	} else {
		requireNoRole(t, tt, ui.RoleButton, left)
	}
	if wantRight {
		requireRole(t, tt, ui.RoleButton, right)
	} else {
		requireNoRole(t, tt, ui.RoleButton, right)
	}
}

func assertScrollStripEndToEnd(t *testing.T, tt *ui.Tester, st *ui.ScrollState) {
	t.Helper()
	if st.MaxX <= 1 {
		t.Fatalf("expected horizontal overflow, MaxX=%.1f", st.MaxX)
	}
	assertScrollArrowsState(t, tt, false, true)
	click(t, tt, l10n.T(l10n.LanguageEn, "common.scroll_right"))
	settleFrames(tt)
	if st.X <= 1 {
		t.Fatalf("right arrow did not advance scroll: X=%.1f", st.X)
	}
	requireRole(t, tt, ui.RoleButton, l10n.T(l10n.LanguageEn, "common.scroll_left"))
	st.ScrollTo(st.MaxX, 0, ui.Animation{})
	tt.Frame()
	tt.Frame()
	assertScrollArrowsState(t, tt, true, false)
	st.ScrollTo(0, 0, ui.Animation{})
	tt.Frame()
	tt.Frame()
	assertScrollArrowsState(t, tt, false, true)
}

func assertHorizontalFadeStripArrows(t *testing.T) {
	if _, ok := horizontalFadeMask(false, false, 0.1); ok {
		t.Fatal("fade mask must be off without overflow")
	}
	if g, ok := horizontalFadeMask(false, true, 0.1); !ok || g.Stops[0].Color.A == 0 || g.Stops[len(g.Stops)-1].Color.A != 0 {
		t.Fatalf("right-only mask malformed: %+v", g.Stops)
	}
	if g, ok := horizontalFadeMask(true, false, 0.1); !ok || g.Stops[0].Color.A != 0 || g.Stops[len(g.Stops)-1].Color.A == 0 {
		t.Fatalf("left-only mask malformed: %+v", g.Stops)
	}
	var scroll ui.ScrollState
	tt := enResilTester(func(c *ui.Context) {
		ui.Box(c).Width(200).Children(func() {
			horizontalFadeStrip(c, "strip-test", fadeStripOptions{MaxWidthPercent: 100, ShowArrows: true, Scroll: &scroll}, func() {
				ui.Row(c).Shrink(0).Gap(8).Children(func() {
					for _, lbl := range []string{"Item-A", "Item-B", "Item-C", "Item-D", "Item-E", "Item-F"} {
						outlineButton(c, lbl)
					}
				})
			})
		})
	}, 260, 80)
	assertScrollStripEndToEnd(t, tt, &scroll)
}

func assertInStrip(t *testing.T, label string, item, host ui.Rect) {
	t.Helper()
	if item.X < host.X-2 || item.X+item.W > host.X+host.W+2 {
		t.Fatalf("%s not in view: %+v vs %+v", label, item, host)
	}
}

func assertTabsAndSegmentedScrollIntoView(t *testing.T) {
	leftAria := l10n.T(l10n.LanguageEn, "common.scroll_left")
	tabIdx := 0
	labels := []string{"Overview", "Benchmarks", "Context Speed", "Config Sweep", "Compare Runs", "Diagnostics"}
	var stripRect ui.Rect
	ttTabs := enResilTester(func(c *ui.Context) {
		stripRect = ui.Box(c).Width(220).Children(func() { studioUnderlineTabs(c, &tabIdx, labels...) }).LayoutBounds()
	}, 280, 90)
	assertScrollArrowsState(t, ttTabs, false, true)
	tabIdx = len(labels) - 1
	ttTabs.Frame()
	settleFrames(ttTabs)
	assertInStrip(t, labels[tabIdx], requireFind(t, ttTabs, labels[tabIdx]), stripRect)
	requireRole(t, ttTabs, ui.RoleButton, leftAria)

	opts := []components.NativeSelectOption[string]{
		{Value: "0", Label: "Default"}, {Value: "1", Label: "Balanced"},
		{Value: "2", Label: "Throughput"}, {Value: "3", Label: "Memory Saver"}, {Value: "4", Label: "Context 256K"},
	}
	for _, noClamp := range []bool{false, true} {
		segVal := "0"
		var segHost ui.Rect
		ttSeg := enResilTester(func(c *ui.Context) {
			segHost = ui.Box(c).Width(210).Children(func() {
				if noClamp {
					segmentedControlNoClamp(c, "nc", "Mode", &segVal, opts)
				} else {
					segmentedControl(c, "Mode", &segVal, opts)
				}
			}).LayoutBounds()
		}, 280, 90)
		assertScrollArrowsState(t, ttSeg, false, true)
		segVal = "4"
		ttSeg.Frame()
		settleFrames(ttSeg)
		assertInStrip(t, "Context 256K", requireRole(t, ttSeg, ui.RoleRadio, "Context 256K").Bounds, segHost)
		requireRole(t, ttSeg, ui.RoleButton, leftAria)
	}
}

func assertWidePageTableScrollArrows(t *testing.T) {
	sel := -1
	st := pageTableState{Selected: &sel, Key: func(i int) any { return i }}
	cols := []ui.TableColumn{
		{Title: "Model", MinWidth: 180}, {Title: "Task Set", MinWidth: 120},
		{Title: "Status", MinWidth: 120}, {Title: "Score", MinWidth: 110},
		{Title: "Decode", MinWidth: 110}, {Title: "Started", MinWidth: 140},
	}
	tt := enResilTester(func(c *ui.Context) {
		ui.Box(c).Width(360).Height(220).Children(func() {
			pageTable(c, &st, "wide-runs", cols, 2, func(int, int) {
				ui.Text(c, "108 / 120").FontFeatures("tnum").SingleLine()
			})
		})
	}, 420, 260)
	tt.Advance(10 * time.Millisecond)
	tt.Frame()
	tt.Frame()
	assertScrollStripEndToEnd(t, tt, &st.scroll)
}

func TestOverflowResilienceScrollStripsFadeArrowsAndScrollIntoView(t *testing.T) {
	withResilienceEnv(t, l10n.LanguageEn, core.FontSizeDefault)
	t.Run("horizontalFadeStrip", assertHorizontalFadeStripArrows)
	t.Run("tabs_and_segmented", assertTabsAndSegmentedScrollIntoView)
	t.Run("wide_pageTable", assertWidePageTableScrollArrows)
}

func TestOverflowResilienceNumbersStatusDatesAndScreenReader(t *testing.T) {
	withResilienceEnv(t, l10n.LanguageEn, core.FontSizeLarger)
	largeTester := func(view func(*ui.Context), w, h int) *ui.Tester {
		return newResilienceTester(l10n.LanguageEn, core.FontSizeLarger, view, w, h)
	}
	ttKPI := largeTester(func(c *ui.Context) {
		ui.Column(c).Width(520).Padding(8).Children(func() {
			kpiStrip(c, []kpiStripItem{
				{Label: "Active Services", Value: "2", ShowDot: true, DotKind: stateSuccess},
				{Label: "Decode Speed", Value: "128.4", Unit: "tok/s"},
				{Label: "Memory Used", Value: "48.2", Unit: "GiB", Sub: "108 / 120"},
			})
		})
	}, 800, 600)
	requireTexts(t, ttKPI, "128.4", "tok/s", "48.2", "GiB", "108 / 120")
	for _, want := range []string{"128.4 tok/s", "48.2 GiB"} {
		info, ok := findAccessMatching(ttKPI, want)
		if !ok {
			t.Fatalf("missing KPI accessible value %q", want)
		}
		assertRectInViewport(t, want, info.Bounds, 800, 600, true)
	}

	fullTS := formatTimestamp(resilTimestamp)
	var shownTS string
	ttTS := largeTester(func(c *ui.Context) {
		tok := tokens(c)
		shownTS = compactTimestamp(c, fullTS, tok.Type.Caption, 72)
		ui.Box(c).Width(72).Children(func() {
			el := ui.Text(c, shownTS).FontSize(tok.Type.Caption).FontFeatures("tnum").SingleLine()
			studioTooltipIfTruncated(c, el, shownTS, fullTS, tok.Type.Caption, false)
		})
	}, 200, 80)
	if strings.Contains(shownTS, "…") || shownTS == "" {
		t.Fatalf("compactTimestamp cut mid-digit: %q", shownTS)
	}
	if _, ok := findAccessMatching(ttTS, fullTS); !ok {
		t.Fatalf("compacted timestamp lost full timestamp %q in a11y", fullTS)
	}

	statusText := "Ready to pick"
	ttBadge := largeTester(func(c *ui.Context) {
		ui.Row(c).Padding(12).Children(func() {
			adaptiveStatusBadge(c, statusText, stateSuccess, badgeOptions{Size: sizeSM}, true)
		})
	}, 240, 100)
	dotInfo := requireRole(t, ttBadge, ui.RoleStatus, statusText)
	assertRectInViewport(t, statusText, dotInfo.Bounds, 240, 100, true)
	assertHoverTooltipState(t, ttBadge, dotInfo.Bounds, statusText, true)
}
