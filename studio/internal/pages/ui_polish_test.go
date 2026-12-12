package pages

import (
	"context"
	"encoding/json"
	"fmt"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/l10n"
)

func TestResetActivePageClearsTransientStateAndPreservesDirtySelections(t *testing.T) {
	s := &viewState{
		navigationViewState: navigationViewState{selected: "services", libraryHwExpanded: true, overviewHwExpanded: true},
		servicesViewState: servicesViewState{
			serviceParams:  serviceParamsDrawerState{open: true, model: "qwen3"},
			serviceUsage:   serviceUsageDrawerState{open: true, baseURL: "http://127.0.0.1:8080/v1"},
			extCheckDialog: extConnCheckDialogState{open: true},
			standalone:     standaloneServeState{drawerOpen: true, modelName: "qwen3"},
		},
		assetsViewState:   assetsViewState{downloadsUI: &downloadsUIState{modelDrawerOpen: true, engineDrawerOpen: true}},
		settingsViewState: settingsViewState{settingsTab: settingsTabAbout},
		benchmarksViewState: benchmarksViewState{
			detailID: "task-1", detailCaseID: "case-2",
			benchmarksTab: benchmarksTabHistory, historyFromFlow: true, historyDetailPath: "/tmp/run-1",
			benchFlowOpen: true,
		},
		reportsViewState: reportsViewState{reportDialogOpen: true},
		nodes:            nodeViewState{compareOpen: true, comparePickerOpen: true, reportSyncOpen: true, remoteModelDetails: "m-1", remoteEngineDetails: "llama-cpp", hwExpanded: true},
	}
	s.resetActivePage("services")
	if s.serviceParams.open || s.serviceUsage.open || s.extCheckDialog.open {
		t.Fatal("expected services drawers/dialogs closed")
	}
	s.resetActivePage("overview")
	if s.standalone.drawerOpen || s.downloadsUI.modelDrawerOpen || s.downloadsUI.engineDrawerOpen || s.nodes.remoteModelDetails != "" || s.nodes.remoteEngineDetails != "" || s.libraryHwExpanded || s.overviewHwExpanded || s.nodes.hwExpanded {
		t.Fatal("expected library drawers and hardware expansions closed")
	}
	s.resetActivePage("settings")
	if s.settingsTab != settingsTabGeneral {
		t.Fatalf("settingsTab = %d, want general", s.settingsTab)
	}
	s.resetActivePage("benchmarks")
	if s.detailID != "" || s.detailCaseID != "" || s.benchmarksTab != benchmarksTabTasks || s.historyDetailPath != "" || s.benchFlowOpen || s.reportDialogOpen {
		t.Fatal("expected benchmarks transient state cleared")
	}
	s.reportDialogOpen = true
	s.reportChoices.Add("/tmp/run-1")
	s.resetActivePage("reports")
	if s.nodes.compareOpen || s.nodes.comparePickerOpen || s.nodes.reportSyncOpen || !s.reportDialogOpen {
		t.Fatal("reports reset failed to close dialogs or preserve dirty reportDialogOpen")
	}
	s.reportChoices.Clear()
	s.resetActivePage("reports")
	if s.reportDialogOpen {
		t.Fatal("expected clean reportDialogOpen closed")
	}
}

func TestPageScrollAboutCopyAndEnglishPlurals(t *testing.T) {
	s := &viewState{
		navigationViewState: navigationViewState{selected: "benchmarks"},
		benchmarksViewState: benchmarksViewState{benchmarksTab: benchmarksTabTasks},
	}
	tasksScroll := s.pageScroll()
	s.benchmarksTab = benchmarksTabHistory
	if tasksScroll == s.pageScroll() {
		t.Fatal("expected distinct ScrollState for benchmarks tabs")
	}
	s.selected, s.reportsTab = "reports", reportsTabList
	listScroll := s.pageScroll()
	s.reportsTab = reportsTabSpeed
	if listScroll == s.pageScroll() {
		t.Fatal("expected distinct ScrollState for reports tabs")
	}

	got := formatAboutCopyText("en", core.BuildInfo{Version: "0.0.25", BuildTime: "2026-11-30T00:00:00Z", GitCommit: "abcdef1"}, core.InferyardProbe{Status: "ok", Version: ptr("0.0.25")})
	wantHeader := fmt.Sprintf("InferYard Studio (%s/%s)", runtime.GOOS, runtime.GOARCH)
	if lines := strings.Split(got, "\n"); len(lines) < 5 || lines[0] != wantHeader || !strings.Contains(got, "Version: v0.0.25") || !strings.Contains(got, "CLI Version: v0.0.25") || !strings.Contains(got, "abcdef1") {
		t.Fatalf("unexpected About copy text:\n%s", got)
	}

	for _, tc := range []struct {
		key             string
		oneKV, pluralKV []any
		oneSub          string
		pluralSub       string
		interpolated    []string
	}{
		{"common.gpu_cores", []any{"cores", 1}, []any{"cores", 2}, "1 core", "2 cores", nil},
		{"device.hardware.cpu_value", []any{"model", "M4 Max", "cores", "1"}, []any{"model", "M4 Max", "cores", "16"}, "1 core", "16 cores", []string{"M4 Max"}},
		{"reports.detail.profile.engine_value", []any{"engine", "llama-server", "backend", "Metal", "threads", "1"}, []any{"engine", "llama-server", "backend", "Metal", "threads", "8"}, "1 thread", "8 threads", []string{"llama-server", "Metal"}},
		{"reports.svg.meta_bytes", []any{"bytes", 1}, []any{"bytes", 1024}, "1 byte", "1,024 bytes", nil},
		{"update.workload.runs_only", []any{"runs", 1}, []any{"runs", 2}, "1 benchmark task", "2 benchmark tasks", nil},
		{"update.workload.downloads_only", []any{"downloads", 1}, []any{"downloads", 2}, "1 download task", "2 download tasks", nil},
		{"downloads.starter.options_count_badge", []any{"count", 1}, []any{"count", 3}, "1 option", "3 options", nil},
		{"models.catalog.variants_count", []any{"count", 1}, []any{"count", 2}, "1 variant", "2 variants", nil},
		{"models.catalog.variants_aria", []any{"count", 1, "model", "Gemma"}, []any{"count", 2, "model", "Gemma"}, "1 variant", "2 variants", []string{"Gemma"}},
		{"speed.select.spec_summary", []any{"bundle", "zh-context-speed", "samples", 1}, []any{"bundle", "zh-context-speed", "samples", 5}, "1 run", "5 runs", []string{"zh-context-speed"}},
	} {
		one := l10n.Tf("en", tc.key, tc.oneKV...)
		plural := l10n.Tf("en", tc.key, tc.pluralKV...)
		if one == "" || plural == "" || one == plural {
			t.Errorf("Tf(en, %q) pluralization collapsed: one=%q plural=%q", tc.key, one, plural)
		}
		if strings.ContainsAny(one+plural, "{}") {
			t.Errorf("Tf(en, %q) left unresolved placeholders: one=%q plural=%q", tc.key, one, plural)
		}
		if !strings.Contains(one, tc.oneSub) || !strings.Contains(plural, tc.pluralSub) {
			t.Errorf("Tf(en, %q) plural forms mismatch: one=%q (want %q), plural=%q (want %q)", tc.key, one, tc.oneSub, plural, tc.pluralSub)
		}
		for _, val := range tc.interpolated {
			if !strings.Contains(one, val) || !strings.Contains(plural, val) {
				t.Errorf("Tf(en, %q) dropped interpolated %q: one=%q plural=%q", tc.key, val, one, plural)
			}
		}
	}
	gotZh := l10n.Tf("zh-Hans", "speed.select.spec_summary", "bundle", "zh-context-speed", "samples", 5)
	if !strings.Contains(gotZh, "zh-context-speed") || !strings.Contains(gotZh, "5") || !strings.Contains(gotZh, "token") || strings.Contains(gotZh, "tokens") || strings.ContainsAny(gotZh, "{}") {
		t.Fatalf("unexpected zh-Hans speed.select.spec_summary semantics: %q", gotZh)
	}
	if formatBytes(ptr(int64(512))) != "512 B" || deviceBytes(json.Number("512")) != "512 B" || formatRate(512) != "512 B/s" {
		t.Fatal("unit formatting mismatch for 512 bytes")
	}
	if got := kvValue(nil, "binary_path", "/opt/inferyard/engines/llama-server"); got != "/opt/inferyard/engines/llama-server" {
		t.Fatalf("kvValue stripped parent directories: got %q", got)
	}
}

func TestTrayQuitAndWindowClosePolicies(t *testing.T) {
	runningSvc := []core.EngineState{runningStandaloneSvc("svc-1", "Qwen3-8B", "", "", 0, 0)}

	// Close to tray hides without quit dialog; Cmd+Q with minimizeToTray still shows quit dialog.
	sHide := readyState("services")
	sHide.minimizeToTray, sHide.managedServices = true, runningSvc
	sHide.handleWindowClose(&mygo.CloseEvent{})
	if sHide.quitDialog.open {
		t.Fatal("window X close must not open quit dialog when minimizeToTray is enabled")
	}
	sHide.quitDialog.appQuitting = true
	sHide.handleWindowClose(&mygo.CloseEvent{})
	if !sHide.quitDialog.open || !sHide.quitDialog.quitApp {
		t.Fatalf("Cmd+Q with minimizeToTray must open quitApp dialog: %+v", sHide.quitDialog)
	}

	// Tray quit immediate when only benchmark engine (no standalone) is running.
	sImm := readyState("services")
	sImm.minimizeToTray = true
	restored, quitCalls := 0, 0
	sImm.restoreFromTray, sImm.quitDialog.quitAppFn = func() { restored++ }, func() { quitCalls++ }
	sImm.engineState = core.EngineState{Origin: core.EngineOriginBenchmark, State: "running"}
	sImm.requestTrayQuit()
	if quitCalls != 1 || restored != 0 || sImm.quitDialog.open {
		t.Fatalf("unexpected immediate tray quit: quit=%d restored=%d open=%v", quitCalls, restored, sImm.quitDialog.open)
	}

	// Tray quit with standalone running shows dialog and calls quitApp (not closeWindow).
	for _, keepKey := range []string{"services.quit_dialog.keep_and_quit", "services.quit_dialog.stop_all_and_quit"} {
		t.Run(keepKey, func(t *testing.T) {
			s := readyState("services")
			s.minimizeToTray, s.managedServices = true, runningSvc
			rest, closeWin, quitApp := 0, 0, 0
			s.restoreFromTray, s.quitDialog.closeWindow, s.quitDialog.quitAppFn = func() { rest++ }, func() { closeWin++ }, func() { quitApp++ }
			s.requestTrayQuit()
			if rest != 1 || !s.quitDialog.open || !s.quitDialog.quitApp {
				t.Fatalf("expected restored window and quitApp dialog: rest=%d open=%v quitApp=%v", rest, s.quitDialog.open, s.quitDialog.quitApp)
			}
			tt := testUI(func(c *ui.Context) { s.quitServiceDialog(c) }, 900, 600)
			click(t, tt, l10n.TR(keepKey))
			tt.Frame()
			if quitApp != 1 || closeWin != 0 || s.quitDialog.open {
				t.Fatalf("confirming tray quit must call quitApp: quitApp=%d closeWin=%d open=%v", quitApp, closeWin, s.quitDialog.open)
			}
		})
	}

	// Window close without tray uses closeWindow on confirm.
	sWin := readyState("services")
	sWin.managedServices = runningSvc
	closeWin, quitApp := 0, 0
	sWin.quitDialog.closeWindow, sWin.quitDialog.quitAppFn = func() { closeWin++ }, func() { quitApp++ }
	sWin.handleWindowClose(&mygo.CloseEvent{})
	if !sWin.quitDialog.open || sWin.quitDialog.quitApp {
		t.Fatalf("expected window-close dialog with quitApp=false: %+v", sWin.quitDialog)
	}
	sWin.confirmQuitWithServicePolicy(false)
	if closeWin != 1 || quitApp != 0 {
		t.Fatalf("expected closeWindow=1 quitApp=0, got %d / %d", closeWin, quitApp)
	}

	// Cancelled context and closing service bypass quit dialog.
	ctx, cancel := context.WithCancel(context.Background())
	sSig := readyState("services")
	sSig.ctx, sSig.managedServices = ctx, runningSvc
	cancel()
	sSig.handleWindowClose(&mygo.CloseEvent{})
	if sSig.quitDialog.open {
		t.Fatal("cancelled context must bypass quit dialog")
	}
	svc, _ := newTestService(t, core.UserSettings{})
	if err := svc.Shutdown(context.Background()); err != nil {
		t.Fatal(err)
	}
	sDown := readyState("services")
	sDown.service, sDown.managedServices = svc, runningSvc
	sDown.handleWindowClose(&mygo.CloseEvent{})
	if sDown.quitDialog.open {
		t.Fatal("closing service must bypass quit dialog")
	}
}

func TestNavigateFromTraySwitchesRemoteViewToLocalAndGuardsUnsavedSettings(t *testing.T) {
	s := readyState("services")
	s.nodes.activeID = "remote-node-1"
	switchedNode := ""
	s.nodes.setActiveNodeFn = func(id string) *core.ApiError { switchedNode = id; return nil }
	s.navigateFromTray("models")
	if switchedNode != core.LocalNodeID || s.nodes.activeID != core.LocalNodeID || s.selected != "models" {
		t.Fatalf("got switched=%q active=%q page=%q", switchedNode, s.nodes.activeID, s.selected)
	}

	s.selected, s.nodes.activeID, switchedNode, s.settingsLoaded, s.downloadProxy = "settings", "remote-node-1", "", true, "http://127.0.0.1:7890"
	s.navigateFromTray("benchmarks")
	if !s.settingsLeaveConfirm || switchedNode != "" || s.nodes.activeID != "remote-node-1" || s.selected != "settings" || s.pendingNavAction == nil {
		t.Fatalf("unsaved settings guard failed: confirm=%v switched=%q active=%q page=%q", s.settingsLeaveConfirm, switchedNode, s.nodes.activeID, s.selected)
	}
	s.pendingNavAction()
	if switchedNode != core.LocalNodeID || s.nodes.activeID != core.LocalNodeID || s.selected != "benchmarks" {
		t.Fatalf("deferred action failed: switched=%q active=%q page=%q", switchedNode, s.nodes.activeID, s.selected)
	}
}

func TestCaseDetailDrawerRequiresAltForArrowNavigation(t *testing.T) {
	s := readyState("benchmarks")
	open, prevCount, nextCount := true, 0, 0
	tt := ui.NewTester(func(c *ui.Context) {
		s.caseDetailDrawer(c, "case-nav-test", &open, caseDetailItem{
			Key: "k1", CaseID: "C-01", Index: 1, Total: 3, Prompt: "Selectable prompt text",
			OnPrev: func() { prevCount++ },
			OnNext: func() { nextCount++ },
		})
	}, 960, 720)
	tt.Frame()
	tt.Key(0, ui.KeyLeft)
	tt.Frame()
	tt.Key(0, ui.KeyRight)
	tt.Frame()
	if prevCount != 0 || nextCount != 0 {
		t.Fatalf("bare arrow keys must not hijack selectable text navigation: prev=%d next=%d", prevCount, nextCount)
	}
	tt.Key(ui.Alt, ui.KeyLeft)
	tt.Frame()
	tt.Key(ui.Alt, ui.KeyRight)
	tt.Frame()
	if prevCount != 1 || nextCount != 1 {
		t.Fatalf("Alt+Left/Right must navigate cases: prev=%d next=%d", prevCount, nextCount)
	}
}

func TestRunningSweepListRowUsesCurrentClockAndTicks(t *testing.T) {
	s := readyState("benchmarks")
	var rec core.SweepRecord
	tt := ui.NewTester(func(c *ui.Context) {
		if rec.CreatedAt == "" {
			rec = core.SweepRecord{
				ID: "sweep-live-clock", State: core.SweepStateRunning, Bundle: core.SweepBundle,
				CreatedAt: s.currentClock(c).Add(-10 * time.Second).Format(time.RFC3339Nano),
				Items:     []core.SweepItem{{SweepPlanItem: core.SweepPlanItem{Index: 0, Status: core.SweepItemRunning}}},
			}
		}
		s.renderSweepListRow(c, rec)
	}, 900, 320)
	tt.Frame()
	requireTexts(t, tt, l10n.TRf("sweep.list.subtitle", "done", 0, "total", 1, "elapsed", formatDurationFor(l10n.CurrentLocale(), 10*time.Second)))
	tt.Advance(5 * time.Second)
	tt.Frame()
	requireTexts(t, tt, l10n.TRf("sweep.list.subtitle", "done", 0, "total", 1, "elapsed", formatDurationFor(l10n.CurrentLocale(), 15*time.Second)))
}
