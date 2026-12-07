package e2e

import (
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
	if strings.TrimSpace(os.Getenv("STUDIO_SPEED_E2E_ROOT")) == "" {
		allowParallel(t)
	}
	uv, err := exec.LookPath("uv")
	if err != nil {
		skipOrFailOnCI(t, "mise uv required for public CLI fixture")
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
	if len(result.Samples) != 5 || result.Summary == nil || result.Measurement.ValidCount != 5 ||
		result.Summary.Columns.Time.Median != 0.4 || result.Summary.Columns.Prefill.Median != 250 || result.Summary.Columns.Decode.Median != 510 {
		t.Fatalf("wrong production projection: %+v", result)
	}
	t.Logf("Synthetic CLI result and original hash evidence: %s", output)
}

func TestStartContextSpeed64KFreshWorkspace(t *testing.T) {
	allowParallel(t)
	if runtime.GOOS != "darwin" && runtime.GOOS != "windows" {
		t.Skip("context-speed community candidate requires darwin/arm64 or windows/x64")
	}
	cli := ResolveCLI(t)
	env := NewEnv(t, cli)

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
		engDir := filepath.Join(env.Workspace, "engines", "fake-llama")
		stageFakeEngineBinary(t, filepath.Join(engDir, "llama-server"), "standalone")
		if err := os.WriteFile(filepath.Join(engDir, "libggml-metal.dylib"), []byte("metal-stub"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	service := newTestService(t, env, 30*time.Second, false)
	updateSettings(t, service, map[string]any{"inferyard_path": cli, "workspace_root": env.Workspace})
	_ = service.RefreshAssets()
	modelName, engineName := discoverFakeAssets(t, service, func(m core.ModelAsset) bool {
		return m.Name == "fake-speed-262k.gguf"
	})
	waitUntil(t, 30*time.Second, 25*time.Millisecond, "device and registry idle", func() bool {
		return !service.Device().Refreshing && !service.Registry().Refreshing
	})
	_ = service.Settings()
	beforeSeq := len(env.Recorder.Records())

	started, apiErr := service.StartContextSpeed(core.StartContextSpeedRequest{
		Model: modelName, Engine: engineName, Context: 65536,
	})
	if apiErr != nil {
		t.Fatalf("StartContextSpeed failed: %+v", apiErr)
	}

	var opsDir string
	waitUntil(t, 45*time.Second, 50*time.Millisecond, "context-speed queued/running; stderr="+lastStderr(env.Recorder), func() bool {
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
					return true
				}
			}
		}
		return false
	})
	_, _ = service.CancelRun(started.TaskId)

	var preBindCLICmds []string
	for _, rec := range env.Recorder.Records()[beforeSeq:] {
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
	for _, rel := range []string{filepath.Join("bound", "selected", "config.toml"), filepath.Join("plans", "selected", "plan.json")} {
		if _, err := os.Stat(filepath.Join(opsDir, rel)); err != nil {
			t.Fatalf("expected %s to exist: %v", rel, err)
		}
	}
}
