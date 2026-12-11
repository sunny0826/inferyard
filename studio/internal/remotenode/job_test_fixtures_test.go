package remotenode

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"testing"

	"inferyard/internal/adapters"
	"inferyard/internal/config"
	"inferyard/internal/contracts/canonicaljson"
	"inferyard/internal/evidence"
	"inferyard/internal/hostlock"
	"inferyard/internal/platforms"
	rt "inferyard/internal/runtime"
)

type fakeLoopbackPrism struct {
	srv     *httptest.Server
	model   string
	answers map[string]string
	onChat  func(w http.ResponseWriter, r *http.Request, prompt string) bool
	afterChat func(prompt string)
}

func startFakeLoopbackPrism(t *testing.T, modelPath string) *fakeLoopbackPrism {
	t.Helper()
	fp := &fakeLoopbackPrism{
		model: modelPath,
		answers: map[string]string{
			"计算1+1米": "2米",
			"计算2+2米": "4米",
			"请回答北京":  "北京",
			"准备就绪":   "准备就绪",
		},
	}
	fp.srv = httptest.NewServer(http.HandlerFunc(fp.handle))
	t.Cleanup(fp.srv.Close)
	return fp
}

func (f *fakeLoopbackPrism) handle(w http.ResponseWriter, r *http.Request) {
	switch r.URL.Path {
	case "/health":
		_ = json.NewEncoder(w).Encode(map[string]any{"status": "ok"})
	case "/v1/models":
		_ = json.NewEncoder(w).Encode(map[string]any{"data": []any{map[string]any{"id": "demo-prism"}}})
	case "/props":
		_ = json.NewEncoder(w).Encode(map[string]any{
			"build_info":                  evidence.PrismBuild,
			"total_slots":                 1,
			"model_path":                  f.model,
			"chat_template":               "{{ messages }}",
			"default_generation_settings": map[string]any{"n_ctx": 4096},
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
		var req map[string]any
		_ = json.NewDecoder(r.Body).Decode(&req)
		prompt := "rendered"
		if msgs, ok := req["messages"].([]any); ok && len(msgs) > 0 {
			if m, ok := msgs[0].(map[string]any); ok {
				prompt = "rendered:" + stringField(m, "content")
			}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"prompt": prompt})
	case "/tokenize":
		_ = json.NewEncoder(w).Encode(map[string]any{"tokens": []int{1, 2, 3, 4, 5, 6, 7, 8, 9, 10}})
	case "/v1/chat/completions":
		f.handleChat(w, r)
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

func (f *fakeLoopbackPrism) handleChat(w http.ResponseWriter, r *http.Request) {
	var body map[string]any
	_ = json.NewDecoder(r.Body).Decode(&body)
	prompt := ""
	if msgs, ok := body["messages"].([]any); ok && len(msgs) > 0 {
		if m, ok := msgs[0].(map[string]any); ok {
			prompt = stringField(m, "content")
		}
	}
	if f.onChat != nil && f.onChat(w, r, prompt) {
		return
	}
	if f.afterChat != nil {
		defer f.afterChat(prompt)
	}
	ans := f.answers[prompt]
	if ans == "" {
		ans = "2米"
	}
	timings := map[string]any{"cache_n": 0, "prompt_n": 10, "prompt_ms": 10.0, "predicted_n": 4, "predicted_ms": 20.0}
	if stream, _ := body["stream"].(bool); stream {
		w.Header().Set("Content-Type", "text/event-stream")
		chunks := []map[string]any{
			{"choices": []any{map[string]any{"index": 0, "delta": map[string]any{"content": ans}, "finish_reason": nil}}},
			{"choices": []any{map[string]any{"index": 0, "delta": map[string]any{}, "finish_reason": "stop"}}, "timings": timings},
			{"choices": []any{}, "usage": map[string]any{"prompt_tokens": 10, "completion_tokens": 4}},
		}
		for _, ch := range chunks {
			b, _ := json.Marshal(ch)
			_, _ = fmt.Fprintf(w, "data: %s\n\n", b)
		}
		_, _ = w.Write([]byte("data: [DONE]\n\n"))
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]any{
		"choices": []any{map[string]any{
			"index": 0, "message": map[string]any{"role": "assistant", "content": ans}, "finish_reason": "stop",
		}},
		"usage":   map[string]any{"prompt_tokens": 10, "completion_tokens": 4},
		"timings": timings,
	})
}

type fakePrismRunFixture struct {
	dir        string
	configPath string
	bundlePath string
	outDir     string
	lockDir    string
	modelPath  string
	server     *fakeLoopbackPrism
	pid        int
	ticks      int64
}

func setupFakePrismRunFixture(t *testing.T, baseDir string) *fakePrismRunFixture {
	t.Helper()
	if err := os.MkdirAll(baseDir, 0o755); err != nil {
		t.Fatal(err)
	}
	modelPath := filepath.Join(baseDir, "model.gguf")
	if err := os.WriteFile(modelPath, []byte("gguf-data"), 0o644); err != nil {
		t.Fatal(err)
	}
	modelPath, _ = evidence.ResolvePathStrict(modelPath)
	binPath := filepath.Join(baseDir, "llama-server")
	if err := os.WriteFile(binPath, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	binPath, _ = evidence.ResolvePathStrict(binPath)
	binSHA := evidence.SHA256Bytes([]byte("#!/bin/sh\n"))
	tmplRaw := "{{ messages }}\n"
	tmplPath := filepath.Join(baseDir, "chat.jinja")
	if err := os.WriteFile(tmplPath, []byte(tmplRaw), 0o644); err != nil {
		t.Fatal(err)
	}
	tmplPath, _ = evidence.ResolvePathStrict(tmplPath)
	tmplSHA := evidence.SHA256Bytes([]byte(tmplRaw))
	srv := startFakeLoopbackPrism(t, modelPath)
	parsed, err := url.Parse(srv.srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	pid := os.Getpid()
	ticks, err := platforms.ProcessStartTicks(pid)
	if err != nil || ticks <= 0 {
		ticks = 777001
	}
	bundleDoc := map[string]any{
		"schema_version": int64(3), "bundle_id": "test-prism-v3", "version": "3.1.0",
		"language": "zh-CN", "task_protocol": "quality", "license_note": "unit test bundle",
		"answer_policy": map[string]any{
			"ignore_empty_lines": true, "instruction_newlines": "crlf_to_lf",
			"reasoning": "separate_channel_excluded_content_unchanged",
			"strip_line_edges": true, "unicode_normalization": "none",
		},
		"cases": []any{
			map[string]any{"case_id": "math-01", "category": "math", "prompt": "计算1+1米", "reference_answer": "2米",
				"rules": map[string]any{"expected": 2, "unit": "米", "absolute_tolerance": 0, "relative_tolerance": 0}},
			map[string]any{"case_id": "math-02", "category": "math", "prompt": "计算2+2米", "reference_answer": "4米",
				"rules": map[string]any{"expected": 4, "unit": "米", "absolute_tolerance": 0, "relative_tolerance": 0}},
		},
	}
	bundleBytes, _ := canonicaljson.MarshalCompact(bundleDoc)
	bundlePath := filepath.Join(baseDir, "bundle.json")
	if err := os.WriteFile(bundlePath, bundleBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	outDir := filepath.Join(baseDir, "runs")
	lockDir := filepath.Join(baseDir, "locks")
	_ = os.MkdirAll(lockDir, 0o700)
	cfgDoc := map[string]any{
		"schema_version": int64(3),
		"device":         map[string]any{"id": "TEST-HOST-1", "client_position": "same_host_native"},
		"endpoint":       map[string]any{"url": srv.srv.URL, "server_pid": int64(pid), "process_start_ticks": ticks},
		"model": map[string]any{
			"display_name": "demo-prism", "repo": "test/demo", "revision": "v1", "packing": "Q4_K_M",
			"local_path": modelPath, "template_path": tmplPath, "template_sha256": tmplSHA,
		},
		"engine": map[string]any{
			"adapter": adapters.PrismAdapterID, "release": "prism-" + evidence.PrismBuild,
			"backend": "cpu", "binary_path": binPath, "binary_sha256": binSHA,
			"startup_args": []any{
				"-m", modelPath, "--host", parsed.Hostname(), "--port", parsed.Port(),
				"-ngl", "0", "-t", "4", "-tb", "8", "--reasoning", "off",
				"--no-cache-prompt", "--no-cache-idle-slots", "--cache-ram", "0",
			},
		},
		"conditions": map[string]any{
			"context_size": int64(4096), "threads": int64(4), "threads_batch": int64(8),
			"slots": int64(1), "cache_policy": "disabled", "model_loaded": true,
			"ac_online": true, "profile": "balanced", "governor": "powersave",
			"epp": "balance_performance", "background_load": "synthetic",
		},
		"generation": map[string]any{
			"seed": int64(42), "seed_support": "supported", "temperature": 0.0,
			"top_k": int64(40), "top_p": 1.0, "min_p": 0.0, "presence_penalty": 0.0,
			"repeat_penalty": 1.0, "max_tokens": int64(64), "reasoning_mode": "off", "stop": []any{},
		},
		"execution": map[string]any{
			"concurrency": int64(1), "repeats": int64(1), "order": "fixed",
			"timeout_seconds": int64(30), "warmup_count": int64(0),
			"warmup_prompt": "准备就绪", "probe_prompt": "请回答北京", "idle_wait_seconds": int64(5),
		},
		"telemetry": map[string]any{
			"interval_ms": int64(50), "baseline_seconds": int64(0),
			"system_memory_required": true, "service_rss_required": false, "window_definition": "v1",
		},
		"evidence": map[string]any{"parameter_evidence": []any{}, "service_evidence": []any{}},
		"output":   map[string]any{"root": outDir, "min_disk_bytes": int64(5 << 30), "min_available_memory_bytes": int64(1 << 30)},
		"bundle":   map[string]any{"path": bundlePath, "version": "3.1.0"},
	}
	cfgBytes, _ := canonicaljson.MarshalCompact(cfgDoc)
	cfgPath := filepath.Join(baseDir, "config.json")
	if err := os.WriteFile(cfgPath, cfgBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	return &fakePrismRunFixture{
		dir: baseDir, configPath: cfgPath, bundlePath: bundlePath, outDir: outDir,
		lockDir: lockDir, modelPath: modelPath, server: srv, pid: pid, ticks: ticks,
	}
}

func (f *fakePrismRunFixture) runOptions() rt.SingleRunOptions {
	return rt.SingleRunOptions{
		ConfigPath:     f.configPath,
		OutputRoot:     f.outDir,
		LockPath:       filepath.Join(f.lockDir, hostlock.LockFileName),
		StatePath:      filepath.Join(f.lockDir, hostlock.StateFileName),
		PreflightFn:    f.mockPreflight(),
		SamplerFactory: f.mockSampler,
		EnvironmentFn:  f.mockEnv,
	}
}

func (f *fakePrismRunFixture) mockPreflight() rt.PreflightFunc {
	return func(_ context.Context, cfg map[string]any, _ rt.PreflightOptions) (rt.PreflightResult, error) {
		ep, _ := cfg["endpoint"].(map[string]any)
		origin := stringField(ep, "url")
		pid, _ := jsonNumberInt(ep["server_pid"])
		ticks := int64(f.ticks)
		if tVal, ok := ep["process_start_ticks"].(int64); ok && tVal > 0 {
			ticks = tVal
		}
		env := map[string]any{
			"platform": "Linux", "ac_online": true, "profile": "balanced",
			"governor": "powersave", "epp": "balance_performance",
			"mem_available_bytes": int64(8 << 30),
		}
		proc := map[string]any{"pid": int64(pid), "start_ticks": ticks, "binary": "verified", "endpoint": "verified"}
		return rt.PreflightResult{
			Identity: map[string]any{"origin": origin, "process": proc, "environment": env, "verification": "verified"},
			Origin:   origin, Process: proc, Environment: env, RuntimeLibraryHashes: map[string]any{},
		}, nil
	}
}

func (f *fakePrismRunFixture) mockEnv(_ context.Context) (map[string]any, error) {
	return map[string]any{
		"platform": "Linux", "ac_online": true, "profile": "balanced",
		"governor": "powersave", "epp": "balance_performance",
		"mem_available_bytes": int64(8 << 30),
	}, nil
}

func (f *fakePrismRunFixture) mockSampler(
	sink platforms.TrialSamplerSink, cfg map[string]any, startEnv map[string]any, _ bool,
) platforms.LiveSampler {
	return platforms.NewMemorySampler(platforms.LiveSamplerOptions{
		Sink: sink, Config: cfg, StartEnvironment: startEnv,
		DisableGPU: true, DisableSensors: true,
		EnvironmentFn: func(_ context.Context, _ map[string]any) (map[string]any, error) {
			return f.mockEnv(context.Background())
		},
	})
}

func createFrozenTestPlan(t *testing.T, fix *fakePrismRunFixture, planOut string) string {
	t.Helper()
	cfgRaw, err := os.ReadFile(fix.configPath)
	if err != nil {
		t.Fatal(err)
	}
	bndRaw, err := os.ReadFile(fix.bundlePath)
	if err != nil {
		t.Fatal(err)
	}
	expDoc := map[string]any{
		"schema_version": int64(3),
		"experiment_id":  "exp-remotenode-test",
		"name":           "RemoteNode Test Experiment",
		"definition_versions": map[string]any{
			"measurement": "phase2.v1",
			"scoring":     "phase2.v3",
			"comparison":  "phase2.v1",
		},
		"execution": map[string]any{
			"concurrency":        int64(1),
			"automatic_retries":  int64(0),
			"order":              "fixed",
			"seed":               nil,
			"service_transition": "operator_verified",
		},
		"comparison": map[string]any{"mode": "model", "factor": nil},
		"budget": map[string]any{
			"max_requests":               int64(100),
			"max_wall_seconds":           int64(120),
			"min_disk_bytes":             int64(1024),
			"min_available_memory_bytes": int64(1024),
		},
		"workloads": []any{
			map[string]any{
				"workload_id":             "w1",
				"purpose":                 "quality",
				"config":                  map[string]any{"path": "config.json", "sha256": evidence.SHA256Bytes(cfgRaw)},
				"bundle":                  map[string]any{"path": "bundle.json", "sha256": evidence.SHA256Bytes(bndRaw)},
				"protocol":                map[string]any{"kind": "fixed", "case_ids": []any{"math-01", "math-02"}},
				"repeats":                 int64(1),
				"timeout_seconds":         int64(30),
				"overhead_budget_seconds": int64(10),
				"input_target_tokens":     nil,
				"output_budget_tokens":    int64(64),
			},
		},
	}
	expBytes, _ := canonicaljson.MarshalCompact(expDoc)
	expPath := filepath.Join(fix.dir, "experiment.json")
	if err := os.WriteFile(expPath, expBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := config.PlanFromExperiment(expPath, planOut); err != nil {
		t.Fatalf("PlanFromExperiment: %v", err)
	}
	return filepath.Join(planOut, "plan.json")
}
