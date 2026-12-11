package core

import (
	"context"
	"encoding/json"
	"errors"
	"inferyard/internal/embedded"
	"inferyard/internal/provisioning"
	"path/filepath"
	"slices"
	"sync/atomic"
	"testing"
	"time"
)

func setupEnvTestService(t *testing.T, withWorkspace bool) (*Service, string) {
	t.Helper()
	withHubVersion(t, "0.20.0")
	origWait := envDeviceWaitLimit
	envDeviceWaitLimit = 150 * time.Millisecond
	t.Cleanup(func() { envDeviceWaitLimit = origWait })

	root := t.TempDir()
	home := filepath.Join(root, "home")
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)

	wsDir := filepath.Join(root, "workspace")
	settingsPath := filepath.Join(root, "settings.json")
	user := UserSettings{}
	if withWorkspace {
		user.WorkspaceRoot = ptr(wsDir)
	}
	mustWriteJSON(t, settingsPath, user, 0o600)

	svc := newTestService(t, Options{
		SettingsPath:  settingsPath,
		HostStatePath: filepath.Join(root, "host.json"),
	})
	return svc, wsDir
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

func TestBuiltinCLIProbeAndLegacySettingsIgnored(t *testing.T) {
	withHubVersion(t, "dev")
	p := builtinCLIProbe()
	if p.Status != "ok" || p.Source != "builtin" || str(p.Version) != embedded.ToolVersion() {
		t.Fatalf("builtinCLIProbe(dev) = %+v, want ok/builtin/%q", p, embedded.ToolVersion())
	}

	withHubVersion(t, "v0.25.1")
	p = builtinCLIProbe()
	if p.Status != "ok" || p.Source != "builtin" || str(p.Version) != "0.25.1" {
		t.Fatalf("builtinCLIProbe(v0.25.1) = %+v, want ok/builtin/0.25.1", p)
	}

	dir := t.TempDir()
	settingsPath := filepath.Join(dir, "settings.json")
	mustWriteFile(t, settingsPath, []byte(`{"inferyard_path":"/legacy/inferyard","theme":"dark"}`), 0o600)
	svc := newTestService(t, Options{SettingsPath: settingsPath, HostStatePath: filepath.Join(dir, "host.json")})
	if st := svc.Settings(); st.Settings.Theme != "dark" || st.Effective.InferyardStatus != "ok" || str(st.Effective.InferyardVersion) != "0.25.1" {
		t.Fatalf("unexpected settings after loading legacy inferyard_path: %+v", st)
	}
	if local := svc.localNodeRecord(); local.CLIVersion != "0.25.1" {
		t.Fatalf("expected local node CLIVersion=0.25.1, got %q", local.CLIVersion)
	}
	rawCLI, _ := json.Marshal("/tmp/inferyard")
	if _, apiErr := svc.UpdateSettings(map[string]json.RawMessage{"inferyard_path": rawCLI}); apiErr == nil || apiErr.Code != "invalid_request" {
		t.Fatalf("expected invalid_request for removed inferyard_path setting, got %+v", apiErr)
	}
}

func TestStartAutoEnvironmentSetupFullFirstRun(t *testing.T) {
	svc, _ := setupEnvTestService(t, false)

	_, unsub, cursor := svc.Bus.Subscribe()
	defer unsub()

	svc.StartAutoEnvironmentSetup()
	st := waitEnvPhase(t, svc, EnvPhaseReady)

	if len(st.Steps) != 3 || st.Steps[0].ID != StepDirectories || st.Steps[1].ID != StepWorkspace || st.Steps[2].ID != StepDeviceScan {
		t.Fatalf("expected 3 clean setup steps, got %+v", st.Steps)
	}
	for _, step := range st.Steps {
		if step.Status != StepDone {
			t.Fatalf("expected all steps done, got %+v", st.Steps)
		}
	}
	r := svc.Readiness()
	if !isReadinessComplete(r) || r.CLI.Status != "ok" || r.CLI.Source != "builtin" {
		t.Fatalf("expected full built-in readiness after auto setup, got %+v", r)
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

func TestStartAutoEnvironmentSetupMarksFailedWorkspaceAndRestartsOnSettingsChange(t *testing.T) {
	svc, _ := setupEnvTestService(t, true)
	var failInit atomic.Bool
	failInit.Store(true)
	origInit := initWorkspace
	t.Cleanup(SetTestInitWorkspace(func(ctx context.Context, opts provisioning.InitWorkspaceOptions) (map[string]any, error) {
		if failInit.Load() {
			return nil, errors.New("disk permission denied")
		}
		return origInit(ctx, opts)
	}))

	svc.StartAutoEnvironmentSetup()
	failed := waitEnvPhase(t, svc, EnvPhaseFailed)
	if failed.Error == nil || failed.Steps[0].Status != StepDone || failed.Steps[1].Status != StepFailed || failed.Steps[1].Error == nil {
		t.Fatalf("expected directories done and workspace failed, got %+v", failed)
	}

	failInit.Store(false)
	rawSource, _ := json.Marshal(DownloadSourceHuggingFace)
	_, apiErr := svc.UpdateSettings(map[string]json.RawMessage{"download_source": rawSource})
	mustAPI(t, apiErr)

	st := waitEnvPhase(t, svc, EnvPhaseReady)
	if st.Error != nil {
		t.Fatalf("expected ready after settings change restart, got %+v", st)
	}
}

func TestCancelEnvironmentSetupCancelsInFlightWorkspaceInit(t *testing.T) {
	svc, _ := setupEnvTestService(t, true)
	started := make(chan struct{})
	t.Cleanup(SetTestInitWorkspace(func(ctx context.Context, _ provisioning.InitWorkspaceOptions) (map[string]any, error) {
		close(started)
		<-ctx.Done()
		return nil, ctx.Err()
	}))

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

func TestBoundPathsEnsureEnvironmentReachesReady(t *testing.T) {
	withHubVersion(t, "0.20.0")
	root, err := filepath.EvalSymlinks(t.TempDir())
	must(t, err)
	wsDir := filepath.Join(root, "ws")

	svc := newTestService(t, Options{
		Paths: &BoundPaths{
			Source: "dev", Workspace: wsDir,
			Results: filepath.Join(wsDir, "results"), Models: filepath.Join(wsDir, "models"),
			Engines: filepath.Join(wsDir, "engines"), Settings: filepath.Join(root, "settings.json"),
		},
		HostStatePath: filepath.Join(root, "host.json"),
	})

	st, apiErr := svc.EnsureEnvironment(context.Background())
	if apiErr != nil || st.Phase != EnvPhaseReady {
		t.Fatalf("expected ready for bound paths with built-in CLI, got st=%+v err=%+v", st, apiErr)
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
