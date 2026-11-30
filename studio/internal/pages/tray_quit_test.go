package pages

import (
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
