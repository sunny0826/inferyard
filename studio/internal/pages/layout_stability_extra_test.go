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

func TestLayoutStabilityBadgeDotLiveToggleNoShift(t *testing.T) {
	for _, sz := range []controlSize{sizeSM, sizeMD} {
		live := false
		var badgeRect, sibRect ui.Rect
		tt := ui.NewTester(func(c *ui.Context) {
			ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
				b := badge(c, "Running", stateActive, badgeOptions{Size: sz, Style: badgeDot, Live: live})
				badgeRect = b.LayoutBounds()
				sib := ui.Box(c).Size(40, 20)
				sibRect = sib.LayoutBounds()
			})
		}, 480, 120)
		tt.Frame()
		b0, s0 := badgeRect, sibRect

		live = true
		tt.Frame()
		b1, s1 := badgeRect, sibRect
		if !almostEq(b0.W, b1.W, 0.5) || !almostEq(b0.H, b1.H, 0.5) || !almostEq(s0.X, s1.X, 0.5) {
			t.Fatalf("badgeDot size=%d shifted on Live toggle: static=%+v sib0=%.1f live=%+v sib1=%.1f", sz, b0, s0.X, b1, s1.X)
		}
	}
}

func TestLayoutStabilityWorkspaceSwitcherInnerContentPinnedWithDot(t *testing.T) {
	s := readyState("overview")
	tt := ui.NewTester(func(c *ui.Context) {
		ui.Box(c).Width(220).Children(func() {
			s.workspaceModeSwitcher(c)
		})
	}, 260, 80)
	tt.Frame()
	infRect0, ok := tt.Find(l10n.TR("workspace.inference"))
	if !ok {
		t.Fatal("expected inference workspace label")
	}
	benchRect0, ok := tt.Find(l10n.TR("workspace.benchmark"))
	if !ok {
		t.Fatal("expected benchmark workspace label")
	}

	s.selected = "benchmarks"
	s.managedServices = []core.EngineState{{ServiceID: "svc-1", State: "running"}}
	tt.Frame()
	infRect1, ok := tt.Find(l10n.TR("workspace.inference"))
	if !ok {
		t.Fatal("expected inference workspace label after switch")
	}
	benchRect1, ok := tt.Find(l10n.TR("workspace.benchmark"))
	if !ok {
		t.Fatal("expected benchmark workspace label after switch")
	}
	if !almostEq(infRect0.X, infRect1.X, 1.0) {
		t.Fatalf("inference label X shifted when activity dot appeared: before=%.1f after=%.1f", infRect0.X, infRect1.X)
	}
	if !almostEq(benchRect0.X, benchRect1.X, 1.0) {
		t.Fatalf("benchmark label X shifted when selected: before=%.1f after=%.1f", benchRect0.X, benchRect1.X)
	}
}

func TestLayoutStabilityKPIStripBottomSlotConsistentHeight(t *testing.T) {
	items := []kpiStripItem{
		{Label: "Speed", Value: "84.2", Unit: "tok/s"},
		{Label: "TTFT", Value: "120", Unit: "ms", Sub: "p50 110 ms"},
		{Label: "Memory", Value: "8.4", Unit: "GB", ShowBar: true, BarRatio: 0.6},
	}
	var tailRect ui.Rect
	tt := ui.NewTester(func(c *ui.Context) {
		ui.Column(c).FillWidth().Gap(8).Children(func() {
			kpiStrip(c, items)
			tailRect = ui.Box(c).FillWidth().Height(20).LayoutBounds()
		})
	}, 820, 220)
	tt.Frame()
	y0 := tailRect.Y

	// Flip all tiles to empty bottom slot: total height and content below must stay pinned.
	items = []kpiStripItem{
		{Label: "Speed", Value: "84.2", Unit: "tok/s"},
		{Label: "TTFT", Value: "120", Unit: "ms"},
		{Label: "Memory", Value: "8.4", Unit: "GB"},
	}
	tt.Frame()
	y1 := tailRect.Y
	if !almostEq(y0, y1, 1.0) {
		t.Fatalf("kpiStrip changed height when Sub/ShowBar cleared: beforeY=%.1f afterY=%.1f", y0, y1)
	}
}

func TestLayoutStabilityCaseModalBodyYPinnedAcrossErrorCategory(t *testing.T) {
	s := readyState("benchmarks")
	open := true
	idx := 0
	items := []caseDetailItem{
		{Index: 0, Total: 10, CaseID: "C-01", Prompt: "Prompt text A"},
		{Index: 1, Total: 10, CaseID: "C-02", Category: "code", ErrorCategory: "timeout", DurationText: "4.2s", Prompt: "Prompt text A"},
	}
	tt := ui.NewTester(func(c *ui.Context) {
		item := items[idx]
		item.OnPrev = func() {}
		item.OnNext = func() {}
		s.caseDetailDrawer(c, "case-modal-err-test", &open, item)
	}, 1120, 800)
	tt.Frame()
	settleMotion(tt)
	p0, ok := tt.Find("Prompt text A")
	if !ok {
		t.Fatal("expected prompt text on first case")
	}

	idx = 1
	tt.Frame()
	settleMotion(tt)
	p1, ok := tt.Find("Prompt text A")
	if !ok {
		t.Fatal("expected prompt text on second case")
	}
	if !almostEq(p0.Y, p1.Y, 1.0) {
		t.Fatalf("caseDetailDrawer prompt Y shifted when ErrorCategory badge appeared: before=%.1f after=%.1f", p0.Y, p1.Y)
	}
}

func TestLayoutStabilityShareCardSegmentedNoShift(t *testing.T) {
	selected := "light"
	opts := []shareCardSegOpt[string]{
		{Label: "Light", Value: "light"},
		{Label: "Dark", Value: "dark"},
		{Label: "System", Value: "system"},
	}
	var tailRect ui.Rect
	tt := ui.NewTester(func(c *ui.Context) {
		ui.Column(c).Width(320).Gap(8).Children(func() {
			shareCardSegmented(c, "Theme", &selected, opts)
			tailRect = ui.Box(c).FillWidth().Height(20).LayoutBounds()
		})
	}, 400, 160)
	tt.Frame()
	y0 := tailRect.Y
	dark0, ok := tt.Access("Dark")
	if !ok {
		t.Fatal("expected Dark segment")
	}

	selected = "dark"
	tt.Frame()
	y1 := tailRect.Y
	dark1, ok := tt.Access("Dark")
	if !ok {
		t.Fatal("expected Dark segment after selection")
	}
	if !almostEq(y0, y1, 0.5) || !almostEq(dark0.Bounds.X, dark1.Bounds.X, 0.5) || !almostEq(dark0.Bounds.W, dark1.Bounds.W, 0.5) {
		t.Fatalf("shareCardSegmented shifted on selection: y=(%.1f->%.1f) dark=(%+v -> %+v)", y0, y1, dark0.Bounds, dark1.Bounds)
	}
}

func TestLayoutStabilitySettingsWorkspaceProxyAndLanguageNoShift(t *testing.T) {
	for _, loc := range []string{l10n.LanguageEn, l10n.LanguageZhHans} {
		restore := l10n.SetTestLocale(loc)
		s := readyState("settings")
		s.workspace = "/tmp/inferyard-ws"
		s.downloadProxy = ""
		s.languageMode = core.LanguageSystem
		var afterProxyRect, afterLangRect ui.Rect
		tt := ui.NewTester(func(c *ui.Context) {
			ui.Column(c).FillWidth().Gap(12).Children(func() {
				s.proxySettingRows(c)
				afterProxyRect = ui.Box(c).FillWidth().Height(16).LayoutBounds()
				s.languageSettingRow(c)
				afterLangRect = ui.Box(c).FillWidth().Height(16).LayoutBounds()
			})
		}, 780, 420)
		tt.Frame()
		proxyY0, langY0 := afterProxyRect.Y, afterLangRect.Y

		// Trigger proxy validation error and switch language mode away from System.
		s.downloadProxy = "not-a-valid-url"
		s.languageMode = core.LanguageEn
		tt.Frame()
		proxyY1, langY1 := afterProxyRect.Y, afterLangRect.Y
		restore()

		if !almostEq(proxyY0, proxyY1, 1.0) {
			t.Fatalf("locale %s: proxySettingRows shifted content below on error: beforeY=%.1f afterY=%.1f", loc, proxyY0, proxyY1)
		}
		if !almostEq(langY0, langY1, 1.0) {
			t.Fatalf("locale %s: languageSettingRow shifted content below on mode switch: beforeY=%.1f afterY=%.1f", loc, langY0, langY1)
		}
	}
}

func TestLayoutStabilityDiscoveredServiceRowPinnedOnSelect(t *testing.T) {
	s := readyState("services")
	svc := inferyard.DiscoveredService{PID: 4321, ProcessName: "llama-server"}
	ep := inferyard.DiscoveredEndpoint{URL: "http://127.0.0.1:8080/v1", Models: []string{"qwen3-8b"}}
	var afterRect ui.Rect
	tt := ui.NewTester(func(c *ui.Context) {
		ui.Column(c).FillWidth().Gap(8).Children(func() {
			s.renderDiscoveredServiceRow(c, svc, ep)
			afterRect = ui.Box(c).FillWidth().Height(16).LayoutBounds()
		})
	}, 720, 200)
	tt.Frame()
	y0 := afterRect.Y

	s.serviceUsage.open = true
	s.serviceUsage.baseURL = normalizeOpenAIBaseURL(ep.URL)
	tt.Frame()
	y1 := afterRect.Y
	if !almostEq(y0, y1, 0.5) {
		t.Fatalf("renderDiscoveredServiceRow shifted sibling on selection: beforeY=%.1f afterY=%.1f", y0, y1)
	}
}

func TestLayoutStabilitySidebarCountPillAndUpdateDialogTitlePinned(t *testing.T) {
	s := readyState("overview")
	countText := "1"
	tt := ui.NewTester(func(c *ui.Context) {
		ui.Column(c).Width(220).Children(func() {
			s.sidebarNavRow(c, "services", "Services", remixicon.Cpu, countText, true, nil)
		})
	}, 260, 80)
	tt.Frame()
	t1, ok := tt.Find("1")
	if !ok {
		t.Fatal("expected sidebar count pill '1'")
	}

	countText = "99+"
	tt.Frame()
	t99, ok := tt.Find("99+")
	if !ok {
		t.Fatal("expected sidebar count pill '99+'")
	}
	center1 := t1.X + t1.W/2
	center99 := t99.X + t99.W/2
	if !almostEq(center1, center99, 1.5) {
		t.Fatalf("sidebar count pill shifted horizontally between 1 and 99+: center1=%.1f center99=%.1f", center1, center99)
	}

	s.updateDialogOpen = true
	s.updateState = core.UpdateState{State: core.UpdateIdle, CurrentVersion: "0.0.17"}
	ttDlg := ui.NewTester(func(c *ui.Context) {
		s.updateDialog(c)
	}, 800, 600)
	ttDlg.Frame()
	settleMotion(ttDlg)
	h0, ok := ttDlg.Find(l10n.TR("update.title"))
	if !ok {
		t.Fatal("expected update dialog title in Idle state")
	}

	s.updateState.State = core.UpdateChecking
	ttDlg.Frame()
	settleMotion(ttDlg)
	h1, ok := ttDlg.Find(l10n.TR("update.title"))
	if !ok {
		t.Fatal("expected update dialog title in Checking state")
	}
	if !almostEq(h0.X, h1.X, 0.5) {
		t.Fatalf("updateDialog title shifted horizontally when status dots appeared: idleX=%.1f checkingX=%.1f", h0.X, h1.X)
	}
}

func TestLayoutStabilitySelectFieldStableHintReservesSlot(t *testing.T) {
	val := "a"
	hint := ""
	opts := []components.NativeSelectOption[string]{
		{Label: "Option A", Value: "a"},
		{Label: "Option B", Value: "b"},
	}
	var belowRect ui.Rect
	tt := ui.NewTester(func(c *ui.Context) {
		ui.Column(c).FillWidth().Gap(8).Children(func() {
			selectFieldStableHint(c, "Context", hint, &val, opts)
			belowRect = ui.Box(c).FillWidth().Height(20).LayoutBounds()
		})
	}, 520, 220)
	tt.Frame()
	y0 := belowRect.Y

	hint = "Recommended: 32K"
	tt.Frame()
	y1 := belowRect.Y
	if !almostEq(y0, y1, 0.5) {
		t.Fatalf("selectFieldStableHint shifted content below when hint appeared: beforeY=%.1f afterY=%.1f", y0, y1)
	}
}

func TestLayoutStabilityPageLoadingSkeletonShapes(t *testing.T) {
	for _, page := range []string{"overview", "services", "models", "benchmarks"} {
		var h float32
		tt := ui.NewTester(func(c *ui.Context) {
			box := ui.Column(c).FillWidth().Children(func() {
				pageLoadingSkeletonFor(c, page)
			})
			h = box.LayoutBounds().H
		}, 960, 720)
		tt.Frame()
		tt.Advance(400 * time.Millisecond)
		tt.Frame()
		if h < 180 {
			t.Fatalf("pageLoadingSkeletonFor(%q) rendered too short: h=%.1f", page, h)
		}
	}
}
