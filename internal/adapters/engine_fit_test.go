package adapters

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func fitErrReason(t *testing.T, err error) string {
	t.Helper()
	var fte *FitTransportError
	if !errors.As(err, &fte) {
		t.Fatalf("expected *FitTransportError, got %T (%v)", err, err)
	}
	return fte.Reason
}

func TestFitClientConstructorValidation(t *testing.T) {
	if _, err := NewFitClient("ollama", "http://127.0.0.1:11434", "m", FitClientOptions{}); fitErrReason(t, err) != "ollama_service_idle_observation_unavailable" {
		t.Fatalf("unexpected ollama error: %v", err)
	}
	if _, err := NewFitClient("unknown", "http://127.0.0.1:8080", "m", FitClientOptions{}); fitErrReason(t, err) != "unsupported_engine" {
		t.Fatalf("unexpected engine error: %v", err)
	}
	if _, err := NewFitClient("llama-cpp", "http://127.0.0.1:8080", "   ", FitClientOptions{}); fitErrReason(t, err) != "invalid_served_model" {
		t.Fatalf("unexpected model error: %v", err)
	}
	emptyKey := ""
	if _, err := NewFitClient("llama-cpp", "http://127.0.0.1:8080", "m", FitClientOptions{APIKey: &emptyKey}); fitErrReason(t, err) != "invalid_api_key" {
		t.Fatalf("unexpected empty key error: %v", err)
	}
	badKey := "abc def"
	if _, err := NewFitClient("llama-cpp", "http://127.0.0.1:8080", "m", FitClientOptions{APIKey: &badKey}); fitErrReason(t, err) != "invalid_api_key" {
		t.Fatalf("unexpected space key error: %v", err)
	}
	if _, err := NewFitClient("llama-cpp", "http://example.com:8080", "m", FitClientOptions{}); fitErrReason(t, err) != "invalid_loopback_origin" {
		t.Fatalf("unexpected origin error: %v", err)
	}
}

func TestFitClientInspectAndEncodingEnforcement(t *testing.T) {
	var seenAcceptEnc, seenAuth string
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/models", func(w http.ResponseWriter, r *http.Request) {
		seenAcceptEnc = r.Header.Get("Accept-Encoding")
		seenAuth = r.Header.Get("Authorization")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":[{"id":"qwen-test"}]}`))
	})
	mux.HandleFunc("/props", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"build_info":"b11146-7fe450e19","extra":"ignored"}`))
	})
	mux.HandleFunc("/version", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"engine_fit_protocol":"mlx-lm.v1","version":"0.22.1"}`))
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	key := "secret-token-123"
	lc, err := NewFitClient("llama-cpp", srv.URL, "qwen-test", FitClientOptions{APIKey: &key})
	if err != nil {
		t.Fatalf("NewFitClient llama-cpp: %v", err)
	}
	defer lc.Close()
	svc, err := lc.Inspect(context.Background())
	if err != nil {
		t.Fatalf("Inspect llama-cpp: %v", err)
	}
	if seenAcceptEnc != "identity" || seenAuth != "Bearer "+key {
		t.Fatalf("headers Accept-Encoding=%q Auth=%q", seenAcceptEnc, seenAuth)
	}
	if svc["version"] != "b11146-7fe450e19" || svc["version_source"] != "/props" || len(svc) != 4 {
		t.Fatalf("unexpected llama-cpp service: %v", svc)
	}

	mlx, err := NewFitClient("mlx-lm", srv.URL, "qwen-test", FitClientOptions{})
	if err != nil {
		t.Fatalf("NewFitClient mlx-lm: %v", err)
	}
	defer mlx.Close()
	svcMLX, err := mlx.Inspect(context.Background())
	if err != nil {
		t.Fatalf("Inspect mlx-lm: %v", err)
	}
	if svcMLX["version"] != "0.22.1" || svcMLX["version_source"] != "/version" {
		t.Fatalf("unexpected mlx-lm service: %v", svcMLX)
	}

	vllm, err := NewFitClient("vllm", srv.URL, "qwen-test", FitClientOptions{})
	if err != nil {
		t.Fatalf("NewFitClient vllm: %v", err)
	}
	defer vllm.Close()
	svcVLLM, err := vllm.Inspect(context.Background())
	if err != nil || svcVLLM["version"] != "0.22.1" {
		t.Fatalf("Inspect vllm: svc=%v err=%v", svcVLLM, err)
	}

	// Reject non-identity Content-Encoding.
	gzipSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Encoding", "gzip")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"data":[{"id":"qwen-test"}]}`))
	}))
	defer gzipSrv.Close()
	gc, _ := NewFitClient("llama-cpp", gzipSrv.URL, "qwen-test", FitClientOptions{})
	defer gc.Close()
	if _, err := gc.Inspect(context.Background()); fitErrReason(t, err) != "unsupported_content_encoding" {
		t.Fatalf("expected unsupported_content_encoding, got %v", err)
	}

	// Reject wrong mlx protocol.
	badMLX := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/models" {
			_, _ = w.Write([]byte(`{"data":[{"id":"qwen-test"}]}`))
			return
		}
		_, _ = w.Write([]byte(`{"engine_fit_protocol":"wrong.v0","version":"0.22.1"}`))
	}))
	defer badMLX.Close()
	bmc, _ := NewFitClient("mlx-lm", badMLX.URL, "qwen-test", FitClientOptions{})
	defer bmc.Close()
	if _, err := bmc.Inspect(context.Background()); fitErrReason(t, err) != "mlx_service_protocol_unverified" {
		t.Fatalf("expected mlx_service_protocol_unverified, got %v", err)
	}
}

func TestFitClientIdleMetricsParsing(t *testing.T) {
	vllmText := "# HELP vllm:num_requests_running running\n" +
		"vllm:num_requests_running{model_name=\"qwen\\n\\\"1\\\"\"} 0 1700000000\n" +
		"vllm:num_requests_waiting{model_name=\"qwen\\n\\\"1\\\"\"} 0\n" +
		"vllm:num_requests_swapped{model_name=\"qwen\\n\\\"1\\\"\"} 0\n"
	res, err := ParseFitIdleMetrics("vllm", vllmText)
	if err != nil || res["idle"] != true {
		t.Fatalf("vllm idle = %v err=%v", res, err)
	}
	vals := res["values"].([]map[string]any)
	if len(vals) != 3 || vals[0]["labels"].(map[string]any)["model_name"] != "qwen\n\"1\"" {
		t.Fatalf("unexpected vllm values: %v", vals)
	}

	busy, err := ParseFitIdleMetrics("llama-cpp", "llamacpp:requests_processing 1\nllamacpp:requests_deferred 0\n")
	if err != nil || busy["idle"] != false {
		t.Fatalf("expected busy false, got %v err=%v", busy, err)
	}

	if _, err := ParseFitIdleMetrics("mlx-lm", "engine_fit:num_requests_running 0\nengine_fit:num_requests_waiting 0\n"); fitErrReason(t, err) != "missing_idle_metrics" {
		t.Fatalf("expected missing_idle_metrics, got %v", err)
	}
	if _, err := ParseFitIdleMetrics("llama-cpp", "llamacpp:requests_processing{a=\"1\"} 0\nllamacpp:requests_deferred{a=\"2\"} 0\n"); fitErrReason(t, err) != "incomplete_idle_metrics_series" {
		t.Fatalf("expected incomplete_idle_metrics_series, got %v", err)
	}
	if _, err := ParseFitIdleMetrics("llama-cpp", "llamacpp:requests_processing 0.5\nllamacpp:requests_deferred 0\n"); fitErrReason(t, err) != "invalid_metrics_value" {
		t.Fatalf("expected invalid_metrics_value, got %v", err)
	}
	if _, err := ParseFitIdleMetrics("llama-cpp", "llamacpp:requests_processing 0\nllamacpp:requests_processing 0\nllamacpp:requests_deferred 0\n"); fitErrReason(t, err) != "duplicate_metrics_series" {
		t.Fatalf("expected duplicate_metrics_series, got %v", err)
	}
}

func TestFitClientCompleteSSEAndErrors(t *testing.T) {
	var mode string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		switch mode {
		case "ok":
			w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
			fl, _ := w.(http.Flusher)
			_, _ = fmt.Fprint(w, ": heartbeat\n\n")
			_, _ = fmt.Fprint(w, "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"4\"},\"finish_reason\":null}]}\n\n")
			fl.Flush()
			_, _ = fmt.Fprint(w, "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"2\"},\"finish_reason\":\"stop\"}]}\n\n")
			_, _ = fmt.Fprint(w, "data: {\"choices\":[],\"usage\":{\"prompt_tokens\":10,\"completion_tokens\":2,\"total_tokens\":12}}\n\n")
			_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
		case "no_usage":
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = fmt.Fprint(w, "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"hi\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
		case "tool_calls":
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = fmt.Fprint(w, "data: {\"choices\":[{\"index\":0,\"delta\":{\"tool_calls\":[{\"id\":\"1\"}]},\"finish_reason\":null}]}\n\n")
		case "bad_ct":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{}`))
		case "slow":
			w.Header().Set("Content-Type", "text/event-stream")
			w.WriteHeader(http.StatusOK)
			if fl, ok := w.(http.Flusher); ok {
				fl.Flush()
			}
			select {
			case <-r.Context().Done():
			case <-time.After(2 * time.Second):
			}
		}
	}))
	defer srv.Close()

	var tick int64 = 1_000_000_000
	clock := func() int64 {
		tick += 5_000_000
		return tick
	}
	client, err := NewFitClient("llama-cpp", srv.URL, "m", FitClientOptions{Clock: clock})
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()

	mode = "ok"
	res, err := client.Complete(context.Background(), "17+25?", 16, 5.0)
	if err != nil {
		t.Fatalf("Complete ok: %v", err)
	}
	if res["text"] != "42" || res["finish_reason"] != "stop" ||
		res["prompt_tokens"] != int64(10) || res["completion_tokens"] != int64(2) ||
		res["usage_missing_reason"] != nil {
		t.Fatalf("unexpected complete result: %v", res)
	}

	mode = "no_usage"
	resNoU, err := client.Complete(context.Background(), "hi", 16, 5.0)
	if err != nil || resNoU["usage_missing_reason"] != "endpoint_usage_missing" {
		t.Fatalf("expected endpoint_usage_missing: res=%v err=%v", resNoU, err)
	}

	mode = "tool_calls"
	if _, err := client.Complete(context.Background(), "hi", 16, 5.0); fitErrReason(t, err) != "unsupported_tool_response" {
		t.Fatalf("expected unsupported_tool_response, got %v", err)
	}

	mode = "bad_ct"
	if _, err := client.Complete(context.Background(), "hi", 16, 5.0); fitErrReason(t, err) != "invalid_sse_content_type" {
		t.Fatalf("expected invalid_sse_content_type, got %v", err)
	}

	mode = "slow"
	if _, err := client.Complete(context.Background(), "hi", 16, 0.08); fitErrReason(t, err) != "request_timeout" {
		t.Fatalf("expected request_timeout, got %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(40 * time.Millisecond)
		cancel()
	}()
	if _, err := client.Complete(ctx, "hi", 16, 5.0); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}

	if _, err := ParseFitJSONBody(`{"a":"\ud800"}`); fitErrReason(t, err) != "invalid_json" {
		t.Fatalf("expected lone surrogate invalid_json, got %v", err)
	}
	if _, err := ParseFitJSONBody(`{"error":"boom"}`); fitErrReason(t, err) != "service_error" {
		t.Fatalf("expected service_error, got %v", err)
	}
	if _, err := client.Complete(context.Background(), "   ", 16, 5.0); fitErrReason(t, err) != "invalid_prompt" {
		t.Fatalf("expected invalid_prompt, got %v", err)
	}
	if !strings.HasPrefix(client.Origin(), "http://127.0.0.1:") {
		t.Fatalf("unexpected origin: %q", client.Origin())
	}
}
