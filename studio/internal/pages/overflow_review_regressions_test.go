package pages

import (
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/components"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/l10n"
)

func assertInitialActiveVisible(t *testing.T) {
	t.Helper()
	labels := []string{"Alpha Overview", "Beta Services", "Gamma Models", "Delta Final"}
	optsA := []components.NativeSelectOption[string]{
		{Value: "a", Label: "Smaller"}, {Value: "b", Label: "Small"},
		{Value: "c", Label: "Default"}, {Value: "d", Label: "Large"}, {Value: "e", Label: "LargerSeg"},
	}
	optsB := []components.NativeSelectOption[string]{
		{Value: "a", Label: "Strict"}, {Value: "b", Label: "Balanced"},
		{Value: "c", Label: "Creative"}, {Value: "d", Label: "Extended"}, {Value: "e", Label: "LargerNC"},
	}
	tabIdx, segVal, ncVal := len(labels)-1, "e", "e"
	tt := enResilTester(func(c *ui.Context) {
		ui.Column(c).Width(220).Padding(4).Gap(8).Children(func() {
			studioUnderlineTabs(c, &tabIdx, labels...)
			segmentedControl(c, "InitSeg", &segVal, optsA)
			segmentedControlNoClamp(c, "init-nc", "InitSegNC", &ncVal, optsB)
		})
	}, 260, 220)
	for _, want := range []struct {
		role ui.Role
		name string
	}{{ui.RoleTab, "Delta Final"}, {ui.RoleRadio, "LargerSeg"}, {ui.RoleRadio, "LargerNC"}} {
		info := requireRole(t, tt, want.role, want.name)
		if info.Offscreen || info.Bounds.W <= 0 {
			t.Fatalf("initial active %q stayed offscreen: %+v", want.name, info)
		}
	}
	// Manual horizontal scroll via left arrow must not snap back on subsequent frames.
	leftArrow := requireRole(t, tt, ui.RoleButton, l10n.TR("common.scroll_left"))
	tt.ClickAt(leftArrow.Bounds.X+leftArrow.Bounds.W/2, leftArrow.Bounds.Y+leftArrow.Bounds.H/2)
	tt.Frame()
	tt.Frame()
	requireRole(t, tt, ui.RoleButton, l10n.TR("common.scroll_right"))
}

func assertNoFalseTooltipOnFittingKPIAndSelect(t *testing.T) {
	t.Helper()
	s := newResilState(t)
	chosen := resilBuildID
	opts := []components.NativeSelectOption[string]{{Value: resilBuildID, Label: "[GPU · CUDA] " + resilBuildID}}
	tt := enResilTester(func(c *ui.Context) {
		ui.Column(c).Width(700).Padding(12).Gap(12).Children(func() {
			kpiStrip(c, []kpiStripItem{{Label: "Memory Used", Value: "48.2", Unit: "GiB"}})
			s.engineSelectField(c, "rev-eng-sel", "Engine", "", &chosen, opts)
		})
	}, 760, 260)
	kpiRect := requireFind(t, tt, "48.2")
	selRect := requireRole(t, tt, ui.RolePopUpButton, "Engine").Bounds
	assertHoverTooltipState(t, tt, kpiRect, "48.2 GiB", false)
	assertHoverTooltipState(t, tt, selRect, "[GPU · CUDA] "+resilBuildID, false)
	if _, ok := findAccessMatching(tt, "48.2 GiB"); !ok {
		t.Fatal("KPI lost full accessible value 48.2 GiB")
	}
	// Open the engine menu and verify a fitting option row with badge prefix shows no false tooltip.
	tt.ClickAt(selRect.X+selRect.W/2, selRect.Y+selRect.H/2)
	tt.Frame()
	tt.Frame()
	optInfo := requireRole(t, tt, ui.RoleOption, "[GPU · CUDA] "+resilBuildID)
	assertHoverTooltipState(t, tt, optInfo.Bounds, "[GPU · CUDA] "+resilBuildID, false)
}

func assertActiveTabStaysVisibleOnResize(t *testing.T) {
	t.Helper()
	labels := []string{"One", "Two", "Three", "Four", "Five", "Final Tab"}
	tabIdx := len(labels) - 1
	boxW := float32(860)
	tt := enResilTester(func(c *ui.Context) {
		ui.Column(c).Width(boxW).Padding(4).Children(func() {
			studioUnderlineTabs(c, &tabIdx, labels...)
		})
	}, 900, 120)
	boxW = 220
	tt.Frame()
	tt.Frame()
	info := requireRole(t, tt, ui.RoleTab, "Final Tab")
	if info.Offscreen || info.Bounds.W <= 0 {
		t.Fatalf("active tab went offscreen after resize 860->220: %+v", info)
	}
}

func assertWideReportHeaderKeepsFullID(t *testing.T) {
	t.Helper()
	const fullID = "20261209T114500Z-a1b2c3d4e5f67890"
	report := &reportViewState{reference: fullID, index: &core.ReportIndex{Runs: []core.ReportRun{{}}}}
	run := core.ReportRun{Source: core.ReportSource{RunID: fullID}}
	tt := enResilTester(func(c *ui.Context) {
		ui.Column(c).Width(800).Padding(12).Children(func() {
			reportHeaderMeta(c, report, run)
		})
	}, 840, 120)
	idRect := requireFind(t, tt, fullID)
	assertHoverTooltipState(t, tt, idRect, fullID, false)
}

func TestOverflowResilienceReviewRegressions(t *testing.T) {
	withResilienceEnv(t, l10n.LanguageEn, core.FontSizeDefault)
	t.Run("initial_active_visible", assertInitialActiveVisible)
	t.Run("active_tab_visible_on_resize", assertActiveTabStaysVisibleOnResize)
	t.Run("no_false_tooltip_kpi_and_select", assertNoFalseTooltipOnFittingKPIAndSelect)
	t.Run("wide_report_header_full_id", assertWideReportHeaderKeepsFullID)
}

func TestOverflowResilienceSimilarPrefixDisambiguation(t *testing.T) {
	withResilienceEnv(t, l10n.LanguageEn, core.FontSizeDefault)
	q4, q8 := resilModelQ4, resilModelQ8
	var mid [2]string
	enResilTester(func(c *ui.Context) {
		ui.Box(c).Size(240, 60).Draw(func(p *ui.Painter, _ ui.Rect) {
			for i, name := range []string{q4, q8} {
				sp, _ := fitCanvasMiddleLine(p, ui.Span{Text: name, Size: 12, Weight: 600}, 200)
				mid[i] = sp.Text
			}
		})
	}, 260, 80)
	if !strings.Contains(mid[0], "…") || !strings.Contains(mid[1], "…") || mid[0] == mid[1] ||
		!strings.HasSuffix(mid[0], "Q4_K_M.gguf") || !strings.HasSuffix(mid[1], "Q8_0.gguf") {
		t.Fatalf("disambiguation lost: %q vs %q", mid[0], mid[1])
	}
	var trunc [2]bool
	tt := enResilTester(func(c *ui.Context) {
		tok := tokens(c)
		ui.Column(c).Width(240).Padding(8).Gap(8).Children(func() {
			for i, pair := range [][2]string{{q4, resilBuildID}, {q8, resilModelStrata}} {
				trunc[i] = truncTextMiddle(c, pair[0], tok.Type.Body, 600, tok.Color.FgPrimary, false).Truncated()
				listRow(c, listRowOptions{Title: pair[0], Subtitle: pair[1], MiddleTruncate: true, OnClick: func() {}})
			}
		})
	}, 800, 600)
	if !trunc[0] || !trunc[1] {
		t.Fatalf("expected narrow truncTextMiddle to truncate both: %v", trunc)
	}
	for _, full := range []string{q4, q8} {
		info := requireRole(t, tt, ui.RoleButton, full)
		if !strings.Contains(info.Description, full) {
			t.Fatalf("Description lost full model %q: %q", full, info.Description)
		}
		assertRectInViewport(t, full, info.Bounds, 800, 600, true)
	}
}
