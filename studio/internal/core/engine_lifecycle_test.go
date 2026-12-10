package core

import (
	"context"
	"errors"
	"fmt"
	"inferyard/studio/internal/core/proctree"
	"inferyard/studio/internal/inferyard"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

func runDrainingHelper() {
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, os.Interrupt)
	_ = os.WriteFile(os.Getenv("RUN_READY"), []byte("ready"), 0600)
	<-signals
	time.Sleep(150 * time.Millisecond)
	resp, err := http.Get(os.Getenv("RUN_ENGINE") + "/health")
	if err != nil || resp.StatusCode != 200 {
		os.Exit(4)
	}
	resp.Body.Close()
	_ = os.WriteFile(os.Getenv("RUN_DRAINED"), []byte("drained"), 0600)
	os.Exit(130)
}

func TestOrderedShutdownDrainsRealRunBeforeEngine(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("SIGINT drain helper requires POSIX signals")
	}
	t.Setenv("ENGINE_HELPER", "1")
	workspace, candidate := engineWorkspace(t, freePort(t))
	drained, ready := filepath.Join(workspace, "drained"), filepath.Join(workspace, "ready")
	t.Setenv("RUN_DRAINED", drained)
	t.Setenv("RUN_READY", ready)
	s := engineService(t, workspace)
	s.mu.Lock()
	s.settings.InferyardPath = ptr(os.Args[0])
	s.mu.Unlock()
	s.clearProbeCache()
	s.setExec(func(ctx context.Context, path string, args ...string) (inferyard.Execution, error) {
		if v, ok := cliVersionReply(args); ok {
			return v, nil
		}
		return (inferyard.Client{Path: path}).Exec(ctx, args...)
	})
	_, apiErr := s.StartEngine(candidate)
	mustAPI(t, apiErr)
	engine := pollEngine(t, s, "running")
	t.Setenv("RUN_ENGINE", engine.Endpoint)
	cfg := config(t, *s.resultsRoot(s.userSettings()), "zh-core")
	tasks, apiErr := s.StartRuns(StartRunsRequest{ConfigPaths: []string{cfg}, AllowSingleBundle: ptr(true)})
	mustAPI(t, apiErr)
	wait(t, func() bool { _, e := os.Stat(ready); return e == nil })
	if _, e := s.StopEngine(); e == nil || e.Code != "run_active" {
		t.Fatalf("stop during run: %v", e)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	must(t, s.Shutdown(ctx))
	mustExist(t, drained)
	if detail, e := s.RunDetail(tasks[0].TaskId); e != nil || detail.Task.State != "cancelled" || detail.Task.Exit == nil {
		t.Fatalf("run not finalized: %+v %v", detail, e)
	}
	if s.Engine().State != "stopped" || s.engine.cmd.ProcessState == nil {
		t.Fatal("shutdown returned before engine reaped")
	}
	if _, e := proctree.StartTicks(engine.Pid); !os.IsNotExist(e) {
		t.Fatalf("process survived: %v", e)
	}
	if _, e := s.StartRuns(StartRunsRequest{ConfigPaths: []string{cfg}, AllowSingleBundle: ptr(true)}); e == nil {
		t.Fatal("shutdown accepted run")
	}
	if _, e := s.StartEngine(candidate); e == nil || e.Code != "service_closing" {
		t.Fatalf("shutdown accepted engine: %v", e)
	}
	must(t, s.Shutdown(ctx))
}

func TestBindingRecoveryAcrossRestartAndCrash(t *testing.T) {
	t.Setenv("ENGINE_HELPER", "1")
	workspace, candidate := engineWorkspace(t, freePort(t))
	s := engineService(t, workspace)
	_, apiErr := s.StartEngine(candidate)
	mustAPI(t, apiErr)
	engine := pollEngine(t, s, "running")
	ticks, err := proctree.StartTicks(engine.Pid)
	must(t, err)
	bound := filepath.Join(workspace, "bound", "zh-core-1")
	content := []byte(fmt.Sprintf("[endpoint]\nserver_pid = %d\nprocess_start_ticks = %d\n", engine.Pid, ticks))
	path := filepath.Join(bound, "config.toml")
	mustWriteFile(t, path, content, 0600)

	reopened := engineService(t, workspace)
	if reopened.Engine().State != "orphaned" || reopened.engine != nil {
		t.Fatal("ownership hint must not adopt managed child")
	}
	if alive, e := reopened.BindingAlive(bound); e != nil || !alive {
		t.Fatalf("live binding: %v %v", alive, e)
	}
	_, apiErr = reopened.StopEngine()
	mustAPI(t, apiErr)
	if alive, e := reopened.BindingAlive(bound); e != nil || !alive {
		t.Fatal("stopped unowned process")
	}
	mustWriteFile(t, path, []byte(fmt.Sprintf("[endpoint]\nserver_pid = %d\nprocess_start_ticks = %d\n", engine.Pid, ticks+1)), 0600)
	if alive, e := reopened.BindingAlive(bound); e != nil || alive {
		t.Fatalf("PID reuse accepted: %v %v", alive, e)
	}
	mustWriteFile(t, path, content, 0600)
	_ = s.engine.cmd.Process.Kill()
	pollEngine(t, s, "failed")
	if alive, e := reopened.BindingAlive(bound); e != nil || alive {
		t.Fatalf("dead binding: %v %v", alive, e)
	}
	_, apiErr = reopened.StopOrphanEngine()
	mustAPI(t, apiErr)
	_, apiErr = reopened.StartEngine(candidate)
	mustAPI(t, apiErr)
	pollEngine(t, reopened, "running")
	if alive, e := reopened.BindingAlive(bound); e != nil || alive {
		t.Fatal("new service incorrectly revived old binding")
	}
	if after, _ := os.ReadFile(path); string(after) != string(content) {
		t.Fatal("old binding overwritten")
	}
}

func TestStartValidationRejectsBeforeLaunch(t *testing.T) {
	for _, tc := range []struct {
		name, path, code, startupCode string
		args                          []string
	}{
		{"wildcard", "", "engine_host_not_loopback", "", []string{"--host", "0.0.0.0", "--port", "48857"}},
		{"inline", "", "engine_host_not_loopback", "", []string{"--host=192.168.1.1", "--port=48857"}},
		{"credential", "", "cli_blocked", "engine_credentials_forbidden", []string{"--host", "127.0.0.1", "--port", "48857", "--api-key=secret"}},
		{"token", "", "cli_blocked", "engine_credentials_forbidden", []string{"--host", "127.0.0.1", "--port", "48857", "sk-secret"}},
		{"missing", "/missing/engine", "engine_not_executable", "", []string{"--host", "127.0.0.1", "--port", "48857"}},
		{"permission", "non-executable", "engine_not_executable", "", []string{"--host", "127.0.0.1", "--port", "48857"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			workspace, candidate := engineWorkspace(t, freePort(t))
			path, _ := os.Executable()
			if tc.path == "non-executable" {
				path = filepath.Join(workspace, "not-executable")
				mustWriteFile(t, path, []byte("not executable"), 0600)
			} else if tc.path != "" {
				path = tc.path
			}
			writeLegacyCandidateConfig(t, candidate, path, tc.args)
			s := engineService(t, workspace)
			_, e := s.StartEngine(candidate)
			if e == nil || e.Code != tc.code || strings.Contains(e.Message, "secret") || strings.Contains(fmt.Sprint(e.Details), "secret") {
				t.Fatalf("%+v", e)
			}
			if tc.startupCode != "" {
				if _, _, se := validateStartup(Startup{Path: path, Args: tc.args}); se == nil || se.Code != tc.startupCode {
					t.Fatalf("validateStartup=%+v, want %s", se, tc.startupCode)
				}
			}
			if s.engine != nil {
				t.Fatal("started rejected engine")
			}
			mustNotExist(t, filepath.Join(workspace, "logs"))
		})
	}
}

func ignoreHelperTermination() {
	if os.Getenv("ENGINE_IGNORE_TERM") == "1" {
		signal.Ignore(syscall.SIGTERM)
	}
}

func TestShutdownWaitsForInFlightExecBeforeReturning(t *testing.T) {
	dir := t.TempDir()
	transcriptDir := filepath.Join(dir, "transcript")
	must(t, os.MkdirAll(transcriptDir, 0o700))

	entered := make(chan struct{}, 1)
	var finished atomic.Bool
	var lateCalls atomic.Int32
	s, err := New(context.Background(), Options{
		SettingsPath: filepath.Join(dir, "settings.json"),
		Execute: func(ctx context.Context, _ string, _ ...string) (inferyard.Execution, error) {
			if finished.Load() {
				lateCalls.Add(1)
				return inferyard.Execution{}, nil
			}
			select {
			case entered <- struct{}{}:
			default:
			}
			<-ctx.Done()
			time.Sleep(40 * time.Millisecond)
			mustWriteFile(t, filepath.Join(transcriptDir, "0001.stdout"), []byte("ok"), 0o600)
			finished.Store(true)
			return inferyard.Execution{}, ctx.Err()
		},
	})
	must(t, err)

	go func() { _, _ = s.exec(s.ctx, "inferyard", "--version") }()
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("in-flight exec did not start")
	}

	shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	must(t, s.Shutdown(shutCtx))

	if !finished.Load() {
		t.Fatal("Shutdown returned while in-flight Execute was still writing transcript files")
	}
	must(t, os.RemoveAll(transcriptDir))
	if _, execErr := s.exec(context.Background(), "inferyard", "--version"); !errors.Is(execErr, context.Canceled) {
		t.Fatalf("expected context.Canceled after shutdown, got %v", execErr)
	}
	if lateCalls.Load() != 0 {
		t.Fatalf("Execute must not be invoked after shutdown, got %d calls", lateCalls.Load())
	}
}

func TestShutdownAllowsBoundedPostCancelQueueDrainExec(t *testing.T) {
	dir := t.TempDir()
	startedRun := make(chan struct{}, 1)
	readSucceeded := make(chan bool, 1)
	s, err := New(context.Background(), Options{
		SettingsPath: filepath.Join(dir, "settings.json"),
		Execute: func(ctx context.Context, _ string, args ...string) (inferyard.Execution, error) {
			if ctx.Err() != nil {
				return inferyard.Execution{}, ctx.Err()
			}
			if len(args) > 0 && args[0] == "speed-results" {
				return inferyard.Execution{ExitCode: 0, Stdout: []byte(`{"ok":true}`)}, nil
			}
			return inferyard.Execution{}, ctx.Err()
		},
	})
	must(t, err)

	// Simulate an in-flight speed-preparing/queue task holding shutdown before queueDone closes.
	s.speedPreparing.Add(1)
	go func() {
		defer s.speedPreparing.Done()
		startedRun <- struct{}{}
		<-s.ctx.Done()
		readCtx, cancel := context.WithTimeout(context.WithoutCancel(s.ctx), 5*time.Second)
		defer cancel()
		out, execErr := s.exec(readCtx, "inferyard", "speed-results", "--batch", dir)
		readSucceeded <- (execErr == nil && out.ExitCode == 0)
	}()
	<-startedRun

	shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	must(t, s.Shutdown(shutCtx))

	if !<-readSucceeded {
		t.Fatal("bounded post-cancel drain exec must succeed before queueDone/execClosed")
	}
}

func TestEngineLaunchDoesNotHoldServiceMuAndCleansUpOnConcurrentShutdown(t *testing.T) {
	t.Setenv("ENGINE_HELPER", "1")
	ws, candidate := engineWorkspace(t, freePort(t))
	entered := make(chan struct{}, 1)
	release := make(chan struct{})
	var blockedOnce atomic.Bool
	s := engineService(t, ws)
	s.identityReader = func(pid int64) (int64, error) {
		if blockedOnce.CompareAndSwap(false, true) {
			entered <- struct{}{}
			<-release
		}
		return proctree.StartTicks(pid)
	}
	startErrCh := make(chan *ApiError, 1)
	go func() {
		_, apiErr := s.StartEngine(candidate)
		startErrCh <- apiErr
	}()
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("engine launch did not reach identityReader")
	}

	// ManagedServices() must acquire Service.mu immediately while launch I/O is blocked.
	servicesDone := make(chan struct{})
	go func() {
		_ = s.ManagedServices()
		close(servicesDone)
	}()
	select {
	case <-servicesDone:
	case <-time.After(1 * time.Second):
		close(release)
		t.Fatal("ManagedServices() blocked on Service.mu while launchEngineProcess was in flight")
	}

	// Concurrent Shutdown() must enter closing immediately and wait for the in-flight launch to clean up.
	shutDone := make(chan error, 1)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		shutDone <- s.Shutdown(ctx)
	}()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		s.mu.Lock()
		closing := s.closing
		s.mu.Unlock()
		if closing {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	close(release)

	apiErr := <-startErrCh
	if apiErr == nil || apiErr.Code != "service_closing" {
		t.Fatalf("expected service_closing abort error, got %v", apiErr)
	}
	if err := <-shutDone; err != nil {
		t.Fatalf("Shutdown returned error: %v", err)
	}
	if st := s.Engine(); st.State != "" && st.State != "stopped" {
		t.Fatalf("expected no committed engine after aborted launch, got %+v", st)
	}
	if _, err := os.Stat(ownerPath(ws)); !os.IsNotExist(err) {
		t.Fatalf("expected owner file removed after aborted launch, stat err = %v", err)
	}
}

func TestStopActiveServicesAndWaitWaitsForInFlightLaunchAndStopsEngine(t *testing.T) {
	t.Setenv("ENGINE_HELPER", "1")
	ws, candidate := engineWorkspace(t, freePort(t))
	entered := make(chan struct{}, 1)
	release := make(chan struct{})
	var blockedOnce atomic.Bool
	s := engineService(t, ws)
	s.identityReader = func(pid int64) (int64, error) {
		if blockedOnce.CompareAndSwap(false, true) {
			entered <- struct{}{}
			<-release
		}
		return proctree.StartTicks(pid)
	}

	startErrCh := make(chan *ApiError, 1)
	go func() {
		_, apiErr := s.StartEngine(candidate)
		startErrCh <- apiErr
	}()
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("engine launch did not reach identityReader")
	}

	stopErrCh := make(chan *ApiError, 1)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		stopErrCh <- s.StopActiveServicesAndWait(ctx)
	}()

	// StopActiveServicesAndWait must wait for the in-flight launch instead of returning early.
	select {
	case err := <-stopErrCh:
		close(release)
		t.Fatalf("StopActiveServicesAndWait returned prematurely while launch was in flight: %v", err)
	case <-time.After(80 * time.Millisecond):
	}

	close(release)
	if apiErr := <-startErrCh; apiErr != nil {
		t.Fatalf("StartEngine returned unexpected error: %v", apiErr)
	}
	if apiErr := <-stopErrCh; apiErr != nil {
		t.Fatalf("StopActiveServicesAndWait returned error: %v", apiErr)
	}
	if st := s.Engine(); isActiveServiceState(st.State) {
		t.Fatalf("expected engine stopped after StopActiveServicesAndWait, got %+v", st)
	}
}

func TestStopPrimaryEngineWaitsForInFlightLaunchInsteadOfStoppingManagedService(t *testing.T) {
	t.Setenv("ENGINE_HELPER", "1")
	binary, err := os.Executable()
	must(t, err)
	for _, tc := range []struct {
		name string
		wait bool
	}{
		{name: "StopEngine", wait: false},
		{name: "StopPrimaryEngineAndWait", wait: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			portA, portB := freePort(t), freePort(t)
			for portB == portA {
				portB = freePort(t)
			}
			ws, candidate := engineWorkspace(t, portB)
			s := engineService(t, ws)
			s.SetKeepServicesOnShutdown(false)
			stA, apiErr := s.startManagedServiceLocked(Startup{
				Path:     binary,
				Args:     []string{"--port", fmt.Sprintf("%d", portA), "--host", "127.0.0.1"},
				Endpoint: fmt.Sprintf("http://127.0.0.1:%d/v1", portA),
			}, "svc-a", "svc-a", 0, "")
			if apiErr != nil {
				t.Fatalf("startManagedServiceLocked(svc-a) failed: %+v", apiErr)
			}
			waitManagedServiceState(t, s, stA.ServiceID, "running")
			entered := make(chan struct{}, 1)
			release := make(chan struct{})
			var blockedOnce atomic.Bool
			s.identityReader = func(pid int64) (int64, error) {
				if blockedOnce.CompareAndSwap(false, true) {
					entered <- struct{}{}
					<-release
				}
				return proctree.StartTicks(pid)
			}

			startErrCh := make(chan *ApiError, 1)
			go func() {
				_, e := s.StartEngine(candidate)
				startErrCh <- e
			}()
			select {
			case <-entered:
			case <-time.After(5 * time.Second):
				t.Fatal("primary engine launch did not reach identityReader")
			}

			type stopOutcome struct {
				state EngineState
				err   *ApiError
			}
			stopCh := make(chan stopOutcome, 1)
			go func() {
				if tc.wait {
					ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
					defer cancel()
					stopCh <- stopOutcome{err: s.StopPrimaryEngineAndWait(ctx)}
					return
				}
				st, e := s.StopEngine()
				stopCh <- stopOutcome{state: st, err: e}
			}()

			select {
			case out := <-stopCh:
				close(release)
				t.Fatalf("%s returned prematurely while primary launch was in flight: %+v", tc.name, out)
			case <-time.After(80 * time.Millisecond):
			}
			if curA, ok := s.ManagedService(stA.ServiceID); !ok || curA.State != "running" {
				close(release)
				t.Fatalf("expected managed service A to stay running while %s waited, got ok=%v %+v", tc.name, ok, curA)
			}

			close(release)
			if apiErr := <-startErrCh; apiErr != nil {
				t.Fatalf("StartEngine returned unexpected error: %+v", apiErr)
			}
			out := <-stopCh
			if out.err != nil {
				t.Fatalf("%s returned error: %+v", tc.name, out.err)
			}
			if tc.wait {
				if st := s.Engine(); isActiveServiceState(st.State) {
					t.Fatalf("expected primary engine stopped after %s, got %+v", tc.name, st)
				}
			} else {
				if out.state.ServiceID != "" || out.state.State != "stopping" {
					t.Fatalf("expected StopEngine to stop primary engine, got %+v", out.state)
				}
				wait(t, func() bool { return !isActiveServiceState(s.Engine().State) })
			}
			if curA, ok := s.ManagedService(stA.ServiceID); !ok || curA.State != "running" {
				t.Fatalf("expected managed service A to remain running after %s, got ok=%v %+v", tc.name, ok, curA)
			}
		})
	}
}
