package adapters

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"inferyard/internal/contracts/timing"
	"inferyard/internal/evidence"
)

func sampleLocalConfig(family, served, modelPath string) map[string]any {
	return map[string]any{
		"definition": evidence.LocalConfigDefinition,
		"engine": map[string]any{
			"adapter":      LocalOpenAIAdapterID,
			"family":       family,
			"served_model": served,
		},
		"model": map[string]any{
			"display_name": served,
			"local_path":   modelPath,
		},
		"conditions": map[string]any{
			"context_size": int64(8192),
		},
		"generation": map[string]any{
			"temperature":    0.0,
			"max_tokens":     int64(256),
			"reasoning_mode": "on",
		},
		"execution": map[string]any{"idle_wait_seconds": 5},
	}
}

func sampleLocalBinding(pid, rootTicks, workerPID, workerTicks int64) map[string]any {
	return map[string]any{
		"pid":         pid,
		"start_ticks": rootTicks,
		"workers": []any{
			map[string]any{"pid": workerPID, "parent_pid": pid, "start_ticks": workerTicks},
		},
	}
}

func TestLocalEngineAdapterAllSixFamiliesDiscoveryQueueAndTimings(t *testing.T) {
	families := []struct {
		family       string
		wantTiming   string
		promFail     bool
		extraTimings map[string]any
	}{
		{family: "omlx", wantTiming: timing.OMLXDefinition},
		{family: "polystrata", wantTiming: timing.StrataDefinition, promFail: true},
		{family: "strata", wantTiming: timing.StrataDefinition, promFail: false},
		{family: "llama-cpp", wantTiming: timing.ServerDefinition},
		{family: "mlx-lm", wantTiming: ""},
		{family: "vllm", wantTiming: ""},
	}

	for _, tc := range families {
		t.Run(tc.family, func(t *testing.T) {
			served := "demo-" + tc.family
			modelPath := "/models/" + served
			cfg := sampleLocalConfig(tc.family, served, modelPath)
			binding := sampleLocalBinding(4242, 9001, 4243, 9002)

			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/v1/models":
					if IsStrataFamily(tc.family) {
						_ = json.NewEncoder(w).Encode(map[string]any{
							"data": []any{
								map[string]any{"id": served},
								map[string]any{"id": "alias-1", "alias_of": served},
							},
						})
					} else {
						_ = json.NewEncoder(w).Encode(map[string]any{"data": []any{map[string]any{"id": served}}})
					}
				case "/health":
					if tc.family == "omlx" {
						_ = json.NewEncoder(w).Encode(map[string]any{"status": "healthy", "pid": 4242})
					} else {
						_ = json.NewEncoder(w).Encode(map[string]any{"service": "strata", "loaded": true, "model": served, "max_context": 8192})
					}
				case "/api/status":
					_ = json.NewEncoder(w).Encode(map[string]any{
						"status": "ok", "active_requests": 0, "waiting_requests": 0, "models_loading": 0,
						"version": "v0.3.2", "ignored_secret": "drop-me",
					})
				case "/v1/models/status":
					_ = json.NewEncoder(w).Encode(map[string]any{
						"models": []any{map[string]any{"id": served, "model_path": modelPath}},
					})
				case "/v1/status":
					_ = json.NewEncoder(w).Encode(map[string]any{
						"service": "strata", "loaded": true, "model": served, "max_context": 8192, "engine": "strata 1.0",
					})
				case "/metrics/prometheus":
					if tc.promFail {
						w.WriteHeader(http.StatusNotFound)
						return
					}
					_, _ = w.Write([]byte("strata:model_loaded 1\nllamacpp:requests_processing 0\nllamacpp:requests_deferred 0\n"))
				case "/status":
					_ = json.NewEncoder(w).Encode(map[string]any{"busy": false, "queued": 0, "loaded": true, "extra": "drop"})
				case "/props":
					_ = json.NewEncoder(w).Encode(map[string]any{"build_info": "b11200-deadbeef"})
				case "/version":
					if tc.family == "mlx-lm" {
						// Must NOT require source hashes; only protocol, synthetic=false, max_model_len, semver.
						_ = json.NewEncoder(w).Encode(map[string]any{
							"local_engine_protocol": "mlx-lm-formal.v1",
							"synthetic":             false,
							"max_model_len":         8192,
							"version":               "0.24.1",
						})
					} else {
						_ = json.NewEncoder(w).Encode(map[string]any{"version": "0.8.5"})
					}
				case "/metrics":
					switch tc.family {
					case "llama-cpp":
						_, _ = w.Write([]byte("llamacpp:requests_processing 0\nllamacpp:requests_deferred 0\n"))
					case "mlx-lm":
						_, _ = w.Write([]byte("engine_fit:num_requests_running 0\nengine_fit:num_requests_waiting 0\nengine_fit:poisoned 0\n"))
					case "vllm":
						_, _ = w.Write([]byte("vllm:num_requests_running 0\nvllm:num_requests_waiting 0\nvllm:num_requests_swapped 0\n"))
					}
				case "/v1/chat/completions":
					w.Header().Set("Content-Type", "text/event-stream")
					if tc.family == "omlx" {
						_, _ = w.Write([]byte(
							"data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"ok\"},\"finish_reason\":\"stop\"}],\"usage\":{\"prompt_tokens\":10,\"completion_tokens\":5,\"generation_duration\":0.5,\"generation_tokens_per_second\":10.0}}\n\ndata: [DONE]\n\n",
						))
					} else {
						_, _ = w.Write([]byte(
							"data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"ok\"},\"finish_reason\":\"stop\"}],\"timings\":{\"cache_n\":0,\"prompt_n\":10,\"prompt_ms\":50.0,\"predicted_n\":5,\"predicted_ms\":100.0,\"predicted_per_second\":50.0}}\n\ndata: [DONE]\n\n",
						))
					}
				default:
					w.WriteHeader(http.StatusNotFound)
				}
			}))
			defer srv.Close()

			ticks := map[int]int64{4242: 9001, 4243: 9002}
			adapter, err := NewLocalEngineAdapter(srv.URL, Options{
				BindingVerifier: func(context.Context, map[string]any) (map[string]any, error) {
					return deepCopyMap(binding), nil
				},
				StartTicks: func(pid int) (int64, error) { return ticks[pid], nil },
			})
			if err != nil {
				t.Fatalf("new local adapter: %v", err)
			}
			defer adapter.Close()
			adapter.SetCaptureArrivals(true)
			adapter.SeedVerifiedBinding(cfg, binding)

			props, err := adapter.VerifyProperties(context.Background(), cfg)
			if err != nil {
				t.Fatalf("VerifyProperties(%s): %v", tc.family, err)
			}
			svcProps := props["service"].(map[string]any)
			if svcProps["engine"] != tc.family {
				t.Fatalf("service.engine = %v, want %s", svcProps["engine"], tc.family)
			}

			// Generate MUST fail before WaitReady grants queue admission.
			body := adapter.RequestBody(cfg, "hi", true)
			_, err = adapter.Generate(context.Background(), body, 5*time.Second, nil, nil)
			var pf *evidence.PreflightError
			if !errors.As(err, &pf) || pf.Code != "local_engine_queue_admission_required" {
				t.Fatalf("expected local_engine_queue_admission_required, got %v", err)
			}

			ready, err := adapter.WaitReady(context.Background(), 2*time.Second, nil)
			if err != nil || !ready || !adapter.QueueReady() {
				t.Fatalf("WaitReady(%s) = (%v, %v)", tc.family, ready, err)
			}

			var timings []map[string]any
			res, err := adapter.Generate(context.Background(), body, 5*time.Second, func(kind string, data map[string]any, _ int64) error {
				if kind == "engine_timings" {
					timings = append(timings, data)
				}
				return nil
			}, nil)
			if err != nil || res["execution_state"] != "completed" {
				t.Fatalf("Generate(%s) = (%#v, %v)", tc.family, res, err)
			}
			if tc.wantTiming == "" {
				if len(timings) != 0 {
					t.Fatalf("expected no engine_timings for %s, got %#v", tc.family, timings)
				}
			} else if len(timings) != 1 || timings[0]["definition"] != tc.wantTiming {
				t.Fatalf("timings for %s = %#v, want def %s", tc.family, timings, tc.wantTiming)
			}
		})
	}
}

func TestLocalEngineWorkerIncarnationChangeAndRegistryDispatch(t *testing.T) {
	cfg := sampleLocalConfig("llama-cpp", "demo", "/models/m.gguf")
	binding := sampleLocalBinding(100, 1111, 101, 2222)
	var workerTick atomic.Int64
	workerTick.Store(2222)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/models":
			_, _ = w.Write([]byte(`{"data":[{"id":"demo"}]}`))
		case "/props":
			_, _ = w.Write([]byte(`{"build_info":"b11200-deadbeef"}`))
		case "/metrics":
			_, _ = w.Write([]byte("llamacpp:requests_processing 0\nllamacpp:requests_deferred 0\n"))
		}
	}))
	defer srv.Close()

	adapter, err := NewLocalEngineAdapter(srv.URL, Options{
		BindingVerifier: func(context.Context, map[string]any) (map[string]any, error) {
			return deepCopyMap(binding), nil
		},
		StartTicks: func(pid int) (int64, error) {
			if pid == 100 {
				return 1111, nil
			}
			return workerTick.Load(), nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer adapter.Close()
	adapter.SeedVerifiedBinding(cfg, binding)
	if _, err := adapter.Discover(context.Background(), cfg); err != nil {
		t.Fatalf("Discover: %v", err)
	}

	// Simulate worker restart (start_ticks changed) -> WaitReady MUST detect and poison!
	workerTick.Store(9999)
	ready, err := adapter.WaitReady(context.Background(), time.Second, nil)
	if err != nil || ready || !adapter.NativeUncertain() {
		t.Fatalf("expected WaitReady false + nativeUncertain after worker restart, got ready=%v err=%v uncertain=%v", ready, err, adapter.NativeUncertain())
	}

	// Registry dispatch for all 5 supported adapters + unknown error.
	for _, id := range SupportedAdapters() {
		a, err := BuildAdapter(map[string]any{
			"engine":   map[string]any{"adapter": id},
			"endpoint": map[string]any{"url": srv.URL},
		}, Options{})
		if err != nil || a.AdapterID() != id {
			t.Fatalf("BuildAdapter(%s) = (%v, %v)", id, a, err)
		}
		_ = a.Close()
	}
	_, err = BuildAdapterByID("unknown_adapter", srv.URL, Options{})
	var ce *evidence.ContractError
	if !errors.As(err, &ce) || ce.Field != "config.engine.adapter" {
		t.Fatalf("expected ContractError for unknown adapter, got %v", err)
	}
}
