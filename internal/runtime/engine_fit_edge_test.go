package runtime

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"inferyard/internal/reporting"
)

func TestEngineFitWindowsRunAndPlatformGuards(t *testing.T) {
	tmp := t.TempDir()
	lockPath, statePath := efLockPaths(t)
	gguf := filepath.Join(tmp, "win-model.gguf")
	efWriteTestGGUF(t, gguf)
	promptsFile := filepath.Join(tmp, "prompts.json")
	if err := os.WriteFile(promptsFile, []byte(`[{"id":"w1","prompt":"Reply ok"}]`), 0o600); err != nil {
		t.Fatal(err)
	}
	maxTok := 16
	timeout := 10.0
	planDir := filepath.Join(tmp, "win-plan")
	if _, err := WriteEngineFitPlan(context.Background(), EngineFitPlanOptions{
		ModelPath:             gguf,
		Engines:               []string{"llama-cpp"},
		PromptsPath:           promptsFile,
		MaxTokens:             &maxTok,
		RequestTimeoutSeconds: &timeout,
		OutDir:                planDir,
		HostIdentityFn:        func() (map[string]any, error) { return efFakeHostIdentity("Windows"), nil },
	}); err != nil {
		t.Fatalf("WriteEngineFitPlan windows: %v", err)
	}
	planFile := filepath.Join(planDir, "plan.json")

	// Platform guards.
	resOllama := ExecuteEngineFitRun(context.Background(), EngineFitRunOptions{
		PlanPath: planFile, Engine: "ollama", PlatformSystem: "Darwin",
		EndpointURL: "http://127.0.0.1:11434", ServerPID: 100, ServedModel: "m", OutDir: filepath.Join(tmp, "o"),
	})
	if resOllama.ExitCode != 2 || len(resOllama.Limitations) != 1 || resOllama.Limitations[0] != "ollama_service_idle_observation_unavailable" {
		t.Fatalf("expected ollama blocked, got %+v", resOllama)
	}
	resWinVLLM := ExecuteEngineFitRun(context.Background(), EngineFitRunOptions{
		PlanPath: planFile, Engine: "vllm", PlatformSystem: "Windows",
		EndpointURL: "http://127.0.0.1:8000", ServerPID: 100, ServedModel: "m", OutDir: filepath.Join(tmp, "wv"),
	})
	if resWinVLLM.ExitCode != 2 || len(resWinVLLM.Limitations) != 1 || resWinVLLM.Limitations[0] != "engine_fit_windows_engine_unavailable" {
		t.Fatalf("expected windows vllm blocked, got %+v", resWinVLLM)
	}
	resLinuxMLX := ExecuteEngineFitRun(context.Background(), EngineFitRunOptions{
		PlanPath: planFile, Engine: "mlx-lm", PlatformSystem: "Linux",
		EndpointURL: "http://127.0.0.1:8000", ServerPID: 100, ServedModel: "m", OutDir: filepath.Join(tmp, "lm"),
	})
	if resLinuxMLX.ExitCode != 2 || len(resLinuxMLX.Limitations) != 1 || resLinuxMLX.Limitations[0] != "engine_fit_engine_requires_native_macos" {
		t.Fatalf("expected linux mlx blocked, got %+v", resLinuxMLX)
	}

	// Windows v6 llama-cpp GGUF run -> verified by Go AND Python!
	srv := newEFFakeServer(t, "llama-cpp", "win-model", "", "ok")
	winOut := filepath.Join(tmp, "win-run")
	resWin := ExecuteEngineFitRun(context.Background(), EngineFitRunOptions{
		PlanPath:           planFile,
		Engine:             "llama-cpp",
		EndpointURL:        srv.server.URL,
		ServerPID:          9001,
		ServedModel:        "win-model",
		OutDir:             winOut,
		LockPath:           lockPath,
		StatePath:          statePath,
		PlatformSystem:     "Windows",
		HostIdentityFn:     func() (map[string]any, error) { return efFakeHostIdentity("Windows"), nil },
		BindServiceFn:      func(e, m string, pid int, u string) (map[string]any, error) { return efFakeBinding(e, m, "Windows", pid, 133800000000000000, u), nil },
		CheckServiceFn:     func(map[string]any) error { return nil },
		ResourceSnapshotFn: func(map[string]any) map[string]any { return efFakeResourceSnapshot("Windows", 2<<30) },
		TemperatureFn:      efFakeTempFn("Windows"),
		DiskFreeFn:         func(string) (int64, error) { return 10 << 30, nil },
	})
	if resWin.ExitCode != 0 || resWin.Status != "completed" {
		t.Fatalf("Windows v6 run failed: %+v", resWin)
	}
	ver, err := reporting.VerifyEngineFit(context.Background(), winOut)
	if err != nil || ver.ExitCode != 0 || ver.Details["run"].(map[string]any)["definition"] != "engine_fit_run.v6" {
		t.Fatalf("VerifyEngineFit(windows v6) = %+v err=%v", ver, err)
	}
	efVerifyWithPythonIfAvailable(t, winOut)
}

func TestEngineFitRawPathSymlinkAndSpaces(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlink traversal test runs on unix")
	}
	tmp := t.TempDir()
	realBase := filepath.Join(tmp, "real-base")
	targetSub := filepath.Join(realBase, "sub")
	if err := os.MkdirAll(targetSub, 0o700); err != nil {
		t.Fatal(err)
	}
	// Symlink points to real-base/sub; raw path link/../ out-space  must resolve to real-base/ out-space !
	link := filepath.Join(tmp, "link")
	if err := os.Symlink(targetSub, link); err != nil {
		t.Fatal(err)
	}
	modelDir := filepath.Join(tmp, " model with spaces ")
	efWriteTestModelDir(t, modelDir)

	rawOut := link + "/../ plan with spaces "
	if _, err := WriteEngineFitPlan(context.Background(), EngineFitPlanOptions{
		ModelPath:      modelDir,
		Engines:        []string{"vllm"},
		OutDir:         rawOut,
		HostIdentityFn: func() (map[string]any, error) { return efFakeHostIdentity("Darwin"), nil },
	}); err != nil {
		t.Fatalf("WriteEngineFitPlan raw symlink+space path: %v", err)
	}
	expectedPlan := filepath.Join(realBase, " plan with spaces ", "plan.json")
	if _, err := os.Stat(expectedPlan); err != nil {
		t.Fatalf("expected plan at symlink-resolved path %q, got err: %v", expectedPlan, err)
	}
	if _, err := reporting.LoadEngineFitPlan(expectedPlan); err != nil {
		t.Fatalf("LoadEngineFitPlan(%q): %v", expectedPlan, err)
	}
}
