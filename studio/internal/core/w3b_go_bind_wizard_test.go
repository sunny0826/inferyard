package core

import (
	"context"
	"errors"
	"fmt"
	"inferyard/internal/bundles"
	iyconfig "inferyard/internal/config"
	"inferyard/internal/evidence"
	"inferyard/internal/preparation"
	"inferyard/internal/provisioning"
	"inferyard/studio/internal/inferyard"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestW3bBindCandidateRunConfigAndErrorMappingsWithoutCLI(t *testing.T) {
	ws, err := canonical(t.TempDir())
	must(t, err)
	s := newNoCLIW3aService(t, ws)
	results := filepath.Join(ws, "results")
	mustMkdir(t, results)
	bundlePath := filepath.Join(ws, "bundles", "zh-core.json")
	writeTestV3Bundle(t, bundlePath, "zh-core-v3")
	candPath := filepath.Join(ws, "candidates", "c1", "candidate.toml")
	mustWriteFile(t, candPath, []byte("schema_version = 3\n"), 0o600)

	var ticks atomic.Int64
	ticks.Store(777)
	s.identityReader = func(int64) (int64, error) { return ticks.Load(), nil }

	var seenBind preparation.BindServiceOptions
	t.Cleanup(SetTestBindService(func(_ context.Context, opts preparation.BindServiceOptions) (map[string]any, error) {
		seenBind = opts
		cfg := filepath.Join(opts.OutDir, "config.toml")
		body := fmt.Sprintf("[endpoint]\nserver_pid = %d\nprocess_start_ticks = 777\n[bundle]\npath = %q\n[output]\nroot = %q\n", opts.PID, bundlePath, results)
		mustWriteFile(t, cfg, []byte(body), 0o600)
		return map[string]any{"config": cfg}, nil
	}))
	entry := &runEntry{
		Task:  RunTask{Bundle: ptr("zh-core")},
		root:  results,
		local: &candidateRunState{candidate: candPath},
	}
	state := EngineState{Pid: 5555, StartTicks: 777, Endpoint: "http://127.0.0.1:48857"}
	cfg, apiErr := s.bindCandidateRunConfig(context.Background(), entry, state)
	mustAPI(t, apiErr)
	if !strings.HasSuffix(cfg, "config.toml") || seenBind.PID != 5555 || seenBind.CandidatePath != candPath {
		t.Fatalf("unexpected bind result cfg=%q opts=%+v", cfg, seenBind)
	}

	// PID start-ticks drift -> candidate_binding_invalid.
	ticks.Store(999)
	if _, driftErr := s.bindCandidateRunConfig(context.Background(), entry, state); driftErr == nil || driftErr.Code != "candidate_binding_invalid" {
		t.Fatalf("expected candidate_binding_invalid on ticks drift, got %+v", driftErr)
	}
	ticks.Store(777)

	// Verify preparationErrorToAPI across all Go error types.
	errCases := []struct {
		err        error
		wantCode   string
		wantLimits []string
	}{
		{context.Canceled, "cancelled", []string{}},
		{&bundles.ContractError{Field: "bundle.cases", Reason: "empty"}, "cli_blocked", []string{"invalid_input"}},
		{&evidence.PreflightError{Code: "service_process_unavailable"}, "cli_blocked", []string{"service_process_unavailable"}},
		{&iyconfig.PreparationError{Code: 2, Reason: "polystrata_config_invalid"}, "cli_blocked", []string{"polystrata_config_invalid"}},
		{os.ErrPermission, "cli_error", []string{"io_error"}},
		{errors.New("unexpected panic detail"), "cli_error", []string{}},
	}
	for _, tc := range errCases {
		got := preparationErrorToAPI(context.Background(), tc.err)
		if got == nil || got.Code != tc.wantCode || !slices.Equal(got.Limitations, tc.wantLimits) {
			t.Fatalf("err=%T: got %+v, want code=%s limits=%v", tc.err, got, tc.wantCode, tc.wantLimits)
		}
	}
}

func TestW3bContextSpeedCreateAndBindWithoutCLI(t *testing.T) {
	t.Setenv("ENGINE_HELPER", "1")
	ws, err := canonical(t.TempDir())
	must(t, err)
	s := newNoCLIW3aService(t, ws)
	s.engineTimeout = 3 * time.Second
	modelFile := filepath.Join(ws, "models", "qwen.gguf")
	mustWriteFile(t, modelFile, []byte("gguf"), 0o600)
	engineBin := writeFakeEngineHelper(t, filepath.Join(ws, "engines", "llama-speed"))
	receipt := filepath.Join(filepath.Dir(engineBin), "runtime-receipt.json")
	mustWriteFile(t, receipt, []byte(`{"engine_binary":"`+filepath.Base(engineBin)+`"}`), 0o600)
	sz := int64(16)
	seedNoCLIAssets(t, s,
		[]inferyard.ScannedModel{{Path: modelFile, Name: "qwen.gguf", Format: "gguf", SizeBytes: &sz, Available: true}},
		[]inferyard.ScannedEngine{{Path: engineBin, Receipt: ptr(receipt), ModifiedNs: time.Now().UnixNano()}},
	)
	engName := s.Registry().Engines[0].Name

	// 1. speedCreateCandidate maps model_context_unsupported with localized message.
	restoreCtxErr := SetTestCreateCandidate(func(_ context.Context, _ preparation.CreateCandidateOptions) (map[string]any, error) {
		return nil, provisioning.NewPrepError("model_context_unsupported", 2, nil)
	})
	_, ctxErr := s.speedCreateCandidate(context.Background(), StartContextSpeedRequest{Model: "qwen.gguf", Engine: engName, Context: 131072}, modelFile, filepath.Join(ws, "ops", "cand"), filepath.Join(ws, "results", "b1"))
	restoreCtxErr()
	if ctxErr == nil || ctxErr.Code != "cli_blocked" || ctxErr.Message != speedFailureMessage("model_context_unsupported") {
		t.Fatalf("expected localized context_unsupported error, got %+v", ctxErr)
	}

	// 2. prepareContextSpeed executes create + engine start + bind in Go; CLI only invoked at Wave 4 `plan`.
	var createOpts preparation.CreateCandidateOptions
	var bindOpts preparation.BindServiceOptions
	t.Cleanup(SetTestCreateCandidate(func(_ context.Context, opts preparation.CreateCandidateOptions) (map[string]any, error) {
		createOpts = opts
		portStr := strconv.Itoa(freePort(t))
		return map[string]any{
			"description": map[string]any{
				"schema_version": 3, "definition": "engine-description.v1", "adapter": inferyard.ContextSpeedAdapter,
				"launch": map[string]any{"kind": "direct_process", "argv": []string{engineBin, "--host", "127.0.0.1", "--port", portStr}, "working_directory": nil, "environment": nil, "ownership": "operator"},
				"assets": map[string]any{
					"engine":   map[string]any{"path": engineBin, "sha256": strings.Repeat("e", 64)},
					"model":    map[string]any{"path": modelFile, "kind": "gguf"},
					"template": map[string]any{"path": filepath.Join(opts.Out, "chat-template.jinja"), "sha256": strings.Repeat("f", 64)},
				},
				"generation": map[string]any{"max_tokens": 512, "temperature": 0}, "conditions": map[string]any{"context_size": 65536},
				"endpoint": map[string]any{"url": "http://127.0.0.1:" + portStr, "server_pid": 1, "process_start_ticks": 1},
				"model_requests_sent": 0,
			},
		}, nil
	}))
	t.Cleanup(SetTestBindService(func(_ context.Context, opts preparation.BindServiceOptions) (map[string]any, error) {
		bindOpts = opts
		return map[string]any{"config": filepath.Join(opts.OutDir, "config.toml")}, nil
	}))
	var planArgs []string
	s.execMu.Lock()
	s.execFn = func(_ context.Context, _ string, args ...string) (inferyard.Execution, error) {
		if len(args) > 0 && args[0] == "plan" {
			planArgs = append([]string(nil), args...)
			return cliJSONExec(2, "plan", "blocked", "none", []string{"plan_wave4_sentinel"}, nil), nil
		}
		panic(fmt.Sprintf("unexpected non-plan CLI call during context speed prepare: %v", args))
	}
	s.execMu.Unlock()

	opsDir := filepath.Join(ws, "context-speed-operations", "w3b-1")
	entry := &runEntry{
		Task: RunTask{TaskId: "w3b-1", Kind: "context_speed", ContextSpeed: &ContextSpeedTask{Model: "qwen.gguf", Engine: engName, Context: 65536, Stage: "preparing", Operations: opsDir}},
		root: filepath.Join(ws, "results", "context-speed-w3b-1"), binary: "/unused/wave4-cli",
	}
	prepErr := s.prepareContextSpeed(context.Background(), entry, StartContextSpeedRequest{Model: "qwen.gguf", Engine: engName, Context: 65536})
	if prepErr == nil || !slices.Equal(prepErr.Limitations, []string{"plan_wave4_sentinel"}) {
		t.Fatalf("expected prepareContextSpeed to reach Wave 4 plan sentinel, got %+v", prepErr)
	}
	if createOpts.Profile != "context-speed" || createOpts.ContextSize == nil || *createOpts.ContextSize != 65536 ||
		createOpts.Bundle != inferyard.ContextSpeedBundleID || bindOpts.PID <= 0 || len(planArgs) == 0 {
		t.Fatalf("unexpected create/bind/plan capture: create=%+v bind=%+v plan=%v", createOpts, bindOpts, planArgs)
	}
}

func TestW3bWizardConfigCreateAndBindWithoutCLI(t *testing.T) {
	ws, err := canonical(t.TempDir())
	must(t, err)
	s := newNoCLIW3aService(t, ws)
	engineBin := filepath.Join(ws, "engines", "llama-server")
	receipt := filepath.Join(ws, "engines", "runtime-receipt.json")
	mustWriteFile(t, engineBin, []byte("#!/bin/sh\n"), 0o755)
	mustWriteFile(t, receipt, []byte(`{}`), 0o600)
	seedNoCLIAssets(t, s, nil, []inferyard.ScannedEngine{{Path: engineBin, Receipt: ptr(receipt), ModifiedNs: time.Now().UnixNano()}})
	engName := s.Registry().Engines[0].Name

	var gotCreate preparation.CreateCandidateOptions
	t.Cleanup(SetTestCreateCandidate(func(_ context.Context, opts preparation.CreateCandidateOptions) (map[string]any, error) {
		gotCreate = opts
		return map[string]any{"out": opts.Out}, nil
	}))
	var gotBind preparation.BindServiceOptions
	t.Cleanup(SetTestBindService(func(_ context.Context, opts preparation.BindServiceOptions) (map[string]any, error) {
		gotBind = opts
		return map[string]any{"out": opts.OutDir}, nil
	}))

	candOut := filepath.Join(ws, "candidates", "wiz-c1")
	preflight := filepath.Join(ws, "preflight.json")
	srcRec := filepath.Join(ws, "source.json")
	res, apiErr := s.WizardExecute(context.Background(), WizardRequest{
		EngineName: engName, PreflightPath: preflight,
		Command: fmt.Sprintf("inferyard config create --workspace %s --bundle zh-core --out %s --port 48861 --model-source %s --model-repo org/repo --model-revision rev123 --reasoning-mode off", ws, candOut, srcRec),
	})
	mustAPI(t, apiErr)
	if res.ExitCode != 0 || res.Status != inferyard.Complete || gotCreate.Workspace != ws || gotCreate.Bundle != "zh-core" ||
		gotCreate.Preflight != preflight || gotCreate.Port == nil || *gotCreate.Port != 48861 || gotCreate.ModelSourceRecord != srcRec ||
		gotCreate.ModelRepo != "org/repo" || gotCreate.ModelRevision != "rev123" || gotCreate.ReasoningMode != "off" {
		t.Fatalf("unexpected wizard config create: res=%+v opts=%+v", res, gotCreate)
	}
	if runtime.GOOS == "windows" && gotCreate.RuntimeReceipt != receipt || runtime.GOOS != "windows" && gotCreate.Engine != engineBin {
		t.Fatalf("unexpected engine locator: opts=%+v", gotCreate)
	}

	boundOut := filepath.Join(ws, "bound", "wiz-b1")
	bindRes, apiErr := s.WizardExecute(context.Background(), WizardRequest{
		Command: fmt.Sprintf("inferyard config bind --candidate %s --pid 4321 --endpoint http://127.0.0.1:48861 --out %s", filepath.Join(candOut, "candidate.toml"), boundOut),
	})
	mustAPI(t, apiErr)
	if bindRes.ExitCode != 0 || bindRes.Status != inferyard.Complete || gotBind.PID != 4321 || gotBind.Endpoint != "http://127.0.0.1:48861" || gotBind.OutDir != boundOut {
		t.Fatalf("unexpected wizard config bind: res=%+v opts=%+v", bindRes, gotBind)
	}

	// Blocked error mapping + invalid --pid + cancellation.
	restoreBindErr := SetTestBindService(func(_ context.Context, _ preparation.BindServiceOptions) (map[string]any, error) {
		return nil, &evidence.PreflightError{Code: "service_process_unavailable"}
	})
	errRes, apiErr := s.WizardExecute(context.Background(), WizardRequest{
		Command: fmt.Sprintf("inferyard config bind --candidate %s --pid 4321 --endpoint http://127.0.0.1:48861 --out %s", filepath.Join(candOut, "candidate.toml"), filepath.Join(ws, "bound", "wiz-b2")),
	})
	restoreBindErr()
	mustAPI(t, apiErr)
	if errRes.ExitCode != 2 || errRes.Status != inferyard.Blocked || !slices.Equal(errRes.Limitations, []string{"service_process_unavailable"}) {
		t.Fatalf("unexpected wizard bind error result: %+v", errRes)
	}
	badPIDRes, apiErr := s.WizardExecute(context.Background(), WizardRequest{
		Command: fmt.Sprintf("inferyard config bind --candidate %s --pid abc --endpoint http://127.0.0.1:48861 --out %s", filepath.Join(candOut, "candidate.toml"), filepath.Join(ws, "bound", "wiz-b3")),
	})
	mustAPI(t, apiErr)
	if badPIDRes.ExitCode != 2 || !slices.Equal(badPIDRes.Limitations, []string{"invalid_input"}) {
		t.Fatalf("expected invalid_input for non-integer --pid, got %+v", badPIDRes)
	}
	cCtx, cCancel := context.WithCancel(context.Background())
	cCancel()
	if _, cErr := s.WizardExecute(cCtx, WizardRequest{
		Command: "inferyard config create --bundle zh-core --out " + filepath.Join(ws, "candidates", "wiz-cancel"),
	}); cErr == nil || cErr.Code != "cancelled" {
		t.Fatalf("expected cancelled wizard config create, got %+v", cErr)
	}
}
