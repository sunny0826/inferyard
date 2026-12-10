package core

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"inferyard/internal/platforms"
)

func TestEnvSetupRefusesNonEmptyDirWithoutCreatingSubdirs(t *testing.T) {
	svc, _, _, _ := setupEnvTestService(t, "0.20.0", false)
	dirtyDir := filepath.Join(t.TempDir(), "existing-project")
	mustWriteFile(t, filepath.Join(dirtyDir, "README.md"), []byte("user project"), 0o644)

	rawWS, _ := json.Marshal(dirtyDir)
	_, apiErr := svc.UpdateSettings(map[string]json.RawMessage{"workspace_root": rawWS})
	mustAPI(t, apiErr)

	st, err := svc.EnsureEnvironment(context.Background())
	if err == nil || err.Code != "conflict" || err.Details["reason"] != "output_exists" || st.Phase != EnvPhaseFailed {
		t.Fatalf("expected conflict/output_exists failure, got st=%+v err=%+v", st, err)
	}
	for _, sub := range []string{"results", "models", "engines"} {
		if _, statErr := os.Stat(filepath.Join(dirtyDir, sub)); !os.IsNotExist(statErr) {
			t.Fatalf("unexpected subdir %q created inside non-empty user dir", sub)
		}
	}
}

func TestEnvSetupSwitchBetweenReadyWorkspacesUpdatesSummary(t *testing.T) {
	blockDevice := make(chan struct{})
	restoreDevice := SetTestInspectDevice(func(ctx context.Context, _ platforms.InspectDeviceOptions) (*platforms.DeviceCheckExecution, error) {
		select {
		case <-blockDevice:
			return &platforms.DeviceCheckExecution{
				ExitCode: 0, Status: "inspected", Completeness: "complete",
				Details: map[string]any{"kind": platforms.PreflightKind, "hardware": map[string]any{"cpu": "Apple M4"}, "models": []any{}, "recommendation": map[string]any{}, "platform_capabilities": map[string]any{}},
			}, nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	})
	t.Cleanup(restoreDevice)
	svc, _, wsA, _ := setupEnvTestService(t, "0.20.0", true)
	t.Cleanup(func() { close(blockDevice) })
	wsB := filepath.Join(t.TempDir(), "workspace-b")
	for _, ws := range []string{wsA, wsB} {
		for _, sub := range []string{"results", "models", "engines", "reports"} {
			if err := os.MkdirAll(filepath.Join(ws, sub), 0o700); err != nil {
				t.Fatal(err)
			}
		}
		mustWriteFile(t, filepath.Join(ws, "preparation.json"), []byte(`{"kind":"community_init.v1","schema_version":3}`), 0o644)
	}

	svc.StartAutoEnvironmentSetup()
	stA := waitEnvPhase(t, svc, EnvPhaseReady)
	if stA.Steps[0].Summary != wsA {
		t.Fatalf("expected summary %q, got %+v", wsA, stA.Steps[0])
	}

	_, unsub, cursor := svc.Bus.Subscribe()
	defer unsub()

	rawB, _ := json.Marshal(wsB)
	_, apiErr := svc.UpdateSettings(map[string]json.RawMessage{"workspace_root": rawB})
	mustAPI(t, apiErr)

	stB := svc.EnvironmentStatus()
	if stB.Phase != EnvPhaseReady || stB.Steps[0].Summary != wsB {
		t.Fatalf("expected updated ready summary %q, got %+v", wsB, stB)
	}
	if stB.Steps[3].Status == StepDone {
		t.Fatalf("expected device_scan not falsely marked done before device snapshot exists, got %+v", stB.Steps[3])
	}
	events, _, _ := svc.Bus.After(cursor)
	var sawEnv bool
	for _, ev := range events {
		if ev.Type == "env.state" {
			sawEnv = true
			break
		}
	}
	if !sawEnv {
		t.Fatalf("expected env.state event when switching ready workspaces")
	}
}

func TestEnsureEnvironmentWaitsWithoutCancellingAutoSetup(t *testing.T) {
	svc, binDir, _, currentVer := setupEnvTestService(t, "", true)
	cliPath := filepath.Join(binDir, cliBinaryName())
	started := make(chan struct{})
	release := make(chan struct{})
	calls := stubUVEnvCmd(binDir, func(ctx context.Context) ([]byte, error) {
		close(started)
		select {
		case <-release:
			mustWriteFile(t, cliPath, []byte("fake-cli"), 0o755)
			currentVer.Store("0.20.0")
			return []byte("installed"), nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	})

	svc.StartAutoEnvironmentSetup()
	<-started

	shortCtx, cancelShort := context.WithCancel(context.Background())
	cancelShort()
	if _, err := svc.EnsureEnvironment(shortCtx); err == nil || err.Code != "cancelled" {
		t.Fatalf("expected caller cancel to return cancelled, got %+v", err)
	}
	if st := svc.EnvironmentStatus(); st.Phase != EnvPhaseRunning {
		t.Fatalf("caller cancel must not abort background auto setup, got %+v", st)
	}

	doneCh := make(chan EnvironmentState, 1)
	go func() {
		st, err := svc.EnsureEnvironment(context.Background())
		if err != nil {
			t.Errorf("EnsureEnvironment wait failed: %+v", err)
		}
		doneCh <- st
	}()
	close(release)

	got := <-doneCh
	if got.Phase != EnvPhaseReady || calls.Load() != 1 {
		t.Fatalf("expected shared single uv install to finish ready, phase=%s calls=%d", got.Phase, calls.Load())
	}
}

func TestEnvStepDeviceScanFailureWithPriorSnapshotMarksSkipped(t *testing.T) {
	var failDevice atomic.Bool
	restoreDevice := SetTestInspectDevice(func(_ context.Context, _ platforms.InspectDeviceOptions) (*platforms.DeviceCheckExecution, error) {
		if failDevice.Load() {
			return nil, errors.New("sensor error")
		}
		return &platforms.DeviceCheckExecution{
			ExitCode: 0, Status: "inspected", Completeness: "complete",
			Details: map[string]any{"kind": platforms.PreflightKind, "hardware": map[string]any{"cpu": "Apple M4"}, "models": []any{}, "recommendation": map[string]any{}, "platform_capabilities": map[string]any{}},
		}, nil
	})
	t.Cleanup(restoreDevice)
	svc, _, ws, _ := setupEnvTestService(t, "0.20.0", true)
	for _, sub := range []string{"results", "models", "engines", "reports"} {
		if err := os.MkdirAll(filepath.Join(ws, sub), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	mustWriteFile(t, filepath.Join(ws, "preparation.json"), []byte(`{"kind":"community_init.v1","schema_version":3}`), 0o644)

	st1, err := svc.EnsureEnvironment(context.Background())
	mustAPI(t, err)
	if st1.Steps[3].Status != StepDone {
		t.Fatalf("expected initial device_scan done, got %+v", st1.Steps[3])
	}

	failDevice.Store(true)
	st2, err := svc.EnsureEnvironment(context.Background())
	mustAPI(t, err)
	if st2.Phase != EnvPhaseReady || st2.Steps[3].Status != StepSkipped {
		t.Fatalf("expected failed rescan with prior snapshot to mark device_scan skipped, got phase=%s step=%+v", st2.Phase, st2.Steps[3])
	}
}

func TestEnsureEnvironmentReplacedBySettingsChangeReturnsCancelled(t *testing.T) {
	svc, binDir, _, currentVer := setupEnvTestService(t, "", true)
	cliPath := filepath.Join(binDir, cliBinaryName())
	started1 := make(chan struct{})
	started2 := make(chan struct{})
	release2 := make(chan struct{})
	var closeRelease2 sync.Once
	releaseSecond := func() { closeRelease2.Do(func() { close(release2) }) }
	t.Cleanup(releaseSecond)

	var attempt atomic.Int32
	stubUVEnvCmd(binDir, func(ctx context.Context) ([]byte, error) {
		if attempt.Add(1) == 1 {
			close(started1)
			<-ctx.Done()
			return nil, ctx.Err()
		}
		close(started2)
		select {
		case <-release2:
			mustWriteFile(t, cliPath, []byte("fake-cli"), 0o755)
			currentVer.Store("0.20.0")
			return []byte("installed"), nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	})

	svc.StartAutoEnvironmentSetup()
	<-started1

	waiting := make(chan struct{})
	var waitOnce sync.Once
	svc.envMu.Lock()
	svc.envWaitHook = func(uint64) { waitOnce.Do(func() { close(waiting) }) }
	svc.envMu.Unlock()
	t.Cleanup(func() {
		svc.envMu.Lock()
		svc.envWaitHook = nil
		svc.envMu.Unlock()
	})

	waitErrCh := make(chan *ApiError, 1)
	go func() {
		_, err := svc.EnsureEnvironment(context.Background())
		waitErrCh <- err
	}()
	select {
	case <-waiting:
	case <-time.After(3 * time.Second):
		t.Fatal("EnsureEnvironment did not attach to initial auto setup run")
	}

	rawSource, _ := json.Marshal(DownloadSourceHuggingFace)
	_, apiErr := svc.UpdateSettings(map[string]json.RawMessage{"download_source": rawSource})
	mustAPI(t, apiErr)
	select {
	case <-started2:
	case <-time.After(3 * time.Second):
		t.Fatal("replacement environment setup did not start")
	}

	select {
	case waitErr := <-waitErrCh:
		if waitErr == nil || waitErr.Code != "cancelled" {
			t.Fatalf("expected replaced waiter to receive cancelled instead of internal_error, got %+v", waitErr)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for replaced EnsureEnvironment waiter")
	}
	releaseSecond()
	waitEnvPhase(t, svc, EnvPhaseReady)
}
