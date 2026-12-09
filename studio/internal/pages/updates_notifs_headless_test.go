package pages

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"inferyard/studio/internal/core"
	"inferyard/studio/internal/inferyard"
	"inferyard/studio/internal/l10n"
)

func fakeUVExeName(base string) string {
	if runtime.GOOS == "windows" {
		return base + ".exe"
	}
	return base
}

func runFakeUVHelper(args []string) int {
	stateDir := os.Getenv("INFERYARD_TEST_FAKE_UV_STATE")
	if len(args) == 1 && args[0] == "--version" {
		fmt.Println("uv 99.0.0")
		return 0
	}
	if len(args) >= 2 && args[0] == "tool" && args[1] == "dir" {
		fmt.Println(filepath.Join(stateDir, "bin"))
		return 0
	}
	if len(args) >= 2 && args[0] == "tool" && args[1] == "install" {
		if !slices.Contains(args, "inferyard==0.0.46") {
			fmt.Fprintf(os.Stderr, "unexpected install target: %v\n", args)
			return 2
		}
		countPath := filepath.Join(stateDir, "install_count")
		raw, _ := os.ReadFile(countPath)
		n, _ := strconv.Atoi(strings.TrimSpace(string(raw)))
		n++
		if err := os.WriteFile(countPath, []byte(strconv.Itoa(n)), 0o600); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 2
		}
		switch n {
		case 1:
			fmt.Fprintln(os.Stderr, "simulated cli upgrade failure")
			return 1
		case 2:
			_ = os.WriteFile(filepath.Join(stateDir, "attempt2_started"), []byte("1"), 0o600)
			time.Sleep(30 * time.Second)
			return 1
		default:
			binDir := filepath.Join(stateDir, "bin")
			if err := os.MkdirAll(binDir, 0o755); err != nil {
				fmt.Fprintln(os.Stderr, err)
				return 2
			}
			cliPath := filepath.Join(binDir, fakeUVExeName("inferyard"))
			if err := os.WriteFile(cliPath, []byte("fake-upgraded-cli"), 0o755); err != nil {
				fmt.Fprintln(os.Stderr, err)
				return 2
			}
			return 0
		}
	}
	fmt.Fprintf(os.Stderr, "unexpected fake uv args: %v\n", args)
	return 2
}

func setupFakeUV(t *testing.T, stateDir string) {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	uvDir := filepath.Join(stateDir, "uvbin")
	if err := os.MkdirAll(uvDir, 0o755); err != nil {
		t.Fatal(err)
	}
	uvPath := filepath.Join(uvDir, fakeUVExeName("uv"))
	if err := os.Symlink(exe, uvPath); err != nil {
		data, readErr := os.ReadFile(exe)
		if readErr != nil {
			t.Fatal(readErr)
		}
		if writeErr := os.WriteFile(uvPath, data, 0o755); writeErr != nil {
			t.Fatal(writeErr)
		}
	}
	t.Setenv("INFERYARD_TEST_FAKE_UV", "1")
	t.Setenv("INFERYARD_TEST_FAKE_UV_STATE", stateDir)
	t.Setenv("PATH", uvDir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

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

	// Real outdated CLI upgrade UI click wiring:
	// outdated(0.0.12) -> start_setup -> cli_upgrade_failed(outdated) -> retry -> running -> cancel(outdated) -> resume -> upgraded(0.0.46) & ready.
	setTestCoreVersion(t, "0.0.46")
	stateDir := t.TempDir()
	setupFakeUV(t, stateDir)
	oldCLIPath := filepath.Join(stateDir, "old", fakeUVExeName("inferyard"))
	writeTestFile(t, oldCLIPath, []byte("fake-old-cli"))
	if err := os.Chmod(oldCLIPath, 0o755); err != nil {
		t.Fatal(err)
	}
	upgradedCLIPath := filepath.Join(stateDir, "bin", fakeUVExeName("inferyard"))
	wsDir := filepath.Join(stateDir, "workspace")
	svc, _ := newTestService(t, core.UserSettings{
		InferyardPath: &oldCLIPath,
		WorkspaceRoot: &wsDir,
	}, func(_ context.Context, bin string, args ...string) (inferyard.Execution, error) {
		if slices.Contains(args, "--version") {
			if filepath.Clean(bin) == filepath.Clean(upgradedCLIPath) {
				return inferyard.Execution{Stdout: []byte("inferyard 0.0.46\n")}, nil
			}
			return inferyard.Execution{Stdout: []byte("inferyard 0.0.12\n")}, nil
		}
		if len(args) >= 3 && args[0] == "init" && args[1] == "--out" {
			writeTestFile(t, filepath.Join(args[2], "preparation.json"), []byte(`{"kind":"community_init.v1","schema_version":3}`))
			return inferyard.Execution{Stdout: []byte(`{"ok":true}`)}, nil
		}
		if len(args) >= 1 && args[0] == "device-check" {
			return inferyard.Execution{Stdout: []byte(`{"command":"device-check","status":"complete","completeness":"complete","details":{"kind":"device_preflight.v1","hardware":{"cpu":"Apple M4"},"models":[],"recommendation":{},"platform_capabilities":{}}}`)}, nil
		}
		return inferyard.Execution{Stdout: []byte(`{"command":"assets scan","status":"scanned","completeness":"complete","details":{"definition":"` + inferyard.AssetScanDefinition + `","model_requests_sent":0,"roots":[],"models":[],"engines":[]}}`)}, nil
	})

	waitEnvPhase := func(want core.EnvironmentPhase) core.EnvironmentState {
		t.Helper()
		deadline := time.Now().Add(8 * time.Second)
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
	waitFile := func(path string) {
		t.Helper()
		deadline := time.Now().Add(8 * time.Second)
		for time.Now().Before(deadline) {
			if _, err := os.Stat(path); err == nil {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatalf("timed out waiting for file %q", path)
	}

	s.service = svc
	s.selected, s.benchFlowOpen, s.serveSupported = "benchmarks", true, false
	s.ready = svc.Readiness()
	if s.ready.CLI.Status != "outdated" {
		t.Fatalf("expected initial CLI status outdated, got %+v", s.ready.CLI)
	}
	s.applyEnvironmentState(svc.EnvironmentStatus())
	tt.Frame()
	requireTexts(t, tt, l10n.TR("env.strip.idle_title"), l10n.TR("env.action.start_setup"))

	// Click Start Setup -> attempt 1 hits installCLILocked and fails with cli_upgrade_failed; CLI stays outdated.
	click(t, tt, l10n.TR("env.action.start_setup"))
	failedSt := waitEnvPhase(core.EnvPhaseFailed)
	if failedSt.Error == nil || failedSt.Error.Code != "cli_upgrade_failed" {
		t.Fatalf("expected cli_upgrade_failed on attempt 1, got %+v", failedSt)
	}
	if r := svc.Readiness(); r.CLI.Status != "outdated" {
		t.Fatalf("expected CLI to remain outdated after failed upgrade, got %+v", r.CLI)
	}
	s.applyEnvironmentState(failedSt)
	tt.Frame()
	requireTexts(t, tt, l10n.TR("env.strip.failed_title"), l10n.TR("common.retry"))

	// Click Retry -> attempt 2 blocks in fake uv tool install -> click Cancel -> EnvPhaseCancelled & CLI still outdated.
	click(t, tt, l10n.TR("common.retry"))
	waitFile(filepath.Join(stateDir, "attempt2_started"))
	runningSt := waitEnvPhase(core.EnvPhaseRunning)
	if !runningSt.Cancelable {
		t.Fatalf("expected running upgrade state to be cancelable, got %+v", runningSt)
	}
	s.applyEnvironmentState(runningSt)
	tt.Frame()
	click(t, tt, l10n.TR("common.cancel"))
	if s.envState.Phase != core.EnvPhaseCancelled {
		t.Fatalf("expected EnvPhaseCancelled after cancel click, got %+v", s.envState)
	}
	if r := svc.Readiness(); r.CLI.Status != "outdated" {
		t.Fatalf("expected CLI to remain outdated after cancel, got %+v", r.CLI)
	}
	tt.Frame()
	requireTexts(t, tt, l10n.TR("env.strip.cancelled_title"), l10n.TR("env.action.resume_setup"))

	// Click Resume Setup -> attempt 3 installs upgraded CLI 0.0.46 -> EnvPhaseReady, CLI ok, strip hidden.
	click(t, tt, l10n.TR("env.action.resume_setup"))
	s.applyEnvironmentState(waitEnvPhase(core.EnvPhaseReady))
	s.ready = svc.Readiness()
	tt.Frame()
	if s.ready.CLI.Status != "ok" || s.ready.CLI.Version == nil || *s.ready.CLI.Version != "0.0.46" {
		t.Fatalf("expected upgraded CLI 0.0.46 ok after resume, got %+v", s.ready.CLI)
	}
	if s.ready.CLI.Path == nil || filepath.Clean(*s.ready.CLI.Path) != filepath.Clean(upgradedCLIPath) {
		t.Fatalf("expected persisted CLI path %q, got %+v", upgradedCLIPath, s.ready.CLI.Path)
	}
	rawCount, err := os.ReadFile(filepath.Join(stateDir, "install_count"))
	if err != nil || strings.TrimSpace(string(rawCount)) != "3" {
		t.Fatalf("expected 3 uv tool install attempts, got %q (err=%v)", string(rawCount), err)
	}
	if s.envStripVisible() {
		t.Fatal("expected env strip hidden after CLI upgrade recovery")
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
