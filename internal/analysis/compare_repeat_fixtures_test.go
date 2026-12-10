package analysis

import (
	"strings"

	"inferyard/internal/evidence"
)

func makeCompareTrial(idx int, mode string, factor any) *TrialData {
	gen := map[string]any{
		"seed": 1, "temperature": 0.0, "top_k": 40, "top_p": 1.0,
		"min_p": 0.0, "presence_penalty": 0.0, "repeat_penalty": 1.0, "max_tokens": 16,
	}
	eff := map[string]any{}
	for k, v := range gen {
		eff[k] = map[string]any{"verification": "verified", "effective": v}
	}
	envStart := map[string]any{
		"platform": "Linux", "architecture": "x86_64", "cpu_model": "TestCPU", "kernel": "6.8.0",
		"ac_online": true, "profile": "performance", "governor": "performance", "epp": "performance",
		"scaling_driver": "intel_pstate", "logical_cpus": 8, "memory_total_bytes": int64(16_000_000_000),
		"cpu_policies": map[string]any{"policy0": "performance"},
	}
	runID := "run-left"
	if idx == 1 {
		runID = "run-right"
	}
	reqID := runID + ":formal:1"
	obs := []map[string]any{
		{
			"metric_id": "Q01", "statistic": "pass_rate", "group": map[string]any{"category": "qa", "error_category": nil},
			"request_id": nil, "source": "scorer.phase2.v3", "layer": "task", "definition_version": "phase2.v3",
			"unit": "ratio", "value": 0.5 + 0.5*float64(idx), "missing_reason": nil,
			"sample_count": 1, "excluded": 0, "comparison_eligible": true, "limitations": []string{},
		},
	}
	for _, spec := range []struct {
		code, unit string
		val        float64
	}{
		{"L01", "ms", 10.0 + float64(idx)},
		{"L03", "ms", 100.0 + 20.0*float64(idx)},
		{"L04", "token/s", 50.0 + 5.0*float64(idx)},
	} {
		obs = append(obs, map[string]any{
			"metric_id": spec.code, "statistic": "p50", "group": map[string]any{"category": "qa", "error_category": nil},
			"request_id": nil, "source": "same", "layer": "client", "definition_version": "v2",
			"unit": spec.unit, "value": spec.val, "missing_reason": nil,
			"sample_count": 1, "excluded": 0, "comparison_eligible": false,
			"limitations": []string{"performance_comparison_gate_pending"},
		})
	}
	return &TrialData{
		Run: map[string]any{
			"origin": "measured", "trial_id": "t1", "run_id": runID, "tool_version": "0.10.0",
			"tool_source_sha256": strings.Repeat("a", 64),
			"definition_versions": map[string]any{"measurement": "v2", "scoring": "phase2.v3"},
		},
		Bundle: map[string]any{
			"cases":         []map[string]any{{"case_id": "c1", "category": "qa", "prompt": "hi"}},
			"answer_policy": map[string]any{"strip": true}, "task_protocol": "quality",
		},
		Selection: map[string]any{
			"bundle_sha256": strings.Repeat("b", 64),
			"scorer_sha256": strings.Repeat("c", 64),
			"case_ids":      []string{"c1"},
		},
		Config: map[string]any{
			"device":     map[string]any{"id": "host"},
			"generation": gen,
			"execution":  map[string]any{"timeout_seconds": 10, "warmup_count": 0},
			"conditions": map[string]any{"threads": 4, "threads_batch": 4, "context_size": 4096, "cache_policy": "disabled"},
			"telemetry":  map[string]any{"interval_ms": 500, "baseline_seconds": 1},
			"endpoint":   map[string]any{"server_pid": 42, "process_start_ticks": 100},
			"engine": map[string]any{
				"adapter": "prism", "release": "b10743-adfffbe41",
				"binary_sha256": strings.Repeat("d", 64), "backend": "cpu",
				"startup_args": []string{"-t", "4", "--port", "1234", "-m", "/tmp/model.gguf"},
			},
			"model": map[string]any{
				"repo": "org/model", "revision": strings.Repeat("1", 40),
				"local_path": "/tmp/model.gguf", "packing": "Q4_K_M",
				"template_sha256": strings.Repeat("e", 64),
			},
		},
		Identity: map[string]any{
			"verification":           "verified",
			"runtime_library_hashes": map[string]any{"libggml": strings.Repeat("f", 64)},
			"effective_parameters":   map[string]any{"parameters": eff},
		},
		EnvironmentStart: envStart,
		Requests: []map[string]any{{
			"request_id": reqID, "case_id": "c1", "category": "qa",
			"execution_state": "completed", "token_source": "endpoint.usage", "token_scope": "completion_tokens",
			"clock_id": "boot:CLOCK_MONOTONIC", "t_send_ns": int64(1_000_000_000), "t_terminal_ns": int64(2_000_000_000),
			"score": map[string]any{"quality_state": "pass"},
		}},
		Summary: map[string]any{
			"completeness":        "complete",
			"completion_rate":     map[string]any{"value": 1.0},
			"counts":              map[string]any{"planned": 1, "valid_executed": 1},
			"measurement_context": map[string]any{"environment_qualification": map[string]any{"eligible": true}},
			"metric_observations": obs,
		},
		Plan: map[string]any{
			"experiment": map[string]any{
				"comparison":              map[string]any{"mode": mode, "factor": factor},
				"performance_environment": map[string]any{"max_external_cpu_percent": 25, "max_external_interval_seconds": 1},
				"workloads": []map[string]any{{
					"workload_id": "w1", "purpose": "quality",
					"protocol":            map[string]any{"kind": "fixed", "case_ids": []string{"c1"}},
					"input_target_tokens": nil, "output_budget_tokens": 16, "timeout_seconds": 10,
				}},
			},
			"trials": []map[string]any{{"trial_id": "t1", "workload_id": "w1"}},
		},
	}
}

func makePerfProof(targetRunID string, assessment map[string]any) map[string]any {
	p := map[string]any{
		"eligible":               true,
		"reasons":                []string{},
		"target_run_id":          targetRunID,
		"tolerance_ratio":        0.05,
		"total_observer_binding": map[string]any{"eligible": true, "evidence_kind": "unit_fixture"},
	}
	if assessment != nil {
		p["assessment"] = assessment
	}
	return p
}

func makeLocalEngineTrial(idx int, family, modelPath, packing string, pid int64, firstBodyNS int64, compTokens int) *TrialData {
	td := makeCompareTrial(idx, "engine", nil)
	td.Run["run_id"] = "run-" + family + "-" + strings.Repeat("x", idx+1)
	td.Config["definition"] = evidence.LocalConfigDefinition
	kind := "directory"
	args := []string{"--port", "8080"}
	if family == "llama-cpp" {
		kind = "gguf"
		args = []string{"-fa", "on", "-b", "512", "-ngl", "99", "--port", "8080"}
	}
	td.Config["engine"] = map[string]any{
		"adapter":             evidence.LocalAdapter,
		"family":              family,
		"installation_sha256": strings.Repeat("2", 64),
		"release":             "1.0",
		"binary_sha256":       strings.Repeat("3", 64),
		"backend":             "metal",
		"startup_args":        args,
	}
	td.Config["model"] = map[string]any{
		"kind": kind, "repo": "org/m-" + kind, "revision": strings.Repeat("4", 40),
		"local_path": modelPath, "packing": packing, "template_sha256": strings.Repeat("5", 64),
	}
	td.Config["execution"] = map[string]any{"timeout_seconds": 10, "warmup_count": 0, "require_fresh_process": true}
	td.Identity = map[string]any{
		"verification": "verified",
		"local_engine": map[string]any{
			"binding": map[string]any{
				"service": map[string]any{"pid": pid, "start_ticks": int64(1000 + pid)},
			},
		},
	}
	ud := map[string]any{"prompt_tokens": int64(64)}
	if family == "llama-cpp" {
		ud["cached_tokens"] = int64(0)
	}
	reqID := asString(td.Run["run_id"]) + ":formal:1"
	td.Requests = []map[string]any{{
		"plan_index": int64(0), "request_id": reqID, "case_id": "c1", "category": "qa",
		"execution_state": "completed", "completion_tokens": int64(compTokens),
		"t_send_ns": int64(1_000_000_000), "t_first_content_ns": int64(1_050_000_000),
		"t_first_body_ns": firstBodyNS, "t_terminal_ns": int64(1_000_000_000) + int64(200+idx*30)*1_000_000,
		"usage_detail": ud, "token_source": "endpoint.usage", "token_scope": "completion_tokens",
	}}
	return td
}
