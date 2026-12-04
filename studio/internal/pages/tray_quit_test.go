package pages

import (
	"context"
	"testing"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/l10n"
)

func TestCloseToTrayHidesWithoutQuitDialogWhenStandaloneRunning(t *testing.T) {
	s := readyState("services")
	s.minimizeToTray = true
	s.managedServices = []core.EngineState{{
		ServiceID: "svc-1",
		Origin:    core.EngineOriginStandalone,
		State:     "running",
		ModelName: "Qwen3-8B",
	}}
	ev := &mygo.CloseEvent{}
	s.handleWindowClose(ev)
	if s.quitDialog.open {
		t.Fatal("window X close must not open quit dialog when minimizeToTray is enabled")
	}
}

func TestTrayQuitImmediateWhenNoStandaloneServiceRunning(t *testing.T) {
	s := readyState("services")
	s.minimizeToTray = true
	restored := 0
	quitCalls := 0
	s.restoreFromTray = func() { restored++ }
	s.quitDialog.quitAppFn = func() { quitCalls++ }

	// Benchmark-owned engine is not a standalone service; tray Quit exits immediately without restoring window.
	s.engineState = core.EngineState{Origin: core.EngineOriginBenchmark, State: "running"}
	s.requestTrayQuit()
	if quitCalls != 1 || restored != 0 || s.quitDialog.open {
		t.Fatalf("unexpected tray quit without standalone: quitCalls=%d restored=%d dialogOpen=%v", quitCalls, restored, s.quitDialog.open)
	}
}

func TestTrayQuitShowsDialogAndQuitsAppWhenStandaloneRunning(t *testing.T) {
	for _, keepKey := range []string{"services.quit_dialog.keep_and_quit", "services.quit_dialog.stop_all_and_quit"} {
		t.Run(keepKey, func(t *testing.T) {
			s := readyState("services")
			s.minimizeToTray = true
			s.managedServices = []core.EngineState{{
				ServiceID: "svc-1",
				Origin:    core.EngineOriginStandalone,
				State:     "running",
				ModelName: "Qwen3-8B",
			}}
			restored := 0
			closeWindowCalls := 0
			quitAppCalls := 0
			s.restoreFromTray = func() { restored++ }
			s.quitDialog.closeWindow = func() { closeWindowCalls++ }
			s.quitDialog.quitAppFn = func() { quitAppCalls++ }

			s.requestTrayQuit()
			if restored != 1 || !s.quitDialog.open || !s.quitDialog.quitApp {
				t.Fatalf("expected restored window and quitApp dialog, got restored=%d open=%v quitApp=%v", restored, s.quitDialog.open, s.quitDialog.quitApp)
			}

			tt := ui.NewTester(func(c *ui.Context) { s.quitServiceDialog(c) }, 900, 600)
			click(t, tt, l10n.TR(keepKey))
			tt.Frame()

			if quitAppCalls != 1 || closeWindowCalls != 0 || s.quitDialog.open {
				t.Fatalf("confirming tray quit must call quitApp (not closeWindow): quitApp=%d closeWindow=%d open=%v", quitAppCalls, closeWindowCalls, s.quitDialog.open)
			}
		})
	}
}

func TestWindowCloseWithoutTrayUsesCloseWindowOnConfirm(t *testing.T) {
	s := readyState("services")
	s.minimizeToTray = false
	s.managedServices = []core.EngineState{{
		ServiceID: "svc-1",
		Origin:    core.EngineOriginStandalone,
		State:     "running",
		ModelName: "Qwen3-8B",
	}}
	closeWindowCalls := 0
	quitAppCalls := 0
	s.quitDialog.closeWindow = func() { closeWindowCalls++ }
	s.quitDialog.quitAppFn = func() { quitAppCalls++ }

	s.handleWindowClose(&mygo.CloseEvent{})
	if !s.quitDialog.open || s.quitDialog.quitApp {
		t.Fatalf("expected window-close dialog with quitApp=false, got open=%v quitApp=%v", s.quitDialog.open, s.quitDialog.quitApp)
	}

	s.confirmQuitWithServicePolicy(false)
	if closeWindowCalls != 1 || quitAppCalls != 0 {
		t.Fatalf("expected closeWindow=1 quitApp=0, got closeWindow=%d quitApp=%d", closeWindowCalls, quitAppCalls)
	}
}

func TestNavigateFromTraySwitchesRemoteViewToLocalAndGuardsUnsavedSettings(t *testing.T) {
	s := readyState("services")
	s.nodes.activeID = "remote-node-1"
	switchedNode := ""
	s.nodes.setActiveNodeFn = func(id string) *core.ApiError {
		switchedNode = id
		return nil
	}

	s.navigateFromTray("library")
	if switchedNode != core.LocalNodeID || s.nodes.activeID != core.LocalNodeID || s.selected != "library" {
		t.Fatalf("expected switch to local node and library page, got switched=%q active=%q page=%q", switchedNode, s.nodes.activeID, s.selected)
	}

	// Unsaved settings edits must defer both node switch and page jump until user confirms leaving settings.
	s.selected = "settings"
	s.nodes.activeID = "remote-node-1"
	switchedNode = ""
	s.settingsLoaded = true
	s.downloadProxy = "http://127.0.0.1:7890"
	s.navigateFromTray("benchmarks")
	if !s.settingsLeaveConfirm || switchedNode != "" || s.nodes.activeID != "remote-node-1" || s.selected != "settings" {
		t.Fatalf("expected unsaved settings guard to defer switch, got confirm=%v switched=%q active=%q page=%q", s.settingsLeaveConfirm, switchedNode, s.nodes.activeID, s.selected)
	}
	if s.pendingNavAction == nil {
		t.Fatal("expected pendingNavAction to be populated")
	}
	s.pendingNavAction()
	if switchedNode != core.LocalNodeID || s.nodes.activeID != core.LocalNodeID || s.selected != "benchmarks" {
		t.Fatalf("expected deferred action to switch to local benchmarks, got switched=%q active=%q page=%q", switchedNode, s.nodes.activeID, s.selected)
	}
}

func TestHandleWindowCloseBypassesDialogOnSignalCancelAndServiceShutdown(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	s := readyState("services")
	s.ctx = ctx
	s.managedServices = []core.EngineState{{
		ServiceID: "svc-1",
		Origin:    core.EngineOriginStandalone,
		State:     "running",
		ModelName: "Qwen3-8B",
	}}
	cancel()
	s.handleWindowClose(&mygo.CloseEvent{})
	if s.quitDialog.open {
		t.Fatal("cancelled context (SIGTERM/SIGINT) must bypass quit confirmation dialog")
	}

	svc, err := core.New(context.Background(), core.Options{SettingsPath: t.TempDir() + "/settings.json"})
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.Shutdown(context.Background()); err != nil {
		t.Fatal(err)
	}
	s2 := readyState("services")
	s2.service = svc
	s2.managedServices = s.managedServices
	s2.handleWindowClose(&mygo.CloseEvent{})
	if s2.quitDialog.open {
		t.Fatal("closing service (e.g. self-update restart) must bypass quit confirmation dialog")
	}
}

func TestAppQuitWithMinimizeToTrayStillShowsQuitDialogWhenStandaloneRunning(t *testing.T) {
	s := readyState("services")
	s.minimizeToTray = true
	s.quitDialog.appQuitting = true
	s.managedServices = []core.EngineState{{
		ServiceID: "svc-1",
		Origin:    core.EngineOriginStandalone,
		State:     "running",
		ModelName: "Qwen3-8B",
	}}
	s.handleWindowClose(&mygo.CloseEvent{})
	if !s.quitDialog.open || !s.quitDialog.quitApp {
		t.Fatalf("expected Cmd+Q with minimizeToTray to open quitApp dialog, got open=%v quitApp=%v", s.quitDialog.open, s.quitDialog.quitApp)
	}
}
