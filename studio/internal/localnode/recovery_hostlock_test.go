package localnode

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestHostLockBooleanPrecheck(t *testing.T) {
	stateDir := shortTempDir(t)
	lockDir := shortTempDir(t)
	lockPath := filepath.Join(lockDir, hostLockFileName)
	statePath := filepath.Join(lockDir, hostStateFileName)

	d, err := Start(Config{
		StateDir:    stateDir,
		HostLockDir: lockDir,
	})
	if err != nil {
		t.Fatalf("start daemon: %v", err)
	}
	defer func() { _ = d.Close() }()
	ctx := context.Background()
	c := mustDial(t, d.SocketPath())

	// 1. Clean state file retaining lingering dirty_token (exact HostLock.clean() state) -> ALLOWED.
	cleanPayload := `{"schema_version":1,"dirty":false,"dirty_token":"prior-token-123","run_id":"run-prev","kind":"run","endpoint":"http://127.0.0.1:8080","server_pid":4242,"process_start_ticks":9001,"request_id":"req-prev"}`
	if err := os.WriteFile(statePath, []byte(cleanPayload), 0o600); err != nil {
		t.Fatalf("write clean state: %v", err)
	}
	res, err := c.CheckHostLock(ctx)
	if err != nil || !res.Allowed || res.Dirty || res.DirtyToken != "prior-token-123" {
		t.Fatalf("expected clean state with lingering dirty_token to be ALLOWED, got %+v err=%v", res, err)
	}

	// 2. Boolean dirty == true -> BLOCKED (host_state_dirty).
	dirtyPayload := `{"schema_version":1,"dirty":true,"dirty_token":"active-token","run_id":"run-crash","kind":"run","endpoint":"http://127.0.0.1:8080","server_pid":4242,"process_start_ticks":9001,"request_id":"req-crash"}`
	if err := os.WriteFile(statePath, []byte(dirtyPayload), 0o600); err != nil {
		t.Fatalf("write dirty state: %v", err)
	}
	res, err = c.CheckHostLock(ctx)
	if err != nil || res.Allowed || !res.Dirty || res.Reason != "host_state_dirty" {
		t.Fatalf("expected dirty=true to be BLOCKED (host_state_dirty), got %+v err=%v", res, err)
	}

	// 3. Held external lock even when state is clean -> BLOCKED (host_lock_held).
	if err := os.WriteFile(statePath, []byte(cleanPayload), 0o600); err != nil {
		t.Fatalf("restore clean state: %v", err)
	}
	extLock, err := AcquireExclusiveLock(lockPath)
	if err != nil {
		t.Fatalf("acquire external host lock: %v", err)
	}
	res, err = c.CheckHostLock(ctx)
	if err != nil || res.Allowed || res.Reason != "host_lock_held" {
		_ = extLock.Close()
		t.Fatalf("expected held external lock to be BLOCKED (host_lock_held), got %+v err=%v", res, err)
	}
	if err := extLock.Close(); err != nil {
		t.Fatalf("release external host lock: %v", err)
	}
	res, err = c.CheckHostLock(ctx)
	if err != nil || !res.Allowed {
		t.Fatalf("expected admission ALLOWED after lock release, got %+v err=%v", res, err)
	}

	// 4. Missing dirty boolean or malformed JSON -> fail-closed BLOCKED.
	for name, raw := range map[string]string{
		"missing_dirty":   `{"schema_version":1,"dirty_token":"orphan"}`,
		"non_bool_dirty":  `{"schema_version":1,"dirty":"false"}`,
		"malformed_json":  `{"schema_version":1,`,
		"invalid_version": `{"schema_version":2,"dirty":false}`,
	} {
		if err := os.WriteFile(statePath, []byte(raw), 0o600); err != nil {
			t.Fatalf("write %s state: %v", name, err)
		}
		res, err = c.CheckHostLock(ctx)
		if err != nil || res.Allowed {
			t.Fatalf("%s: expected fail-closed BLOCKED, got %+v err=%v", name, res, err)
		}
	}
}

type daemonReadyLine struct {
	Ready    bool   `json:"ready"`
	PID      int    `json:"pid"`
	Socket   string `json:"socket"`
	StateDir string `json:"state_dir"`
}

func startRealDaemonProcess(t *testing.T, bin, stateDir, sockPath, lockDir string) (*exec.Cmd, daemonReadyLine) {
	t.Helper()
	cmd := exec.Command(bin, "node", "serve", "--state-dir", stateDir, "--socket", sockPath, "--host-lock-dir", lockDir)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatalf("stdout pipe: %v", err)
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		t.Fatalf("start real inferyardd: %v", err)
	}
	t.Cleanup(func() {
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
			_, _ = cmd.Process.Wait()
		}
	})

	lineCh := make(chan string, 1)
	errCh := make(chan error, 1)
	go func() {
		scanner := bufio.NewScanner(stdout)
		if scanner.Scan() {
			lineCh <- scanner.Text()
			return
		}
		if err := scanner.Err(); err != nil {
			errCh <- err
			return
		}
		errCh <- errors.New("eof waiting for ready notice")
	}()

	select {
	case line := <-lineCh:
		var ready daemonReadyLine
		if err := json.Unmarshal([]byte(line), &ready); err != nil || !ready.Ready {
			t.Fatalf("invalid ready notice %q: err=%v stderr=%s", line, err, stderr.String())
		}
		return cmd, ready
	case err := <-errCh:
		t.Fatalf("failed reading ready notice: %v stderr=%s", err, stderr.String())
	case <-time.After(8 * time.Second):
		t.Fatalf("timed out waiting for inferyardd ready notice; stderr=%s", stderr.String())
	}
	return nil, daemonReadyLine{}
}

func runCLIJSON(t *testing.T, bin string, dst any, args ...string) {
	t.Helper()
	cmd := exec.Command(bin, args...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("inferyardd %v failed: %v\nstdout=%s\nstderr=%s", args, err, stdout.String(), stderr.String())
	}
	if dst != nil {
		if err := json.Unmarshal(stdout.Bytes(), dst); err != nil {
			t.Fatalf("decode JSON from inferyardd %v failed: %v\nraw=%s", args, err, stdout.String())
		}
	}
}

func TestRealInferyarddKill9WALRecoveryAndCLICommands(t *testing.T) {
	bin := buildInferyarddBinary(t)
	stateDir := shortTempDir(t)
	lockDir := shortTempDir(t)
	sockPath := filepath.Join(stateDir, DefaultSocketName)

	// Verify --version works standalone without a running daemon.
	verOut, err := exec.Command(bin, "--version").CombinedOutput()
	if err != nil || !strings.HasPrefix(strings.TrimSpace(string(verOut)), "inferyardd ") {
		t.Fatalf("inferyardd --version failed: out=%q err=%v", string(verOut), err)
	}

	// Start real inferyardd #1.
	cmd1, ready1 := startRealDaemonProcess(t, bin, stateDir, sockPath, lockDir)

	testExe, err := os.Executable()
	if err != nil {
		t.Fatalf("resolve test executable: %v", err)
	}

	// Exercise real CLI subcommands: service start/list, job enqueue/cancel/list, status.
	var started ServiceRecord
	runCLIJSON(t, bin, &started,
		"service", "start",
		"--socket", ready1.Socket,
		"--id", "svc-persist",
		"--cmd", testExe,
		"--retention", RetentionKeepOnExit,
		"--env", "GO_WANT_HELPER_PROCESS=1",
		"--", "-test.run=^$",
	)
	cleanupProcess(t, started.PID, started.StartTicks)
	assertProcessAlive(t, started.PID, started.StartTicks)

	var listedServices ListServicesResult
	runCLIJSON(t, bin, &listedServices, "service", "list", "--socket", ready1.Socket)
	if len(listedServices.Services) != 1 || listedServices.Services[0].ServiceID != "svc-persist" {
		t.Fatalf("unexpected service list: %+v", listedServices)
	}

	var queuedJob, cancelledJob JobRecord
	runCLIJSON(t, bin, &queuedJob, "job", "enqueue", "--socket", ready1.Socket, "--id", "job-survive")
	runCLIJSON(t, bin, &cancelledJob, "job", "enqueue", "--socket", ready1.Socket, "--id", "job-cancel-me")
	runCLIJSON(t, bin, &cancelledJob, "job", "cancel", "--socket", ready1.Socket, "--id", "job-cancel-me")
	if cancelledJob.State != JobStateCancelled {
		t.Fatalf("expected cancelled job state, got %+v", cancelledJob)
	}

	var status1 StatusResult
	runCLIJSON(t, bin, &status1, "status", "--socket", ready1.Socket)
	if status1.PID != int64(ready1.PID) || status1.DBIntegrity != "ok" || status1.RunningServiceCount != 1 || status1.QueuedJobCount != 1 || !status1.HostLock.Allowed {
		t.Fatalf("unexpected status before SIGKILL: %+v", status1)
	}

	// Crash inferyardd #1 with SIGKILL (kill -9) to exercise WAL crash recovery + stale socket unlink.
	if err := cmd1.Process.Kill(); err != nil {
		t.Fatalf("SIGKILL inferyardd #1: %v", err)
	}
	_ = cmd1.Wait()

	if _, err := os.Lstat(ready1.Socket); err != nil {
		t.Fatalf("expected stale socket after SIGKILL: %v", err)
	}
	assertProcessAlive(t, started.PID, started.StartTicks)

	// Restart real inferyardd #2 -> must clean stale socket, pass PRAGMA integrity_check, and adopt svc-persist.
	cmd2, ready2 := startRealDaemonProcess(t, bin, stateDir, sockPath, lockDir)

	// Competing inferyardd #3 MUST exit with ExitCodeAlreadyRunning (2).
	competing := exec.Command(bin, "node", "serve", "--state-dir", stateDir, "--socket", sockPath, "--host-lock-dir", lockDir)
	compErr := competing.Run()
	var exitErr *exec.ExitError
	if !errors.As(compErr, &exitErr) || exitErr.ExitCode() != ExitCodeAlreadyRunning {
		t.Fatalf("expected competing inferyardd to exit %d, got err=%v", ExitCodeAlreadyRunning, compErr)
	}

	var status2 StatusResult
	runCLIJSON(t, bin, &status2, "status", "--socket", ready2.Socket)
	if status2.DBIntegrity != "ok" || status2.RunningServiceCount != 1 || status2.QueuedJobCount != 1 {
		t.Fatalf("unexpected status after WAL recovery: %+v", status2)
	}

	var jobsAfter ListJobsResult
	runCLIJSON(t, bin, &jobsAfter, "job", "list", "--socket", ready2.Socket)
	jobStates := make(map[string]string, len(jobsAfter.Jobs))
	for _, j := range jobsAfter.Jobs {
		jobStates[j.JobID] = j.State
	}
	if jobStates["job-survive"] != JobStateQueued || jobStates["job-cancel-me"] != JobStateCancelled {
		t.Fatalf("jobs did not survive kill -9 WAL recovery: %+v", jobStates)
	}

	var servicesAfter ListServicesResult
	runCLIJSON(t, bin, &servicesAfter, "service", "list", "--socket", ready2.Socket)
	if len(servicesAfter.Services) != 1 {
		t.Fatalf("expected 1 service after recovery, got %+v", servicesAfter)
	}
	adopted := servicesAfter.Services[0]
	if adopted.PID != started.PID || adopted.StartTicks != started.StartTicks || !adopted.Adopted || adopted.State != ServiceStateRunning {
		t.Fatalf("expected adopted svc-persist pid=%d ticks=%d, got %+v", started.PID, started.StartTicks, adopted)
	}

	// Stop the re-adopted child cleanly via CLI subcommand.
	var stopped ServiceRecord
	runCLIJSON(t, bin, &stopped, "service", "stop", "--socket", ready2.Socket, "--id", "svc-persist")
	if stopped.State != ServiceStateStopped {
		t.Fatalf("expected stopped state from CLI, got %+v", stopped)
	}
	waitProcessGone(t, started.PID, started.StartTicks, 3*time.Second)

	// Shut down daemon #2 cleanly (POSIX SIGTERM; Windows Process.Signal only supports Kill).
	if runtime.GOOS == "windows" {
		if err := cmd2.Process.Kill(); err != nil && !errors.Is(err, os.ErrProcessDone) {
			t.Fatalf("daemon #2 kill failed: %v", err)
		}
		_ = cmd2.Wait()
	} else {
		_ = cmd2.Process.Signal(syscall.SIGTERM)
		if err := cmd2.Wait(); err != nil {
			t.Fatalf("daemon #2 graceful shutdown failed: %v", err)
		}
	}
}
