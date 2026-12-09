package pages

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"inferyard/studio/internal/core"
	"inferyard/studio/internal/inferyard"
	"inferyard/studio/internal/l10n"
)

func TestUpdatesHeadlessDialogLifecycleAndCLIOutdatedStrip(t *testing.T) {
	s := readyState("overview")
	rel := &core.UpdateRelease{
		Version:      "0.10.0",
		TagName:      "v0.10.0",
		ReleaseURL:   "https://github.com/sunny0826/inferyard/releases/tag/v0.10.0",
		AssetName:    "InferYard-Studio-0.10.0.dmg",
		AssetURL:     "https://github.com/sunny0826/inferyard/releases/download/v0.10.0/InferYard-Studio-0.10.0.dmg",
		ChecksumsURL: "https://github.com/sunny0826/inferyard/releases/download/v0.10.0/SHA256SUMS.txt",
	}
	s.updateDialogOpen = true
	s.updateState = core.UpdateState{
		State:          core.UpdateAvailable,
		CurrentVersion: "0.0.17",
		Release:        rel,
		CanSelfUpdate:  true,
	}
	failNext := false
	s.updateStartFn = func() {
		if failNext {
			failNext = false
			s.applyUpdateState(core.UpdateState{
				State:          core.UpdateError,
				CurrentVersion: "0.0.17",
				Release:        rel,
				CanSelfUpdate:  true,
				ErrorCode:      "checksum_mismatch",
				ErrorMessage:   "Installer SHA-256 verification failed.",
			})
			return
		}
		if s.updateState.State == core.UpdateError {
			s.applyUpdateState(core.UpdateState{
				State:          core.UpdateUpToDate,
				CurrentVersion: "0.10.0",
				Release:        rel,
			})
			s.updateDialogOpen = false
			return
		}
		s.applyUpdateState(core.UpdateState{
			State:           core.UpdateDownloading,
			CurrentVersion:  "0.0.17",
			Release:         rel,
			CanSelfUpdate:   true,
			DownloadedBytes: 8 << 20,
			TotalBytes:      ptr(int64(24 << 20)),
		})
	}
	s.updateCancelFn = func() core.UpdateState {
		return core.UpdateState{
			State:          core.UpdateAvailable,
			CurrentVersion: "0.0.17",
			Release:        rel,
			CanSelfUpdate:  true,
		}
	}

	tt := renderThemed(s.view, 1240, 2200)
	tt.Frame()
	settleMotion(tt)
	requireTexts(t, tt, "v0.0.17 → v0.10.0", l10n.TR("update.action.open_release"))

	// Download -> cancel -> return to UpdateAvailable.
	click(t, tt, l10n.TR("update.action.update_now"))
	tt.Frame()
	if s.updateState.State != core.UpdateDownloading || s.updateState.DownloadedBytes <= 0 {
		t.Fatalf("expected update downloading progress, got %+v", s.updateState)
	}
	click(t, tt, l10n.TR("common.action.cancel_download"))
	tt.Frame()
	if s.updateState.State != core.UpdateAvailable {
		t.Fatalf("expected cancel_download to return to UpdateAvailable, got %q", s.updateState.State)
	}

	// Checksum error -> retry -> UpdateUpToDate closes dialog.
	failNext = true
	click(t, tt, l10n.TR("update.action.update_now"))
	tt.Frame()
	if s.updateState.State != core.UpdateError || !tt.HasText("Installer SHA-256 verification failed.") {
		t.Fatalf("expected checksum error state, got %+v", s.updateState)
	}
	click(t, tt, l10n.TR("common.retry"))
	tt.Frame()
	if s.updateState.State != core.UpdateUpToDate || s.updateState.CurrentVersion != "0.10.0" || s.updateDialogOpen {
		t.Fatalf("expected retry to complete to v0.10.0: open=%v state=%+v", s.updateDialogOpen, s.updateState)
	}

	// Real environment setup UI click wiring: start -> fail -> retry -> running -> cancel -> resume -> ready.
	setTestCoreVersion(t, "0.0.46")
	cliPath := os.Args[0]
	wsDir := filepath.Join(t.TempDir(), "workspace")
	var initCalls atomic.Int32
	attempt2Started := make(chan struct{})
	svc, _ := newTestService(t, core.UserSettings{
		InferyardPath: &cliPath,
		WorkspaceRoot: &wsDir,
	}, func(ctx context.Context, _ string, args ...string) (inferyard.Execution, error) {
		if slices.Contains(args, "--version") {
			return inferyard.Execution{Stdout: []byte("inferyard 0.0.46\n")}, nil
		}
		if len(args) >= 3 && args[0] == "init" && args[1] == "--out" {
			switch initCalls.Add(1) {
			case 1:
				return inferyard.Execution{ExitCode: 1, Stderr: []byte("simulated init failure")}, nil
			case 2:
				close(attempt2Started)
				<-ctx.Done()
				return inferyard.Execution{}, ctx.Err()
			default:
				writeTestFile(t, filepath.Join(args[2], "preparation.json"), []byte(`{"kind":"community_init.v1","schema_version":3}`))
				return inferyard.Execution{Stdout: []byte(`{"ok":true}`)}, nil
			}
		}
		if len(args) >= 1 && args[0] == "device-check" {
			return inferyard.Execution{Stdout: []byte(`{"command":"device-check","status":"complete","completeness":"complete","details":{"kind":"device_preflight.v1","hardware":{"cpu":"Apple M4"},"models":[],"recommendation":{},"platform_capabilities":{}}}`)}, nil
		}
		return inferyard.Execution{Stdout: []byte(`{"command":"assets scan","status":"scanned","completeness":"complete","details":{"definition":"` + inferyard.AssetScanDefinition + `","model_requests_sent":0,"roots":[],"models":[],"engines":[]}}`)}, nil
	})

	waitEnvPhase := func(want core.EnvironmentPhase) core.EnvironmentState {
		t.Helper()
		deadline := time.Now().Add(4 * time.Second)
		for time.Now().Before(deadline) {
			st := svc.EnvironmentStatus()
			if st.Phase == want {
				return st
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatalf("timed out waiting for env phase %q, got %+v", want, svc.EnvironmentStatus())
		return core.EnvironmentState{}
	}

	s.service = svc
	s.selected, s.benchFlowOpen, s.serveSupported = "benchmarks", true, false
	s.ready = svc.Readiness()
	s.applyEnvironmentState(svc.EnvironmentStatus())
	tt.Frame()
	requireTexts(t, tt, l10n.TR("env.strip.idle_title"), l10n.TR("env.action.start_setup"))

	// Click Start Setup -> attempt 1 fails -> Retry button appears.
	click(t, tt, l10n.TR("env.action.start_setup"))
	s.applyEnvironmentState(waitEnvPhase(core.EnvPhaseFailed))
	tt.Frame()
	requireTexts(t, tt, l10n.TR("common.retry"))

	// Click Retry -> attempt 2 runs -> click Cancel -> EnvPhaseCancelled & Resume appears.
	click(t, tt, l10n.TR("common.retry"))
	select {
	case <-attempt2Started:
	case <-time.After(4 * time.Second):
		t.Fatal("timed out waiting for retry setup attempt to start")
	}
	s.applyEnvironmentState(waitEnvPhase(core.EnvPhaseRunning))
	tt.Frame()
	click(t, tt, l10n.TR("common.cancel"))
	if s.envState.Phase != core.EnvPhaseCancelled {
		t.Fatalf("expected EnvPhaseCancelled after cancel click, got %+v", s.envState)
	}
	tt.Frame()
	requireTexts(t, tt, l10n.TR("env.action.resume_setup"))

	// Click Resume Setup -> attempt 3 succeeds -> EnvPhaseReady hides strip.
	click(t, tt, l10n.TR("env.action.resume_setup"))
	s.applyEnvironmentState(waitEnvPhase(core.EnvPhaseReady))
	s.ready = svc.Readiness()
	tt.Frame()
	if s.envStripVisible() || initCalls.Load() != 3 {
		t.Fatalf("expected strip hidden after 3 setup attempts, visible=%v calls=%d", s.envStripVisible(), initCalls.Load())
	}
}

func TestNotificationsHeadlessCenterBellActionsAndClear(t *testing.T) {
	s := readyState("benchmarks")
	nc := s.notifications()
	nc.items, nc.nextID = nil, 0
	baseTime, hold := time.Date(2026, 10, 17, 0, 0, 0, 0, time.UTC), 10*time.Minute
	for _, n := range []studioNotification{
		{Key: "dl:polystrata-blocked:failed", Title: l10n.TR("desktop.notif.download.polystrata.failed.title"), Body: l10n.TRf("notif.download.polystrata.failed.body", "label", "PolyStrata · coder · IQ1_M"), Kind: stateDanger, CreatedAt: baseTime.Add(-4 * time.Minute), AutoDismissAfter: hold, NeedsDecision: true, Primary: &notificationAction{Label: l10n.TR("notif.action.view_and_retry"), OnClick: func() { s.navigateTo("engines", "") }}},
		{Key: "engine-updates:1", Title: l10n.TR("notif.engine_updates.available.title"), Body: l10n.TRf("notif.engine_updates.available.body", "count", 1, "engines", "llama.cpp (b11146)"), Kind: stateInfo, CreatedAt: baseTime.Add(-2 * time.Minute), AutoDismissAfter: hold, Primary: &notificationAction{Label: l10n.TR("notif.action.view_engines"), OnClick: func() { s.navigateTo("engines", "") }}},
		{Key: "report:rep-1", Title: l10n.TR("common.report_ready"), Body: l10n.TRf("notif.report_created.body_id", "id", "rep-1"), Kind: stateSuccess, CreatedAt: baseTime.Add(-30 * time.Second), AutoDismissAfter: hold, Primary: &notificationAction{Label: l10n.TR("common.action.view_report"), OnClick: func() { s.navigateTo("reports", "") }}},
		{Key: "run:run-1:done", Title: l10n.TRf("desktop.notif.run.done.title", "name", l10n.TRf("desktop.notif.run.name_bundle", "bundle", inferyard.DefaultBundleCore)), Body: l10n.TR("notif.run.done.body"), Kind: stateSuccess, CreatedAt: baseTime.Add(-8 * time.Minute), Primary: &notificationAction{Label: l10n.TR("notif.action.view_details"), OnClick: func() { s.navigateTo("benchmarks", "") }}},
	} {
		s.pushNotification(n)
	}
	nc.items[0].VisibleOnScreen = false
	nc.items = append(nc.items[1:], nc.items[0])

	tt := renderThemed(s.view, 1240, 2200)
	tt.Frame()
	settleMotion(tt)
	if len(nc.screenItems()) != 3 || len(nc.inboxItems()) != 4 || nc.unreadCount() != 4 {
		t.Fatalf("expected 3 screen and 4 unread inbox items: screen=%d inbox=%d unread=%d", len(nc.screenItems()), len(nc.inboxItems()), nc.unreadCount())
	}
	requireTexts(t, tt, l10n.TR("common.report_ready"))
	requireNoTexts(t, tt, l10n.TR("notif.run.done.body"))

	click(t, tt, l10n.TRf("notif.bell_unread", "count", 4))
	tt.Frame()
	settleMotion(tt)
	if !nc.bellOpen || !tt.HasText(l10n.TR("notif.run.done.body")) {
		t.Fatal("expected bell popover open with center-only item")
	}
	click(t, tt, l10n.TR("notif.action.view_and_retry"))
	tt.Frame()
	if nc.bellOpen || nc.unreadCount() != 3 || s.selected != "engines" {
		t.Fatalf("expected view_and_retry to open engines: bell=%v unread=%d page=%q", nc.bellOpen, nc.unreadCount(), s.selected)
	}
	click(t, tt, l10n.TR("common.report_ready"))
	tt.Frame()
	click(t, tt, l10n.TR("notif.clear_all"))
	tt.Frame()
	if len(nc.screenItems()) != 0 || nc.unreadCount() != 1 {
		t.Fatalf("expected clear_all to leave 1 center-only unread: screen=%d unread=%d", len(nc.screenItems()), nc.unreadCount())
	}
	click(t, tt, l10n.TRf("notif.bell_unread", "count", 1))
	tt.Frame()
	settleMotion(tt)
	click(t, tt, l10n.TR("notif.mark_all_read"))
	tt.Frame()
	if nc.unreadCount() != 0 || !tt.HasText(l10n.TR("notif.empty")) {
		t.Fatal("expected 0 unread and empty inbox")
	}
}
