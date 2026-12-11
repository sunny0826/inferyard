package remotenode

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"inferyard/internal/hostlock"
	rt "inferyard/internal/runtime"
	"inferyard/studio/internal/remote"
)

func TestJobManagerPureGoStandardRunRerunResumeAndCancel(t *testing.T) {
	t.Setenv("PATH", "")
	stateDir := t.TempDir()
	fix := setupFakePrismRunFixture(t, filepath.Join(stateDir, "fixture"))

	var eventsMu sync.Mutex
	var events []remote.ControlV2Frame
	mgr := newJobManager(stateDir, nil, nil, func(f remote.ControlV2Frame) {
		eventsMu.Lock()
		events = append(events, f)
		eventsMu.Unlock()
	})
	defer mgr.Close()

	// Hook standard execution to pass test preflight/sampler/lock overrides into real ExecuteSingleRun/ExecuteBatchRun.
	mgr.execStandardFn = func(ctx context.Context, req preparedCommandRequest) rt.RunResult {
		if req.Command == "resume" {
			return rt.ExecuteBatchRun(ctx, rt.BatchRunOptions{
				ResumeFrom: req.FromRun, EndpointURL: req.EndpointURL, ServerPID: req.ServerPID,
				LockPath: filepath.Join(fix.lockDir, hostlock.LockFileName), StatePath: filepath.Join(fix.lockDir, hostlock.StateFileName),
				PreflightFn: fix.mockPreflight(), SamplerFactory: fix.mockSampler, EnvironmentFn: fix.mockEnv,
			})
		}
		if req.FromRun != "" {
			return rt.ExecuteSingleRun(ctx, rt.SingleRunOptions{
				RerunFrom: req.FromRun, OutputRoot: req.OutputRoot, EndpointURL: req.EndpointURL, ServerPID: req.ServerPID,
				LockPath: filepath.Join(fix.lockDir, hostlock.LockFileName), StatePath: filepath.Join(fix.lockDir, hostlock.StateFileName),
				PreflightFn: fix.mockPreflight(), SamplerFactory: fix.mockSampler, EnvironmentFn: fix.mockEnv,
				ProcessStartTicksFn: func(pid int) (int64, error) { return fix.ticks + int64(pid), nil },
			})
		}
		return rt.ExecuteSingleRun(ctx, rt.SingleRunOptions{
			ConfigPath: req.ConfigPath, OutputRoot: req.OutputRoot,
			LockPath: filepath.Join(fix.lockDir, hostlock.LockFileName), StatePath: filepath.Join(fix.lockDir, hostlock.StateFileName),
			PreflightFn: fix.mockPreflight(), SamplerFactory: fix.mockSampler, EnvironmentFn: fix.mockEnv,
		})
	}

	// 1. Standard config run completes end-to-end against real fake prism HTTP server.
	res, rpcErr := mgr.Start(context.Background(), map[string]any{
		"job_id":      "job-std-ok",
		"config_path": fix.configPath,
	})
	if rpcErr != nil {
		t.Fatalf("job.start standard: %+v", rpcErr)
	}
	if rec, _ := res.(map[string]any); stringField(rec, "job_id") != "job-std-ok" {
		t.Fatalf("unexpected start record: %+v", res)
	}
	doneRec := waitJobTerminalState(t, mgr, "job-std-ok", 8*time.Second)
	if doneRec["state"] != "done" || jsonNumInt(doneRec["code"]) != 0 {
		t.Fatalf("expected standard job done/0, got %+v", doneRec)
	}
	evDir := stringField(doneRec, "evidence_dir")
	if evDir == "" || !isPlainRegularFile(filepath.Join(evDir, "manifest.json")) {
		t.Fatalf("expected sealed evidence_dir, got %q", evDir)
	}

	// 2. Rerun without running service fails validation cleanly.
	if _, err := mgr.Start(context.Background(), map[string]any{
		"job_id":   "job-rerun-nosvc",
		"action":   "rerun",
		"from_run": evDir,
	}); err == nil || err.Code != "invalid_params" {
		t.Fatalf("expected invalid_params for rerun without service, got %+v", err)
	}

	// 3. Rerun with explicit new loopback service succeeds and links parent.
	srv2 := startFakeLoopbackPrism(t, fix.modelPath)
	if _, rpcErr := mgr.Start(context.Background(), map[string]any{
		"job_id":       "job-rerun-ok",
		"action":       "rerun",
		"from_run":     evDir,
		"endpoint_url": srv2.srv.URL,
		"server_pid":   fix.pid + 500,
	}); rpcErr != nil {
		t.Fatalf("job.start rerun: %+v", rpcErr)
	}
	rerunRec := waitJobTerminalState(t, mgr, "job-rerun-ok", 8*time.Second)
	if rerunRec["state"] != "done" || jsonNumInt(rerunRec["code"]) != 0 {
		t.Fatalf("expected rerun done/0, got %+v", rerunRec)
	}

	// 4. Interrupted batch run resumed end-to-end via action=resume.
	planPath := createFrozenTestPlan(t, fix, filepath.Join(fix.dir, "resume-plan"))
	batchOut := filepath.Join(stateDir, "resume-batch")
	batchCtx, batchCancel := context.WithCancel(context.Background())
	fix.server.afterChat = func(prompt string) {
		if prompt == "计算1+1米" {
			batchCancel()
		}
	}
	_ = rt.ExecuteBatchRun(batchCtx, rt.BatchRunOptions{
		PlanDir: planPath, OutputRoot: batchOut,
		LockPath: filepath.Join(fix.lockDir, hostlock.LockFileName), StatePath: filepath.Join(fix.lockDir, hostlock.StateFileName),
		PreflightFn: fix.mockPreflight(), SamplerFactory: fix.mockSampler, EnvironmentFn: fix.mockEnv,
	})
	fix.server.afterChat = nil
	interruptedRuns := iterJobRunDirs(filepath.Join(batchOut, "runs"), 0)
	if len(interruptedRuns) != 1 {
		t.Fatalf("expected 1 interrupted run for resume, got %v", interruptedRuns)
	}
	if _, rpcErr := mgr.Start(context.Background(), map[string]any{
		"job_id":   "job-resume-ok",
		"action":   "resume",
		"from_run": interruptedRuns[0],
	}); rpcErr != nil {
		t.Fatalf("job.start resume: %+v", rpcErr)
	}
	resumedRec := waitJobTerminalState(t, mgr, "job-resume-ok", 8*time.Second)
	if resumedRec["state"] != "done" || jsonNumInt(resumedRec["code"]) != 0 {
		t.Fatalf("expected resume job done/0, got %+v", resumedRec)
	}

	// 5. Slow request cancelled cleanly via job.cancel.
	fix.server.onChat = func(w http.ResponseWriter, r *http.Request, _ string) bool {
		select {
		case <-r.Context().Done():
		case <-time.After(10 * time.Second):
		}
		w.WriteHeader(http.StatusServiceUnavailable)
		return true
	}
	if _, rpcErr := mgr.Start(context.Background(), map[string]any{
		"job_id":      "job-cancel-live",
		"config_path": fix.configPath,
	}); rpcErr != nil {
		t.Fatalf("job.start slow: %+v", rpcErr)
	}
	cancelRec, rpcErr := mgr.Cancel(map[string]any{
		"job_id":                "job-cancel-live",
		"force":                 true,
		"drain_timeout_seconds": 2,
	})
	if rpcErr != nil {
		t.Fatalf("job.cancel: %+v", rpcErr)
	}
	if cancelRec["state"] != "cancelled" || jsonNumInt(cancelRec["code"]) != 130 {
		t.Fatalf("expected cancelled/130, got %+v", cancelRec)
	}
	eventsMu.Lock()
	evCount := len(events)
	eventsMu.Unlock()
	if evCount < 4 {
		t.Fatalf("expected >=4 emitted job events, got %d", evCount)
	}
}

func TestJobManagerPureGoBatchAtomicPrepareAndLoopbackValidation(t *testing.T) {
	t.Setenv("PATH", "")
	stateDir := t.TempDir()
	fix := setupFakePrismRunFixture(t, filepath.Join(stateDir, "fixture"))
	mgr := newJobManager(stateDir, nil, nil, nil)
	defer mgr.Close()

	// Reject non-loopback endpoint_url.
	if _, err := mgr.Start(context.Background(), map[string]any{
		"config_path":  fix.configPath,
		"endpoint_url": "http://192.168.1.50:8080",
	}); err == nil || err.Code != "invalid_params" || !strings.Contains(err.Message, "loopback") {
		t.Fatalf("expected loopback rejection, got %+v", err)
	}

	// Batch with one invalid config path rolls back all allocated job dirs.
	if _, err := mgr.Start(context.Background(), map[string]any{
		"config_paths": []any{fix.configPath, filepath.Join(stateDir, "does-not-exist.toml")},
	}); err == nil {
		t.Fatal("expected error for invalid second batch item")
	}
	if entries, _ := os.ReadDir(filepath.Join(stateDir, "jobs")); len(entries) != 0 {
		t.Fatalf("expected atomic rollback leaving 0 job dirs, found %d", len(entries))
	}

	// Empty config_paths rejected.
	if _, err := mgr.Start(context.Background(), map[string]any{"config_paths": []any{}}); err == nil || err.Code != "invalid_params" {
		t.Fatalf("expected invalid_params for empty config_paths, got %+v", err)
	}
}

func TestJobManagerPureGoCandidateAndContextSpeedValidation(t *testing.T) {
	t.Setenv("PATH", "")
	stateDir := t.TempDir()
	mgr := newJobManager(stateDir, nil, nil, nil)
	defer mgr.Close()

	// candidate_run validation errors.
	badCandidateCases := []map[string]any{
		{"action": "candidate_run", "engine_path": "/e", "bundles": []any{"zh-core"}},
		{"action": "candidate_run", "model_path": "/m.gguf", "bundles": []any{"zh-core"}},
		{"action": "candidate_run", "model_path": "/m.gguf", "engine_path": "/e", "bundles": []any{}},
		{"action": "candidate_run", "model_path": "/m.gguf", "engine_path": "/e", "bundles": []any{"zh-core", "zh-core"}},
		{"action": "candidate_run", "model_path": "/m.gguf", "engine_path": "/e", "bundles": []any{"../bad"}},
		{"action": "candidate_run", "model_path": "/m.gguf", "engine_path": "/e", "bundles": []any{"zh-core"}, "context_size": 0},
		{"action": "candidate_run", "model_path": "/m.gguf", "engine_path": "/e", "bundles": []any{"zh-core"}, "reasoning_mode": "maybe"},
	}
	for i, tc := range badCandidateCases {
		if _, err := validateCandidateRunParams(tc); err == nil || err.Code != "invalid_params" {
			t.Fatalf("candidate case %d: expected invalid_params, got %+v", i, err)
		}
	}
	spec, rpcErr := validateCandidateRunParams(map[string]any{
		"action": "candidate_run", "model_path": "/models/Qwen3-8B.gguf", "engine_path": "/bin/llama-server",
		"bundles": []any{"zh-core", "zh-svg-pelican"}, "context_size": json.Number("8192"),
		"reasoning_mode": "off", "reuse_service_id": "svc-1", "initial_exclusivity": "exclusive",
	})
	if rpcErr != nil || spec.ModelName != "Qwen3-8B" || len(spec.Bundles) != 2 || *spec.ContextSize != 8192 {
		t.Fatalf("unexpected valid candidate spec: %+v err=%+v", spec, rpcErr)
	}
	candRec := buildInitialCandidateRecord("job-c1", spec, true)
	if candRec["kind"] != "run" || candRec["queued"] != true || candRec["bundle"] != "zh-core" {
		t.Fatalf("unexpected initial candidate record: %+v", candRec)
	}

	// context_speed validation errors (installation rejected, unsupported context rejected).
	instDir := filepath.Join(stateDir, "inst")
	_ = os.MkdirAll(instDir, 0o700)
	_ = os.WriteFile(filepath.Join(instDir, "installation.json"), []byte(`{}`), 0o600)
	if _, err := validateContextSpeedParams(map[string]any{
		"action": "context_speed", "model_path": "/m.gguf", "engine_path": instDir, "context_size": json.Number("65536"),
	}); err == nil || err.Message != "local_engine_context_speed_unsupported" {
		t.Fatalf("expected local_engine_context_speed_unsupported, got %+v", err)
	}
	if _, err := validateContextSpeedParams(map[string]any{
		"action": "context_speed", "model_path": "/m.gguf", "engine_path": "/bin/llama-server", "context_size": json.Number("12345"),
	}); err == nil || err.Message != "context_unsupported" {
		t.Fatalf("expected context_unsupported, got %+v", err)
	}
	spdSpec, rpcErr := validateContextSpeedParams(map[string]any{
		"action": "context_speed", "model_path": "/m/qwen.gguf", "engine_path": "/bin/llama-server", "context_size": json.Number("65536"),
	})
	if rpcErr != nil || spdSpec.ContextSize != 65536 || spdSpec.ModelName != "qwen" {
		t.Fatalf("unexpected context_speed spec: %+v err=%+v", spdSpec, rpcErr)
	}
	spdRec := buildInitialSpeedRecord("job-s1", filepath.Join(stateDir, "jobs", "job-s1"), spdSpec, false)
	csMap, _ := spdRec["context_speed"].(map[string]any)
	if spdRec["kind"] != "context_speed" || csMap["stage"] != "preparing" || csMap["context"] != 65536 {
		t.Fatalf("unexpected initial speed record: %+v", spdRec)
	}
}

func waitJobTerminalState(t *testing.T, mgr *JobManager, jobID string, timeout time.Duration) map[string]any {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		rec, err := mgr.Progress(jobID)
		if err == nil && !isActiveJobState(normalizedJobState(rec)) {
			return rec
		}
		time.Sleep(25 * time.Millisecond)
	}
	rec, _ := mgr.Progress(jobID)
	t.Fatalf("job %s did not reach terminal state within %v: %+v", jobID, timeout, rec)
	return nil
}

func jsonNumInt(v any) int {
	n, _ := jsonNumberInt(v)
	return n
}
