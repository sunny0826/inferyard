package adapters

import (
	"testing"

	"inferyard/internal/contracts/canonicaljson"
)

func TestRequestBodiesAllAdaptersAndFamilies(t *testing.T) {
	baseGen := map[string]any{
		"seed": 7, "seed_support": "supported", "temperature": 0.2, "top_k": 40, "top_p": 0.9,
		"min_p": 0.05, "presence_penalty": 0.0, "repeat_penalty": 1.1, "max_tokens": 128,
		"reasoning_mode": "on", "stop": []any{"END"},
	}
	cases := []struct {
		name   string
		config map[string]any
		prompt string
		stream bool
		check  func(t *testing.T, body map[string]any)
	}{
		{
			name: "prism-stream-on",
			config: map[string]any{
				"engine":     map[string]any{"adapter": PrismAdapterID},
				"model":      map[string]any{"display_name": "m1"},
				"conditions": map[string]any{"cache_policy": "enabled"},
				"generation": baseGen,
			},
			prompt: "hello", stream: true,
			check: func(t *testing.T, body map[string]any) {
				if body["model"] != "m1" || body["stream"] != true || body["cache_prompt"] != true || body["seed"] != 7 {
					t.Fatalf("unexpected prism body: %#v", body)
				}
			},
		},
		{
			name: "llama-cpp-legacy-ordinary",
			config: map[string]any{
				"engine":     map[string]any{"adapter": LlamaCppAdapterID},
				"model":      map[string]any{"display_name": "m2"},
				"conditions": map[string]any{"cache_policy": "disabled"},
				"generation": baseGen,
			},
			prompt: "hi", stream: false,
			check: func(t *testing.T, body map[string]any) {
				if body["model"] != "m2" || body["stream"] != false || body["cache_prompt"] != false {
					t.Fatalf("unexpected llama-cpp body: %#v", body)
				}
			},
		},
		{
			name: "kvmem-stream",
			config: map[string]any{
				"engine":     map[string]any{"adapter": KVMemAdapterID},
				"model":      map[string]any{"display_name": "m3"},
				"generation": baseGen,
			},
			prompt: "ping", stream: true,
			check: func(t *testing.T, body map[string]any) {
				if body["model"] != "m3" || body["stream"] != true {
					t.Fatalf("unexpected kvmem body: %#v", body)
				}
			},
		},
		{
			name: "local-llama-cpp-cache-disabled",
			config: map[string]any{
				"engine":     map[string]any{"adapter": LocalOpenAIAdapterID, "family": "llama-cpp", "served_model": "s1", "tuning": map[string]any{"prompt_cache": "disabled"}},
				"generation": map[string]any{"temperature": 0.0, "max_tokens": 64, "reasoning_mode": "off"},
			},
			prompt: "q", stream: true,
			check: func(t *testing.T, body map[string]any) {
				if body["model"] != "s1" || body["cache_prompt"] != false {
					t.Fatalf("unexpected local-llama-cpp body: %#v", body)
				}
				ctk, _ := body["chat_template_kwargs"].(map[string]any)
				if ctk["enable_thinking"] != false {
					t.Fatalf("expected enable_thinking=false, got %#v", body)
				}
			},
		},
		{
			name: "local-strata-qwen4-35b-a3b-on",
			config: map[string]any{
				"engine":     map[string]any{"adapter": LocalOpenAIAdapterID, "family": "polystrata", "served_model": "Qwen4-35B-A3B"},
				"model":      map[string]any{"display_name": "Qwen4-35B-A3B", "local_path": "/m/qwen4"},
				"generation": map[string]any{"temperature": 0.0, "max_tokens": 64, "reasoning_mode": "on"},
			},
			prompt: "q", stream: false,
			check: func(t *testing.T, body map[string]any) {
				if body["model"] != "Qwen4-35B-A3B" || body["stream"] != false {
					t.Fatalf("unexpected strata qwen4 body: %#v", body)
				}
			},
		},
		{
			name: "local-strata-standard-on",
			config: map[string]any{
				"engine":     map[string]any{"adapter": LocalOpenAIAdapterID, "family": "strata", "served_model": "llama3"},
				"model":      map[string]any{"display_name": "llama3", "local_path": "/m/l3"},
				"generation": map[string]any{"temperature": 0.0, "max_tokens": 64, "reasoning_mode": "on"},
			},
			prompt: "q", stream: true,
			check: func(t *testing.T, body map[string]any) {
				if body["model"] != "llama3" || body["stream"] != true {
					t.Fatalf("unexpected strata standard body: %#v", body)
				}
			},
		},
		{
			name: "local-omlx-no-reasoning",
			config: map[string]any{
				"engine":     map[string]any{"adapter": LocalOpenAIAdapterID, "family": "omlx", "served_model": "q3"},
				"generation": map[string]any{"temperature": 0.1, "max_tokens": 32},
			},
			prompt: "q", stream: true,
			check: func(t *testing.T, body map[string]any) {
				if body["model"] != "q3" || body["max_tokens"] != 32 {
					t.Fatalf("unexpected omlx body: %#v", body)
				}
				if _, has := body["chat_template_kwargs"]; has {
					t.Fatalf("omlx without reasoning_mode should omit chat_template_kwargs: %#v", body)
				}
			},
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := RequestBody(c.config, c.prompt, c.stream)
			if err != nil {
				t.Fatalf("%s: %v", c.name, err)
			}
			c.check(t, got)
		})
	}
}

func TestLocalProtocolAndOMLXTimingsContract(t *testing.T) {
	omlxUsage := map[string]any{
		"prompt_tokens": 50, "completion_tokens": 20,
		"prompt_tokens_details":        map[string]any{"cached_tokens": 10},
		"prompt_eval_duration":         0.25,
		"generation_duration":          0.5,
		"prompt_tokens_per_second":     160.0,
		"generation_tokens_per_second": 40.0,
	}
	gotTimings := ExtractOMLXTimings(omlxUsage)
	if gotTimings["cache_n"] != int64(10) || gotTimings["prompt_n"] != int64(40) || gotTimings["predicted_n"] != int64(20) ||
		gotTimings["prompt_ms"] != 250.0 || gotTimings["predicted_ms"] != 500.0 ||
		gotTimings["prompt_per_second"] != 160.0 || gotTimings["predicted_per_second"] != 40.0 {
		t.Fatalf("unexpected ExtractOMLXTimings: %#v", gotTimings)
	}

	cfg := map[string]any{"engine": map[string]any{"served_model": "demo"}, "conditions": map[string]any{"context_size": int64(8192)}}
	mlxVersion := map[string]any{
		"local_engine_protocol": "mlx-lm-formal.v1",
		"synthetic":             false,
		"max_model_len":         8192,
		"version":               "0.24.0",
	}
	gotMLX, err := ValidateLocalService("mlx-lm", mlxVersion, cfg, nil, nil)
	if err != nil || gotMLX["version"] != "0.24.0" || gotMLX["engine"] != "mlx-lm" {
		t.Fatalf("unexpected MLX service: got=(%#v, %v)", gotMLX, err)
	}

	vllmRaw := "vllm:num_requests_running{model=\"m\"} 0\nvllm:num_requests_waiting{model=\"m\"} 0\nvllm:num_requests_swapped{model=\"m\"} 0\n"
	gotQueue, err := ValidateLocalQueue("vllm", "demo", &vllmRaw, nil)
	if err != nil || gotQueue["idle"] != true {
		t.Fatalf("unexpected vLLM queue: got=(%#v, %v)", gotQueue, err)
	}

	omlxSan, err := SanitizeOMLXStatus(`{"status":"ok","active_requests":0,"waiting_requests":0,"models_loading":0,"version":" v0.3.1 ","extra":123}`)
	if err != nil {
		t.Fatalf("SanitizeOMLXStatus: %v", err)
	}
	omlxJSON, _ := canonicaljson.MarshalDisplay(omlxSan)
	wantOMLX := `{"active_requests": 0, "models_loading": 0, "status": "ok", "version": "v0.3.1", "waiting_requests": 0}`
	if omlxJSON != wantOMLX {
		t.Fatalf("omlx sanitized JSON:\n got: %s\nwant: %s", omlxJSON, wantOMLX)
	}

	strataSan, err := SanitizePolystrataStatus(`{"busy":false,"queued":0,"loaded":true,"extra":"ignored"}`)
	if err != nil {
		t.Fatalf("SanitizePolystrataStatus: %v", err)
	}
	strataJSON, _ := canonicaljson.MarshalDisplay(strataSan)
	wantStrata := `{"busy": false, "loaded": true, "queued": 0}`
	if strataJSON != wantStrata {
		t.Fatalf("strata sanitized JSON:\n got: %s\nwant: %s", strataJSON, wantStrata)
	}
}
