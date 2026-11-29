package core

import (
	"context"
	"encoding/json"
	"inferyard/studio/internal/inferyard"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

func TestUpdateEngineVenvInUseGuardAndExecution(t *testing.T) {
	dir := t.TempDir()
	venvDir := filepath.Join(dir, "mlx-venv")
	binDir := filepath.Join(venvDir, "bin")
	if runtime.GOOS == "windows" {
		binDir = filepath.Join(venvDir, "Scripts")
	}
	_ = os.MkdirAll(binDir, 0o755)
	pyName := "python"
	if runtime.GOOS == "windows" {
		pyName = "python.exe"
	}
	pyPath := filepath.Join(binDir, pyName)
	_ = os.WriteFile(pyPath, []byte("#!/bin/sh\n"), 0o755)
	siteDir := filepath.Join(venvDir, "lib", "python3.12", "site-packages", "mlx_lm-0.31.0.dist-info")
	if runtime.GOOS == "windows" {
		siteDir = filepath.Join(venvDir, "Lib", "site-packages", "mlx_lm-0.31.0.dist-info")
	}
	_ = os.MkdirAll(siteDir, 0o755)
	_ = os.WriteFile(filepath.Join(siteDir, "METADATA"), []byte("Name: mlx-lm\nVersion: 0.31.0\n"), 0o644)
	mlxInst := filepath.Join(venvDir, "installation.json")
	rawMlx, _ := json.Marshal(map[string]any{
		"schema_version":    3,
		"definition":        "local-engine-installation.v1",
		"family":            "mlx-lm",
		"executable":        pyPath,
		"working_directory": venvDir,
		"runtime_roots":     []string{venvDir},
		"environment":       map[string]string{},
	})
	_ = os.WriteFile(mlxInst, rawMlx, 0o644)

	var gotSpec string
	doneCh := make(chan struct{})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	svc, err := New(ctx, Options{
		SettingsPath: filepath.Join(dir, "settings.json"),
		EngineUpdate: EngineUpdateOptions{
			Platform: "darwin/arm64",
			ExecUpgrade: func(_ context.Context, _ string, args ...string) (inferyard.Execution, error) {
				gotSpec = args[len(args)-1]
				_ = os.WriteFile(filepath.Join(siteDir, "METADATA"), []byte("Name: mlx-lm\nVersion: 0.32.2\n"), 0o644)
				close(doneCh)
				return inferyard.Execution{ExitCode: 0}, nil
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Shutdown(context.Background())

	svc.settingsMu.Lock()
	svc.settings.EngineInstallations = []string{mlxInst}
	svc.settingsMu.Unlock()

	reg := svc.Registry()
	if len(reg.Engines) != 1 {
		t.Fatalf("expected 1 registered engine, got %d", len(reg.Engines))
	}
	engName := reg.Engines[0].Name

	// 1a) Guard: block in-place venv upgrade when legacy StartEngine runs with basename-only Executable & cmd.Path.
	svc.mu.Lock()
	svc.engine = &engineEntry{
		cmd:   &exec.Cmd{Path: pyPath},
		state: EngineState{State: "running", Executable: filepath.Base(pyPath)},
	}
	svc.mu.Unlock()
	if _, apiErr := svc.UpdateEngine(engName); apiErr == nil || apiErr.Code != "engine_in_use" {
		t.Fatalf("expected engine_in_use error when legacy candidate engine active via cmd.Path, got %+v", apiErr)
	}
	svc.mu.Lock()
	svc.engine = nil
	// 1b) Guard: block in-place venv upgrade while a standalone service uses this engine.
	svc.services["svc-mlx"] = &engineEntry{
		cmd:   &exec.Cmd{Path: pyPath},
		state: EngineState{State: "running", EngineName: engName, Executable: filepath.Base(pyPath)},
	}
	svc.mu.Unlock()
	if _, apiErr := svc.UpdateEngine(engName); apiErr == nil || apiErr.Code != "engine_in_use" {
		t.Fatalf("expected engine_in_use error when service active, got %+v", apiErr)
	}

	// 2) Clear active service -> upgrade executes cleanly.
	svc.mu.Lock()
	delete(svc.services, "svc-mlx")
	svc.mu.Unlock()

	task, apiErr := svc.UpdateEngine(engName)
	if apiErr != nil {
		t.Fatalf("UpdateEngine failed: %+v", apiErr)
	}
	if task.Kind != "engine_update" || task.State != "downloading" {
		t.Fatalf("unexpected task: %+v", task)
	}

	select {
	case <-doneCh:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for venv upgrade execution")
	}
	if gotSpec != "mlx-lm==0.32.2" {
		t.Fatalf("expected pip spec mlx-lm==0.32.2, got %q", gotSpec)
	}

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		tasks := svc.Downloads()
		if len(tasks) > 0 && tasks[0].State == "done" {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if updates := svc.EngineUpdates(); updates[engName].HasUpdate {
		t.Fatalf("expected mlx-lm to be up to date after upgrade, got %+v", updates[engName])
	}
}
