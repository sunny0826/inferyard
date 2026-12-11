package core

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"inferyard/internal/bundles"
	iyconfig "inferyard/internal/config"
	"inferyard/internal/evidence"
	"inferyard/internal/preparation"
	iyruntime "inferyard/internal/runtime"
	"inferyard/studio/internal/inferyard"
)

func TestW4cStartContextSpeedRealPlanAndBatchWithoutCLI(t *testing.T) {
	t.Setenv("MISE_DISABLE_TOOLS", "python,uv")
	t.Setenv("ENGINE_HELPER", "1")
	ws, err := canonical(t.TempDir())
	must(t, err)
	results := filepath.Join(ws, "results")
	mustMkdir(t, results)
	s := newNoCLIW3aService(t, ws)
	s.engineTimeout = 10 * time.Second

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

	t.Cleanup(SetTestCreateCandidate(func(_ context.Context, opts preparation.CreateCandidateOptions) (map[string]any, error) {
		portStr := strconv.Itoa(freePort(t))
		return map[string]any{
			"description": map[string]any{
				"schema_version": 3, "definition": "engine-description.v1", "adapter": inferyard.ContextSpeedAdapter,
				"launch": map[string]any{"kind": "direct_process", "argv": []string{engineBin, "--host", "127.0.0.1", "--port", portStr}, "working_directory": nil, "environment": nil, "ownership": "operator"},
				"assets": map[string]any{
					"engine":   map[string]any{"path": engineBin, "sha256": synthHex("e")},
					"model":    map[string]any{"path": modelFile, "kind": "gguf"},
					"template": map[string]any{"path": filepath.Join(opts.Out, "chat-template.jinja"), "sha256": synthHex("f")},
				},
				"generation": map[string]any{"max_tokens": 256, "temperature": 0}, "conditions": map[string]any{"context_size": 65536},
				"endpoint": map[string]any{"url": "http://127.0.0.1:" + portStr, "server_pid": 1, "process_start_ticks": 1},
				"model_requests_sent": 0,
			},
		}, nil
	}))
	t.Cleanup(SetTestBindService(func(_ context.Context, opts preparation.BindServiceOptions) (map[string]any, error) {
		bndRaw, bErr := bundles.BundleBytes("zh-context-speed")
		must(t, bErr)
		mustWriteFile(t, filepath.Join(opts.OutDir, "bundle.json"), bndRaw, 0o600)
		cfgPath := filepath.Join(opts.OutDir, "config.toml")
		cfgTOML := fmt.Sprintf(`schema_version = 3
[device]
id = "LAB-LOCAL-001"
client_position = "same_host_native"
[model]
display_name = "pure-go-speed-model"
repo = "fixture/local"
revision = "fixture-v1"
packing = "fixture"
local_path = %q
template_path = %q
template_sha256 = %q
[engine]
adapter = "prism_llama_server_v1"
release = "fixture"
backend = "cpu"
binary_path = %q
binary_sha256 = %q
runtime_library_manifest = %q
startup_args = ["--no-cache-prompt", "--no-cache-idle-slots", "--cache-ram", "0", "-m", %q, "-c", "65536", "-np", "1", "--reasoning", "off"]
[endpoint]
url = %q
server_pid = %d
process_start_ticks = 67890
[bundle]
path = "bundle.json"
version = %q
[conditions]
context_size = 65536
threads = 6
threads_batch = 6
slots = 1
cache_policy = "disabled"
ac_online = true
profile = "balanced"
governor = "powersave"
epp = "balance_performance"
model_loaded = true
background_load = "synthetic"
[generation]
temperature = 0
top_p = 1
top_k = 1
min_p = 0
presence_penalty = 0
repeat_penalty = 1
seed = 0
seed_support = "supported"
reasoning_mode = "off"
max_tokens = 256
stop = []
[execution]
repeats = 1
concurrency = 1
warmup_count = 0
order = "fixed"
timeout_seconds = 3
[output]
root = %q
`, modelFile, filepath.Join(opts.OutDir, "fixture.jinja"), evidence.SHA256Bytes([]byte(synthSpeedTemplate)),
			engineBin, synthHex("1"), filepath.Join(opts.OutDir, "fixture-libs.json"), modelFile,
			opts.Endpoint, opts.PID, iyconfig.ContextSpeedBundleVersion, results)
		mustWriteFile(t, cfgPath, []byte(cfgTOML), 0o600)
		return map[string]any{"config": cfgPath}, nil
	}))
	var batchPlanSeen atomic.Value
	t.Cleanup(SetTestExecuteBatchRun(func(_ context.Context, opts iyruntime.BatchRunOptions) iyruntime.RunResult {
		batchPlanSeen.Store(opts.PlanDir)
		frozen, fErr := iyconfig.ReadFrozenPlan(opts.PlanDir)
		must(t, fErr)
		planDir := filepath.Dir(opts.PlanDir)
		must(t, filepath.WalkDir(planDir, func(p string, d os.DirEntry, wErr error) error {
			if wErr != nil || d.IsDir() {
				return wErr
			}
			rel, rErr := filepath.Rel(planDir, p)
			if rErr != nil {
				return rErr
			}
			raw, readErr := os.ReadFile(p)
			if readErr != nil {
				return readErr
			}
			mustWriteFile(t, filepath.Join(opts.OutputRoot, "frozen-plan", rel), raw, 0o600)
			return nil
		}))
		planSHA := frozen.Plan["plan_sha256"].(string)
		writeCanonicalFixtureJSON(t, filepath.Join(opts.OutputRoot, "batch.json"), jsonObj{
			"schema_version": int64(3), "plan_sha256": planSHA, "diagnostic": false, "tool_source_sha256": synthHex("2"),
		})
		loaded := frozen.Workloads["context-speed"]
		pms, dms := []float64{380, 400, 420, 410, 390}, []float64{480, 500, 520, 510, 490}
		for i, rawTrial := range frozen.Plan["trials"].([]any) {
			tid := rawTrial.(jsonObj)["trial_id"].(string)
			writeSyntheticSpeedRun(t, filepath.Join(opts.OutputRoot, "runs"), frozen.Plan, loaded.Config, loaded.Bundle, tid, i, pms[i], dms[i])
			if opts.LiveEvents != nil {
				opts.LiveEvents.Emit(inferyard.LiveEventBatchTrialSealed, map[string]any{"trial_id": tid, "completed": i + 1})
			}
		}
		return iyruntime.RunResult{ExitCode: 0, Status: "finished", Completeness: "complete", Limitations: []string{}}
	}))

	task, apiErr := s.StartContextSpeed(StartContextSpeedRequest{Model: "qwen.gguf", Engine: engName, Context: inferyard.ContextSpeed64K})
	mustAPI(t, apiErr)
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		if d, _ := s.RunDetail(task.TaskId); terminal(d.Task.State) {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	detail, apiErr := s.RunDetail(task.TaskId)
	mustAPI(t, apiErr)
	if detail.Task.State != "done" || detail.Task.ContextSpeed == nil || detail.Task.ContextSpeed.Plan == nil ||
		len(detail.Task.ContextSpeed.Plan.TrialIDs) != 5 || detail.Task.ContextSpeed.Completed != 5 ||
		detail.Task.ContextSpeed.DisplayModel != "pure-go-speed-model" ||
		fmt.Sprint(batchPlanSeen.Load()) != detail.Task.ContextSpeed.Plan.Path {
		var errCode string
		var errLimits []string
		var errDetails any
		if detail.Task.Error != nil {
			errCode, errLimits, errDetails = detail.Task.Error.Code, detail.Task.Error.Limitations, detail.Task.Error.Details
		}
		t.Fatalf("unexpected pure-Go context-speed execution: state=%s err=%s limits=%v details=%+v cs=%+v planSeen=%v",
			detail.Task.State, errCode, errLimits, errDetails, detail.Task.ContextSpeed, batchPlanSeen.Load())
	}

	// Verify ContractError context_unsupported receives localized speedFailureMessage.
	restorePlanErr := SetTestWriteContextSpeedPlan(func(_ iyconfig.ContextSpeedPlanOptions) (map[string]any, error) {
		return nil, &evidence.ContractError{Field: "context_speed.profile", Reason: "context_unsupported"}
	})
	defer restorePlanErr()
	entry := &runEntry{
		Task: RunTask{TaskId: "err-1", Kind: "context_speed", ContextSpeed: &ContextSpeedTask{Stage: "planning"}},
		root: filepath.Join(results, "speed-err"),
	}
	opsDir := filepath.Join(ws, "context-speed-operations", "err-1")
	_, planErr := s.planContextSpeed(context.Background(), entry, opsDir, filepath.Join(opsDir, "bound"))
	if planErr == nil || planErr.Code != "cli_blocked" || planErr.Message != speedFailureMessage("context_unsupported") {
		t.Fatalf("expected localized context_unsupported plan error, got %+v", planErr)
	}
}
