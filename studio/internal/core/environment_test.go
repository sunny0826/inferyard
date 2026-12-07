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

func setupEnvTestService(t *testing.T, initialVer string, withWorkspace bool) (*Service, string, string, *atomic.Value) {
	t.Helper()
	withHubVersion(t, "0.20.0")
	origDelays, origWait := autoEnvRetryDelays, envDeviceWaitLimit
	autoEnvRetryDelays = []time.Duration{2 * time.Millisecond, 2 * time.Millisecond}
	envDeviceWaitLimit = 150 * time.Millisecond
	t.Cleanup(func() {
		autoEnvRetryDelays = origDelays
		envDeviceWaitLimit = origWait
	})

	root := t.TempDir()
	home := filepath.Join(root, "home")
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)

	binDir := filepath.Join(root, "bin")
	cliPath, uvPath := filepath.Join(binDir, cliBinaryName()), filepath.Join(binDir, uvBinaryName())
	if initialVer != "" {
		mustWriteFile(t, cliPath, []byte("fake-cli"), 0o755)
	}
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
			if currentVer.Load().(string) != "" {
				return cliPath, nil
			}
		}
		return "", errors.New("not found")
	}
	installStat = os.Stat

	wsDir := filepath.Join(root, "workspace")
	settingsPath := filepath.Join(root, "settings.json")
	user := UserSettings{}
	if initialVer != "" {
		user.InferyardPath = ptr(cliPath)
	}
	if withWorkspace {
		user.WorkspaceRoot = ptr(wsDir)
	}
	mustWriteJSON(t, settingsPath, user, 0o600)

	svc := newTestService(t, Options{
		SettingsPath:  settingsPath,
		HostStatePath: filepath.Join(root, "host.json"),
		Execute: func(_ context.Context, _ string, args ...string) (inferyard.Execution, error) {
			if slices.Contains(args, "--version") {
				v := currentVer.Load().(string)
				if v == "" {
					return inferyard.Execution{ExitCode: 1}, nil
				}
				return inferyard.Execution{Stdout: []byte("inferyard " + v + "\n")}, nil
			}
			if len(args) >= 3 && args[0] == "init" && args[1] == "--out" {
				outDir := args[2]
				mustWriteFile(t, filepath.Join(outDir, "preparation.json"), []byte(`{"kind":"community_init.v1","schema_version":3}`), 0o644)
				return inferyard.Execution{Stdout: []byte(`{"ok":true}`)}, nil
			}
			if len(args) >= 1 && args[0] == "device-check" {
				return inferyard.Execution{Stdout: []byte(`{"command":"device-check","status":"complete","completeness":"complete","details":{"kind":"device_preflight.v1","hardware":{"cpu":"Apple M4"},"models":[],"recommendation":{},"platform_capabilities":{}}}`)}, nil
			}
			if len(args) >= 2 && args[0] == "assets" && args[1] == "scan" {
				return inferyard.Execution{Stdout: []byte(`{"command":"assets scan","status":"scanned","completeness":"complete","details":{"definition":"` + inferyard.AssetScanDefinition + `","model_requests_sent":0,"roots":[],"models":[],"engines":[]}}`)}, nil
			}
			return inferyard.Execution{Stdout: []byte(`{"ok":true}`)}, nil
		},
	})
	return svc, binDir, wsDir, &currentVer
}

func stubUVEnvCmd(binDir string, onInstall func(context.Context) ([]byte, error)) *atomic.Int32 {
	var calls atomic.Int32
	installCommandOutput = func(ctx context.Context, _ string, args ...string) ([]byte, error) {
		if len(args) >= 1 && args[0] == "--version" {
			return []byte("uv " + uvRelease + "\n"), nil
		}
		if len(args) >= 2 && args[0] == "tool" && args[1] == "install" {
			calls.Add(1)
			return onInstall(ctx)
		}
		if len(args) >= 3 && args[0] == "tool" && args[1] == "dir" && args[2] == "--color" {
			return []byte(binDir + "\n"), nil
		}
		return []byte(""), nil
	}
	return &calls
}

func waitEnvPhase(t *testing.T, svc *Service, want EnvironmentPhase) EnvironmentState {
	t.Helper()
	var st EnvironmentState
	wait(t, func() bool {
		st = svc.EnvironmentStatus()
		return st.Phase == want
	})
	return st
}

func TestStartAutoEnvironmentSetupFullFirstRun(t *testing.T) {
	svc, binDir, _, currentVer := setupEnvTestService(t, "", false)
	cliPath := filepath.Join(binDir, cliBinaryName())
	installCalls := stubUVEnvCmd(binDir, func(context.Context) ([]byte, error) {
		mustWriteFile(t, cliPath, []byte("fake-cli"), 0o755)
		currentVer.Store("0.20.0")
		return []byte("installed inferyard==0.20.0\n"), nil
	})

	_, unsub, cursor := svc.Bus.Subscribe()
	defer unsub()

	svc.StartAutoEnvironmentSetup()
	st := waitEnvPhase(t, svc, EnvPhaseReady)

	if got := installCalls.Load(); got != 1 {
		t.Fatalf("expected 1 uv install call, got %d", got)
	}
	for _, step := range st.Steps {
		if step.Status != StepDone {
			t.Fatalf("expected all steps done, got %+v", st.Steps)
		}
	}
	r := svc.Readiness()
	if !isReadinessComplete(r) {
		t.Fatalf("expected full readiness after auto setup, got %+v", r)
	}

	events, _, _ := svc.Bus.After(cursor)
	var sawEnvState, sawReset bool
	for _, ev := range events {
		if ev.Type == "env.state" {
			sawEnvState = true
		}
		var payload map[string]string
		if ev.Type == "sync.reset" && json.Unmarshal(ev.Data, &payload) == nil && payload["reason"] == "environment_ready" {
			sawReset = true
		}
	}
	if !sawEnvState || !sawReset {
		t.Fatalf("expected env.state and sync.reset(environment_ready), sawEnv=%v sawReset=%v", sawEnvState, sawReset)
	}
}

func TestStartAutoEnvironmentSetupRetriesAndMarksFailedStep(t *testing.T) {
	svc, binDir, _, _ := setupEnvTestService(t, "0.0.1", true)
	installCalls := stubUVEnvCmd(binDir, func(context.Context) ([]byte, error) {
		return []byte("network timeout"), errors.New("exit status 1")
	})

	svc.StartAutoEnvironmentSetup()
	failed := waitEnvPhase(t, svc, EnvPhaseFailed)

	if got := installCalls.Load(); got != 3 {
		t.Fatalf("expected 3 attempts (initial + 2 retries), got %d", got)
	}
	if failed.Error == nil || failed.Error.Code != "cli_upgrade_failed" {
		t.Fatalf("expected cli_upgrade_failed, got %+v", failed)
	}
	if failed.Steps[0].Status != StepDone || failed.Steps[1].Status != StepFailed || failed.Steps[1].Error == nil {
		t.Fatalf("expected directories done and cli failed, got %+v", failed.Steps)
	}
}

func TestStartAutoEnvironmentSetupRecoversMidRetry(t *testing.T) {
	svc, binDir, _, currentVer := setupEnvTestService(t, "0.0.1", true)
	svc.mu.Lock()
	svc.device.LastError = &ApiError{Code: "cli_outdated", Message: "outdated"}
	svc.assets.AssetsError = &ApiError{Code: "cli_outdated", Message: "outdated"}
	svc.mu.Unlock()

	installCalls := stubUVEnvCmd(binDir, func(context.Context) ([]byte, error) {
		currentVer.Store("0.20.0")
		svc.clearProbeCache()
		return []byte("transient failure"), errors.New("exit status 1")
	})

	svc.StartAutoEnvironmentSetup()
	st := waitEnvPhase(t, svc, EnvPhaseReady)
	if st.Error != nil || installCalls.Load() != 1 {
		t.Fatalf("expected recovery after 1 call, st=%+v calls=%d", st, installCalls.Load())
	}
	wait(t, func() bool {
		svc.mu.Lock()
		defer svc.mu.Unlock()
		return !svc.device.Refreshing && !svc.assets.AssetsRefreshing
	})
	svc.mu.Lock()
	devErr, assetErr := svc.device.LastError, svc.assets.AssetsError
	svc.mu.Unlock()
	if devErr != nil || assetErr != nil {
		t.Fatalf("expected stale cli_outdated cleared, got dev=%+v assets=%+v", devErr, assetErr)
	}
}

func TestCancelEnvironmentSetupCancelsInFlightInstall(t *testing.T) {
	svc, binDir, _, _ := setupEnvTestService(t, "", true)
	started := make(chan struct{})
	stubUVEnvCmd(binDir, func(ctx context.Context) ([]byte, error) {
		close(started)
		<-ctx.Done()
		return nil, ctx.Err()
	})

	svc.StartEnvironmentSetup()
	<-started
	svc.envMu.Lock()
	envDone := svc.envDone
	svc.envMu.Unlock()
	st := svc.CancelEnvironmentSetup()
	if st.Phase != EnvPhaseCancelled {
		t.Fatalf("expected cancelled phase, got %+v", st)
	}
	if envDone != nil {
		select {
		case <-envDone:
		case <-time.After(3 * time.Second):
			t.Fatal("cancelled environment setup goroutine did not exit")
		}
	}
	if after := svc.EnvironmentStatus(); after.Phase != EnvPhaseCancelled {
		t.Fatalf("expected phase to remain cancelled after old goroutine exits, got %+v", after)
	}
}

func TestBoundPathsOutdatedEntersBoundBlockedAndRecovers(t *testing.T) {
	withHubVersion(t, "0.20.0")
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	cliPath := filepath.Join(root, cliBinaryName())
	mustWriteFile(t, cliPath, []byte("dev-cli"), 0o755)
	wsDir := filepath.Join(root, "ws")
	var currentVer atomic.Value
	currentVer.Store("0.0.1")

	svc := newTestService(t, Options{
		Paths: &BoundPaths{
			Source: "dev", CLI: cliPath, Workspace: wsDir,
			Results: filepath.Join(wsDir, "results"), Models: filepath.Join(wsDir, "models"),
			Engines: filepath.Join(wsDir, "engines"), Settings: filepath.Join(root, "settings.json"),
		},
		HostStatePath: filepath.Join(root, "host.json"),
		Execute: func(_ context.Context, _ string, args ...string) (inferyard.Execution, error) {
			if slices.Contains(args, "--version") {
				return inferyard.Execution{Stdout: []byte("inferyard " + currentVer.Load().(string) + "\n")}, nil
			}
			if len(args) >= 3 && args[0] == "init" && args[1] == "--out" {
				mustWriteFile(t, filepath.Join(args[2], "preparation.json"), []byte(`{"kind":"community_init.v1","schema_version":3}`), 0o644)
				return inferyard.Execution{Stdout: []byte(`{"ok":true}`)}, nil
			}
			return inferyard.Execution{Stdout: []byte(`{"schema_version":3}`)}, nil
		},
	})

	st, apiErr := svc.EnsureEnvironment(context.Background())
	if apiErr == nil || apiErr.Code != "cli_outdated" || st.Phase != EnvPhaseBoundBlocked {
		t.Fatalf("expected bound_blocked/cli_outdated, got st=%+v err=%+v", st, apiErr)
	}

	currentVer.Store("0.20.0")
	st, apiErr = svc.EnsureEnvironment(context.Background())
	if apiErr != nil || st.Phase != EnvPhaseReady {
		t.Fatalf("expected ready after bound CLI updated, got st=%+v err=%+v", st, apiErr)
	}
}

func TestUpdateSettingsRestartsFailedEnvironmentSetup(t *testing.T) {
	svc, binDir, _, currentVer := setupEnvTestService(t, "0.0.1", true)
	cliPath := filepath.Join(binDir, cliBinaryName())
	var failFirst atomic.Bool
	failFirst.Store(true)
	stubUVEnvCmd(binDir, func(context.Context) ([]byte, error) {
		if failFirst.Load() {
			return []byte("proxy required"), errors.New("exit status 1")
		}
		mustWriteFile(t, cliPath, []byte("fake-cli"), 0o755)
		currentVer.Store("0.20.0")
		return []byte("installed"), nil
	})

	svc.StartAutoEnvironmentSetup()
	waitEnvPhase(t, svc, EnvPhaseFailed)

	failFirst.Store(false)
	rawSource, _ := json.Marshal(DownloadSourceHuggingFace)
	_, apiErr := svc.UpdateSettings(map[string]json.RawMessage{"download_source": rawSource})
	mustAPI(t, apiErr)

	st := waitEnvPhase(t, svc, EnvPhaseReady)
	if st.Error != nil {
		t.Fatalf("expected ready after changing download_source, got %+v", st)
	}
}

func TestApplyInstallMirrorEnv(t *testing.T) {
	base := []string{"PATH=/usr/bin"}
	got := applyInstallMirrorEnv(base, DownloadSourceModelScope, "")
	if !slices.Contains(got, "UV_INDEX="+cnPyPIDefaultIndex) ||
		!slices.Contains(got, "UV_INDEX_STRATEGY=unsafe-first-match") ||
		slices.Contains(got, "UV_DEFAULT_INDEX="+cnPyPIDefaultIndex) {
		t.Fatalf("expected UV_INDEX CN mirror with unsafe-first-match fallback to PyPI, got %v", got)
	}
	withStrategy := append(slices.Clone(base), "UV_INDEX_STRATEGY=unsafe-best-match")
	gotWithStrategy := applyInstallMirrorEnv(withStrategy, DownloadSourceModelScope, "")
	if !slices.Contains(gotWithStrategy, "UV_INDEX="+cnPyPIDefaultIndex) ||
		!slices.Contains(gotWithStrategy, "UV_INDEX_STRATEGY=unsafe-best-match") ||
		slices.Contains(gotWithStrategy, "UV_INDEX_STRATEGY=unsafe-first-match") {
		t.Fatalf("expected explicit UV_INDEX_STRATEGY preserved, got %v", gotWithStrategy)
	}
	withEmpty := append(slices.Clone(base), "UV_INDEX=", "UV_INDEX_STRATEGY= ")
	gotWithEmpty := applyInstallMirrorEnv(withEmpty, DownloadSourceModelScope, "")
	if !slices.Contains(gotWithEmpty, "UV_INDEX="+cnPyPIDefaultIndex) ||
		!slices.Contains(gotWithEmpty, "UV_INDEX_STRATEGY=unsafe-first-match") ||
		slices.Contains(gotWithEmpty, "UV_INDEX=") ||
		slices.Contains(gotWithEmpty, "UV_INDEX_STRATEGY= ") {
		t.Fatalf("expected empty UV_INDEX/UV_INDEX_STRATEGY replaced cleanly, got %v", gotWithEmpty)
	}
	if withProxy := applyInstallMirrorEnv(base, DownloadSourceModelScope, "http://127.0.0.1:7890"); len(withProxy) != len(base) {
		t.Fatalf("expected no mirror override when explicit proxy set, got %v", withProxy)
	}
	if hf := applyInstallMirrorEnv(base, DownloadSourceHuggingFace, ""); len(hf) != len(base) {
		t.Fatalf("expected no mirror override for huggingface, got %v", hf)
	}
	for _, existing := range []string{
		"UV_DEFAULT_INDEX=https://custom.invalid/simple",
		"UV_INDEX=https://custom.invalid/simple",
		"UV_EXTRA_INDEX_URL=https://extra.invalid/simple",
	} {
		custom := append(slices.Clone(base), existing)
		if preserved := applyInstallMirrorEnv(custom, DownloadSourceModelScope, ""); len(preserved) != len(custom) {
			t.Fatalf("expected %s preserved, got %v", existing, preserved)
		}
	}
}
