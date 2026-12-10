package analysis

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"inferyard/internal/contracts/canonicaljson"
	"inferyard/internal/contracts/timing"
	"inferyard/internal/evidence"
)

func writeTempLineageArtifacts(t *testing.T, packing, content string) (string, map[string]any, map[string]any, map[string]any) {
	t.Helper()
	dir := t.TempDir()
	write := func(name, data string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(data), 0o600); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
		return evidence.SHA256Bytes([]byte(data))
	}
	baseSHA := write("weights.safetensors", "base-weights")
	tokSHA := write("tokenizer.json", "tok-data")
	convToolSHA := write("convert.py", "conv-tool")
	convRecSHA := write("conv.recipe", "conv-recipe")
	interSHA := write("fp16.gguf", "inter-gguf")
	quantToolSHA := write("quantize", "quant-tool")
	quantRecSHA := write("quant-"+packing+".recipe", "recipe-"+packing)
	outName := "model-" + packing + ".gguf"
	outSHA := write(outName, content)

	convObj := map[string]any{
		"definition": "conversion_receipt.v1", "base_repo": "org/base",
		"base_revision": strings.Repeat("a", 40),
		"base_artifacts": []map[string]any{{"name": "weights.safetensors", "sha256": baseSHA}},
		"tokenizer_sha256": tokSHA, "tool_sha256": convToolSHA, "recipe_sha256": convRecSHA,
		"output_sha256": interSHA, "exit_code": 0,
	}
	convRaw, _ := canonicaljson.MarshalCompact(convObj)
	quantObj := map[string]any{
		"definition": "quantization_receipt.v1", "input_sha256": interSHA,
		"tool_sha256": quantToolSHA, "recipe_sha256": quantRecSHA,
		"output_sha256": outSHA, "packing": packing, "exit_code": 0,
	}
	quantRaw, _ := canonicaljson.MarshalCompact(quantObj)

	lineage := map[string]any{
		"definition": "declared_quantization_lineage.v1", "base_repo": "org/base",
		"base_revision": strings.Repeat("a", 40),
		"base_artifacts": []map[string]any{{"name": "weights.safetensors", "sha256": baseSHA}},
		"tokenizer_sha256": tokSHA, "conversion_tool_sha256": convToolSHA,
		"conversion_recipe_sha256": convRecSHA, "quantization_tool_sha256": quantToolSHA,
		"quantization_recipe_sha256": quantRecSHA, "output_sha256": outSHA, "packing": packing,
	}
	records := map[string]any{
		"conversion":   map[string]any{"sha256": evidence.SHA256Bytes(convRaw), "text": string(convRaw)},
		"quantization": map[string]any{"sha256": evidence.SHA256Bytes(quantRaw), "text": string(quantRaw)},
	}
	binding := map[string]any{
		"root": dir,
		"files": map[string]any{
			"base:weights.safetensors": "weights.safetensors",
			"tokenizer":                "tokenizer.json",
			"conversion_tool":          "convert.py",
			"conversion_recipe":        "conv.recipe",
			"intermediate":             "fp16.gguf",
			"quantization_tool":        "quantize",
			"quantization_recipe":      "quant-" + packing + ".recipe",
			"output":                   outName,
		},
	}
	return filepath.Join(dir, outName), lineage, records, binding
}

func makeLegacyImplIdentity(t *testing.T, depVer any, depReason any) map[string]any {
	t.Helper()
	roleEntry := func(path string) map[string]any {
		body := map[string]any{
			"files":        []map[string]any{{"path": path, "sha256": strings.Repeat("1", 64)}},
			"dependencies": []map[string]any{{"name": "pkg", "version": depVer, "reason": depReason}},
		}
		dig, err := canonicaljson.Digest(body, false)
		if err != nil {
			t.Fatalf("digest role: %v", err)
		}
		body["sha256"] = dig
		return body
	}
	return map[string]any{
		"definition":   "implementation-identity.v1",
		"measurement":  roleEntry("a/measure.py"),
		"scoring":      roleEntry("b/score.py"),
		"presentation": roleEntry("c/present.py"),
	}
}

func addResourceWindowFixture(td *TrialData, metricVal float64, baseRSS int64) {
	reqID := asString(td.Requests[0]["request_id"])
	td.Plan["experiment"].(map[string]any)["resource_comparison"] = map[string]any{
		"min_baseline_samples": 2, "min_coverage_ratio": 0.5,
		"max_sample_gap_intervals": 2.0, "max_window_offset_difference": 0.1,
	}
	td.ResourceCollector = map[string]any{
		"collector": "linux-resource.v2", "interval_ms": 500, "boot_id": "boot-1",
		"clock_ticks_per_second": 100, "page_size_bytes": 4096,
		"cpu_scope":  "bound_pid_all_threads_excludes_child_processes",
		"swap_scope": "host_including_swap_and_zram_not_model_attribution",
	}
	td.HasResourceCollector = true
	td.Samples = []map[string]any{
		{
			"metric_name": "service_rss", "phase": "baseline", "request_id": nil,
			"source": "/proc/<pid>/status:VmRSS", "unit": "bytes", "clock_id": "boot:CLOCK_MONOTONIC",
			"read_started_ns": int64(100_000_000), "read_finished_ns": int64(101_000_000),
			"server_pid": 42, "process_start_ticks": 100, "value": baseRSS, "missing_reason": nil,
		},
		{
			"metric_name": "service_rss", "phase": "baseline", "request_id": nil,
			"source": "/proc/<pid>/status:VmRSS", "unit": "bytes", "clock_id": "boot:CLOCK_MONOTONIC",
			"read_started_ns": int64(800_000_000), "read_finished_ns": int64(801_000_000),
			"server_pid": 42, "process_start_ticks": 100, "value": baseRSS, "missing_reason": nil,
		},
		{
			"metric_name": "service_rss", "phase": "formal", "request_id": reqID,
			"source": "/proc/<pid>/status:VmRSS", "unit": "bytes", "clock_id": "boot:CLOCK_MONOTONIC",
			"read_started_ns": int64(1_100_000_000), "read_finished_ns": int64(1_105_000_000),
			"server_pid": 42, "process_start_ticks": 100, "value": baseRSS + int64(metricVal), "missing_reason": nil,
		},
		{
			"metric_name": "service_rss", "phase": "formal", "request_id": reqID,
			"source": "/proc/<pid>/status:VmRSS", "unit": "bytes", "clock_id": "boot:CLOCK_MONOTONIC",
			"read_started_ns": int64(1_895_000_000), "read_finished_ns": int64(1_900_000_000),
			"server_pid": 42, "process_start_ticks": 100, "value": baseRSS + int64(metricVal), "missing_reason": nil,
		},
	}
	obs := asMapSlice(td.Summary["metric_observations"])
	obs = append(obs, map[string]any{
		"metric_id": "C03", "statistic": "peak_minus_idle_baseline",
		"group": map[string]any{"category": "qa", "error_category": nil},
		"request_id": reqID, "source": "/proc/<pid>/status:VmRSS", "layer": "resource",
		"definition_version": "phase2.v1", "unit": "bytes", "value": metricVal,
		"missing_reason": nil, "sample_count": 2, "excluded": 0,
		"sampled_start_ns": int64(1_100_000_000), "sampled_end_ns": int64(1_900_000_000),
		"coverage_ratio": 0.8, "comparison_eligible": false,
		"limitations": []string{"performance_comparison_gate_pending"},
	})
	td.Summary["metric_observations"] = obs
}

func addEngineRateFixture(td *TrialData, promptMS float64) {
	td.Requests[0]["engine_build_verified"] = true
	td.Requests[0]["engine_timings"] = []map[string]any{{
		"definition": timing.Definition, "final": true, "speculative": false, "missing_reason": nil,
		"cache_n": 0, "prompt_n": 100, "predicted_n": 20, "prompt_ms": promptMS, "predicted_ms": 200.0,
	}}
	obs := asMapSlice(td.Summary["metric_observations"])
	obs = append(obs, map[string]any{
		"metric_id": "L06", "statistic": "p50",
		"group": map[string]any{"category": "qa", "error_category": nil},
		"request_id": nil, "source": "verified_engine_timings", "layer": "engine",
		"definition_version": "v2", "unit": "token/s", "value": 100.0 / (promptMS / 1000.0),
		"missing_reason": nil, "sample_count": 1, "excluded": 0, "comparison_eligible": false,
		"limitations": []string{"performance_comparison_gate_pending"},
	})
	td.Summary["metric_observations"] = obs
}
