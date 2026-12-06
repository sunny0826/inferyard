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
	withHubVersion(t, "0.20.0")
	origDelays := autoCLIUpgradeRetryDelays
	autoCLIUpgradeRetryDelays = []time.Duration{2 * time.Millisecond, 2 * time.Millisecond}
	t.Cleanup(func() { autoCLIUpgradeRetryDelays = origDelays })

	root := t.TempDir()
	binDir := filepath.Join(root, "bin")
	cliPath, uvPath := filepath.Join(binDir, cliBinaryName()), filepath.Join(binDir, uvBinaryName())
	mustWriteFile(t, cliPath, []byte("fake-cli"), 0o755)
	mustWriteFile(t, uvPath, []byte("fake-uv"), 0o755)

	var currentVer atomic.Value
	currentVer.Store(initialVer)

	origLookPath, origStat, origCmd := installLookPath, installStat, installCommandOutput
	t.Cleanup(func() { installLookPath, installStat, installCommandOutput = origLookPath, origStat, origCmd })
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
	mustWriteJSON(t, settingsPath, UserSettings{InferyardPath: ptr(cliPath)}, 0o600)

	svc := newTestService(t, Options{
		SettingsPath:  settingsPath,
		HostStatePath: filepath.Join(root, "host.json"),
		Execute: func(_ context.Context, _ string, args ...string) (inferyard.Execution, error) {
			if slices.Contains(args, "--version") {
				return inferyard.Execution{Stdout: []byte("inferyard " + currentVer.Load().(string) + "\n")}, nil
			}
			return inferyard.Execution{Stdout: []byte(`{"ok":true}`)}, nil
		},
	})
	return svc, binDir, &currentVer
}

func stubUVUpgradeCmd(binDir string, onInstall func() ([]byte, error)) *atomic.Int32 {
	var calls atomic.Int32
	installCommandOutput = func(_ context.Context, _ string, args ...string) ([]byte, error) {
		if len(args) >= 1 && args[0] == "--version" {
			return []byte("uv " + uvRelease + "\n"), nil
		}
		if len(args) >= 2 && args[0] == "tool" && args[1] == "install" {
			calls.Add(1)
			return onInstall()
		}
		if len(args) >= 3 && args[0] == "tool" && args[1] == "dir" && args[2] == "--color" {
			return []byte(binDir + "\n"), nil
		}
		return []byte(""), nil
	}
	return &calls
}

func waitCLIUpgradeState(t *testing.T, svc *Service, wantState string) CLIUpgradeState {
	t.Helper()
	var st CLIUpgradeState
	wait(t, func() bool {
		st = svc.CLIUpgradeStatus()
		return st.State == wantState
	})
	return st
}

func TestStartAutoCLIUpgradeTriggersOnOutdatedAndPublishesReset(t *testing.T) {
	svc, binDir, currentVer := setupCLIUpgradeTestService(t, "0.0.1")
	installCalls := stubUVUpgradeCmd(binDir, func() ([]byte, error) {
		currentVer.Store("0.20.0")
		return []byte("installed inferyard==0.20.0\n"), nil
	})

	_, unsub, cursor := svc.Bus.Subscribe()
	defer unsub()

	svc.StartAutoCLIUpgrade()
	waitCLIUpgradeState(t, svc, CLIUpgradeIdle)

	if got := installCalls.Load(); got != 1 {
		t.Fatalf("expected 1 uv tool install call, got %d", got)
	}
	if p := svc.probe(svc.userSettings()); p.Status != "ok" {
		t.Fatalf("expected CLI status ok after auto-upgrade, got %+v", p)
	}

	events, _, _ := svc.Bus.After(cursor)
	for _, ev := range events {
		var payload map[string]string
		if ev.Type == "sync.reset" && json.Unmarshal(ev.Data, &payload) == nil && payload["reason"] == "cli_upgraded" {
			return
		}
	}
	t.Fatalf("expected sync.reset(cli_upgraded) event on Bus, got %+v", events)
}

func TestStartAutoCLIUpgradeRetriesAndSurfacesFailureBanner(t *testing.T) {
	svc, binDir, _ := setupCLIUpgradeTestService(t, "0.0.1")
	installCalls := stubUVUpgradeCmd(binDir, func() ([]byte, error) {
		return []byte("network timeout"), errors.New("exit status 1")
	})

	svc.StartAutoCLIUpgrade()
	failed := waitCLIUpgradeState(t, svc, CLIUpgradeFailed)

	if got := installCalls.Load(); got != 3 {
		t.Fatalf("expected 3 attempts (initial + 2 retries), got %d", got)
	}
	if failed.Error == nil || failed.Error.Code != "cli_upgrade_failed" || failed.TargetVersion != "0.20.0" {
		t.Fatalf("expected cli_upgrade_failed for 0.20.0, got %+v", failed)
	}
}

func TestStartAutoCLIUpgradeRecoversWhenCLIBecomesCompatibleAfterAttempt(t *testing.T) {
	svc, binDir, currentVer := setupCLIUpgradeTestService(t, "0.0.1")
	svc.mu.Lock()
	svc.device.LastError = &ApiError{Code: "cli_outdated", Message: "outdated"}
	svc.assets.AssetsError = &ApiError{Code: "cli_outdated", Message: "outdated"}
	svc.mu.Unlock()

	installCalls := stubUVUpgradeCmd(binDir, func() ([]byte, error) {
		currentVer.Store("0.20.0")
		svc.clearProbeCache()
		return []byte("transient failure"), errors.New("exit status 1")
	})

	svc.StartAutoCLIUpgrade()
	if st := waitCLIUpgradeState(t, svc, CLIUpgradeIdle); st.Error != nil {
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

func TestUpgradeCLIShortCircuitsWhenAlreadyCompatible(t *testing.T) {
	svc, _, _ := setupCLIUpgradeTestService(t, "0.20.0")
	var installCalls atomic.Int32
	installCommandOutput = func(context.Context, string, ...string) ([]byte, error) {
		installCalls.Add(1)
		return nil, nil
	}

	path, apiErr := svc.UpgradeCLI(context.Background(), nil)
	if apiErr != nil || path == "" || installCalls.Load() != 0 {
		t.Fatalf("UpgradeCLI when compatible: path=%q err=%+v calls=%d", path, apiErr, installCalls.Load())
	}
}
