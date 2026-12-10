package hostlock

import (
	"bufio"
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func repoRoot(t *testing.T) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("cannot resolve caller path")
	}
	return filepath.Clean(filepath.Join(filepath.Dir(file), "..", ".."))
}

func pythonCommand(t *testing.T, script string, extraArgs ...string) *exec.Cmd {
	t.Helper()
	root := repoRoot(t)
	cliDir := filepath.Join(root, "cli")
	var pyBin string
	for _, cand := range []string{
		filepath.Join(cliDir, ".venv", "bin", "python"),
		filepath.Join(cliDir, ".venv", "Scripts", "python.exe"),
	} {
		if st, err := os.Stat(cand); err == nil && !st.IsDir() {
			pyBin = cand
			break
		}
	}
	var cmd *exec.Cmd
	if pyBin != "" {
		cmd = exec.Command(pyBin, append([]string{"-B", "-c", script}, extraArgs...)...)
	} else {
		if _, err := exec.LookPath("uv"); err != nil {
			t.Skip("neither cli/.venv nor uv available for Python interop test")
		}
		args := append([]string{"run", "--project", cliDir, "--frozen", "python", "-B", "-c", script}, extraArgs...)
		cmd = exec.Command("uv", args...)
	}
	cmd.Dir = root
	cmd.Env = append(os.Environ(), "PYTHONPATH="+filepath.Join(cliDir, "src"))
	return cmd
}

func runPython(t *testing.T, script string, extraArgs ...string) (string, string, error) {
	t.Helper()
	cmd := pythonCommand(t, script, extraArgs...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	return strings.TrimSpace(stdout.String()), strings.TrimSpace(stderr.String()), err
}

func TestInteropGoHoldsLockPythonSeesBusyThenSucceeds(t *testing.T) {
	dir := t.TempDir()
	lockPath := filepath.Join(dir, LockFileName)
	statePath := filepath.Join(dir, StateFileName)

	lock, err := Acquire(lockPath, statePath)
	if err != nil {
		t.Fatalf("Go Acquire: %v", err)
	}
	defer func() { _ = lock.Release() }()

	pyTryLock := `
import json, sys
from pathlib import Path
import inferyard.runtime.lock as locking
from inferyard.errors import PreflightError

locking.LOCK_PATH = Path(sys.argv[1])
locking.STATE_PATH = Path(sys.argv[2])
try:
    with locking.HostLock() as lk:
        print(json.dumps({"acquired": True, "state": lk.state}))
except PreflightError as exc:
    print(json.dumps({"acquired": False, "code": str(exc)}))
`
	out, stderr, err := runPython(t, pyTryLock, lockPath, statePath)
	if err != nil {
		t.Fatalf("python busy probe crashed: %v\nstderr=%s", err, stderr)
	}
	var res struct {
		Acquired bool           `json:"acquired"`
		Code     string         `json:"code"`
		State    map[string]any `json:"state"`
	}
	if err := json.Unmarshal([]byte(out), &res); err != nil {
		t.Fatalf("decode python output %q: %v", out, err)
	}
	if res.Acquired || res.Code != ErrCodeLockUnavailable {
		t.Fatalf("expected Python to fail with host_lock_unavailable while Go holds lock, got %+v", res)
	}

	if err := lock.Release(); err != nil {
		t.Fatalf("Go Release: %v", err)
	}
	out, stderr, err = runPython(t, pyTryLock, lockPath, statePath)
	if err != nil {
		t.Fatalf("python post-release probe crashed: %v\nstderr=%s", err, stderr)
	}
	res = struct {
		Acquired bool           `json:"acquired"`
		Code     string         `json:"code"`
		State    map[string]any `json:"state"`
	}{}
	if err := json.Unmarshal([]byte(out), &res); err != nil {
		t.Fatalf("decode python post-release output %q: %v", out, err)
	}
	if !res.Acquired || res.State["dirty"] != false {
		t.Fatalf("expected Python to acquire after Go release, got %+v", res)
	}
}

func TestInteropPythonHoldsLockGoSeesBusyThenSucceeds(t *testing.T) {
	dir := t.TempDir()
	lockPath := filepath.Join(dir, LockFileName)
	statePath := filepath.Join(dir, StateFileName)

	pyHold := `
import sys
from pathlib import Path
import inferyard.runtime.lock as locking

locking.LOCK_PATH = Path(sys.argv[1])
locking.STATE_PATH = Path(sys.argv[2])
with locking.HostLock():
    sys.stdout.write("LOCKED\n")
    sys.stdout.flush()
    sys.stdin.readline()
`
	cmd := pythonCommand(t, pyHold, lockPath, statePath)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		t.Fatalf("start python lock holder: %v", err)
	}
	t.Cleanup(func() {
		_ = stdin.Close()
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
			_, _ = cmd.Process.Wait()
		}
	})

	ready := make(chan string, 1)
	go func() {
		scanner := bufio.NewScanner(stdout)
		if scanner.Scan() {
			ready <- scanner.Text()
		} else {
			ready <- ""
		}
	}()
	select {
	case line := <-ready:
		if line != "LOCKED" {
			t.Fatalf("python failed before locking: line=%q stderr=%s", line, stderr.String())
		}
	case <-time.After(15 * time.Second):
		t.Fatalf("timed out waiting for Python HostLock; stderr=%s", stderr.String())
	}

	if _, err := Acquire(lockPath, statePath); !IsCode(err, ErrCodeLockHeld) {
		t.Fatalf("Go Acquire while Python holds lock got %v, want host_lock_held", err)
	}
	if adm := CheckAdmission(lockPath, statePath); adm.Allowed || adm.Reason != ErrCodeLockHeld {
		t.Fatalf("Go CheckAdmission while Python holds lock got %+v, want host_lock_held", adm)
	}

	_, _ = stdin.Write([]byte("RELEASE\n"))
	_ = stdin.Close()
	if err := cmd.Wait(); err != nil {
		t.Fatalf("python lock holder exit error: %v\nstderr=%s", err, stderr.String())
	}

	if adm := CheckAdmission(lockPath, statePath); !adm.Allowed {
		t.Fatalf("expected Go CheckAdmission allowed after Python release, got %+v", adm)
	}
	lock, err := Acquire(lockPath, statePath)
	if err != nil {
		t.Fatalf("Go Acquire after Python release failed: %v", err)
	}
	_ = lock.Release()
}

func TestInteropGoMarkDirtyPythonReadsAndVerifies(t *testing.T) {
	dir := t.TempDir()
	lockPath := filepath.Join(dir, LockFileName)
	statePath := filepath.Join(dir, StateFileName)

	lock, err := Acquire(lockPath, statePath)
	if err != nil {
		t.Fatalf("Go Acquire: %v", err)
	}
	svc := ServiceProcess{
		PID: 510001, StartTicks: 777001,
		Workers: []WorkerProcess{{PID: 510002, StartTicks: 777002}},
	}
	if err := lock.AdmitLocalService(testScopeSHA, svc); err != nil {
		t.Fatalf("AdmitLocalService: %v", err)
	}
	token, err := lock.MarkDirty("run-go-1", "http://127.0.0.1:8080", 510001, 777001, "req-go-1", "run")
	if err != nil {
		t.Fatalf("MarkDirty: %v", err)
	}
	if err := lock.Release(); err != nil {
		t.Fatalf("Release: %v", err)
	}

	pyVerify := `
import json, sys
from pathlib import Path
import inferyard.runtime.lock as locking
from inferyard.errors import PreflightError

locking.LOCK_PATH = Path(sys.argv[1])
locking.STATE_PATH = Path(sys.argv[2])
expected_token = sys.argv[3]
expected_scope = sys.argv[4]

def dead_process(_pid):
    raise PreflightError("service_process_unavailable")

locking.process_start_ticks = dead_process
with locking.HostLock() as lk:
    assert lk.state["dirty"] is True
    assert lk.state["dirty_token"] == expected_token
    assert lk.state["run_id"] == "run-go-1"
    assert lk.state["endpoint"] == "http://127.0.0.1:8080"
    assert lk.state["request_id"] == "req-go-1"
    ls = lk.state["local_service"]
    assert ls["definition"] == "local-host-service.v1"
    assert ls["scope_sha256"] == expected_scope
    assert ls["service"]["workers"] == [{"pid": 510002, "start_ticks": 777002}]
    receipt = lk.verify_manual_recovery(
        expected_token,
        "recovered-by-python",
        {"server_pid": 520001, "process_start_ticks": 888001},
    )
    print(json.dumps(receipt))
`
	out, stderr, err := runPython(t, pyVerify, lockPath, statePath, token, testScopeSHA)
	if err != nil {
		t.Fatalf("python verification failed: %v\nstdout=%s\nstderr=%s", err, out, stderr)
	}
	var receipt map[string]any
	if err := json.Unmarshal([]byte(out), &receipt); err != nil || receipt["old_run_id"] != "run-go-1" || receipt["dirty_token"] != token {
		t.Fatalf("unexpected python recovery receipt: %q err=%v", out, err)
	}
}

func TestInteropPythonDirtyGoReadsAndCleansForPython(t *testing.T) {
	dir := t.TempDir()
	lockPath := filepath.Join(dir, LockFileName)
	statePath := filepath.Join(dir, StateFileName)

	pyDirty := `
import sys
from pathlib import Path
import inferyard.runtime.lock as locking

locking.LOCK_PATH = Path(sys.argv[1])
locking.STATE_PATH = Path(sys.argv[2])
scope = sys.argv[3]
with locking.HostLock() as lk:
    lk.local_service = {
        "definition": "local-host-service.v1",
        "scope_sha256": scope,
        "service": {"pid": 610001, "start_ticks": 999001, "workers": [{"pid": 610002, "start_ticks": 999002}]},
    }
    lk.dirty(
        "run-py-1",
        {"url": "http://127.0.0.1:9090", "server_pid": 610001, "process_start_ticks": 999001},
        "req-py-1",
    )
    print(lk.state["dirty_token"])
`
	token, stderr, err := runPython(t, pyDirty, lockPath, statePath, testScopeSHA)
	if err != nil || len(token) != 32 {
		t.Fatalf("python dirty failed: tok=%q err=%v stderr=%s", token, err, stderr)
	}

	st, err := ReadStateFile(statePath)
	if err != nil || !st.Dirty || st.DirtyToken != token || st.RunID != "run-py-1" || st.LocalService == nil {
		t.Fatalf("Go ReadStateFile mismatch: st=%+v err=%v", st, err)
	}
	if adm := CheckAdmission(lockPath, statePath); adm.Allowed || adm.Reason != "host_state_dirty" || adm.DirtyToken != token {
		t.Fatalf("Go CheckAdmission on python dirty state = %+v", adm)
	}

	lock, err := Acquire(lockPath, statePath)
	if err != nil {
		t.Fatalf("Go Acquire python dirty state: %v", err)
	}
	deadCheck := func(int64, int64) (bool, error) { return false, nil }
	if err := lock.VerifyManualRecovery(token, "recovered-by-go", 620001, 999009, deadCheck); err != nil {
		_ = lock.Release()
		t.Fatalf("Go VerifyManualRecovery failed: %v", err)
	}
	if err := lock.MarkClean(); err != nil {
		_ = lock.Release()
		t.Fatalf("Go MarkClean failed: %v", err)
	}
	if err := lock.Release(); err != nil {
		t.Fatalf("Go Release failed: %v", err)
	}

	pyCheckClean := `
import sys
from pathlib import Path
import inferyard.runtime.lock as locking

locking.LOCK_PATH = Path(sys.argv[1])
locking.STATE_PATH = Path(sys.argv[2])
expected_token = sys.argv[3]
with locking.HostLock() as lk:
    assert lk.state["dirty"] is False
    assert lk.state["dirty_token"] == expected_token
    assert lk.state["run_id"] == "run-py-1"
    assert lk.state["local_service"]["service"]["pid"] == 610001
print("OK")
`
	out, stderr, err := runPython(t, pyCheckClean, lockPath, statePath, token)
	if err != nil || out != "OK" {
		t.Fatalf("python check clean failed: out=%q err=%v stderr=%s", out, err, stderr)
	}
}
