package e2e

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"inferyard/studio/internal/core"
	"inferyard/studio/internal/inferyard"
)

func TestContextSpeedPublicCLI(t *testing.T) {
	uv, err := exec.LookPath("uv")
	if err != nil {
		t.Skip("mise uv required for public CLI fixture")
	}
	root := t.TempDir()
	if keep := os.Getenv("STUDIO_SPEED_E2E_ROOT"); keep != "" {
		root = keep
	}
	if err := os.MkdirAll(root, 0700); err != nil {
		t.Fatal(err)
	}
	output := filepath.Join(root, "output")
	project := filepath.Join(repoRoot(t), "cli")
	helper := filepath.Join(repoRoot(t), "studio", "tests", "e2e", "context_speed_bridge.py")
	cmd := exec.CommandContext(t.Context(), uv, "run", "--project", project, "--frozen", "pytest", "-p", "no:cacheprovider", helper, "--basetemp", filepath.Join(root, "fixture"), "-q")
	cmd.Dir = project
	cmd.Env = append(os.Environ(), "PYTHONPATH="+project, "PYTHONDONTWRITEBYTECODE=1", "STUDIO_BRIDGE_OUTPUT="+output)
	log, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("CLI fixture failed: %v\n%s", err, log)
	}
	raw, err := os.ReadFile(filepath.Join(output, "result.json"))
	if err != nil {
		t.Fatal(err)
	}
	result, err := inferyard.ParseContextSpeed(raw, 0)
	if err != nil {
		t.Fatalf("Studio rejected real CLI: %v", err)
	}
	if len(result.Samples) != 5 || result.Summary == nil || result.Measurement.ValidCount != 5 || result.Summary.Columns.Time.Median != 0.4 || result.Summary.Columns.Prefill.Median != 250 || result.Summary.Columns.Decode.Median != 510 {
		t.Fatalf("wrong production projection: %+v", result)
	}
	t.Logf("Synthetic CLI result and original hash evidence: %s", output)
}

func TestStartContextSpeed64KFreshWorkspace(t *testing.T) {
	if runtime.GOOS != "darwin" && runtime.GOOS != "windows" {
		t.Skip("context-speed community candidate requires darwin/arm64 or windows/x64")
	}
	cli := ResolveCLI(t)
	env := NewEnv(t, cli)
	ctx := context.Background()

	if err := os.MkdirAll(env.Models, 0o700); err != nil {
		t.Fatal(err)
	}
	modelFile := filepath.Join(env.Models, "fake-speed-262k.gguf")
	if err := os.WriteFile(modelFile, append(fakeGGUFWithContext(262144), make([]byte, 4096)...), 0o600); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS == "windows" {
		setupWindowsCommunityFake(t, env.Workspace)
	} else {
		t.Setenv("INFERYARD_E2E_STANDALONE_FAKE", "1")
		binary, err := os.Executable()
		if err != nil {
			t.Fatal(err)
		}
		engDir := filepath.Join(env.Workspace, "engines", "fake-llama")
		copyExecutableFile(t, binary, filepath.Join(engDir, "llama-server"))
		if err := os.WriteFile(filepath.Join(engDir, "libggml-metal.dylib"), []byte("metal-stub"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	service, err := core.New(ctx, env.Options)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		shutdownCtx, stop := context.WithTimeout(context.Background(), 30*time.Second)
		defer stop()
		_ = service.Shutdown(shutdownCtx)
	}()

	mustJSON := func(v any) json.RawMessage {
		data, _ := json.Marshal(v)
		return data
	}
	if _, e := service.UpdateSettings(map[string]json.RawMessage{
		"inferyard_path": mustJSON(cli),
		"workspace_root": mustJSON(env.Workspace),
	}); e != nil {
		t.Fatal(e)
	}
	_ = service.RefreshAssets()

	var modelName, engineName string
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		reg := service.Registry()
		for _, m := range reg.Models {
			if m.Available && m.Name == "fake-speed-262k.gguf" {
				modelName = m.Name
			}
		}
		for _, e := range reg.Engines {
			if strings.Contains(e.Path, "fake-llama") || strings.Contains(e.Name, "fake-llama") {
				engineName = e.Name
			}
		}
		if modelName != "" && engineName != "" {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if modelName == "" || engineName == "" {
		t.Fatalf("failed to discover fake speed assets: model=%q engine=%q", modelName, engineName)
	}

	// Wait for background RefreshDevice / RefreshAssets from UpdateSettings to settle,
	// and ensure CLI probe is warm so we measure only StartContextSpeed's own CLI calls.
	for time.Now().Before(deadline) {
		if !service.Device().Refreshing && !service.Registry().Refreshing {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	_ = service.Settings()
	beforeSeq := len(env.Recorder.Records())

	started, apiErr := service.StartContextSpeed(core.StartContextSpeedRequest{
		Model:   modelName,
		Engine:  engineName,
		Context: 65536,
	})
	if apiErr != nil {
		t.Fatalf("StartContextSpeed failed: %+v", apiErr)
	}

	// Wait until prepareContextSpeed finishes binding + planning and enters queued/running.
	var reachedRunningOrQueued bool
	var opsDir string
	waitDeadline := time.Now().Add(45 * time.Second)
	for time.Now().Before(waitDeadline) {
		for _, task := range service.RunTasks() {
			if task.TaskId != started.TaskId {
				continue
			}
			if task.State == "failed" {
				t.Fatalf("context-speed task failed during setup: %+v (stderr: %s)", task.Error, lastStderr(env.Recorder))
			}
			if task.ContextSpeed != nil {
				opsDir = task.ContextSpeed.Operations
				stage := task.ContextSpeed.Stage
				if stage == "queued" || stage == "running" || task.State == "running" || task.ContextSpeed.Plan != nil {
					reachedRunningOrQueued = true
					break
				}
			}
		}
		if reachedRunningOrQueued {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if !reachedRunningOrQueued {
		t.Fatalf("context-speed task did not reach queued/running within timeout; stderr=%s", lastStderr(env.Recorder))
	}

	_, _ = service.CancelRun(started.TaskId)

	records := env.Recorder.Records()[beforeSeq:]
	var preBindCLICmds []string
	for _, rec := range records {
		if len(rec.Argv) < 2 {
			continue
		}
		cmd := strings.Join(rec.Argv[1:min(len(rec.Argv), 3)], " ")
		if strings.HasPrefix(cmd, "--versions") {
			continue
		}
		if cmd == "config bind" {
			break
		}
		preBindCLICmds = append(preBindCLICmds, cmd)
	}
	if len(preBindCLICmds) != 1 || preBindCLICmds[0] != "config create" {
		t.Fatalf("expected strictly 1 pre-engine CLI call ('config create'), got %v", preBindCLICmds)
	}
	if _, err := os.Stat(filepath.Join(opsDir, "bound", "selected", "config.toml")); err != nil {
		t.Fatalf("expected bound config.toml to exist: %v", err)
	}
	if _, err := os.Stat(filepath.Join(opsDir, "plans", "selected", "plan.json")); err != nil {
		t.Fatalf("expected frozen plan.json to exist: %v", err)
	}
}
