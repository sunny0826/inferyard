package runtime

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"inferyard/internal/reporting"
)

func TestEngineFitPlanPrepareAndWrite(t *testing.T) {
	tmp := t.TempDir()
	modelDir := filepath.Join(tmp, "qwen-dir")
	efWriteTestModelDir(t, modelDir)

	// v4 plan with memory stop override and custom prompts.
	promptsFile := filepath.Join(tmp, "prompts.json")
	if err := os.WriteFile(promptsFile, []byte(`[{"id":"math-1","prompt":"1+1?"}]`), 0o600); err != nil {
		t.Fatal(err)
	}
	override := "dedicated test host with verified headroom"
	maxTok := 32
	timeout := 15.0
	planDir := filepath.Join(tmp, "plan-v4")
	res := ExecuteEngineFitPlan(context.Background(), EngineFitPlanOptions{
		ModelPath:                modelDir,
		Engines:                  []string{"vllm", "mlx-lm"},
		PromptsPath:              promptsFile,
		MaxTokens:                &maxTok,
		RequestTimeoutSeconds:    &timeout,
		MemoryStopOverrideReason: &override,
		OutDir:                   planDir,
		HostIdentityFn:           func() (map[string]any, error) { return efFakeHostIdentity("Darwin"), nil },
	})
	if res.ExitCode != 0 || res.Status != "frozen" || res.Details["definition"] != "engine_fit_plan.v4" {
		t.Fatalf("ExecuteEngineFitPlan v4 = %+v", res)
	}
	loaded, err := reporting.LoadEngineFitPlan(filepath.Join(planDir, "plan.json"))
	if err != nil {
		t.Fatalf("LoadEngineFitPlan: %v", err)
	}
	if loaded["plan_id"] != res.Details["plan_id"] {
		t.Fatalf("plan_id mismatch: %v vs %v", loaded["plan_id"], res.Details["plan_id"])
	}

	// Out dir already exists -> exit 2 blocked invalid_input.
	resDup := ExecuteEngineFitPlan(context.Background(), EngineFitPlanOptions{
		ModelPath:      modelDir,
		OutDir:         planDir,
		HostIdentityFn: func() (map[string]any, error) { return efFakeHostIdentity("Darwin"), nil },
	})
	if resDup.ExitCode != 2 || resDup.Status != "blocked" {
		t.Fatalf("expected blocked for existing out dir, got %+v", resDup)
	}

	// Out dir inside model directory -> exit 2 blocked.
	resInside := ExecuteEngineFitPlan(context.Background(), EngineFitPlanOptions{
		ModelPath:      modelDir,
		OutDir:         filepath.Join(modelDir, "sub-plan"),
		HostIdentityFn: func() (map[string]any, error) { return efFakeHostIdentity("Darwin"), nil },
	})
	if resInside.ExitCode != 2 || resInside.Status != "blocked" {
		t.Fatalf("expected blocked for out inside model, got %+v", resInside)
	}

	// Cancelled context -> exit 130 interrupted ["cancelled"].
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	resCancel := ExecuteEngineFitPlan(ctx, EngineFitPlanOptions{
		ModelPath: modelDir,
		OutDir:    filepath.Join(tmp, "cancelled-plan"),
	})
	if resCancel.ExitCode != 130 || resCancel.Status != "interrupted" || !slices.Equal(resCancel.Limitations, []string{"cancelled"}) {
		t.Fatalf("expected cancelled 130, got %+v", resCancel)
	}
}

func TestEngineFitRunLlamaCppAndMLXEndToEnd(t *testing.T) {
	tmp := t.TempDir()
	lockPath, statePath := efLockPaths(t)

	// 1. GGUF + llama-cpp on fake localhost server (v4 plan with memory override).
	gguf := filepath.Join(tmp, "tiny.gguf")
	efWriteTestGGUF(t, gguf)
	override := "dedicated local test machine"
	maxTok := 32
	timeout := 10.0
	promptsFile := filepath.Join(tmp, "cases.json")
	if err := os.WriteFile(promptsFile, []byte(`[{"id":"c1","prompt":"What is 17 + 25?"},{"id":"c2","prompt":"Say ok."}]`), 0o600); err != nil {
		t.Fatal(err)
	}
	ggufPlanDir := filepath.Join(tmp, "gguf-plan")
	if _, err := WriteEngineFitPlan(context.Background(), EngineFitPlanOptions{
		ModelPath:                gguf,
		Engines:                  []string{"llama-cpp"},
		PromptsPath:              promptsFile,
		MaxTokens:                &maxTok,
		RequestTimeoutSeconds:    &timeout,
		MemoryStopOverrideReason: &override,
		OutDir:                   ggufPlanDir,
		HostIdentityFn:           func() (map[string]any, error) { return efFakeHostIdentity("Darwin"), nil },
	}); err != nil {
		t.Fatalf("WriteEngineFitPlan gguf: %v", err)
	}
	llamaSrv := newEFFakeServer(t, "llama-cpp", "tiny-gguf", "", "42")
	llamaOut := filepath.Join(tmp, "llama-run")
	llamaRes := ExecuteEngineFitRun(context.Background(), EngineFitRunOptions{
		PlanPath:           filepath.Join(ggufPlanDir, "plan.json"),
		Engine:             "llama-cpp",
		EndpointURL:        llamaSrv.server.URL,
		ServerPID:          4242,
		ServedModel:        "tiny-gguf",
		OutDir:             llamaOut,
		LockPath:           lockPath,
		StatePath:          statePath,
		PlatformSystem:     "Darwin",
		HostIdentityFn:     func() (map[string]any, error) { return efFakeHostIdentity("Darwin"), nil },
		BindServiceFn:      func(e, m string, pid int, u string) (map[string]any, error) { return efFakeBinding(e, m, "Darwin", pid, 999111, u), nil },
		CheckServiceFn:     func(map[string]any) error { return nil },
		ResourceSnapshotFn: func(map[string]any) map[string]any { return efFakeResourceSnapshot("Darwin", 2<<30) },
		TemperatureFn:      efFakeTempFn("Darwin"),
		DiskFreeFn:         func(string) (int64, error) { return 10 << 30, nil },
	})
	if llamaRes.ExitCode != 0 || llamaRes.Status != "completed" || llamaRes.Completeness != "complete" {
		t.Fatalf("llama-cpp run failed: %+v", llamaRes)
	}
	verLlama, err := reporting.VerifyEngineFit(context.Background(), llamaOut)
	if err != nil || verLlama.ExitCode != 0 || verLlama.Status != "verified" {
		t.Fatalf("VerifyEngineFit(llama-cpp) = %+v err=%v", verLlama, err)
	}
	efVerifyWithPythonIfAvailable(t, llamaOut)

	// 2. Directory + mlx-lm and vllm on fake localhost servers -> compare -> verify (Go + Python).
	modelDir := filepath.Join(tmp, "dir-model")
	efWriteTestModelDir(t, modelDir)
	dirPlanDir := filepath.Join(tmp, "dir-plan")
	if _, err := WriteEngineFitPlan(context.Background(), EngineFitPlanOptions{
		ModelPath:             modelDir,
		Engines:               []string{"vllm", "mlx-lm"},
		PromptsPath:           promptsFile,
		MaxTokens:             &maxTok,
		RequestTimeoutSeconds: &timeout,
		OutDir:                dirPlanDir,
		HostIdentityFn:        func() (map[string]any, error) { return efFakeHostIdentity("Darwin"), nil },
	}); err != nil {
		t.Fatalf("WriteEngineFitPlan dir: %v", err)
	}
	runOne := func(engine, outDir string) {
		srv := newEFFakeServer(t, engine, "qwen-dir", "", "ok")
		res := ExecuteEngineFitRun(context.Background(), EngineFitRunOptions{
			PlanPath:           filepath.Join(dirPlanDir, "plan.json"),
			Engine:             engine,
			EndpointURL:        srv.server.URL,
			ServerPID:          5151,
			ServedModel:        "qwen-dir",
			OutDir:             outDir,
			LockPath:           lockPath,
			StatePath:          statePath,
			PlatformSystem:     "Darwin",
			HostIdentityFn:     func() (map[string]any, error) { return efFakeHostIdentity("Darwin"), nil },
			BindServiceFn:      func(e, m string, pid int, u string) (map[string]any, error) { return efFakeBinding(e, m, "Darwin", pid, 888222, u), nil },
			CheckServiceFn:     func(map[string]any) error { return nil },
			ResourceSnapshotFn: func(map[string]any) map[string]any { return efFakeResourceSnapshot("Darwin", 2<<30) },
			TemperatureFn:      efFakeTempFn("Darwin"),
			DiskFreeFn:         func(string) (int64, error) { return 10 << 30, nil },
		})
		if res.ExitCode != 0 || res.Status != "completed" {
			t.Fatalf("%s run failed: %+v", engine, res)
		}
		if v, err := reporting.VerifyEngineFit(context.Background(), outDir); err != nil || v.ExitCode != 0 {
			t.Fatalf("VerifyEngineFit(%s) = %+v err=%v", engine, v, err)
		}
		efVerifyWithPythonIfAvailable(t, outDir)
	}
	vllmOut := filepath.Join(tmp, "vllm-run")
	mlxOut := filepath.Join(tmp, "mlx-run")
	runOne("vllm", vllmOut)
	runOne("mlx-lm", mlxOut)

	compOut := filepath.Join(tmp, "compare-out")
	compExec := reporting.ExecuteEngineFitCompare(context.Background(), []string{vllmOut, mlxOut}, compOut)
	if compExec.ExitCode != 0 || compExec.Status != "compared" {
		t.Fatalf("ExecuteEngineFitCompare = %+v", compExec)
	}
	if v, err := reporting.VerifyEngineFit(context.Background(), compOut); err != nil || v.ExitCode != 0 {
		t.Fatalf("VerifyEngineFit(comparison) = %+v err=%v", v, err)
	}
	efVerifyWithPythonIfAvailable(t, compOut)
}

func TestEngineFitRunRedactionSafetyCancelAndRecovery(t *testing.T) {
	tmp := t.TempDir()
	lockPath, statePath := efLockPaths(t)
	gguf := filepath.Join(tmp, "m.gguf")
	efWriteTestGGUF(t, gguf)
	promptsFile := filepath.Join(tmp, "p.json")
	if err := os.WriteFile(promptsFile, []byte(`[{"id":"c1","prompt":"hello"},{"id":"c2","prompt":"world"}]`), 0o600); err != nil {
		t.Fatal(err)
	}
	maxTok := 16
	timeout := 10.0
	planDir := filepath.Join(tmp, "plan")
	if _, err := WriteEngineFitPlan(context.Background(), EngineFitPlanOptions{
		ModelPath:             gguf,
		Engines:               []string{"llama-cpp"},
		PromptsPath:           promptsFile,
		MaxTokens:             &maxTok,
		RequestTimeoutSeconds: &timeout,
		OutDir:                planDir,
		HostIdentityFn:        func() (map[string]any, error) { return efFakeHostIdentity("Darwin"), nil },
	}); err != nil {
		t.Fatal(err)
	}
	planFile := filepath.Join(planDir, "plan.json")

	// 1. Secret redaction in response text.
	const secretEnv = "INFERYARD_TEST_EF_SECRET"
	const secretVal = "super-secret-fit-token-xyz"
	t.Setenv(secretEnv, secretVal)
	redSrv := newEFFakeServer(t, "llama-cpp", "m", secretVal, "leaked:"+secretVal)
	redOut := filepath.Join(tmp, "redacted-run")
	redRes := ExecuteEngineFitRun(context.Background(), EngineFitRunOptions{
		PlanPath:           planFile,
		Engine:             "llama-cpp",
		EndpointURL:        redSrv.server.URL,
		ServerPID:          6001,
		ServedModel:        "m",
		APIKeyEnv:          secretEnv,
		OutDir:             redOut,
		LockPath:           lockPath,
		StatePath:          statePath,
		PlatformSystem:     "Darwin",
		HostIdentityFn:     func() (map[string]any, error) { return efFakeHostIdentity("Darwin"), nil },
		BindServiceFn:      func(e, m string, pid int, u string) (map[string]any, error) { return efFakeBinding(e, m, "Darwin", pid, 111222, u), nil },
		CheckServiceFn:     func(map[string]any) error { return nil },
		ResourceSnapshotFn: func(map[string]any) map[string]any { return efFakeResourceSnapshot("Darwin", 2<<30) },
		TemperatureFn:      efFakeTempFn("Darwin"),
		DiskFreeFn:         func(string) (int64, error) { return 10 << 30, nil },
	})
	if redRes.ExitCode != 0 || !slices.Contains(redRes.Limitations, "output_credential_redacted") {
		t.Fatalf("expected output_credential_redacted: %+v", redRes)
	}
	reqBytes, err := os.ReadFile(filepath.Join(redOut, "requests.json"))
	if err != nil || strings.Contains(string(reqBytes), secretVal) || !strings.Contains(string(reqBytes), "[REDACTED]") {
		t.Fatalf("secret was not redacted in requests.json: %s", reqBytes)
	}

	// 2. Pre-run ctx cancellation -> exit 130, status "interrupted", limitations ["cancelled"].
	preCtx, preCancel := context.WithCancel(context.Background())
	preCancel()
	preRes := ExecuteEngineFitRun(preCtx, EngineFitRunOptions{
		PlanPath: planFile, Engine: "llama-cpp", EndpointURL: redSrv.server.URL,
		ServerPID: 6001, ServedModel: "m", OutDir: filepath.Join(tmp, "pre-cancel"),
	})
	if preRes.ExitCode != 130 || preRes.Status != "interrupted" || !slices.Equal(preRes.Limitations, []string{"cancelled"}) {
		t.Fatalf("pre-run cancel = %+v", preRes)
	}

	// 3. Mid-run ctx cancellation -> exit 130, sealed incomplete run, dirty lock with recovery_token.
	chatStarted := make(chan struct{}, 1)
	slowSrv := newEFFakeServer(t, "llama-cpp", "m", "", "ok")
	slowSrv.delay = 2 * time.Second
	slowSrv.onChatStart = func() {
		select {
		case chatStarted <- struct{}{}:
		default:
		}
	}
	midCtx, midCancel := context.WithCancel(context.Background())
	go func() {
		<-chatStarted
		midCancel()
	}()
	midOut := filepath.Join(tmp, "mid-cancel")
	midRes := ExecuteEngineFitRun(midCtx, EngineFitRunOptions{
		PlanPath:           planFile,
		Engine:             "llama-cpp",
		EndpointURL:        slowSrv.server.URL,
		ServerPID:          7001,
		ServedModel:        "m",
		OutDir:             midOut,
		LockPath:           lockPath,
		StatePath:          statePath,
		PlatformSystem:     "Darwin",
		GuardInterval:      50 * time.Millisecond,
		HostIdentityFn:     func() (map[string]any, error) { return efFakeHostIdentity("Darwin"), nil },
		BindServiceFn:      func(e, m string, pid int, u string) (map[string]any, error) { return efFakeBinding(e, m, "Darwin", pid, 777111, u), nil },
		CheckServiceFn:     func(map[string]any) error { return nil },
		ResourceSnapshotFn: func(map[string]any) map[string]any { return efFakeResourceSnapshot("Darwin", 2<<30) },
		TemperatureFn:      efFakeTempFn("Darwin"),
		DiskFreeFn:         func(string) (int64, error) { return 10 << 30, nil },
	})
	if midRes.ExitCode != 130 || midRes.Status != "interrupted" || midRes.Completeness != "incomplete" {
		t.Fatalf("mid-run cancel = %+v", midRes)
	}
	if !slices.Contains(midRes.Limitations, "cancelled") || midRes.Details["stop_reason"] != "cancelled" {
		t.Fatalf("mid-run cancel details/lims = %+v", midRes)
	}
	token, _ := midRes.Details["recovery_token"].(string)
	if len(token) != 32 {
		t.Fatalf("expected 32-hex recovery_token on dirty lock, got %q", token)
	}
	if v, err := reporting.VerifyEngineFit(context.Background(), midOut); err != nil || v.ExitCode != 0 {
		t.Fatalf("VerifyEngineFit(mid-cancel) = %+v err=%v", v, err)
	}
	efVerifyWithPythonIfAvailable(t, midOut)

	// 4. Next run recovers dirty lock using token + note + new server PID/ticks, then hits memory stop!
	fastSrv := newEFFakeServer(t, "llama-cpp", "m", "", "ok")
	callN := 0
	memOut := filepath.Join(tmp, "mem-stop")
	memRes := ExecuteEngineFitRun(context.Background(), EngineFitRunOptions{
		PlanPath:            planFile,
		Engine:              "llama-cpp",
		EndpointURL:         fastSrv.server.URL,
		ServerPID:           7002,
		ServedModel:         "m",
		RecoveryConfirm:     token,
		RecoveryNote:        "restarted local server after interrupt",
		OutDir:              memOut,
		LockPath:            lockPath,
		StatePath:           statePath,
		PlatformSystem:      "Darwin",
		HostIdentityFn:      func() (map[string]any, error) { return efFakeHostIdentity("Darwin"), nil },
		BindServiceFn:       func(e, m string, pid int, u string) (map[string]any, error) { return efFakeBinding(e, m, "Darwin", pid, 777222, u), nil },
		CheckServiceFn:      func(map[string]any) error { return nil },
		ProcessStartTicksFn: func(pid int) (int64, error) { return 0, os.ErrNotExist },
		ResourceSnapshotFn: func(map[string]any) map[string]any {
			callN++
			if callN >= 2 {
				return efFakeResourceSnapshot("Darwin", 64<<20) // below 512 MiB plan threshold
			}
			return efFakeResourceSnapshot("Darwin", 2<<30)
		},
		TemperatureFn: efFakeTempFn("Darwin"),
		DiskFreeFn:    func(string) (int64, error) { return 10 << 30, nil },
	})
	if memRes.ExitCode != 3 || memRes.Status != "stopped" || memRes.Details["stop_reason"] != "memory_safety_threshold_reached" {
		t.Fatalf("expected memory_safety_threshold_reached stop, got %+v", memRes)
	}
	if v, err := reporting.VerifyEngineFit(context.Background(), memOut); err != nil || v.ExitCode != 0 {
		t.Fatalf("VerifyEngineFit(mem-stop) = %+v err=%v", v, err)
	}
	efVerifyWithPythonIfAvailable(t, memOut)
}
