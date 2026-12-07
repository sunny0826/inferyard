package pages

import (
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/icons/kubai"
	"inferyard/studio/internal/inferyard"
	"inferyard/studio/internal/l10n"
)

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
			sNav.sidebarNavRow(c, sidebarNavRowSpec{id: "services", label: "Services", icon: kubai.Cpu, countText: countTxt, countLive: true})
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
