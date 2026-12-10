package adapters

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"inferyard/internal/contracts/timing"
	"inferyard/internal/evidence"
)

func sampleLabConfig(engineID string) map[string]any {
	kind := "gguf"
	if engineID == NInferAdapterID {
		kind = "ninfer"
	}
	return map[string]any{
		"engine": map[string]any{
			"adapter":          engineID,
			"release":          "lab-v1.2.3",
			"observation_mode": "auto",
		},
		"model": map[string]any{
			"display_name":    "demo-lab",
			"kind":            kind,
			"sha256":          strings.Repeat("a", 64),
			"bytes":           int64(1024),
			"template_sha256": strings.Repeat("b", 64),
		},
		"conditions": map[string]any{
			"context_size":  int64(4096),
			"threads":       int64(4),
			"threads_batch": int64(8),
			"slots":         int64(1),
			"cache_policy":  "disabled",
		},
		"generation": map[string]any{
			"temperature":      0.0,
			"top_p":            1.0,
			"top_k":            int64(40),
			"min_p":            0.0,
			"presence_penalty": 0.0,
			"repeat_penalty":   1.0,
			"seed":             int64(42),
			"seed_support":     "supported",
			"max_tokens":       int64(128),
			"reasoning_mode":   "off",
			"stop":             []any{"STOP"},
		},
		"execution": map[string]any{"idle_wait_seconds": 5},
	}
}

func TestLabAdapterFullLabModeFlowAndNonWhitespaceTTFT(t *testing.T) {
	cfg := sampleLabConfig(KVMemAdapterID)
	instanceID := strings.Repeat("1", 32)
	secret := "lab-secret-999"
	var lastReqID atomic.Value
	var seq atomic.Int64
	var waitPoll atomic.Int32
	var tick atomic.Int64
	tick.Store(5000)
	clock := func() int64 { return tick.Add(100) }
	chunk1Seen := make(chan struct{})
	var closeChunk1Once atomic.Bool

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/lab/v1/identity":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"protocol":           evidence.LabProtocolVersion,
				"server_instance_id": instanceID,
				"engine":             KVMemAdapterID,
				"build_id":           "lab-v1.2.3",
				"model":              map[string]any{"kind": "gguf", "sha256": strings.Repeat("a", 64), "bytes": 1024},
				"template_sha256":    strings.Repeat("b", 64),
				"capabilities": map[string]any{
					"lifecycle": true, "request_cancel": true, "request_id": true,
					"token_budget": true, "effective_parameters": true,
				},
			})
		case r.URL.Path == "/lab/v1/lifecycle":
			n := seq.Add(1)
			busy := waitPoll.Load() == 1
			reqs := []any{}
			stages := map[string]any{
				"accepted_waiting": 0, "preparing": 0, "prefilling": 0,
				"decoding": 0, "output_draining": 0, "releasing": 0,
			}
			active := 0
			if busy {
				active = 1
				stages["releasing"] = 1
				reqs = append(reqs, map[string]any{"request_id": lastReqID.Load().(string), "phase": "releasing", "cancel_requested": false})
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"protocol": evidence.LabProtocolVersion, "server_instance_id": instanceID,
				"snapshot_seq": n, "poisoned": false, "active_total": active,
				"stages": stages, "requests": reqs,
			})
		case r.URL.Path == "/lab/v1/token-budget":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"protocol":               evidence.LabProtocolVersion,
				"server_instance_id":     instanceID,
				"input_tokens":           15,
				"context_size":           4096,
				"template_sha256":        strings.Repeat("b", 64),
				"template_prompt_sha256": strings.Repeat("c", 64),
			})
		case r.URL.Path == "/v1/chat/completions":
			var reqBody map[string]any
			_ = json.NewDecoder(r.Body).Decode(&reqBody)
			rid := reqBody["lab_request_id"].(string)
			lastReqID.Store(rid)
			w.Header().Set("Content-Type", "text/event-stream")
			flusher, _ := w.(http.Flusher)
			frames := []map[string]any{
				// Whitespace-only delta MUST NOT trigger t_first_content_ns or t_first_answer_ns!
				{"lab_request_id": rid, "lab_server_instance_id": instanceID, "choices": []any{map[string]any{"index": 0, "delta": map[string]any{"content": "   \n"}, "finish_reason": nil}}},
				// First non-whitespace delta triggers both timestamps + split secret redaction!
				{"lab_request_id": rid, "lab_server_instance_id": instanceID, "choices": []any{map[string]any{"index": 0, "delta": map[string]any{"content": "val=lab-sec"}, "finish_reason": nil}}},
				{"lab_request_id": rid, "lab_server_instance_id": instanceID, "choices": []any{map[string]any{"index": 0, "delta": map[string]any{"content": "ret-999"}, "finish_reason": "stop"}}, "usage": map[string]any{"prompt_tokens": 15, "completion_tokens": 3, "total_tokens": 18}},
			}
			for idx, f := range frames {
				raw, _ := json.Marshal(f)
				_, _ = fmt.Fprintf(w, "data: %s\n\n", raw)
				if flusher != nil {
					flusher.Flush()
				}
				if idx == 0 {
					select {
					case <-chunk1Seen:
					case <-r.Context().Done():
						return
					}
				}
			}
			_, _ = w.Write([]byte("data: [DONE]\n\n"))
		case strings.HasPrefix(r.URL.Path, "/lab/v1/requests/") && strings.HasSuffix(r.URL.Path, "/parameters"):
			rid := lastReqID.Load().(string)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"protocol":           evidence.LabProtocolVersion,
				"server_instance_id": instanceID,
				"request_id":         rid,
				"generation":         cfg["generation"],
				"conditions":         cfg["conditions"],
				"auxiliary_routes":   map[string]any{"vision": false, "speculative": false, "ngram": false},
			})
		case strings.HasPrefix(r.URL.Path, "/lab/v1/requests/"):
			rid := lastReqID.Load().(string)
			p := waitPoll.Add(1)
			n := seq.Add(1)
			phase, outcome := "releasing", any(nil)
			if p >= 2 {
				phase, outcome = "released", "completed"
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"protocol": evidence.LabProtocolVersion, "server_instance_id": instanceID,
				"snapshot_seq": n, "request_id": rid, "phase": phase,
				"cancel_requested": false, "outcome": outcome,
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	adapter, err := NewKVMemAdapter(srv.URL, Options{Secret: secret, Clock: clock})
	if err != nil {
		t.Fatalf("new kvmem: %v", err)
	}
	defer adapter.Close()
	adapter.SetCaptureArrivals(true)

	if _, err := adapter.VerifyProperties(context.Background(), cfg); err != nil {
		t.Fatalf("VerifyProperties: %v", err)
	}
	if adapter.ObservationMode() != "lab" {
		t.Fatalf("mode = %q, want lab", adapter.ObservationMode())
	}
	budget, err := adapter.TokenBudget(context.Background(), cfg, "hello")
	if err != nil || budget["input_tokens"] != int64(15) {
		t.Fatalf("TokenBudget = (%v, %v)", budget, err)
	}
	body, err := adapter.PrepareRequest(adapter.RequestBody(cfg, "hello", true))
	if err != nil {
		t.Fatalf("PrepareRequest: %v", err)
	}

	var wireJoined strings.Builder
	var sawLabUsage bool
	res, err := adapter.Generate(context.Background(), body, 5*time.Second, func(kind string, data map[string]any, ts int64) error {
		if kind == "lab_wire" {
			wireJoined.WriteString(stringVal(data["text"]))
			if closeChunk1Once.CompareAndSwap(false, true) {
				close(chunk1Seen)
			}
		}
		if kind == "lab_usage" {
			sawLabUsage = true
		}
		return nil
	}, nil)
	if err != nil || res["execution_state"] != "completed" {
		t.Fatalf("Generate = (%#v, %v)", res, err)
	}
	if res["content"] != "   \nval=[REDACTED]" {
		t.Fatalf("content = %q, want whitespace + redacted", res["content"])
	}
	if strings.Contains(wireJoined.String(), secret) {
		t.Fatalf("lab_wire leaked secret: %q", wireJoined.String())
	}
	if !sawLabUsage {
		t.Fatal("expected lab_usage event")
	}
	// Verify TTFT did NOT trigger on whitespace-only chunk 1 (first non-whitespace chunk is later).
	sendNS := res["t_send_ns"].(int64)
	firstContent := res["t_first_content_ns"].(int64)
	if firstContent <= sendNS+200 {
		t.Fatalf("expected TTFT to skip whitespace-only first chunk: send=%d first=%d", sendNS, firstContent)
	}

	eff, err := adapter.VerifyEffective(context.Background(), cfg, int64Ptr(15), adapter.LastState())
	if err != nil || eff["template_count_matches_usage"] != true {
		t.Fatalf("VerifyEffective = (%v, %v)", eff, err)
	}
	idle, err := adapter.WaitIdle(context.Background(), 2*time.Second, nil)
	if err != nil || !idle {
		t.Fatalf("WaitIdle = (%v, %v)", idle, err)
	}
}

func TestLabAdapterNativeFallbackOMLXTimingsAndCancel(t *testing.T) {
	cfg := sampleLabConfig(NInferAdapterID)
	var cancelCalled atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/health":
			_, _ = w.Write([]byte(`{"status":"ok"}`))
		case "/v1/chat/completions":
			var req map[string]any
			_ = json.NewDecoder(r.Body).Decode(&req)
			if req["model"] == "timeout" {
				time.Sleep(200 * time.Millisecond)
				return
			}
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = w.Write([]byte(
				"data: {\"choices\":[{\"index\":0,\"delta\":{\"reasoning_content\":\"think\",\"content\":\"\"},\"finish_reason\":null}]}\n\n" +
					"data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"ans\"},\"finish_reason\":\"stop\"}],\"usage\":{\"prompt_tokens\":20,\"completion_tokens\":8,\"prompt_tokens_details\":{\"cached_tokens\":4},\"prompt_eval_duration\":0.2,\"generation_duration\":0.4,\"prompt_tokens_per_second\":80.0,\"generation_tokens_per_second\":20.0}}\n\n" +
					"data: [DONE]\n\n",
			))
		default:
			if strings.HasSuffix(r.URL.Path, "/cancel") {
				cancelCalled.Store(true)
			}
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	adapter, err := NewNInferAdapter(srv.URL, Options{})
	if err != nil {
		t.Fatalf("new ninfer: %v", err)
	}
	defer adapter.Close()
	adapter.SetCaptureArrivals(true)
	adapter.SetTimingDefinition(timing.OMLXDefinition)

	if _, err := adapter.VerifyProperties(context.Background(), cfg); err != nil {
		t.Fatalf("VerifyProperties native fallback: %v", err)
	}
	if adapter.ObservationMode() != "native" {
		t.Fatalf("mode = %q, want native", adapter.ObservationMode())
	}
	if b, err := adapter.TokenBudget(context.Background(), cfg, "p"); err != nil || b["verification"] != "not_observed" {
		t.Fatalf("native TokenBudget = (%v, %v)", b, err)
	}

	var capturedTiming map[string]any
	res, err := adapter.Generate(context.Background(), map[string]any{"model": "ok", "stream": true}, 5*time.Second, func(kind string, data map[string]any, _ int64) error {
		if kind == "engine_timings" {
			capturedTiming = data
		}
		return nil
	}, nil)
	if err != nil || res["execution_state"] != "completed" || res["reasoning"] != "think" || res["content"] != "ans" {
		t.Fatalf("native Generate = (%#v, %v)", res, err)
	}
	if capturedTiming == nil || capturedTiming["definition"] != timing.OMLXDefinition ||
		capturedTiming["cache_n"] != int64(4) || capturedTiming["prompt_n"] != int64(16) ||
		capturedTiming["predicted_per_second"] != 20.0 {
		t.Fatalf("unexpected oMLX timings: %#v", capturedTiming)
	}
	ready, err := adapter.WaitReady(context.Background(), time.Second, nil)
	if err != nil || !ready {
		t.Fatalf("WaitReady after completed = (%v, %v)", ready, err)
	}

	// Timeout in native mode marks nativeUncertain and sets nativeCancellation.
	resTimeout, err := adapter.Generate(context.Background(), map[string]any{"model": "timeout", "stream": true}, 50*time.Millisecond, nil, nil)
	if err != nil || resTimeout["error_category"] != "total_timeout" || !adapter.NativeUncertain() || cancelCalled.Load() {
		t.Fatalf("timeout native = (%#v, %v, uncertain=%v)", resTimeout, err, adapter.NativeUncertain())
	}
	ready2, _ := adapter.WaitReady(context.Background(), time.Second, nil)
	if ready2 {
		t.Fatal("expected WaitReady false when nativeUncertain")
	}

	// lab_required rejects native fallback.
	reqCfg := sampleLabConfig(NInferAdapterID)
	reqCfg["engine"].(map[string]any)["observation_mode"] = "lab_required"
	a2, _ := NewNInferAdapter(srv.URL, Options{})
	defer a2.Close()
	_, err = a2.Discover(context.Background(), reqCfg)
	var pf *evidence.PreflightError
	if !errors.As(err, &pf) {
		t.Fatalf("expected PreflightError for lab_required on native server, got %v", err)
	}
}
