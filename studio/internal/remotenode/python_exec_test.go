package remotenode

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"inferyard/studio/internal/remote"
)

func TestPythonExecutableResolutionPriorityAndUnavailable(t *testing.T) {
	root := t.TempDir()
	stateDir := filepath.Join(root, "state")
	if err := os.MkdirAll(stateDir, 0o700); err != nil {
		t.Fatalf("mkdir stateDir: %v", err)
	}

	makeFakeBin := func(rel string) string {
		p := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatalf("mkdir %s: %v", p, err)
		}
		if err := os.WriteFile(p, []byte("#!/bin/sh\n"), 0o700); err != nil {
			t.Fatalf("write %s: %v", p, err)
		}
		return p
	}

	pyExplicit := makeFakeBin("explicit/python")
	pyMig := makeFakeBin("mig/python")
	pyCfg := makeFakeBin("cfg/python")
	pyEnv := makeFakeBin("env/python")
	uvBin := makeFakeBin("uvhome/bin/uv")
	pyName := "python3"
	if runtime.GOOS == "windows" {
		pyName = "python.exe"
	}
	pyUVSibling := makeFakeBin(filepath.Join("uvhome", "bin", pyName))

	t.Setenv(pythonEnvVar, pyEnv)
	t.Setenv("UV_TOOL_DIR", "")
	t.Setenv("XDG_DATA_HOME", "")
	t.Setenv("APPDATA", "")
	t.Setenv("LOCALAPPDATA", "")
	t.Setenv("HOME", filepath.Join(root, "empty-home"))
	t.Setenv("USERPROFILE", filepath.Join(root, "empty-home"))
	t.Setenv("PATH", "")

	migPath := filepath.Join(stateDir, MigrationFileName)
	rawMig, _ := json.Marshal(map[string]any{"migration_id": "mig-p1", "state": "candidate_started", "python_executable": pyMig})
	if err := os.WriteFile(migPath, rawMig, 0o600); err != nil {
		t.Fatalf("write migration.json: %v", err)
	}
	if err := MarkMigrationCommitted(stateDir, "mig-p1"); err != nil {
		t.Fatalf("MarkMigrationCommitted: %v", err)
	}
	if got := readJSONStringField(migPath, "python_executable"); got != pyMig {
		t.Fatalf("MarkMigrationCommitted lost python_executable: got %q want %q", got, pyMig)
	}

	got, err := ResolvePythonExecutable(PythonExecOptions{
		StateDir: stateDir, PythonExecutable: pyExplicit, ConfigPythonExecutable: pyCfg, UVPath: uvBin,
	})
	if err != nil || got != pyExplicit {
		t.Fatalf("priority 1 got (%q, %v), want %q", got, err, pyExplicit)
	}

	got, err = ResolvePythonExecutable(PythonExecOptions{
		StateDir: stateDir, ConfigPythonExecutable: pyCfg, UVPath: uvBin,
	})
	if err != nil || got != pyMig {
		t.Fatalf("priority 2a got (%q, %v), want %q", got, err, pyMig)
	}

	_ = os.Remove(migPath)
	got, err = ResolvePythonExecutable(PythonExecOptions{
		StateDir: stateDir, ConfigPythonExecutable: pyCfg, UVPath: uvBin,
	})
	if err != nil || got != pyCfg {
		t.Fatalf("priority 2b got (%q, %v), want %q", got, err, pyCfg)
	}

	got, err = ResolvePythonExecutable(PythonExecOptions{StateDir: stateDir, UVPath: uvBin})
	if err != nil || got != pyEnv {
		t.Fatalf("priority 3 got (%q, %v), want %q", got, err, pyEnv)
	}

	t.Setenv(pythonEnvVar, "")
	got, err = ResolvePythonExecutable(PythonExecOptions{StateDir: stateDir, UVPath: uvBin})
	if err != nil || got != pyUVSibling {
		t.Fatalf("priority 4 got (%q, %v), want %q", got, err, pyUVSibling)
	}

	if _, rpcErr := runOneShotPythonWorker(context.Background(), PythonExecOptions{StateDir: stateDir}, "report-export", map[string]any{}); rpcErr == nil || rpcErr.Code != "python_runtime_unavailable" {
		t.Fatalf("expected python_runtime_unavailable RPCError, got %+v", rpcErr)
	}

	relResolved, err := ResolveStateDir(filepath.Join(".", "relative-node-state"))
	if err != nil || !filepath.IsAbs(relResolved) {
		t.Fatalf("expected absolute stateDir for relative input, got %q (err=%v)", relResolved, err)
	}
}

func TestResolvePythonExecutableProbesBarePathCandidates(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell stub probe test targets POSIX")
	}
	root := t.TempDir()
	stateDir := filepath.Join(root, "state")
	if err := os.MkdirAll(stateDir, 0o700); err != nil {
		t.Fatal(err)
	}
	binDir := filepath.Join(root, "bin")
	if err := os.MkdirAll(binDir, 0o700); err != nil {
		t.Fatal(err)
	}

	// System python3 without inferyard exits non-zero on find_spec('inferyard').
	py3NoInferyard := filepath.Join(binDir, "python3")
	if err := os.WriteFile(py3NoInferyard, []byte("#!/bin/sh\nexit 1\n"), 0o700); err != nil {
		t.Fatal(err)
	}

	t.Setenv(pythonEnvVar, "")
	t.Setenv("UV_TOOL_DIR", "")
	t.Setenv("XDG_DATA_HOME", "")
	t.Setenv("HOME", filepath.Join(root, "empty-home"))
	t.Setenv("PATH", binDir)

	if got, err := ResolvePythonExecutable(PythonExecOptions{StateDir: stateDir}); err == nil {
		t.Fatalf("expected ErrPythonRuntimeUnavailable when PATH python3 lacks inferyard, got %q", got)
	}
	if _, rpcErr := runOneShotPythonWorker(context.Background(), PythonExecOptions{StateDir: stateDir}, "report-export", map[string]any{}); rpcErr == nil || rpcErr.Code != "python_runtime_unavailable" {
		t.Fatalf("expected python_runtime_unavailable when PATH python3 lacks inferyard, got %+v", rpcErr)
	}

	// When a second PATH candidate ("python") reports inferyard present, it is selected cleanly.
	pyWithInferyard := filepath.Join(binDir, "python")
	if err := os.WriteFile(pyWithInferyard, []byte("#!/bin/sh\nexit 0\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	got, err := ResolvePythonExecutable(PythonExecOptions{StateDir: stateDir})
	if err != nil || got != pyWithInferyard {
		t.Fatalf("ResolvePythonExecutable with valid PATH python = (%q, %v), want %q", got, err, pyWithInferyard)
	}
}

func waitPeerEventName(t *testing.T, events <-chan remote.HubEvent, eventName string) remote.HubEvent {
	t.Helper()
	timer := time.NewTimer(5 * time.Second)
	defer timer.Stop()
	for {
		select {
		case ev := <-events:
			if ev.Type == remote.HubEventPeerEvent && ev.EventName == eventName {
				return ev
			}
		case <-timer.C:
			t.Fatalf("timed out waiting for peer event %q", eventName)
		}
	}
}
