package core

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"inferyard/studio/internal/inferyard"
)

func setupCLIUpgradeTestService(t *testing.T, initialVer string) (*Service, string, *atomic.Value) {
	t.Helper()
	origVersion := Version
	Version = "0.20.0"
	t.Cleanup(func() { Version = origVersion })

	origDelays := autoCLIUpgradeRetryDelays
	autoCLIUpgradeRetryDelays = []time.Duration{2 * time.Millisecond, 2 * time.Millisecond}
	t.Cleanup(func() { autoCLIUpgradeRetryDelays = origDelays })

	root := t.TempDir()
	binDir := filepath.Join(root, "bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}
	cliPath := filepath.Join(binDir, cliBinaryName())
	if err := os.WriteFile(cliPath, []byte("fake-cli"), 0o755); err != nil {
		t.Fatal(err)
	}
	uvPath := filepath.Join(binDir, uvBinaryName())
	if err := os.WriteFile(uvPath, []byte("fake-uv"), 0o755); err != nil {
		t.Fatal(err)
	}

	var currentVer atomic.Value
	currentVer.Store(initialVer)

	origLookPath := installLookPath
	origStat := installStat
	origCmd := installCommandOutput
	t.Cleanup(func() {
		installLookPath = origLookPath
		installStat = origStat
		installCommandOutput = origCmd
	})
	installLookPath = func(file string) (string, error) {
		switch file {
		case uvBinaryName():
			return uvPath, nil
		case cliBinaryName():
			return cliPath, nil
		default:
			return "", errors.New("not found")
		}
	}
	installStat = os.Stat

	settingsPath := filepath.Join(root, "settings.json")
	rawSettings, _ := json.Marshal(UserSettings{
		InferyardPath: ptr(cliPath),
	})
	if err := os.WriteFile(settingsPath, rawSettings, 0o600); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	svc, err := New(ctx, Options{
		SettingsPath:  settingsPath,
		HostStatePath: filepath.Join(root, "host.json"),
		Execute: func(_ context.Context, _ string, args ...string) (inferyard.Execution, error) {
			if slices.Contains(args, "--version") {
				return inferyard.Execution{ExitCode: 0, Stdout: []byte("inferyard " + currentVer.Load().(string) + "\n")}, nil
			}
			return inferyard.Execution{ExitCode: 0, Stdout: []byte(`{"ok":true}`)}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		c, done := context.WithTimeout(context.Background(), 5*time.Second)
		defer done()
		_ = svc.Shutdown(c)
	})
	return svc, binDir, &currentVer
}

func waitCLIUpgradeState(t *testing.T, svc *Service, wantState string, timeout time.Duration) CLIUpgradeState {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		st := svc.CLIUpgradeStatus()
		if st.State == wantState {
			return st
		}
		time.Sleep(5 * time.Millisecond)
	}
	st := svc.CLIUpgradeStatus()
	t.Fatalf("CLIUpgradeStatus did not reach %q (got %+v)", wantState, st)
	return st
}

// INV-UPD-01: Outdated CLI triggers automatic upgrade, updates probe to ok, and publishes sync.reset.
func TestStartAutoCLIUpgradeTriggersOnOutdatedAndPublishesReset(t *testing.T) {
	svc, binDir, currentVer := setupCLIUpgradeTestService(t, "0.0.1")

	var installCalls atomic.Int32
	installCommandOutput = func(_ context.Context, _ string, args ...string) ([]byte, error) {
		if len(args) >= 1 && args[0] == "--version" {
			return []byte("uv " + uvRelease + "\n"), nil
		}
		if len(args) >= 2 && args[0] == "tool" && args[1] == "install" {
			installCalls.Add(1)
			currentVer.Store("0.20.0")
			return []byte("installed inferyard==0.20.0\n"), nil
		}
		if len(args) >= 3 && args[0] == "tool" && args[1] == "dir" && args[2] == "--color" {
			return []byte(binDir + "\n"), nil
		}
		return []byte(""), nil
	}

	wake, unsub, cursor := svc.Bus.Subscribe()
	defer unsub()

	svc.StartAutoCLIUpgrade()
	waitCLIUpgradeState(t, svc, CLIUpgradeIdle, 5*time.Second)

	if got := installCalls.Load(); got != 1 {
		t.Fatalf("expected 1 uv tool install call, got %d", got)
	}
	if p := svc.probe(svc.userSettings()); p.Status != "ok" {
		t.Fatalf("expected CLI status ok after auto-upgrade, got %+v", p)
	}

	// Verify sync.reset (cli_upgraded) event was published to notify UI pages.
	_ = wake
	events, _, _ := svc.Bus.After(cursor)
	sawReset := false
	for _, ev := range events {
		if ev.Type == "sync.reset" && string(ev.Data) != "" && json.Valid(ev.Data) {
			var payload map[string]string
			if json.Unmarshal(ev.Data, &payload) == nil && payload["reason"] == "cli_upgraded" {
				sawReset = true
				break
			}
		}
	}
	if !sawReset {
		t.Fatalf("expected sync.reset(cli_upgraded) event on Bus, got %+v", events)
	}
}

// INV-UPD-01: Retryable auto-upgrade failure exhausts retries and surfaces CLIUpgradeFailed banner state.
func TestStartAutoCLIUpgradeRetriesAndSurfacesFailureBanner(t *testing.T) {
	svc, _, _ := setupCLIUpgradeTestService(t, "0.0.1")

	var installCalls atomic.Int32
	installCommandOutput = func(_ context.Context, _ string, args ...string) ([]byte, error) {
		if len(args) >= 1 && args[0] == "--version" {
			return []byte("uv " + uvRelease + "\n"), nil
		}
		if len(args) >= 2 && args[0] == "tool" && args[1] == "install" {
			installCalls.Add(1)
			return []byte("network timeout"), errors.New("exit status 1")
		}
		return []byte(""), nil
	}

	svc.StartAutoCLIUpgrade()
	failed := waitCLIUpgradeState(t, svc, CLIUpgradeFailed, 5*time.Second)

	if got := installCalls.Load(); got != 3 {
		t.Fatalf("expected 3 attempts (initial + 2 retries), got %d", got)
	}
	if failed.Error == nil || failed.Error.Code != "cli_upgrade_failed" {
		t.Fatalf("expected cli_upgrade_failed error surfaced, got %+v", failed)
	}
	if failed.TargetVersion != "0.20.0" {
		t.Fatalf("expected TargetVersion 0.20.0, got %q", failed.TargetVersion)
	}
}

// INV-UPD-01: Compatible CLI discovered right after a failed attempt aborts retries and clears stale cli_outdated errors.
func TestStartAutoCLIUpgradeRecoversWhenCLIBecomesCompatibleAfterAttempt(t *testing.T) {
	svc, _, currentVer := setupCLIUpgradeTestService(t, "0.0.1")
	svc.mu.Lock()
	svc.device.LastError = &ApiError{Code: "cli_outdated", Message: "outdated"}
	svc.assets.AssetsError = &ApiError{Code: "cli_outdated", Message: "outdated"}
	svc.mu.Unlock()

	var installCalls atomic.Int32
	installCommandOutput = func(_ context.Context, _ string, args ...string) ([]byte, error) {
		if len(args) >= 1 && args[0] == "--version" {
			return []byte("uv " + uvRelease + "\n"), nil
		}
		if len(args) >= 2 && args[0] == "tool" && args[1] == "install" {
			installCalls.Add(1)
			// Simulate external upgrade completing while install returned an error.
			currentVer.Store("0.20.0")
			svc.clearProbeCache()
			return []byte("transient failure"), errors.New("exit status 1")
		}
		return []byte(""), nil
	}

	svc.StartAutoCLIUpgrade()
	st := waitCLIUpgradeState(t, svc, CLIUpgradeIdle, 5*time.Second)
	if st.Error != nil {
		t.Fatalf("expected clean idle state after mid-retry recovery, got %+v", st)
	}
	if got := installCalls.Load(); got != 1 {
		t.Fatalf("expected retry loop to stop after compatible probe, got %d install calls", got)
	}
	svc.mu.Lock()
	devErr, assetErr := svc.device.LastError, svc.assets.AssetsError
	svc.mu.Unlock()
	if devErr != nil || assetErr != nil {
		t.Fatalf("expected stale cli_outdated errors cleared on recovery, got dev=%+v assets=%+v", devErr, assetErr)
	}
}

// INV-UPD-01: UpgradeCLI short-circuits without spawning uv when CLI is already compatible.
func TestUpgradeCLIShortCircuitsWhenAlreadyCompatible(t *testing.T) {
	svc, _, _ := setupCLIUpgradeTestService(t, "0.20.0")

	var installCalls atomic.Int32
	installCommandOutput = func(_ context.Context, _ string, args ...string) ([]byte, error) {
		installCalls.Add(1)
		return []byte(""), nil
	}

	path, apiErr := svc.UpgradeCLI(context.Background(), nil)
	if apiErr != nil || path == "" {
		t.Fatalf("UpgradeCLI when compatible: path=%q err=%+v", path, apiErr)
	}
	if got := installCalls.Load(); got != 0 {
		t.Fatalf("expected 0 uv calls when CLI already compatible, got %d", got)
	}
}
