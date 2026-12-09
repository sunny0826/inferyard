package remotenode

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"inferyard/studio/internal/core/proctree"
	"inferyard/studio/internal/remote"
)

func TestNodeCLIUpgradeRejectsActiveJob(t *testing.T) {
	h := startPairedHubHarness(t)
	var fetchCalled atomic.Bool
	agent, err := NewAgent(AgentOptions{
		StateDir:      h.stateDir,
		CLIVersion:    "0.0.45",
		UpgradeSkipUV: true,
		UpgradeFetcher: func(_ context.Context, _, _ string) ([]byte, error) {
			fetchCalled.Store(true)
			return nil, errors.New("should not fetch")
		},
	})
	if err != nil {
		t.Fatalf("NewAgent: %v", err)
	}
	jobDir := filepath.Join(h.stateDir, "jobs", "job-active-1")
	if err := os.MkdirAll(jobDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := writeAtomicPrivateJSON(filepath.Join(jobDir, "job.json"), map[string]any{
		"job_id": "job-active-1",
		"state":  "running",
	}); err != nil {
		t.Fatal(err)
	}

	raw, _ := json.Marshal(map[string]any{"version": "0.0.46"})
	_, rpcErr := agent.handleNodeCLIUpgrade(context.Background(), raw)
	if rpcErr == nil || rpcErr.Code != "run_active" {
		t.Fatalf("expected run_active, got %+v", rpcErr)
	}
	if fetchCalled.Load() {
		t.Fatal("fetcher must not be called when a job is active")
	}
}

func TestNodeCLIUpgradeRejectsConcurrentUpgrade(t *testing.T) {
	h := startPairedHubHarness(t)
	fetchStarted := make(chan struct{}, 1)
	releaseFetch := make(chan struct{})

	agent, err := NewAgent(AgentOptions{
		StateDir:      h.stateDir,
		CLIVersion:    "0.0.45",
		UpgradeSkipUV: true,
		UpgradeFetcher: func(_ context.Context, _, _ string) ([]byte, error) {
			select {
			case fetchStarted <- struct{}{}:
			default:
			}
			<-releaseFetch
			return nil, errors.New("simulated network failure")
		},
	})
	if err != nil {
		t.Fatalf("NewAgent: %v", err)
	}

	raw, _ := json.Marshal(map[string]any{"version": "0.0.46"})
	firstErrCh := make(chan *remote.RPCError, 1)
	go func() {
		_, rpcErr := agent.handleNodeCLIUpgrade(context.Background(), raw)
		firstErrCh <- rpcErr
	}()

	select {
	case <-fetchStarted:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for first upgrade fetch to start")
	}

	_, secondErr := agent.handleNodeCLIUpgrade(context.Background(), raw)
	if secondErr == nil || secondErr.Code != "upgrade_in_progress" {
		t.Fatalf("expected upgrade_in_progress on concurrent call, got %+v", secondErr)
	}

	close(releaseFetch)
	firstErr := <-firstErrCh
	if firstErr == nil || firstErr.Code != "cli_upgrade_failed" {
		t.Fatalf("expected cli_upgrade_failed from first upgrade, got %+v", firstErr)
	}
	if agent.isUpgrading() {
		t.Fatal("upgrading guard must be cleared after failed upgrade")
	}
}

func TestNodeCLIUpgradeBlocksConcurrentJobStartAndMutatingRPCs(t *testing.T) {
	h := startPairedHubHarness(t)
	fetchStarted := make(chan struct{}, 1)
	releaseFetch := make(chan struct{})

	agent, err := NewAgent(AgentOptions{
		StateDir:      h.stateDir,
		CLIVersion:    "0.0.45",
		UpgradeSkipUV: true,
		UpgradeFetcher: func(_ context.Context, _, _ string) ([]byte, error) {
			select {
			case fetchStarted <- struct{}{}:
			default:
			}
			<-releaseFetch
			return nil, errors.New("blocked upgrade aborted")
		},
	})
	if err != nil {
		t.Fatalf("NewAgent: %v", err)
	}

	rawUpgrade, _ := json.Marshal(map[string]any{"version": "1.2.4"})
	upgradeDone := make(chan *remote.RPCError, 1)
	go func() {
		_, rpcErr := agent.handleNodeCLIUpgrade(context.Background(), rawUpgrade)
		upgradeDone <- rpcErr
	}()

	select {
	case <-fetchStarted:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for upgrade download to start")
	}

	ctx := context.Background()
	emptyObj := json.RawMessage(`{}`)
	if _, rpcErr := agent.handleJobStart(ctx, emptyObj); rpcErr == nil || rpcErr.Code != "upgrade_in_progress" {
		t.Fatalf("concurrent job.start = %+v, want upgrade_in_progress", rpcErr)
	}
	if entries, readErr := os.ReadDir(filepath.Join(h.stateDir, "jobs")); readErr == nil && len(entries) != 0 {
		t.Fatalf("job.start during upgrade must create zero job dirs, found %v", entries)
	}
	for _, tc := range []struct {
		name string
		call func() *remote.RPCError
	}{
		{"node.download.start", func() *remote.RPCError { _, e := agent.handleDownloadStart(emptyObj); return e }},
		{"service.start", func() *remote.RPCError { _, e := agent.handleServiceStart(ctx, emptyObj); return e }},
		{"node.asset.delete", func() *remote.RPCError { _, e := agent.handleAssetDelete(emptyObj); return e }},
		{"workspace.clean", func() *remote.RPCError { _, e := agent.handleWorkspaceClean(emptyObj); return e }},
		{"node.workspace.set", func() *remote.RPCError { _, e := agent.handleWorkspaceSet(emptyObj); return e }},
	} {
		if rpcErr := tc.call(); rpcErr == nil || rpcErr.Code != "upgrade_in_progress" {
			t.Fatalf("%s during upgrade = %+v, want upgrade_in_progress", tc.name, rpcErr)
		}
	}

	close(releaseFetch)
	if firstErr := <-upgradeDone; firstErr == nil || firstErr.Code != "cli_upgrade_failed" {
		t.Fatalf("expected cli_upgrade_failed after aborting fetch, got %+v", firstErr)
	}

	// Reverse direction: upgrade must be rejected while job.start is mid-prepare.
	if rpcErr := agent.beginJobStart(); rpcErr != nil {
		t.Fatalf("beginJobStart after upgrade settled: %+v", rpcErr)
	}
	if _, rpcErr := agent.handleNodeCLIUpgrade(ctx, rawUpgrade); rpcErr == nil || rpcErr.Code != "run_active" {
		t.Fatalf("upgrade while job preparing = %+v, want run_active", rpcErr)
	}
	agent.endJobStart()
}

func TestNodeCLIUpgradeRejectsNonUVToolPython(t *testing.T) {
	h := startPairedHubHarness(t)
	standaloneVenv := filepath.Join(t.TempDir(), "standalone-venv")
	fakePy := venvPythonPaths(standaloneVenv)[0]
	if err := os.MkdirAll(filepath.Dir(fakePy), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(fakePy, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("UV_TOOL_DIR", t.TempDir())
	t.Setenv(StateDirEnvVar, "")

	var fetchCalled atomic.Bool
	agent, err := NewAgent(AgentOptions{
		StateDir:         h.stateDir,
		CLIVersion:       "0.0.46",
		PythonExecutable: fakePy,
		UpgradeSkipUV:    false,
		UpgradeFetcher: func(_ context.Context, _, _ string) ([]byte, error) {
			fetchCalled.Store(true)
			return nil, errors.New("must not fetch for non-uv python")
		},
	})
	if err != nil {
		t.Fatalf("NewAgent: %v", err)
	}

	raw, _ := json.Marshal(map[string]any{"version": "1.2.4"})
	_, rpcErr := agent.handleNodeCLIUpgrade(context.Background(), raw)
	if rpcErr == nil || rpcErr.Code != "cli_upgrade_unsupported" {
		t.Fatalf("expected cli_upgrade_unsupported, got %+v", rpcErr)
	}
	if fetchCalled.Load() {
		t.Fatal("fetcher must not be called when Python is not managed by uv tool")
	}
	if _, statErr := os.Lstat(filepath.Join(h.stateDir, "runtime")); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("runtime dir must not be created on unsupported upgrade, statErr=%v", statErr)
	}
	wantStateDir := resolvePathLikePython(h.stateDir)
	if rpcErr.Details["state_dir"] != wantStateDir || rpcErr.Details["default_state_dir"] != false {
		t.Fatalf("unexpected custom state_dir details: %+v (want state_dir=%q default=false)", rpcErr.Details, wantStateDir)
	}

	t.Setenv(StateDirEnvVar, h.stateDir)
	_, rpcErrDefault := agent.handleNodeCLIUpgrade(context.Background(), raw)
	if rpcErrDefault == nil || rpcErrDefault.Code != "cli_upgrade_unsupported" || rpcErrDefault.Details["default_state_dir"] != true {
		t.Fatalf("expected default_state_dir=true when stateDir matches default, got %+v", rpcErrDefault)
	}
}

func fakeUpgradeExecBytes(t *testing.T) []byte {
	t.Helper()
	if runtime.GOOS != "windows" {
		return []byte("#!/bin/sh\nsleep 30\n")
	}
	t.Setenv(sleepHelperEnv, "1")
	data, err := os.ReadFile(os.Args[0])
	if err != nil {
		t.Fatalf("read test executable for windows upgrade helper: %v", err)
	}
	return data
}

func TestNodeCLIUpgradeLaunchAgentHandoffOnSupersede(t *testing.T) {
	h := startPairedHubHarness(t)
	plistPath := filepath.Join(t.TempDir(), "io.inferyard.agent.plist")
	if err := os.WriteFile(plistPath, []byte("<plist version=\"1.0\"><dict/></plist>\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := writeAtomicPrivateJSON(filepath.Join(h.stateDir, "autostart.json"), map[string]any{
		"mode": "launch_agent",
		"path": plistPath,
	}); err != nil {
		t.Fatal(err)
	}

	const targetVer = "1.2.4"
	asset := officialInferyarddAssetName(targetVer, runtime.GOOS, runtime.GOARCH)
	sumsURL, binURL := officialInferyarddReleaseURLs(targetVer, asset)
	binBytes := fakeUpgradeExecBytes(t)
	sum := sha256.Sum256(binBytes)
	sumsBody := []byte(fmt.Sprintf("%s  %s\n", hex.EncodeToString(sum[:]), asset))

	var mu sync.Mutex
	var handoffCalls [][]string
	oldAgent, err := NewAgent(AgentOptions{
		StateDir:       h.stateDir,
		CLIVersion:     "0.0.46",
		InitialBackoff: 15 * time.Millisecond,
		UpgradeSkipUV:  true,
		UpgradeFetcher: func(_ context.Context, rawURL, _ string) ([]byte, error) {
			switch rawURL {
			case sumsURL:
				return sumsBody, nil
			case binURL:
				return binBytes, nil
			default:
				return nil, fmt.Errorf("unexpected url %s", rawURL)
			}
		},
		AutostartHandoffRunner: func(_ context.Context, argv []string) error {
			mu.Lock()
			handoffCalls = append(handoffCalls, slices.Clone(argv))
			mu.Unlock()
			return nil
		},
	})
	if err != nil {
		t.Fatalf("NewAgent(old): %v", err)
	}
	t.Cleanup(func() {
		if pid, ticks := oldAgent.LastUpgradedProcess(); pid > 0 {
			if ticks <= 0 {
				ticks, _ = proctree.StartTicks(pid)
			}
			if same, err := (proctree.Ops{}).SameProcess(proctree.Identity{PID: pid, StartTicks: ticks}); err == nil && same {
				_ = proctree.SignalPID(pid, os.Kill)
			}
		}
	})

	oldCtx, cancelOld := context.WithCancel(context.Background())
	oldDone := make(chan error, 1)
	go func() { oldDone <- oldAgent.Run(oldCtx) }()
	t.Cleanup(func() { cancelOld() })
	waitDirectVersion(t, h.hub, h.nodeID, "0.0.46")

	peer, ok := h.hub.Peer(h.nodeID)
	if !ok {
		t.Fatal("expected old peer online")
	}
	var upgRes map[string]any
	if err := peer.Call(context.Background(), remote.MethodNodeCLIUpgrade, map[string]any{"version": targetVer}, &upgRes); err != nil {
		t.Fatalf("node.cli_upgrade failed: %v", err)
	}
	if upgRes["state"] != "restarting" || upgRes["version"] != targetVer {
		t.Fatalf("unexpected upgrade response: %+v", upgRes)
	}
	mu.Lock()
	preCalls := len(handoffCalls)
	mu.Unlock()
	if preCalls != 0 {
		t.Fatalf("autostart handoff must not run before supersede, got %v", handoffCalls)
	}

	replacement, err := NewAgent(AgentOptions{
		StateDir:       h.stateDir,
		CLIVersion:     targetVer,
		InitialBackoff: 15 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("NewAgent(replacement): %v", err)
	}
	replCtx, cancelRepl := context.WithCancel(context.Background())
	replDone := make(chan struct{})
	go func() { defer close(replDone); _ = replacement.Run(replCtx) }()
	t.Cleanup(func() { cancelRepl(); <-replDone })

	select {
	case runErr := <-oldDone:
		if runErr != nil {
			t.Fatalf("expected superseded oldAgent to exit nil, got %v", runErr)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for superseded oldAgent exit")
	}

	wantLint := []string{"plutil", "-lint", plistPath}
	uid := os.Getuid()
	quoted := shellSingleQuote(plistPath)
	wantReload := []string{"/bin/sh", "-c", fmt.Sprintf(
		"trap '' TERM HUP; launchctl bootout gui/%d %s >/dev/null 2>&1 || true; launchctl bootstrap gui/%d %s",
		uid, quoted, uid, quoted,
	)}
	mu.Lock()
	gotCalls := slices.Clone(handoffCalls)
	mu.Unlock()
	if len(gotCalls) != 2 || !slices.Equal(gotCalls[0], wantLint) || !slices.Equal(gotCalls[1], wantReload) {
		t.Fatalf("handoff calls = %#v, want [%#v, %#v]", gotCalls, wantLint, wantReload)
	}

	// Verify plutil -lint failure aborts launchctl reload, and systemd_user runs daemon-reload + restart.
	var lintFailCalls [][]string
	lintFailAgent := &Agent{
		opts: AgentOptions{
			AutostartHandoffRunner: func(_ context.Context, argv []string) error {
				lintFailCalls = append(lintFailCalls, slices.Clone(argv))
				return errors.New("invalid plist")
			},
		},
		pendingHandoff: &pendingAutostartHandoff{mode: "launch_agent", path: plistPath},
	}
	lintFailAgent.finalizeUpgradeAutostartHandoff()
	if len(lintFailCalls) != 1 || !slices.Equal(lintFailCalls[0], wantLint) {
		t.Fatalf("failed plutil -lint must skip launchctl reload, got %#v", lintFailCalls)
	}

	var systemdCalls [][]string
	systemdAgent := &Agent{
		opts: AgentOptions{
			AutostartHandoffRunner: func(_ context.Context, argv []string) error {
				systemdCalls = append(systemdCalls, slices.Clone(argv))
				return nil
			},
		},
		pendingHandoff: &pendingAutostartHandoff{mode: "systemd_user", path: "/home/u/.config/systemd/user/inferyard-agent.service"},
	}
	systemdAgent.finalizeUpgradeAutostartHandoff()
	wantDaemonReload := []string{"systemctl", "--user", "daemon-reload"}
	wantRestart := []string{"systemctl", "--user", "restart", "inferyard-agent.service"}
	if len(systemdCalls) != 2 || !slices.Equal(systemdCalls[0], wantDaemonReload) || !slices.Equal(systemdCalls[1], wantRestart) {
		t.Fatalf("systemd handoff calls = %#v, want [%#v, %#v]", systemdCalls, wantDaemonReload, wantRestart)
	}
}

func TestNodeCLIUpgradeMigrationJSONAndHelpers(t *testing.T) {
	// 1. Absent migration.json must NOT be created.
	dirAbsent := t.TempDir()
	if rpcErr := updateMigrationStagedBinaryIfExists(dirAbsent, "/tmp/inferyardd"); rpcErr != nil {
		t.Fatalf("updateMigrationStagedBinaryIfExists(absent): %+v", rpcErr)
	}
	if _, err := os.Lstat(filepath.Join(dirAbsent, MigrationFileName)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("migration.json must not be created when absent, err=%v", err)
	}

	// 2. Existing migration.json updates staged_binary and preserves 64-bit candidate_start_ticks.
	dirPresent := t.TempDir()
	const wantTicks int64 = 134412347895173683 // low 4 bits non-zero; float64 would round to ...680
	migPath := filepath.Join(dirPresent, MigrationFileName)
	initial := fmt.Sprintf(`{"migration_id":"mig-1","state":"committed","candidate_pid":4648,"candidate_start_ticks":%d,"staged_binary":"/old/bin"}`+"\n", wantTicks)
	if err := os.WriteFile(migPath, []byte(initial), 0o600); err != nil {
		t.Fatal(err)
	}
	if rpcErr := updateMigrationStagedBinaryIfExists(dirPresent, "/new/runtime/1.2.4/inferyardd"); rpcErr != nil {
		t.Fatalf("updateMigrationStagedBinaryIfExists(present): %+v", rpcErr)
	}
	raw, err := os.ReadFile(migPath)
	if err != nil {
		t.Fatal(err)
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var doc map[string]any
	if err := dec.Decode(&doc); err != nil {
		t.Fatal(err)
	}
	if doc["staged_binary"] != "/new/runtime/1.2.4/inferyardd" {
		t.Fatalf("staged_binary not updated: %+v", doc)
	}
	gotNum, ok := doc["candidate_start_ticks"].(json.Number)
	if !ok || gotNum.String() != fmt.Sprintf("%d", wantTicks) {
		t.Fatalf("candidate_start_ticks lost precision: got %#v want %d", doc["candidate_start_ticks"], wantTicks)
	}

	// 3. Explicit HubAddrs preserved in spawn args; omitted otherwise.
	h := startPairedHubHarness(t)
	defaultAgent, err := NewAgent(AgentOptions{StateDir: h.stateDir})
	if err != nil {
		t.Fatal(err)
	}
	wantDefault := []string{"node", "connect", "--state-dir", h.stateDir}
	if got := defaultAgent.buildUpgradedAgentArgs(); !slices.Equal(got, wantDefault) {
		t.Fatalf("default args = %v, want %v", got, wantDefault)
	}
	overrideAgent, err := NewAgent(AgentOptions{
		StateDir: h.stateDir,
		HubAddrs: []string{"127.0.0.1:48860", "10.0.0.2:48861"},
	})
	if err != nil {
		t.Fatal(err)
	}
	wantOverride := []string{"node", "connect", "--state-dir", h.stateDir, "--hub", "127.0.0.1:48860", "--hub", "10.0.0.2:48861"}
	if got := overrideAgent.buildUpgradedAgentArgs(); !slices.Equal(got, wantOverride) {
		t.Fatalf("override args = %v, want %v", got, wantOverride)
	}

	// 4. UV tool prefix detection and proxy env helper.
	fakeToolDir := t.TempDir()
	t.Setenv("UV_TOOL_DIR", fakeToolDir)
	managedPy := filepath.Join(fakeToolDir, "inferyard", "bin", "python3")
	if !isUVManagedInferyardPython(context.Background(), "/nonexistent/uv", managedPy) {
		t.Fatalf("expected %s to match UV_TOOL_DIR/inferyard", managedPy)
	}
	if isUVManagedInferyardPython(context.Background(), "/nonexistent/uv", "/usr/bin/python3") {
		t.Fatal("system python must not be treated as uv tool install")
	}
	env := envWithOptionalProxy([]string{"PATH=/bin", "HTTPS_PROXY=http://old:1", "http_proxy=http://old:2"}, "http://new:7890")
	if !slices.Contains(env, "HTTPS_PROXY=http://new:7890") || slices.Contains(env, "HTTPS_PROXY=http://old:1") {
		t.Fatalf("unexpected proxy env: %v", env)
	}
}
