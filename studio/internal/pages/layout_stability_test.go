package pages

import (
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/components"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/icons/remixicon"
	"inferyard/studio/internal/inferyard"
	"inferyard/studio/internal/l10n"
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
	if tbl := requireRole(t, ttN, ui.RoleTable, "narrow-cases"); tbl.Bounds.W < 670 || stN.scroll.MaxX <= 0 {
		t.Fatalf("narrow pageTable failed: W=%.1f MaxX=%.1f", tbl.Bounds.W, stN.scroll.MaxX)
	}

	ttKV := ui.NewTester(func(c *ui.Context) {
		kvview(c, "kv-test", map[string]any{"exit_code": 1, "nested": map[string]any{"gpu": "Metal"}})
	}, 500, 300)
	ttKV.Frame()
	requireRole(t, ttKV, ui.RoleTree, "")
	requireRole(t, ttKV, ui.RoleTreeItem, "nested")
}

func TestLayoutStabilityControlsChipsWorkspaceAndKPI(t *testing.T) {
	query := ""
	var boxRect ui.Rect
	ttS := ui.NewTester(func(c *ui.Context) {
		ui.Row(c).FillWidth().AlignItems(ui.Center).Children(func() {
			modelCardSearchControl(c, "search-test", &query, "Search models")
			boxRect = ui.Box(c).Size(32, 32).LayoutBounds()
		})
	}, 640, 120)
	ttS.Frame()
	r0 := boxRect
	query = "q"
	ttS.Frame()
	if !almostEq(r0.X, boxRect.X, 0.5) || !almostEq(r0.Y, boxRect.Y, 0.5) {
		t.Fatalf("modelCardSearchControl shifted sibling: %+v -> %+v", r0, boxRect)
	}

	s := readyState("overview")
	ttW := ui.NewTester(func(c *ui.Context) { ui.Box(c).Width(220).Children(func() { s.workspaceModeSwitcher(c) }) }, 260, 80)
	ttW.Frame()
	bench0, ok := ttW.Access(l10n.TR("workspace.benchmark.aria"))
	if !ok {
		t.Fatal("missing benchmark workspace segment")
	}
	inf0, benchLbl0 := requireFind(t, ttW, l10n.TR("workspace.inference")), requireFind(t, ttW, l10n.TR("workspace.benchmark"))
	s.selected = "benchmarks"
	s.managedServices = []core.EngineState{{ServiceID: "svc-1", State: "running"}}
	ttW.Frame()
	bench1, ok := ttW.Access(l10n.TR("workspace.benchmark.aria"))
	if !ok || !almostEq(bench0.Bounds.X, bench1.Bounds.X, 1.0) || !almostEq(bench0.Bounds.W, bench1.Bounds.W, 1.0) {
		t.Fatalf("workspace segment shifted: %+v -> %+v", bench0.Bounds, bench1.Bounds)
	}
	inf1, benchLbl1 := requireFind(t, ttW, l10n.TR("workspace.inference")), requireFind(t, ttW, l10n.TR("workspace.benchmark"))
	if !almostEq(inf0.X, inf1.X, 1.0) || !almostEq(benchLbl0.X, benchLbl1.X, 1.0) {
		t.Fatalf("workspace inner labels shifted: inf %.1f->%.1f bench %.1f->%.1f", inf0.X, inf1.X, benchLbl0.X, benchLbl1.X)
	}

	cur, checked := 0, false
	var chipAfter, phaseEnd ui.Rect
	ttP := ui.NewTester(func(c *ui.Context) {
		ui.Column(c).FillWidth().Gap(12).Children(func() {
			ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
				sweepOptionChip(c, "chip-a", "q8_0", &checked)
				chipAfter = ui.Box(c).Size(40, 24).LayoutBounds()
			})
			ui.Row(c).FillWidth().AlignItems(ui.Center).Children(func() {
				phaseProgress(c, phaseProgressOptions{Labels: []string{"Download", "Extract", "Verify"}, Current: cur, RowLabel: "steps"})
			})
			phaseEnd = ui.Box(c).Height(20).FillWidth().LayoutBounds()
		})
	}, 720, 240)
	ttP.Frame()
	sx0, py0 := chipAfter.X, phaseEnd.Y
	checked, cur = true, 1
	ttP.Frame()
	if !almostEq(chipAfter.X, sx0, 1.0) || !almostEq(phaseEnd.Y, py0, 1.0) {
		t.Fatalf("chip/phaseProgress shifted: x %.1f->%.1f y %.1f->%.1f", sx0, chipAfter.X, py0, phaseEnd.Y)
	}

	items := []kpiStripItem{
		{Label: "Speed", Value: "84.2", Unit: "tok/s"},
		{Label: "TTFT", Value: "120", Unit: "ms", Sub: "p50 110 ms"},
		{Label: "Memory", Value: "8.4", Unit: "GB", ShowBar: true, BarRatio: 0.6},
	}
	var kpiTail ui.Rect
	ttK := ui.NewTester(func(c *ui.Context) {
		ui.Column(c).FillWidth().Gap(8).Children(func() {
			kpiStrip(c, items)
			kpiTail = ui.Box(c).FillWidth().Height(20).LayoutBounds()
		})
	}, 820, 220)
	ttK.Frame()
	ky0 := kpiTail.Y
	items = []kpiStripItem{{Label: "Speed", Value: "84.2", Unit: "tok/s"}, {Label: "TTFT", Value: "120", Unit: "ms"}, {Label: "Memory", Value: "8.4", Unit: "GB"}}
	ttK.Frame()
	if !almostEq(ky0, kpiTail.Y, 1.0) {
		t.Fatalf("kpiStrip changed height: %.1f -> %.1f", ky0, kpiTail.Y)
	}
}

func TestLayoutStabilityModalsSettingsRowsSidebarAndSkeletons(t *testing.T) {
	for _, loc := range []string{l10n.LanguageEn, l10n.LanguageZhHans} {
		at60, at61 := formatElapsedDurationFor(loc, 60*time.Second), formatElapsedDurationFor(loc, 61*time.Second)
		if len([]rune(at60)) != len([]rune(at61)) {
			t.Fatalf("locale %s elapsed length pulsed: %q vs %q", loc, at60, at61)
		}
	}
	ui.NewTester(func(c *ui.Context) {
		if c1, c3, c4, c5 := modelCardGridColumns(c, 1), modelCardGridColumns(c, 3), modelCardGridColumns(c, 4), modelCardGridColumns(c, 5); !(c1 == 3 && c3 == 3 && c4 == 3 && c5 == 3) {
			t.Fatalf("expected constant 3 columns at 1440px: %d %d %d %d", c1, c3, c4, c5)
		}
	}, 1440, 800).Frame()

	s := readyState("benchmarks")
	open, idx := true, 0
	cases := []caseDetailItem{
		{Index: 0, Total: 100, CaseID: "C-01", Prompt: "Prompt text A"},
		{Index: 9, Total: 100, CaseID: "C-10", Category: "math", ErrorCategory: "timeout", DurationText: "1.2s", Prompt: "Prompt text A", Response: "Full model response text"},
	}
	ttD := ui.NewTester(func(c *ui.Context) {
		item := cases[idx]
		item.OnPrev, item.OnNext = func() {}, func() {}
		s.caseDetailDrawer(c, "case-detail-test", &open, item)
	}, 1120, 800)
	ttD.Frame()
	settleMotion(ttD)
	dlg0 := requireRole(t, ttD, ui.RoleDialog, l10n.TR("detail.case_drawer.title")).Bounds
	p0 := requireFind(t, ttD, "Prompt text A")
	idx = 1
	ttD.Frame()
	settleMotion(ttD)
	dlg1 := requireRole(t, ttD, ui.RoleDialog, l10n.TR("detail.case_drawer.title")).Bounds
	p1 := requireFind(t, ttD, "Prompt text A")
	if !almostEq(dlg0.W, dlg1.W, 1.0) || !almostEq(dlg0.H, dlg1.H, 1.0) || !almostEq(dlg0.X, dlg1.X, 1.0) || !almostEq(dlg0.Y, dlg1.Y, 1.0) || !almostEq(p0.Y, p1.Y, 1.0) {
		t.Fatalf("caseDetailDrawer shifted: dlg %+v->%+v promptY %.1f->%.1f", dlg0, dlg1, p0.Y, p1.Y)
	}

	selected := "light"
	segOpts := []shareCardSegOpt[string]{{Label: "Light", Value: "light"}, {Label: "Dark", Value: "dark"}, {Label: "System", Value: "system"}}
	var segTail ui.Rect
	ttSeg := ui.NewTester(func(c *ui.Context) {
		ui.Column(c).Width(320).Gap(8).Children(func() {
			shareCardSegmented(c, "Theme", &selected, segOpts)
			segTail = ui.Box(c).FillWidth().Height(20).LayoutBounds()
		})
	}, 400, 160)
	ttSeg.Frame()
	sy0 := segTail.Y
	dark0, _ := ttSeg.Access("Dark")
	selected = "dark"
	ttSeg.Frame()
	dark1, _ := ttSeg.Access("Dark")
	if !almostEq(sy0, segTail.Y, 0.5) || !almostEq(dark0.Bounds.X, dark1.Bounds.X, 0.5) || !almostEq(dark0.Bounds.W, dark1.Bounds.W, 0.5) {
		t.Fatalf("shareCardSegmented shifted: y %.1f->%.1f dark %+v->%+v", sy0, segTail.Y, dark0.Bounds, dark1.Bounds)
	}

	for _, loc := range []string{l10n.LanguageEn, l10n.LanguageZhHans} {
		restore := l10n.SetTestLocale(loc)
		ss := readyState("settings")
		ss.workspace, ss.languageMode = "/tmp/inferyard-ws", core.LanguageSystem
		var afterProxy, afterLang ui.Rect
		ttSet := ui.NewTester(func(c *ui.Context) {
			ui.Column(c).FillWidth().Gap(12).Children(func() {
				ss.proxySettingRows(c)
				afterProxy = ui.Box(c).FillWidth().Height(16).LayoutBounds()
				ss.languageSettingRow(c)
				afterLang = ui.Box(c).FillWidth().Height(16).LayoutBounds()
			})
		}, 780, 420)
		ttSet.Frame()
		py0, ly0 := afterProxy.Y, afterLang.Y
		ss.downloadProxy, ss.languageMode = "not-a-valid-url", core.LanguageEn
		ttSet.Frame()
		restore()
		if !almostEq(py0, afterProxy.Y, 1.0) || !almostEq(ly0, afterLang.Y, 1.0) {
			t.Fatalf("locale %s settings shifted: proxy %.1f->%.1f lang %.1f->%.1f", loc, py0, afterProxy.Y, ly0, afterLang.Y)
		}
	}

	sSvc := readyState("services")
	svc := inferyard.DiscoveredService{PID: 4321, ProcessName: "llama-server"}
	ep := inferyard.DiscoveredEndpoint{URL: "http://127.0.0.1:8080/v1", Models: []string{"qwen3-8b"}}
	var svcAfter ui.Rect
	ttSvc := ui.NewTester(func(c *ui.Context) {
		ui.Column(c).FillWidth().Gap(8).Children(func() {
			sSvc.renderDiscoveredServiceRow(c, svc, ep)
			svcAfter = ui.Box(c).FillWidth().Height(16).LayoutBounds()
		})
	}, 720, 200)
	ttSvc.Frame()
	svY0 := svcAfter.Y
	sSvc.serviceUsage.open, sSvc.serviceUsage.baseURL = true, normalizeOpenAIBaseURL(ep.URL)
	ttSvc.Frame()
	if !almostEq(svY0, svcAfter.Y, 0.5) {
		t.Fatalf("renderDiscoveredServiceRow shifted: %.1f -> %.1f", svY0, svcAfter.Y)
	}

	sNav := readyState("overview")
	countTxt := "1"
	ttNav := ui.NewTester(func(c *ui.Context) {
		ui.Column(c).Width(220).Children(func() {
			sNav.sidebarNavRow(c, "services", "Services", remixicon.Cpu, countTxt, true, nil)
		})
	}, 260, 80)
	ttNav.Frame()
	t1 := requireFind(t, ttNav, "1")
	countTxt = "99+"
	ttNav.Frame()
	t99 := requireFind(t, ttNav, "99+")
	if !almostEq(t1.X+t1.W/2, t99.X+t99.W/2, 1.5) {
		t.Fatalf("sidebar count pill shifted: %.1f vs %.1f", t1.X+t1.W/2, t99.X+t99.W/2)
	}

	sNav.updateDialogOpen = true
	sNav.updateState = core.UpdateState{State: core.UpdateIdle, CurrentVersion: "0.0.17"}
	ttUpd := ui.NewTester(func(c *ui.Context) { sNav.updateDialog(c) }, 800, 600)
	ttUpd.Frame()
	settleMotion(ttUpd)
	h0 := requireFind(t, ttUpd, l10n.TR("update.title"))
	sNav.updateState.State = core.UpdateChecking
	ttUpd.Frame()
	settleMotion(ttUpd)
	if h1 := requireFind(t, ttUpd, l10n.TR("update.title")); !almostEq(h0.X, h1.X, 0.5) {
		t.Fatalf("updateDialog title shifted: %.1f -> %.1f", h0.X, h1.X)
	}

	for _, page := range []string{"overview", "services", "models", "benchmarks"} {
		var h float32
		ttSk := ui.NewTester(func(c *ui.Context) {
			h = ui.Column(c).FillWidth().Children(func() { pageLoadingSkeletonFor(c, page) }).LayoutBounds().H
		}, 960, 720)
		ttSk.Frame()
		ttSk.Advance(400 * time.Millisecond)
		ttSk.Frame()
		if h < 180 {
			t.Fatalf("pageLoadingSkeletonFor(%q) too short: h=%.1f", page, h)
		}
	}
}
