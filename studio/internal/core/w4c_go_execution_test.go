package core

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"inferyard/internal/adapters"
	"inferyard/internal/contracts/canonicaljson"
	"inferyard/internal/evidence"
	"inferyard/internal/platforms"
	"inferyard/internal/preparation"
	iyruntime "inferyard/internal/runtime"
	"inferyard/studio/internal/inferyard"
)

func startW4cFakePrismServer(t *testing.T, modelPath string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/props":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"build_info": evidence.PrismBuild, "total_slots": 1, "model_path": modelPath,
				"chat_template": "{{ messages }}", "default_generation_settings": map[string]any{"n_ctx": 4096},
			})
		case "/slots":
			_ = json.NewEncoder(w).Encode([]any{map[string]any{
				"id": 0, "is_processing": false,
				"params": map[string]any{
					"seed": 42, "temperature": 0.0, "top_k": 40, "top_p": 1.0,
					"min_p": 0.0, "presence_penalty": 0.0, "repeat_penalty": 1.0,
					"max_tokens": 64, "ignore_eos": false,
				},
			}})
		case "/apply-template":
			_ = json.NewEncoder(w).Encode(map[string]any{"prompt": "rendered"})
		case "/tokenize":
			_ = json.NewEncoder(w).Encode(map[string]any{"tokens": []int{1, 2, 3, 4}})
		case "/v1/chat/completions":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			timings := map[string]any{"cache_n": 0, "prompt_n": 4, "prompt_ms": 5.0, "predicted_n": 2, "predicted_ms": 10.0}
			if stream, _ := body["stream"].(bool); stream {
				w.Header().Set("Content-Type", "text/event-stream")
				chunks := []map[string]any{
					{"choices": []any{map[string]any{"index": 0, "delta": map[string]any{"content": "2米"}, "finish_reason": nil}}},
					{"choices": []any{map[string]any{"index": 0, "delta": map[string]any{}, "finish_reason": "stop"}}, "timings": timings},
					{"choices": []any{}, "usage": map[string]any{"prompt_tokens": 4, "completion_tokens": 2}},
				}
				for _, ch := range chunks {
					b, _ := json.Marshal(ch)
					_, _ = fmt.Fprintf(w, "data: %s\n\n", b)
				}
				_, _ = w.Write([]byte("data: [DONE]\n\n"))
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"choices": []any{map[string]any{"index": 0, "message": map[string]any{"role": "assistant", "content": "2米"}, "finish_reason": "stop"}},
				"usage":   map[string]any{"prompt_tokens": 4, "completion_tokens": 2}, "timings": timings,
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func writeW4cRealPrismConfig(t *testing.T, ws, results string) (string, int, int64) {
	t.Helper()
	modelPath := filepath.Join(ws, "models", "demo.gguf")
	binPath := filepath.Join(ws, "engines", "llama-server")
	tmplPath := filepath.Join(ws, "templates", "chat.jinja")
	mustWriteFile(t, modelPath, []byte("gguf-data"), 0o600)
	mustWriteFile(t, binPath, []byte("#!/bin/sh\n"), 0o755)
	mustWriteFile(t, tmplPath, []byte("{{ messages }}\n"), 0o600)
	binSHA := evidence.SHA256Bytes([]byte("#!/bin/sh\n"))
	tmplSHA := evidence.SHA256Bytes([]byte("{{ messages }}\n"))
	srv := startW4cFakePrismServer(t, modelPath)
	parsed, err := url.Parse(srv.URL)
	must(t, err)
	pid := os.Getpid()
	ticks, err := platforms.ProcessStartTicks(pid)
	if err != nil || ticks <= 0 {
		ticks = 777001
	}
	bundleDoc := map[string]any{
		"schema_version": int64(3), "bundle_id": "test-prism-v3", "version": "3.1.0",
		"language": "zh-CN", "task_protocol": "quality", "license_note": "synthetic",
		"answer_policy": map[string]any{
			"ignore_empty_lines": true, "instruction_newlines": "crlf_to_lf",
			"reasoning": "separate_channel_excluded_content_unchanged", "strip_line_edges": true, "unicode_normalization": "none",
		},
		"cases": []any{map[string]any{
			"case_id": "math-01", "category": "math", "prompt": "计算1+1米", "reference_answer": "2米",
			"rules": map[string]any{"expected": 2, "unit": "米", "absolute_tolerance": 0, "relative_tolerance": 0},
		}},
	}
	bundleRaw, err := canonicaljson.MarshalCompact(bundleDoc)
	must(t, err)
	bundlePath := filepath.Join(ws, "bundles", "test-prism.json")
	mustWriteFile(t, bundlePath, bundleRaw, 0o600)
	startupArgs := []string{
		"-m", modelPath, "--host", parsed.Hostname(), "--port", parsed.Port(),
		"-ngl", "0", "-t", "4", "-tb", "8", "--reasoning", "off",
		"--no-cache-prompt", "--no-cache-idle-slots", "--cache-ram", "0",
	}
	cfgTOML := fmt.Sprintf(`schema_version = 3
[device]
id = "W4C-HOST-1"
client_position = "same_host_native"
[endpoint]
url = %q
server_pid = %d
process_start_ticks = %d
[model]
display_name = "demo-prism"
repo = "test/demo"
revision = "v1"
packing = "Q4_K_M"
local_path = %q
template_path = %q
template_sha256 = %q
[engine]
adapter = %q
release = %q
backend = "cpu"
binary_path = %q
binary_sha256 = %q
startup_args = %s
[conditions]
context_size = 4096
threads = 4
threads_batch = 8
slots = 1
cache_policy = "disabled"
model_loaded = true
ac_online = true
profile = "balanced"
governor = "powersave"
epp = "balance_performance"
background_load = "synthetic"
[generation]
seed = 42
seed_support = "supported"
temperature = 0.0
top_k = 40
top_p = 1.0
min_p = 0.0
presence_penalty = 0.0
repeat_penalty = 1.0
max_tokens = 64
reasoning_mode = "off"
stop = []
[execution]
concurrency = 1
repeats = 1
order = "fixed"
timeout_seconds = 30
warmup_count = 0
warmup_prompt = "准备就绪"
probe_prompt = "请回答北京"
idle_wait_seconds = 5
[telemetry]
interval_ms = 50
baseline_seconds = 0
system_memory_required = true
service_rss_required = false
window_definition = "v1"
[evidence]
parameter_evidence = []
service_evidence = []
[output]
root = %q
min_disk_bytes = 5368709120
min_available_memory_bytes = 1073741824
[bundle]
path = %q
version = "3.1.0"
`, srv.URL, pid, ticks, modelPath, tmplPath, tmplSHA, adapters.PrismAdapterID, "prism-"+evidence.PrismBuild,
		binPath, binSHA, formatTOMLStringSlice(startupArgs), results, bundlePath)
	cfgPath := filepath.Join(ws, "bound", "prism", "config.toml")
	mustWriteFile(t, cfgPath, []byte(cfgTOML), 0o600)
	return cfgPath, pid, ticks
}

func TestW4cStartRunsRealInProcessRuntimeWithoutCLI(t *testing.T) {
	t.Setenv("MISE_DISABLE_TOOLS", "python,uv")
	t.Setenv("PATH", t.TempDir())
	ws, err := canonical(t.TempDir())
	must(t, err)
	results := filepath.Join(ws, "results")
	mustMkdir(t, results)
	s := newNoCLIW3aService(t, ws)
	cfgPath, pid, ticks := writeW4cRealPrismConfig(t, ws, results)

	mockEnv := func(_ context.Context) (map[string]any, error) {
		return map[string]any{
			"platform": "Linux", "ac_online": true, "profile": "balanced",
			"governor": "powersave", "epp": "balance_performance", "mem_available_bytes": int64(8 << 30),
		}, nil
	}
	t.Cleanup(SetTestExecuteSingleRun(func(ctx context.Context, opts iyruntime.SingleRunOptions) iyruntime.RunResult {
		opts.PreflightFn = func(_ context.Context, cfg map[string]any, _ iyruntime.PreflightOptions) (iyruntime.PreflightResult, error) {
			ep := cfg["endpoint"].(map[string]any)
			origin := ep["url"].(string)
			env, _ := mockEnv(context.Background())
			proc := map[string]any{"pid": int64(pid), "start_ticks": ticks, "binary": "verified", "endpoint": "verified"}
			return iyruntime.PreflightResult{
				Identity: map[string]any{"origin": origin, "process": proc, "environment": env, "verification": "verified"},
				Origin: origin, Process: proc, Environment: env, RuntimeLibraryHashes: map[string]any{},
			}, nil
		}
		opts.EnvironmentFn = mockEnv
		opts.SamplerFactory = func(sink platforms.TrialSamplerSink, cfg, startEnv map[string]any, _ bool) platforms.LiveSampler {
			return platforms.NewMemorySampler(platforms.LiveSamplerOptions{
				Sink: sink, Config: cfg, StartEnvironment: startEnv, DisableGPU: true, DisableSensors: true,
				EnvironmentFn: func(_ context.Context, _ map[string]any) (map[string]any, error) { return mockEnv(context.Background()) },
			})
		}
		return iyruntime.ExecuteSingleRun(ctx, opts)
	}))

	tasks, apiErr := s.StartRuns(StartRunsRequest{ConfigPaths: []string{cfgPath}, AllowSingleBundle: ptr(true)})
	mustAPI(t, apiErr)
	wait(t, func() bool { d, _ := s.RunDetail(tasks[0].TaskId); return terminal(d.Task.State) })
	detail, apiErr := s.RunDetail(tasks[0].TaskId)
	mustAPI(t, apiErr)
	if detail.Task.State != "done" || detail.Task.Exit == nil || detail.Task.Exit.ExitCode != 0 ||
		str(detail.Task.RunId) == "" || str(detail.Task.RunPath) == "" || detail.Progress == nil || detail.Progress.Done != 1 {
		var errDetails any
		var errLimits []string
		if detail.Task.Error != nil {
			errDetails, errLimits = detail.Task.Error.Details, detail.Task.Error.Limitations
		}
		t.Fatalf("unexpected real in-process run result: state=%s exit=%+v limits=%v details=%+v progress=%+v",
			detail.Task.State, detail.Task.Exit, errLimits, errDetails, detail.Progress)
	}
	ev, loadErr := evidence.LoadTrialEvidence(str(detail.Task.RunPath), evidence.LoadOptions{AllowUnsealed: false})
	if loadErr != nil || ev == nil {
		t.Fatalf("expected sealed v3 run evidence on disk, got err=%v", loadErr)
	}
}

func TestW4cResumeAndCandidateRunsWithoutCLI(t *testing.T) {
	t.Setenv("MISE_DISABLE_TOOLS", "python,uv")
	t.Setenv("PATH", t.TempDir())
	ws, err := canonical(t.TempDir())
	must(t, err)
	results := filepath.Join(ws, "results")
	mustMkdir(t, results)
	s := newNoCLIW3aService(t, ws)
	s.identityReader = func(pid int64) (int64, error) {
		if pid == 4242 {
			return 55555, nil
		}
		return 0, os.ErrNotExist
	}
	writeDirtyHostMarker(t, s.hostStatePath, true, "tok-resume-dirty", 9999, 8888, 0, 0)

	batchDir := filepath.Join(results, "batch-w4c")
	runDir := filepath.Join(batchDir, "runs", "r1")
	mustWriteFile(t, filepath.Join(batchDir, "batch.json"), []byte(`{"batch_id":"batch-w4c"}`), 0o600)
	mustWriteJSON(t, filepath.Join(runDir, "inputs.json"), map[string]any{
		"schema_version": 3, "evidence_layout_version": 2, "run_id": "r1",
		"documents": map[string]any{
			"run":       map[string]any{"payload": map[string]any{"trial_id": "t1", "relation": "initial"}},
			"config":    map[string]any{"payload": map[string]any{"model": map[string]any{"display_name": "m"}, "engine": map[string]any{"adapter": "llama"}}},
			"bundle":    map[string]any{"payload": map[string]any{"bundle_id": "zh-core", "cases": []any{map[string]any{"case_id": "c1"}, map[string]any{"case_id": "c2"}}}},
			"selection": map[string]any{"payload": map[string]any{"case_ids": []any{"c1", "c2"}}},
			"plan":      map[string]any{"payload": map[string]any{"trials": []any{map[string]any{"trial_id": "t1"}}}},
		},
	}, 0o600)
	mustWriteFile(t, filepath.Join(runDir, "events.jsonl"), []byte(
		`{"seq":1,"utc":"2026-12-04T00:00:00Z","phase":"formal","request_id":"q1","event_type":"request_started","data":{"case_id":"c1"}}`+"\n"+
			`{"seq":2,"utc":"2026-12-04T00:00:01Z","phase":"formal","request_id":"q1","event_type":"request_finished","data":{"execution_state":"completed"}}`+"\n"+
			`{"seq":3,"utc":"2026-12-04T00:00:02Z","phase":"formal","event_type":"run_stopped","data":{"reason":"user_cancelled"}}`+"\n",
	), 0o600)

	var seenResume atomic.Value
	t.Cleanup(SetTestExecuteBatchRun(func(_ context.Context, opts iyruntime.BatchRunOptions) iyruntime.RunResult {
		seenResume.Store(opts)
		return iyruntime.RunResult{ExitCode: 0, Status: "finished", Completeness: "complete", Limitations: []string{}}
	}))
	wizRes, apiErr := s.WizardExecute(context.Background(), WizardRequest{
		Command: fmt.Sprintf("inferyard resume --from-run %s --endpoint-url http://127.0.0.1:48857 --server-pid 4242", quoteWizardArg(runDir)),
	})
	mustAPI(t, apiErr)
	if len(wizRes.Tasks) != 1 {
		t.Fatalf("expected 1 resumed task, got %+v", wizRes)
	}
	wait(t, func() bool { d, _ := s.RunDetail(wizRes.Tasks[0].TaskId); return terminal(d.Task.State) })
	gotOpts, ok := seenResume.Load().(iyruntime.BatchRunOptions)
	if !ok || gotOpts.ResumeFrom != runDir || gotOpts.EndpointURL != "http://127.0.0.1:48857" ||
		gotOpts.ServerPID == nil || *gotOpts.ServerPID != 4242 ||
		!gotOpts.RecoveryConfirm || gotOpts.RecoveryToken != "tok-resume-dirty" || gotOpts.RecoveryNote != studioDirtyRecoveryNote {
		t.Fatalf("unexpected resume batch opts: %+v", gotOpts)
	}

	// Candidate run with attached ExistingService works with zero CLI!
	candPath := filepath.Join(ws, "candidates", "c1", "candidate.toml")
	bundlePath := filepath.Join(ws, "bundles", "zh-core.json")
	writeTestV3Bundle(t, bundlePath, "zh-core-v3")
	mustWriteFile(t, candPath, []byte(fmt.Sprintf("[endpoint]\nserver_pid = 1\nprocess_start_ticks = 1\n[bundle]\npath = %q\n[output]\nroot = %q\n", bundlePath, results)), 0o600)
	t.Cleanup(SetTestBindService(func(_ context.Context, opts preparation.BindServiceOptions) (map[string]any, error) {
		cfg := filepath.Join(opts.OutDir, "config.toml")
		mustWriteFile(t, cfg, []byte(fmt.Sprintf("[endpoint]\nserver_pid = %d\nprocess_start_ticks = 55555\n[bundle]\npath = %q\n[output]\nroot = %q\n", opts.PID, bundlePath, results)), 0o600)
		return map[string]any{"config": cfg}, nil
	}))
	var seenCandCfg atomic.Value
	t.Cleanup(SetTestExecuteSingleRun(func(_ context.Context, opts iyruntime.SingleRunOptions) iyruntime.RunResult {
		seenCandCfg.Store(opts.ConfigPath)
		return iyruntime.RunResult{ExitCode: 0, Status: "finished", Completeness: "complete", Limitations: []string{}}
	}))
	desc := inferyard.CandidateDescription{
		Definition: "local-engine-description.v2", Family: "llama-cpp", Adapter: "local_openai_v1",
		Endpoint: inferyard.CandidateEndpoint{URL: "http://127.0.0.1:48857"},
	}
	desc.Assets.Model.Path = filepath.Join(ws, "models", "m.gguf")
	cTasks, apiErr := s.StartCandidateRuns(CandidateRunsRequest{
		Candidates:        []CandidateRun{{CandidatePath: candPath, Bundle: "zh-core", Family: "llama-cpp", Description: &desc}},
		AllowSingleBundle: true,
		ExistingService:   &EngineState{Pid: 4242, StartTicks: 55555, Endpoint: "http://127.0.0.1:48857"},
	})
	mustAPI(t, apiErr)
	wait(t, func() bool { d, _ := s.RunDetail(cTasks[0].TaskId); return terminal(d.Task.State) })
	if d, _ := s.RunDetail(cTasks[0].TaskId); d.Task.State != "done" || !strings.HasSuffix(fmt.Sprint(seenCandCfg.Load()), "config.toml") {
		t.Fatalf("unexpected candidate run without CLI: %+v cfg=%v", d.Task, seenCandCfg.Load())
	}
}

func TestW4cModelCatalogForHardwareWithoutCLI(t *testing.T) {
	t.Setenv("MISE_DISABLE_TOOLS", "python,uv")
	t.Setenv("INFERYARD_CATALOG_CACHE_DIR", t.TempDir())
	ws := t.TempDir()
	s := newNoCLIW3aService(t, ws)

	snapLocal, apiErr := s.ModelCatalogForHardware(context.Background(), nil)
	mustAPI(t, apiErr)
	if len(snapLocal.Families) == 0 || snapLocal.Hardware.Platform == "" {
		t.Fatalf("expected pure-Go local catalog snapshot without CLI, got %+v", snapLocal)
	}
	snapRemote, apiErr := s.ModelCatalogForHardware(context.Background(), json.RawMessage(`{"platform":"Linux","memory_total_bytes":34359738368}`))
	mustAPI(t, apiErr)
	if len(snapRemote.Families) == 0 || snapRemote.Hardware.Platform != "Linux" {
		t.Fatalf("expected pure-Go remote catalog snapshot without CLI, got %+v", snapRemote)
	}
	if _, badErr := s.ModelCatalogForHardware(context.Background(), json.RawMessage(`[1,2,3]`)); badErr == nil || badErr.Code != "invalid_request" {
		t.Fatalf("expected invalid_request on non-object JSON, got %+v", badErr)
	}
	cCtx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, cErr := s.ModelCatalogForHardware(cCtx, nil); cErr == nil || cErr.Code != "cancelled" {
		t.Fatalf("expected cancelled on canceled ctx, got %+v", cErr)
	}
	if !slices.Contains([]string{"bundled", "cache"}, snapLocal.SourceKind) {
		t.Fatalf("unexpected source_kind=%q", snapLocal.SourceKind)
	}
}
