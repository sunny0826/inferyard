package adapters

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"

	"inferyard/internal/contracts/canonicaljson"
	"inferyard/internal/evidence"
)

func runPythonAdapterParity[T any](t *testing.T, script string, payload any) T {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("cannot resolve caller path")
	}
	root := filepath.Clean(filepath.Join(filepath.Dir(file), "..", ".."))
	cliDir := filepath.Join(root, "cli")

	var pyExe string
	for _, cand := range []string{
		filepath.Join(cliDir, ".venv", "bin", "python"),
		filepath.Join(cliDir, ".venv", "Scripts", "python.exe"),
	} {
		if st, err := os.Stat(cand); err == nil && !st.IsDir() {
			pyExe = cand
			break
		}
	}
	var cmd *exec.Cmd
	if pyExe != "" {
		cmd = exec.Command(pyExe, "-B", "-c", script)
	} else if uvPath, err := exec.LookPath("uv"); err == nil {
		cmd = exec.Command(uvPath, "run", "--frozen", "--project", cliDir, "python", "-B", "-c", script)
	} else {
		t.Skip("neither cli/.venv nor uv available for Python parity check")
	}
	inBytes, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("marshal payload: %v", err)
	}
	cmd.Dir = root
	cmd.Stdin = bytes.NewReader(inBytes)
	cmd.Env = append(os.Environ(), "PYTHONPATH="+filepath.Join(cliDir, "src"))
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("python helper failed: %v\nstdout:\n%s\nstderr:\n%s", err, stdout.String(), stderr.String())
	}
	var out T
	if err := json.Unmarshal(stdout.Bytes(), &out); err != nil {
		t.Fatalf("unmarshal python output: %v\nraw: %s", err, stdout.String())
	}
	return out
}

func TestParityRequestBodiesAllAdaptersAndFamilies(t *testing.T) {
	baseGen := map[string]any{
		"seed": 7, "seed_support": "supported", "temperature": 0.2, "top_k": 40, "top_p": 0.9,
		"min_p": 0.05, "presence_penalty": 0.0, "repeat_penalty": 1.1, "max_tokens": 128,
		"reasoning_mode": "on", "stop": []any{"END"},
	}
	cases := []struct {
		Name   string         `json:"name"`
		Config map[string]any `json:"config"`
		Prompt string         `json:"prompt"`
		Stream bool           `json:"stream"`
	}{
		{
			Name: "prism-stream-on",
			Config: map[string]any{
				"engine":     map[string]any{"adapter": PrismAdapterID},
				"model":      map[string]any{"display_name": "m1"},
				"conditions": map[string]any{"cache_policy": "enabled"},
				"generation": baseGen,
			},
			Prompt: "hello", Stream: true,
		},
		{
			Name: "llama-cpp-legacy-ordinary",
			Config: map[string]any{
				"engine":     map[string]any{"adapter": LlamaCppAdapterID},
				"model":      map[string]any{"display_name": "m2"},
				"conditions": map[string]any{"cache_policy": "disabled"},
				"generation": baseGen,
			},
			Prompt: "hi", Stream: false,
		},
		{
			Name: "kvmem-stream",
			Config: map[string]any{
				"engine":     map[string]any{"adapter": KVMemAdapterID},
				"model":      map[string]any{"display_name": "m3"},
				"generation": baseGen,
			},
			Prompt: "ping", Stream: true,
		},
		{
			Name: "local-llama-cpp-cache-disabled",
			Config: map[string]any{
				"engine":     map[string]any{"adapter": LocalOpenAIAdapterID, "family": "llama-cpp", "served_model": "s1", "tuning": map[string]any{"prompt_cache": "disabled"}},
				"generation": map[string]any{"temperature": 0.0, "max_tokens": 64, "reasoning_mode": "off"},
			},
			Prompt: "q", Stream: true,
		},
		{
			Name: "local-strata-qwen4-35b-a3b-on",
			Config: map[string]any{
				"engine":     map[string]any{"adapter": LocalOpenAIAdapterID, "family": "polystrata", "served_model": "Qwen4-35B-A3B"},
				"model":      map[string]any{"display_name": "Qwen4-35B-A3B", "local_path": "/m/qwen4"},
				"generation": map[string]any{"temperature": 0.0, "max_tokens": 64, "reasoning_mode": "on"},
			},
			Prompt: "q", Stream: false,
		},
		{
			Name: "local-strata-standard-on",
			Config: map[string]any{
				"engine":     map[string]any{"adapter": LocalOpenAIAdapterID, "family": "strata", "served_model": "llama3"},
				"model":      map[string]any{"display_name": "llama3", "local_path": "/m/l3"},
				"generation": map[string]any{"temperature": 0.0, "max_tokens": 64, "reasoning_mode": "on"},
			},
			Prompt: "q", Stream: true,
		},
		{
			Name: "local-omlx-no-reasoning",
			Config: map[string]any{
				"engine":     map[string]any{"adapter": LocalOpenAIAdapterID, "family": "omlx", "served_model": "q3"},
				"generation": map[string]any{"temperature": 0.1, "max_tokens": 32},
			},
			Prompt: "q", Stream: true,
		},
	}

	want := runPythonAdapterParity[[]map[string]any](t, `
import json, sys
from inferyard.adapters.requests import request_body
out = [request_body(c["config"], c["prompt"], stream=c["stream"]) for c in json.load(sys.stdin)]
json.dump(out, sys.stdout, ensure_ascii=False)
`, cases)

	for i, c := range cases {
		got, err := RequestBody(c.Config, c.Prompt, c.Stream)
		if err != nil {
			t.Fatalf("%s: %v", c.Name, err)
		}
		if !evidence.ValuesEqual(got, want[i]) {
			t.Errorf("%s mismatch\n got: %#v\nwant: %#v", c.Name, got, want[i])
		}
	}
}

func TestParityLocalProtocolAndOMLXTimings(t *testing.T) {
	payload := map[string]any{
		"omlx_usage": map[string]any{
			"prompt_tokens": 50, "completion_tokens": 20,
			"prompt_tokens_details":        map[string]any{"cached_tokens": 10},
			"prompt_eval_duration":         0.25,
			"generation_duration":          0.5,
			"prompt_tokens_per_second":     160.0,
			"generation_tokens_per_second": 40.0,
		},
		"mlx_version": map[string]any{
			"local_engine_protocol": "mlx-lm-formal.v1",
			"synthetic":             false,
			"max_model_len":         8192,
			"version":               "0.24.0",
		},
		"vllm_metrics":  "vllm:num_requests_running{model=\"m\"} 0\nvllm:num_requests_waiting{model=\"m\"} 0\nvllm:num_requests_swapped{model=\"m\"} 0\n",
		"omlx_status":   `{"status":"ok","active_requests":0,"waiting_requests":0,"models_loading":0,"version":" v0.3.1 ","extra":123}`,
		"strata_status": `{"busy":false,"queued":0,"loaded":true,"extra":"ignored"}`,
	}

	want := runPythonAdapterParity[struct {
		OMLXTimings     map[string]any `json:"omlx_timings"`
		MLXService      map[string]any `json:"mlx_service"`
		VLLMQueue       map[string]any `json:"vllm_queue"`
		OMLXSanitized   string         `json:"omlx_sanitized"`
		StrataSanitized string         `json:"strata_sanitized"`
	}](t, `
import json, sys
from inferyard.adapters.native_observation import _extract_omlx_timings
from inferyard.adapters.local_engines.protocol import (
    queue, sanitize_omlx_status, sanitize_polystrata_status, service,
)
p = json.load(sys.stdin)
cfg = {"engine": {"served_model": "demo"}, "conditions": {"context_size": 8192}}
json.dump({
    "omlx_timings": _extract_omlx_timings(p["omlx_usage"]),
    "mlx_service": service("mlx-lm", p["mlx_version"], cfg),
    "vllm_queue": queue("vllm", "demo", p["vllm_metrics"]),
    "omlx_sanitized": json.dumps(sanitize_omlx_status(p["omlx_status"]), sort_keys=True),
    "strata_sanitized": json.dumps(sanitize_polystrata_status(p["strata_status"]), sort_keys=True),
}, sys.stdout)
`, payload)

	gotTimings := ExtractOMLXTimings(payload["omlx_usage"].(map[string]any))
	if !evidence.ValuesEqual(gotTimings, want.OMLXTimings) {
		t.Fatalf("ExtractOMLXTimings mismatch\n got: %#v\nwant: %#v", gotTimings, want.OMLXTimings)
	}
	cfg := map[string]any{"engine": map[string]any{"served_model": "demo"}, "conditions": map[string]any{"context_size": int64(8192)}}
	gotMLX, err := ValidateLocalService("mlx-lm", payload["mlx_version"].(map[string]any), cfg, nil, nil)
	if err != nil || !evidence.ValuesEqual(gotMLX, want.MLXService) {
		t.Fatalf("MLX service mismatch: got=(%#v,%v) want=%#v", gotMLX, err, want.MLXService)
	}
	vllmRaw := payload["vllm_metrics"].(string)
	gotQueue, err := ValidateLocalQueue("vllm", "demo", &vllmRaw, nil)
	if err != nil || !evidence.ValuesEqual(gotQueue, want.VLLMQueue) {
		t.Fatalf("vLLM queue mismatch: got=(%#v,%v) want=%#v", gotQueue, err, want.VLLMQueue)
	}
	omlxSan, err := SanitizeOMLXStatus(payload["omlx_status"].(string))
	if err != nil {
		t.Fatalf("SanitizeOMLXStatus: %v", err)
	}
	omlxJSON, _ := canonicaljson.MarshalDisplay(omlxSan)
	if omlxJSON != want.OMLXSanitized {
		t.Fatalf("omlx sanitized JSON mismatch:\n got: %s\nwant: %s", omlxJSON, want.OMLXSanitized)
	}
	strataSan, err := SanitizePolystrataStatus(payload["strata_status"].(string))
	if err != nil {
		t.Fatalf("SanitizePolystrataStatus: %v", err)
	}
	strataJSON, _ := canonicaljson.MarshalDisplay(strataSan)
	if strataJSON != want.StrataSanitized {
		t.Fatalf("strata sanitized JSON mismatch:\n got: %s\nwant: %s", strataJSON, want.StrataSanitized)
	}
}
