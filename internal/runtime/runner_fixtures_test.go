package runtime

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"inferyard/internal/adapters"
	"inferyard/internal/contracts/canonicaljson"
	"inferyard/internal/evidence"
	"inferyard/internal/platforms"
)

type fakePrismServer struct {
	srv         *httptest.Server
	modelPath   string
	mu          sync.Mutex
	answers     map[string]string
	onChat      func(w http.ResponseWriter, r *http.Request, body map[string]any) bool
	onSlots     func()
	chatCount   int
	slotsBusy   bool
	promptToks  int64
	compToks    int64
	ignoreEOS   bool
	maxTokens   int64
}

func newFakePrismServer(t *testing.T, modelPath string) *fakePrismServer {
	t.Helper()
	fp := &fakePrismServer{
		modelPath:  modelPath,
		answers:    map[string]string{},
		promptToks: 10,
		compToks:   4,
		maxTokens:  64,
	}
	fp.srv = httptest.NewServer(http.HandlerFunc(fp.handle))
	t.Cleanup(fp.srv.Close)
	return fp
}

func (f *fakePrismServer) handle(w http.ResponseWriter, r *http.Request) {
	switch r.URL.Path {
	case "/props":
		_ = json.NewEncoder(w).Encode(map[string]any{
			"build_info":                  evidence.PrismBuild,
			"total_slots":                 1,
			"model_path":                  f.modelPath,
			"chat_template":               "{{ messages }}",
			"default_generation_settings": map[string]any{"n_ctx": 4096},
		})
	case "/slots":
		f.mu.Lock()
		busy, maxTok, ign, slotsHook := f.slotsBusy, f.maxTokens, f.ignoreEOS, f.onSlots
		f.mu.Unlock()
		if slotsHook != nil {
			slotsHook()
		}
		_ = json.NewEncoder(w).Encode([]any{map[string]any{
			"id": 0, "is_processing": busy,
			"params": map[string]any{
				"seed": 42, "temperature": 0.0, "top_k": 40, "top_p": 1.0,
				"min_p": 0.0, "presence_penalty": 0.0, "repeat_penalty": 1.0,
				"max_tokens": maxTok, "ignore_eos": ign,
			},
		}})
	case "/apply-template":
		var req map[string]any
		_ = json.NewDecoder(r.Body).Decode(&req)
		prompt := "rendered"
		if msgs, ok := req["messages"].([]any); ok && len(msgs) > 0 {
			if m, ok := msgs[0].(map[string]any); ok {
				prompt = "rendered:" + asString(m["content"])
			}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"prompt": prompt})
	case "/tokenize":
		f.mu.Lock()
		n := int(f.promptToks)
		f.mu.Unlock()
		toks := make([]int, n)
		for i := range toks {
			toks[i] = i + 1
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"tokens": toks})
	case "/v1/chat/completions":
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		f.mu.Lock()
		f.chatCount++
		hook := f.onChat
		pt, ct := f.promptToks, f.compToks
		ansMap := f.answers
		f.mu.Unlock()
		if hook != nil && hook(w, r, body) {
			return
		}
		prompt := ""
		if msgs, ok := body["messages"].([]any); ok && len(msgs) > 0 {
			if m, ok := msgs[0].(map[string]any); ok {
				prompt = asString(m["content"])
			}
		}
		answer := ansMap[prompt]
		if answer == "" {
			answer = "2米"
		}
		stream, _ := body["stream"].(bool)
		timings := map[string]any{
			"cache_n": 0, "prompt_n": pt, "prompt_ms": 10.0,
			"predicted_n": ct, "predicted_ms": 20.0,
		}
		if stream {
			w.Header().Set("Content-Type", "text/event-stream")
			fl, _ := w.(http.Flusher)
			chunks := []map[string]any{
				{"choices": []any{map[string]any{"index": 0, "delta": map[string]any{"content": answer}, "finish_reason": nil}}},
				{"choices": []any{map[string]any{"index": 0, "delta": map[string]any{}, "finish_reason": "stop"}}, "timings": timings},
				{"choices": []any{}, "usage": map[string]any{"prompt_tokens": pt, "completion_tokens": ct}},
			}
			for _, ch := range chunks {
				b, _ := json.Marshal(ch)
				_, _ = fmt.Fprintf(w, "data: %s\n\n", b)
				if fl != nil {
					fl.Flush()
				}
			}
			_, _ = w.Write([]byte("data: [DONE]\n\n"))
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []any{map[string]any{
				"index": 0, "message": map[string]any{"role": "assistant", "content": answer}, "finish_reason": "stop",
			}},
			"usage":   map[string]any{"prompt_tokens": pt, "completion_tokens": ct},
			"timings": timings,
		})
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

type prismTestEnv struct {
	dir        string
	configPath string
	bundlePath string
	outDir     string
	lockDir    string
	modelPath  string
	binPath    string
	tmplPath   string
	server     *fakePrismServer
	pid        int
	ticks      int64
}

func setupPrismTestEnv(t *testing.T, warmupCount int64) *prismTestEnv {
	t.Helper()
	dir := t.TempDir()
	modelPath, _ := writeTempRegularFile(t, dir, "model.gguf", "gguf-data")
	binPath, binSHA := writeTempRegularFile(t, dir, "bin/llama-server", "#!/bin/sh\n")
	tmplRaw := "{{ messages }}\n"
	tmplPath, tmplSHA := writeTempRegularFile(t, dir, "chat.jinja", tmplRaw)

	srv := newFakePrismServer(t, modelPath)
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
		"schema_version": int64(3),
		"bundle_id":      "test-prism-v3",
		"version":        "3.1.0",
		"language":       "zh-CN",
		"task_protocol":  "quality",
		"license_note":   "synthetic unit test bundle",
		"answer_policy": map[string]any{
			"ignore_empty_lines":    true,
			"instruction_newlines":  "crlf_to_lf",
			"reasoning":             "separate_channel_excluded_content_unchanged",
			"strip_line_edges":      true,
			"unicode_normalization": "none",
		},
		"cases": []any{
			map[string]any{
				"case_id":          "math-01",
				"category":         "math",
				"prompt":           "计算1+1米",
				"reference_answer": "2米",
				"rules":            map[string]any{"expected": 2, "unit": "米", "absolute_tolerance": 0, "relative_tolerance": 0},
			},
			map[string]any{
				"case_id":          "math-02",
				"category":         "math",
				"prompt":           "计算2+2米",
				"reference_answer": "4米",
				"rules":            map[string]any{"expected": 4, "unit": "米", "absolute_tolerance": 0, "relative_tolerance": 0},
			},
		},
	}
	srv.answers["计算1+1米"] = "2米"
	srv.answers["计算2+2米"] = "4米"
	srv.answers["请回答北京"] = "北京"
	srv.answers["准备就绪"] = "准备就绪"

	bundleBytes, err := canonicaljson.MarshalCompact(bundleDoc)
	if err != nil {
		t.Fatal(err)
	}
	bundlePath := filepath.Join(dir, "bundle.json")
	if err := os.WriteFile(bundlePath, bundleBytes, 0o644); err != nil {
		t.Fatal(err)
	}

	outDir := filepath.Join(dir, "runs")
	lockDir := filepath.Join(dir, "locks")
	if err := os.MkdirAll(lockDir, 0o700); err != nil {
		t.Fatal(err)
	}
	cfgDoc := map[string]any{
		"schema_version": int64(3),
		"device":         map[string]any{"id": "TEST-HOST-1", "client_position": "same_host_native"},
		"endpoint": map[string]any{
			"url":                 srv.srv.URL,
			"server_pid":          int64(pid),
			"process_start_ticks": ticks,
		},
		"model": map[string]any{
			"display_name":    "demo-prism",
			"repo":            "test/demo",
			"revision":        "v1",
			"packing":         "Q4_K_M",
			"local_path":      modelPath,
			"template_path":   tmplPath,
			"template_sha256": tmplSHA,
		},
		"engine": map[string]any{
			"adapter":       adapters.PrismAdapterID,
			"release":       "prism-" + evidence.PrismBuild,
			"backend":       "cpu",
			"binary_path":   binPath,
			"binary_sha256": binSHA,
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
			"timeout_seconds": int64(30), "warmup_count": warmupCount,
			"warmup_prompt": "准备就绪", "probe_prompt": "请回答北京", "idle_wait_seconds": int64(5),
		},
		"telemetry": map[string]any{
			"interval_ms": int64(50), "baseline_seconds": int64(0),
			"system_memory_required": true, "service_rss_required": false, "window_definition": "v1",
		},
		"evidence": map[string]any{"parameter_evidence": []any{}, "service_evidence": []any{}},
		"output": map[string]any{
			"root": outDir, "min_disk_bytes": int64(5 * 1024 * 1024 * 1024), "min_available_memory_bytes": int64(1024 * 1024 * 1024),
		},
		"bundle": map[string]any{"path": bundlePath, "version": "3.1.0"},
	}
	cfgBytes, err := canonicaljson.MarshalCompact(cfgDoc)
	if err != nil {
		t.Fatal(err)
	}
	cfgPath := filepath.Join(dir, "config.json")
	if err := os.WriteFile(cfgPath, cfgBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	return &prismTestEnv{
		dir: dir, configPath: cfgPath, bundlePath: bundlePath, outDir: outDir,
		lockDir: lockDir, modelPath: modelPath, binPath: binPath, tmplPath: tmplPath,
		server: srv, pid: pid, ticks: ticks,
	}
}

func (e *prismTestEnv) mockPreflight() PreflightFunc {
	return func(_ context.Context, cfg map[string]any, _ PreflightOptions) (PreflightResult, error) {
		ep := asMap(cfg["endpoint"])
		origin := asString(ep["url"])
		pid, _ := strictInt64(ep["server_pid"])
		ticks, _ := strictInt64(ep["process_start_ticks"])
		env := map[string]any{
			"platform": "Linux", "ac_online": true, "profile": "balanced",
			"governor": "powersave", "epp": "balance_performance",
			"mem_available_bytes": int64(8 * 1024 * 1024 * 1024),
		}
		proc := map[string]any{"pid": pid, "start_ticks": ticks, "binary": "verified", "endpoint": "verified"}
		return PreflightResult{
			Identity: map[string]any{
				"origin": origin, "process": proc, "environment": env, "verification": "verified",
			},
			Origin: origin, Process: proc, Environment: env, RuntimeLibraryHashes: map[string]any{},
		}, nil
	}
}

func mockEnvSnapshot(_ context.Context) (map[string]any, error) {
	return map[string]any{
		"platform": "Linux", "ac_online": true, "profile": "balanced",
		"governor": "powersave", "epp": "balance_performance",
		"mem_available_bytes": int64(8 * 1024 * 1024 * 1024),
	}, nil
}

func mockMemorySampler(sink platforms.TrialSamplerSink, cfg map[string]any, startEnv map[string]any, _ bool) platforms.LiveSampler {
	return platforms.NewMemorySampler(platforms.LiveSamplerOptions{
		Sink: sink, Config: cfg, StartEnvironment: startEnv,
		DisableGPU: true, DisableSensors: true,
		EnvironmentFn: func(_ context.Context, _ map[string]any) (map[string]any, error) {
			return mockEnvSnapshot(context.Background())
		},
	})
}
