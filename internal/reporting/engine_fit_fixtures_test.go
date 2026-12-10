package reporting

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"inferyard/internal/contracts/canonicaljson"
	"inferyard/internal/evidence"
)

const (
	efTestHashA = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	efTestHashB = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	efTestHashC = "cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc"
	efTestHashD = "dddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddd"
	efTestHashE = "eeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee"
)

func efFinalizePlan(t *testing.T, body map[string]any) map[string]any {
	t.Helper()
	dig, err := canonicaljson.Digest(body, true)
	if err != nil {
		t.Fatalf("digest plan: %v", err)
	}
	plan := deepCopyMap(body)
	plan["plan_id"] = dig
	return plan
}

func efWriteCanonFile(t *testing.T, dir, name string, doc any) []byte {
	t.Helper()
	raw, err := canonicaljson.MarshalCompact(doc)
	if err != nil {
		t.Fatalf("marshal %s: %v", name, err)
	}
	if err := os.WriteFile(filepath.Join(dir, name), raw, 0o600); err != nil {
		t.Fatalf("write %s: %v", name, err)
	}
	return raw
}

func efSealRunDir(t *testing.T, dir string, plan, run map[string]any, rows []map[string]any, manifestDef string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	blobs := map[string][]byte{
		"plan.json":     efWriteCanonFile(t, dir, "plan.json", plan),
		"run.json":      efWriteCanonFile(t, dir, "run.json", run),
		"requests.json": efWriteCanonFile(t, dir, "requests.json", rows),
	}
	if manifestDef == efLegacyV2ManifestDef {
		html := []byte("<html><body>legacy report</body></html>\n")
		if err := os.WriteFile(filepath.Join(dir, "report.html"), html, 0o600); err != nil {
			t.Fatal(err)
		}
		blobs["report.html"] = html
	}
	files := make(map[string]any, len(blobs))
	for name, raw := range blobs {
		files[name] = evidence.SHA256Bytes(raw)
	}
	efWriteCanonFile(t, dir, "manifest.json", map[string]any{
		"schema_version": 3, "definition": manifestDef, "kind": "run", "files": files,
	})
}

func efBasePlan(t *testing.T, def, platform, hostHash string, model map[string]any, engines []any, timeout, wall any, override string) map[string]any {
	params := map[string]any{
		"max_tokens": 64, "temperature": 0, "repetitions": 1,
		"request_timeout_seconds": timeout,
		"min_free_memory_bytes":   256 * 1024 * 1024,
		"min_free_disk_bytes":     256 * 1024 * 1024,
	}
	if override != "" {
		params["min_free_memory_bytes"] = nil
		params["memory_stop_override_reason"] = override
	}
	return efFinalizePlan(t, map[string]any{
		"schema_version": 3, "definition": def, "model": model,
		"host":    map[string]any{"platform": platform, "sha256": hostHash},
		"engines": engines,
		"cases": []any{
			map[string]any{"id": "arithmetic", "prompt": "What is 17 + 25?"},
			map[string]any{"id": "chinese", "prompt": "请用一句中文解释本地推理。"},
		},
		"parameters": params, "request_count": 2, "max_request_wall_seconds": wall,
	})
}

func efDirFiles() []any {
	return []any{
		map[string]any{"path": "config.json", "size": 128, "mtime_ns": 1700000000000000000},
		map[string]any{"path": "model.safetensors", "size": 4096, "mtime_ns": 1700000000000000001},
	}
}

func efPlanV1(t *testing.T, platform string) map[string]any {
	return efBasePlan(t, "engine_fit_plan.v1", platform, efTestHashA,
		map[string]any{"path": "/models/qwen-dir", "files": efDirFiles()},
		[]any{"vllm"}, 30, 60, "")
}

func efPlanV2Dir(t *testing.T, platform string, engines []any) map[string]any {
	return efBasePlan(t, "engine_fit_plan.v2", platform, efTestHashA,
		map[string]any{"path": "/models/qwen-dir", "kind": "directory", "definition": efModelAssetsDef, "files": efDirFiles()},
		engines, 30.5, 61.0, "")
}

func efPlanV2WindowsGGUF(t *testing.T) map[string]any {
	model := map[string]any{
		"path": `C:\Models\Qwen4.GGUF`, "kind": "gguf",
		"files": []any{map[string]any{"path": "Qwen4.GGUF", "size": 8192, "mtime_ns": 1700000000000000000}},
	}
	return efBasePlan(t, "engine_fit_plan.v2", "Windows", efTestHashB, model, []any{"llama-cpp"}, 45, 90, "")
}

func efPlanV4Override(t *testing.T) map[string]any {
	model := map[string]any{
		"path": "/models/qwen-dir", "kind": "directory", "definition": efModelAssetsDef,
		"files": []any{map[string]any{"path": "config.json", "size": 128, "mtime_ns": 1700000000000000000}},
	}
	return efBasePlan(t, "engine_fit_plan.v4", "Linux", efTestHashA, model, []any{"vllm"}, 30, 60, "operator verified dedicated host headroom")
}

func efIdleSample(engine string, idle bool) map[string]any {
	v := 0
	if !idle {
		v = 1
	}
	var rows []any
	switch engine {
	case "vllm":
		rows = []any{
			map[string]any{"metric": "vllm:num_requests_running", "labels": map[string]any{"model_name": "m"}, "value": v},
			map[string]any{"metric": "vllm:num_requests_waiting", "labels": map[string]any{"model_name": "m"}, "value": 0},
		}
	case "llama-cpp":
		rows = []any{
			map[string]any{"metric": "llamacpp:requests_processing", "labels": map[string]any{}, "value": v},
			map[string]any{"metric": "llamacpp:requests_deferred", "labels": map[string]any{}, "value": 0},
		}
	case "mlx-lm":
		rows = []any{
			map[string]any{"metric": "engine_fit:num_requests_running", "labels": map[string]any{}, "value": v},
			map[string]any{"metric": "engine_fit:num_requests_waiting", "labels": map[string]any{}, "value": 0},
			map[string]any{"metric": "engine_fit:poisoned", "labels": map[string]any{}, "value": 0},
		}
	}
	return map[string]any{"idle": idle, "source": "/metrics", "values": rows}
}

func efCompletedRows(elapsedA, elapsedB any, missingTokensB bool) []map[string]any {
	var ctB, reasonB any = 8, nil
	if missingTokensB {
		ctB, reasonB = nil, "endpoint_omitted_completion_tokens"
	}
	return []map[string]any{
		{
			"request_id": "r000001", "case_id": "arithmetic", "status": "completed", "reason": nil,
			"response": map[string]any{
				"text": "42", "finish_reason": "stop", "elapsed_ms": elapsedA, "first_content_ms": 12.5,
				"prompt_tokens": 10, "completion_tokens": 4, "usage_missing_reason": nil,
			},
		},
		{
			"request_id": "r000002", "case_id": "chinese", "status": "completed", "reason": nil,
			"response": map[string]any{
				"text": "本地推理是在本机运行模型。", "finish_reason": "stop", "elapsed_ms": elapsedB, "first_content_ms": 18.0,
				"prompt_tokens": 12, "completion_tokens": ctB, "usage_missing_reason": reasonB,
			},
		},
	}
}

func efBuildRun(plan map[string]any, def, engine, platform, runID string, rows []map[string]any, complete bool, stopReason any) map[string]any {
	modern := def == "engine_fit_run.v3" || def == "engine_fit_run.v5" || def == "engine_fit_run.v6"
	windows := def == "engine_fit_run.v6"
	macos := def == "engine_fit_run.v2" || (modern && platform == "Darwin")
	modelSrc := "verified_startup_directory_identity"
	if engine == "llama-cpp" {
		modelSrc = "verified_startup_file_identity"
	}
	var devVal, inoVal any = 100, 200
	if windows {
		devVal = json.Number("18446744073709551615")
		inoVal = json.Number("170141183460469231731687303715884105727")
	}
	binding := map[string]any{
		"pid": 4242, "start_ticks": 987654, "origin": "http://127.0.0.1:8080",
		"address": "127.0.0.1", "port": 8080,
		"executable_sha256": efTestHashB, "argv_sha256": efTestHashC, "listener_inode": "123456",
		"model_binding": map[string]any{
			"engine": engine, "path": asMap(plan["model"])["path"],
			"device": devVal, "inode": inoVal, "source": modelSrc,
		},
	}
	if macos || windows {
		binding["listener_inode"] = nil
		binding["cwd_sha256"] = efTestHashD
		if windows {
			binding["listener_source"] = efWinListenerSource
			binding["listener_identity"] = "windows:tcp:127.0.0.1:8080:pid:4242"
			binding["process_start_source"] = efWinStartSource
		} else {
			binding["listener_source"] = "lsof:TCP:LISTEN:pid"
			binding["listener_identity"] = "macos:tcp:127.0.0.1:8080:pid:4242"
		}
	}
	if engine == "mlx-lm" {
		binding["entrypoint_sha256"] = efTestHashE
	}
	svc := map[string]any{
		"engine": engine, "version": "1.2.3", "served_model": "qwen4",
		"version_source": efVersionSources[engine], "measurement_source_sha256": efTestHashE,
		"idle_before": efIdleSample(engine, true),
	}
	if modern {
		svc["version_missing_reason"] = nil
	}
	lims := []any{"diagnostic_only_no_performance_qualification"}
	if windows {
		for _, w := range efWinLimitations {
			lims = append(lims, w)
		}
	}
	if asMap(plan["parameters"])["memory_stop_override_reason"] != nil {
		lims = append(lims, "memory_stop_explicitly_disabled")
	}
	compStr := "incomplete"
	if complete {
		compStr = "complete"
	}
	run := map[string]any{
		"schema_version": 3, "definition": def, "run_id": runID, "plan_id": plan["plan_id"],
		"engine": engine, "diagnostic": true, "performance_comparison_qualified": false,
		"completeness": compStr, "stop_reason": stopReason, "binding": binding, "service": svc,
		"resources": efBuildResources(engine, macos, windows), "counts": efRequestCounts(rows), "limitations": lims,
	}
	if modern {
		run["platform"] = platform
	}
	return run
}

func efTempSample(collector, src, semantics string, raw, val, missing any, startNS, endNS int) map[string]any {
	return map[string]any{
		"collector": collector, "server_pid": nil, "process_start_ticks": nil,
		"phase": "engine_fit", "request_id": nil, "metric_name": "temperature",
		"source": src, "unit": "celsius", "semantics": semantics,
		"raw_value": raw, "value": val, "missing_reason": missing,
		"read_started_ns": startNS, "read_finished_ns": endNS,
	}
}

func efBuildResources(engine string, macos, windows bool) []any {
	if windows {
		scope := map[string]any{}
		for k, v := range efWinScope {
			scope[k] = v
		}
		return []any{
			map[string]any{
				"phase": "before_run", "memory_available_bytes": 8000000000,
				"process_tree_rss_bytes": 1200000000, "process_tree_cpu_seconds": 1.5, "process_count": 2,
				"scope": scope, "missing_reasons": map[string]any{},
				"temperature_samples":        []any{efTempSample("windows-nvidia-temperature.v1", "nvidia-smi:gpu:0:temperature.gpu", "gpu_temperature_reported", 58, 58.0, nil, 100, 150)},
				"temperature_missing_reason": nil, "idle": efIdleSample(engine, true), "disk_free_bytes": 50000000000,
			},
			map[string]any{
				"phase": "after:r000001", "memory_available_bytes": 7500000000,
				"process_tree_rss_bytes": nil, "process_tree_cpu_seconds": nil, "process_count": nil,
				"scope": scope, "missing_reasons": map[string]any{
					"process_tree_rss_bytes": "process_exited", "process_tree_cpu_seconds": "process_exited", "process_count": "process_exited",
				},
				"temperature_samples":        []any{efTempSample("windows-nvidia-temperature.v1", "nvidia-smi:unavailable", "gpu_temperature_reported", nil, nil, "nvidia_smi_not_found", 200, 220)},
				"temperature_missing_reason": "nvidia_smi_not_found",
			},
		}
	}
	collector, semantics, src := "linux-sensors.v2", "thermal_zone_reported", "thermal_zone0"
	var rawTemp, valTemp any = 45125, 45.125
	if macos {
		collector, semantics, src = "macos-smc.v1", "smc_key_reported", "AppleSMC:TC0P"
		rawTemp, valTemp = 52.5, 52.5
	}
	return []any{
		map[string]any{
			"phase": "before_run", "memory_available_bytes": 6000000000,
			"process_tree_rss_bytes": 900000000, "process_tree_cpu_seconds": 0.75, "process_count": 1,
			"scope": map[string]any{"collector": "psutil", "pid": 4242}, "missing_reasons": map[string]any{},
			"temperature_samples":        []any{efTempSample(collector, src, semantics, rawTemp, valTemp, nil, 100, 120)},
			"temperature_missing_reason": nil, "idle": efIdleSample(engine, true), "disk_free_bytes": 40000000000,
		},
	}
}
