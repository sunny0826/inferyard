package adapters

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"inferyard/internal/contracts/timing"
	"inferyard/internal/evidence"
)

func samplePrismConfig(t *testing.T, adapterID, release, backend string) (map[string]any, string) {
	t.Helper()
	tplRaw := "{{ messages }}\r\n"
	tplPath := filepath.Join(t.TempDir(), "chat.jinja")
	if err := os.WriteFile(tplPath, []byte(tplRaw), 0o644); err != nil {
		t.Fatal(err)
	}
	ngl := "0"
	if backend == "cuda" || backend == "metal" {
		ngl = "99"
	}
	eng := map[string]any{
		"adapter": adapterID,
		"release": release,
		"backend": backend,
		"startup_args": []any{
			"-ngl", ngl, "-t", "4", "-tb", "8", "--reasoning", "on",
			"--no-cache-prompt", "--no-cache-idle-slots", "--cache-ram", "0",
		},
	}
	if adapterID == LlamaCppAdapterID {
		eng["slots_debug"] = true
	}
	cfg := map[string]any{
		"engine": eng,
		"model": map[string]any{
			"display_name":    "demo-model",
			"local_path":      "/models/demo.gguf",
			"template_path":   tplPath,
			"template_sha256": evidence.SHA256Bytes([]byte(tplRaw)),
		},
		"conditions": map[string]any{
			"context_size":  int64(4096),
			"threads":       int64(4),
			"threads_batch": int64(8),
			"slots":         int64(1),
			"cache_policy":  "disabled",
		},
		"generation": map[string]any{
			"seed":             int64(7),
			"seed_support":     "supported",
			"temperature":      0.0,
			"top_k":            int64(40),
			"top_p":            1.0,
			"min_p":            0.0,
			"presence_penalty": 0.0,
			"repeat_penalty":   1.0,
			"max_tokens":       int64(64),
			"reasoning_mode":   "on",
			"stop":             []any{"END"},
		},
	}
	return cfg, "{{ messages }}"
}

func TestPrismAdapterStreamingWhitespaceTTFTAndRedaction(t *testing.T) {
	secret := "secret-prism-token"
	var tick atomic.Int64
	tick.Store(1000)
	clock := func() int64 { return tick.Add(10) }

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		flusher, _ := w.(http.Flusher)
		chunks := []string{
			// Whitespace-only reasoning delta MUST trigger t_first_content_ns for Prism!
			`{"choices":[{"index":0,"delta":{"reasoning_content":" "},"finish_reason":null}]}`,
			// Secret split across two content deltas + literal <think> tag preserved (never stripped!).
			`{"choices":[{"index":0,"delta":{"content":" "},"finish_reason":null}]}`,
			`{"choices":[{"index":0,"delta":{"content":"<think>hi secret-pri"},"finish_reason":null}]}`,
			`{"choices":[{"index":0,"delta":{"content":"sm-token!</think>"},"finish_reason":"stop"}],"timings":{"cache_n":0,"prompt_n":12,"prompt_ms":50.0,"predicted_n":5,"predicted_ms":100.0}}`,
			`{"choices":[],"usage":{"prompt_tokens":12,"completion_tokens":5}}`,
		}
		for _, c := range chunks {
			_, _ = fmt.Fprintf(w, "data: %s\n\n", c)
			if flusher != nil {
				flusher.Flush()
			}
		}
		_, _ = w.Write([]byte("data: [DONE]\n\n"))
	}))
	defer srv.Close()

	adapter, err := NewPrismAdapter(srv.URL, Options{Secret: secret, Clock: clock})
	if err != nil {
		t.Fatalf("new prism adapter: %v", err)
	}
	defer adapter.Close()
	adapter.SetCaptureArrivals(true)

	var events []string
	var capturedTiming map[string]any
	res, err := adapter.Generate(context.Background(), map[string]any{"stream": true}, 5*time.Second, func(kind string, data map[string]any, ts int64) error {
		events = append(events, kind)
		if kind == "engine_timings" {
			capturedTiming = data
		}
		return nil
	}, nil)
	if err != nil {
		t.Fatalf("generate: %v", err)
	}
	if res["execution_state"] != "completed" || res["protocol_complete"] != true {
		t.Fatalf("unexpected terminal: %#v", res)
	}
	if res["content"] != " <think>hi [REDACTED]!</think>" {
		t.Fatalf("content = %q, want redacted content with preserved <think>", res["content"])
	}
	if res["reasoning"] != " " {
		t.Fatalf("reasoning = %q, want single space", res["reasoning"])
	}
	if !adapter.LastState().Redacted {
		t.Fatal("expected LastState().Redacted == true")
	}
	if res["t_first_content_ns"] == nil || res["t_first_answer_ns"] == nil {
		t.Fatalf("expected non-nil TTFT timestamps on whitespace deltas: %#v", res)
	}
	if capturedTiming == nil || capturedTiming["definition"] != timing.Definition || capturedTiming["final"] != true {
		t.Fatalf("unexpected engine_timings: %#v", capturedTiming)
	}
}

func TestPrismAdapterOrdinaryPropertiesBudgetWaitIdleAndLlamaCpp(t *testing.T) {
	cfg, prismTpl := samplePrismConfig(t, PrismAdapterID, PrismBuild, "metal")
	var slotCalls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/props":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"build_info":                  PrismBuild,
				"total_slots":                 1,
				"model_path":                  "/models/demo.gguf",
				"chat_template":               prismTpl,
				"endpoint_slots":              true,
				"default_generation_settings": map[string]any{"n_ctx": 4096},
			})
		case "/apply-template":
			_ = json.NewEncoder(w).Encode(map[string]any{"prompt": "<user>hi</user>"})
		case "/tokenize":
			_ = json.NewEncoder(w).Encode(map[string]any{"tokens": []int{1, 2, 3, 4}})
		case "/slots":
			busy := slotCalls.Add(1) == 1
			_ = json.NewEncoder(w).Encode([]map[string]any{{
				"id": 0, "is_processing": busy,
				"params": map[string]any{
					"seed": 7, "temperature": 0.0, "top_k": 40, "top_p": 1.0, "min_p": 0.0,
					"presence_penalty": 0.0, "repeat_penalty": 1.0, "max_tokens": 64,
					"n_predict": 64, "stop": []string{"END"},
				},
			}})
		case "/v1/chat/completions":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"choices": []map[string]any{{
					"index":         0,
					"message":       map[string]any{"content": "Beijing"},
					"finish_reason": "stop",
				}},
				"usage": map[string]any{"prompt_tokens": 4, "completion_tokens": 2},
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	adapter, err := NewPrismAdapter(srv.URL, Options{})
	if err != nil {
		t.Fatalf("new prism: %v", err)
	}
	defer adapter.Close()

	if _, err := adapter.VerifyProperties(context.Background(), cfg); err != nil {
		t.Fatalf("VerifyProperties: %v", err)
	}
	if adapter.TemplateIdentity() == nil {
		t.Fatal("expected templateIdentity to be populated")
	}
	budget, err := adapter.TokenBudget(context.Background(), cfg, "hi")
	if err != nil || budget["input_tokens"] != int64(4) {
		t.Fatalf("TokenBudget = (%v, %v)", budget, err)
	}
	var observed []string
	idle, err := adapter.WaitIdle(context.Background(), 2*time.Second, func(st string, _ any) {
		observed = append(observed, st)
	})
	if err != nil || !idle || len(observed) < 2 || observed[0] != "busy" || observed[1] != "idle" {
		t.Fatalf("WaitIdle = (%v, %v), observed=%v", idle, err, observed)
	}
	body := adapter.RequestBody(cfg, "hi", false)
	res, err := adapter.Generate(context.Background(), body, 5*time.Second, nil, nil)
	if err != nil || res["execution_state"] != "completed" || res["content"] != "Beijing" {
		t.Fatalf("ordinary Generate = (%v, %v)", res, err)
	}
	eff, err := adapter.VerifyEffective(context.Background(), cfg, int64Ptr(4), adapter.LastState())
	if err != nil || eff["template_count_matches_usage"] != true {
		t.Fatalf("VerifyEffective = (%v, %v)", eff, err)
	}
}

func TestLlamaCppAdapterChecksAndPrismCancelTimeout(t *testing.T) {
	cfg, _ := samplePrismConfig(t, LlamaCppAdapterID, LlamaCppBuild, "cpu")
	rawTpl, _ := os.ReadFile(cfg["model"].(map[string]any)["template_path"].(string))

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/props":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"build_info":                  LlamaCppBuild,
				"total_slots":                 1,
				"model_path":                  "/models/demo.gguf",
				"chat_template":               string(rawTpl),
				"endpoint_slots":              true,
				"default_generation_settings": map[string]any{"n_ctx": 4096},
			})
		case "/slots":
			_ = json.NewEncoder(w).Encode([]map[string]any{{
				"id": 0, "is_processing": false,
				"params": map[string]any{
					"seed": 7, "temperature": 0.0, "top_k": 40, "top_p": 1.0, "min_p": 0.0,
					"presence_penalty": 0.0, "repeat_penalty": 1.0, "max_tokens": 64,
					"n_predict": 64, "stop": []string{"END"},
				},
			}})
		case "/v1/chat/completions":
			select {
			case <-r.Context().Done():
			case <-time.After(2 * time.Second):
			}
		}
	}))
	defer srv.Close()

	lc, err := NewLlamaCppAdapter(srv.URL, Options{})
	if err != nil {
		t.Fatalf("new llama_cpp: %v", err)
	}
	defer lc.Close()

	if _, err := lc.VerifyProperties(context.Background(), cfg); err != nil {
		t.Fatalf("LlamaCpp VerifyProperties: %v", err)
	}
	st := &ResponseState{PromptTokens: int64Ptr(10)}
	eff, err := lc.VerifyEffective(context.Background(), cfg, int64Ptr(10), st)
	if err != nil {
		t.Fatalf("LlamaCpp VerifyEffective: %v", err)
	}
	stopMap, _ := eff["stop"].(map[string]any)
	if stopMap["source"] != "slots.params.stop" {
		t.Fatalf("stop = %#v, want slots.params.stop", stopMap)
	}

	// Verify per-request timeout produces total_timeout terminal (not Go error).
	res, err := lc.Generate(context.Background(), map[string]any{"stream": true}, 50*time.Millisecond, nil, nil)
	if err != nil || res["execution_state"] != "failed" || res["error_category"] != "total_timeout" {
		t.Fatalf("timeout Generate = (%v, %v)", res, err)
	}

	// Verify parent context cancellation propagates context.Canceled.
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(30 * time.Millisecond)
		cancel()
	}()
	if _, err := lc.Generate(ctx, map[string]any{"stream": true}, 2*time.Second, nil, nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}

	// Verify beforeSend returning false returns (nil, nil) without setting lastState.
	if got, err := lc.Generate(context.Background(), map[string]any{"stream": true}, time.Second, nil, func(int64) bool { return false }); got != nil || err != nil || lc.LastState() != nil {
		t.Fatalf("beforeSend false = (%v, %v, %v)", got, err, lc.LastState())
	}
}
