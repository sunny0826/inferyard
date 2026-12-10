package reporting

import (
	"inferyard/internal/evidence"
)

var (
	efRunFields = []string{
		"schema_version", "definition", "run_id", "plan_id", "engine",
		"diagnostic", "performance_comparison_qualified", "completeness",
		"stop_reason", "binding", "service", "resources", "counts", "limitations",
	}
	efResponseFields = []string{
		"text", "finish_reason", "elapsed_ms", "first_content_ms",
		"prompt_tokens", "completion_tokens", "usage_missing_reason",
	}
	efPlanDefs = map[string]string{
		"engine_fit_run.v1": "engine_fit_plan.v1",
		"engine_fit_run.v2": "engine_fit_plan.v1",
		"engine_fit_run.v3": "engine_fit_plan.v2",
		"engine_fit_run.v5": "engine_fit_plan.v4",
	}
	efRunDefinitions = []any{
		"engine_fit_run.v1", "engine_fit_run.v2", "engine_fit_run.v3",
		"engine_fit_run.v5", "engine_fit_run.v6",
	}
	efVersionSources = map[string]string{
		"vllm":      "/version",
		"llama-cpp": "/props",
		"mlx-lm":    "/version",
	}
	efWinLimitations = []string{
		"model_binding_is_startup_file_not_observed_gpu_residency",
		"windows_cpu_temperature_not_collected",
		"windows_executable_hash_is_current_disk_file_not_loaded_image_bytes",
		"windows_gpu_backend_and_model_residency_not_independently_verified",
	}
	efMemStopReasons = map[string]bool{
		"memory_safety_threshold_reached": true,
		"system_memory_unavailable":       true,
	}
)

func efValidateRun(plan map[string]any, rawRun any, rawRows any) error {
	run, ok := rawRun.(map[string]any)
	if !ok || run == nil {
		return evidence.NewEvidenceError("engine_fit_run_fields")
	}
	if err := evidence.RequireCore(run, "engine-fit run"); err != nil {
		return err
	}
	modern, macos, windows, err := efValidateRunPlatform(plan, run)
	if err != nil {
		return err
	}
	disabledReasons, err := efValidateRunMetadata(plan, run, macos, windows)
	if err != nil {
		return err
	}
	engine := run["engine"].(string)
	if err := efValidateBinding(run["binding"], plan, engine, macos, windows); err != nil {
		return err
	}
	if err := efValidateRunService(run, modern); err != nil {
		return err
	}
	rows, ok := efAsAnySlice(rawRows)
	reqCount, _ := strictInt(plan["request_count"])
	if err := efRequire(ok && int64(len(rows)) == reqCount, "request_count"); err != nil {
		return err
	}
	expected := efRequestRows(plan)
	reqIDs := make([]string, len(expected))
	for i, r := range expected {
		reqIDs[i] = r["request_id"].(string)
	}
	if err := efValidateResources(run["resources"], reqIDs, engine, macos, windows); err != nil {
		return err
	}
	return efValidateRunRowsAndCounts(run, rows, expected, disabledReasons)
}

func efValidateRunPlatform(plan, run map[string]any) (bool, bool, bool, error) {
	if err := evidence.RequireVersion(run, "definition", efRunDefinitions, "engine-fit run"); err != nil {
		return false, false, false, err
	}
	def := run["definition"].(string)
	modern := def == "engine_fit_run.v3" || def == "engine_fit_run.v5" || def == "engine_fit_run.v6"
	expectedFields := efRunFields
	if modern {
		expectedFields = append(append([]string(nil), efRunFields...), "platform")
	}
	if _, err := efRequireFields(run, expectedFields, "run_fields"); err != nil {
		return false, false, false, err
	}
	windows := def == "engine_fit_run.v6"
	planDef, _ := plan["definition"].(string)
	planModel := asMap(plan["model"])
	planHost := asMap(plan["host"])
	if windows {
		if err := efRequire(planDef == "engine_fit_plan.v2" || planDef == "engine_fit_plan.v4", "run_plan_definition"); err != nil {
			return false, false, false, err
		}
		winOK := run["platform"] == "Windows" && run["engine"] == "llama-cpp" && planModel["kind"] == "gguf"
		if err := efRequire(winOK, "windows_engine_platform"); err != nil {
			return false, false, false, err
		}
	} else {
		if err := efRequire(planDef == efPlanDefs[def], "run_plan_definition"); err != nil {
			return false, false, false, err
		}
	}
	if modern {
		plat, ok := run["platform"].(string)
		allowed := (windows && plat == "Windows") || (!windows && (plat == "Darwin" || plat == "Linux"))
		hostPlat, okHost := planHost["platform"].(string)
		if err := efRequire(ok && okHost && allowed && plat == hostPlat, "run_platform"); err != nil {
			return false, false, false, err
		}
	}
	macos := def == "engine_fit_run.v2" || (modern && run["platform"] == "Darwin")
	if macos {
		if err := efRequire(planHost["platform"] == "Darwin", "run_platform"); err != nil {
			return false, false, false, err
		}
	}
	return modern, macos, windows, nil
}

func efValidateRunMetadata(plan, run map[string]any, macos, windows bool) (map[string]string, error) {
	diag, okDiag := run["diagnostic"].(bool)
	if err := efRequire(okDiag && diag, "diagnostic_required"); err != nil {
		return nil, err
	}
	perf, okPerf := run["performance_comparison_qualified"].(bool)
	if err := efRequire(okPerf && !perf, "performance_not_qualified"); err != nil {
		return nil, err
	}
	if err := efRequire(efText(run["run_id"]), "run_id"); err != nil {
		return nil, err
	}
	if err := efRequire(run["plan_id"] == plan["plan_id"], "plan_mismatch"); err != nil {
		return nil, err
	}
	engine, okEng := run["engine"].(string)
	planEngines, _ := toStringSlice(plan["engines"])
	if err := efRequire(okEng && efStringInSlice(engine, planEngines), "engine_mismatch"); err != nil {
		return nil, err
	}
	if err := efRequire(engine != "ollama", "engine_execution_unavailable"); err != nil {
		return nil, err
	}
	if err := efRequire(engine != "mlx-lm" || macos, "engine_platform"); err != nil {
		return nil, err
	}
	comp, _ := run["completeness"].(string)
	if err := efRequire(comp == "complete" || comp == "incomplete", "completeness"); err != nil {
		return nil, err
	}
	if err := efRequire(run["stop_reason"] == nil || efText(run["stop_reason"]), "stop_reason"); err != nil {
		return nil, err
	}
	lims, okLims := toStringSlice(run["limitations"])
	if !okLims {
		return nil, evidence.NewEvidenceError("engine_fit_limitations")
	}
	limSet := make(map[string]bool, len(lims))
	for _, item := range lims {
		if !efText(item) {
			return nil, evidence.NewEvidenceError("engine_fit_limitations")
		}
		limSet[item] = true
	}
	if windows {
		for _, reqLim := range efWinLimitations {
			if !limSet[reqLim] {
				return nil, evidence.NewEvidenceError("engine_fit_windows_limitations")
			}
		}
		if limSet["model_binding_is_startup_directory_not_observed_gpu_residency"] {
			return nil, evidence.NewEvidenceError("engine_fit_windows_limitations")
		}
	}
	planParams := asMap(plan["parameters"])
	disabled := planParams["memory_stop_override_reason"] != nil
	if err := efRequire(limSet["memory_stop_explicitly_disabled"] == disabled, "memory_override"); err != nil {
		return nil, err
	}
	if disabled {
		if sr, ok := run["stop_reason"].(string); ok && efMemStopReasons[sr] {
			return nil, evidence.NewEvidenceError("engine_fit_memory_override")
		}
		return map[string]string{
			"memory_safety_threshold_reached": "memory",
			"system_memory_unavailable":       "memory",
		}, nil
	}
	return nil, nil
}

func efValidateRunService(run map[string]any, modern bool) error {
	keys := []string{
		"engine", "version", "served_model", "version_source",
		"measurement_source_sha256", "idle_before",
	}
	if modern {
		keys = append(keys, "version_missing_reason")
	}
	svc, err := efRequireFields(run["service"], keys, "service")
	if err != nil {
		return err
	}
	engine := run["engine"].(string)
	if err := efRequire(svc["engine"] == engine, "service_engine"); err != nil {
		return err
	}
	for _, k := range []string{"engine", "served_model", "version_source", "measurement_source_sha256"} {
		if err := efRequire(efText(svc[k]), "service_identity"); err != nil {
			return err
		}
	}
	if err := efRequire(efText(svc["version"]), "service_version"); err != nil {
		return err
	}
	if err := efRequire(svc["version_missing_reason"] == nil, "service_version_reason"); err != nil {
		return err
	}
	if err := efRequire(efIsHex64(svc["measurement_source_sha256"]), "measurement_source"); err != nil {
		return err
	}
	expectedVerSrc, okSrc := efVersionSources[engine]
	if err := efRequire(okSrc && svc["version_source"] == expectedVerSrc, "version_source"); err != nil {
		return err
	}
	if err := efValidateIdle(svc["idle_before"], engine); err != nil {
		return err
	}
	idleMap := asMap(svc["idle_before"])
	idleFlag, okFlag := idleMap["idle"].(bool)
	return efRequire(okFlag && idleFlag, "service_not_initially_idle")
}

func efValidateResponse(raw any) error {
	val, err := efRequireFields(raw, efResponseFields, "response_fields")
	if err != nil {
		return err
	}
	txt, okTxt := val["text"].(string)
	if err := efRequire(okTxt, "response_text"); err != nil {
		return err
	}
	fr, _ := val["finish_reason"].(string)
	if err := efRequire(fr == "stop" || fr == "length", "response_finish"); err != nil {
		return err
	}
	if err := efRequire(efNumber(val["elapsed_ms"], false), "response_elapsed"); err != nil {
		return err
	}
	elapsedF, _ := efStrictFiniteFloat(val["elapsed_ms"])
	first := val["first_content_ms"]
	if first != nil {
		firstF, _ := efStrictFiniteFloat(first)
		if err := efRequire(efNumber(first, false) && firstF <= elapsedF, "response_first_content"); err != nil {
			return err
		}
	}
	if err := efRequire((len(txt) > 0) == (first != nil), "response_content_timing"); err != nil {
		return err
	}
	pt, ct := val["prompt_tokens"], val["completion_tokens"]
	ptOK := pt == nil || efNumber(pt, true)
	ctOK := ct == nil || efNumber(ct, true)
	if err := efRequire(ptOK && ctOK, "response_usage"); err != nil {
		return err
	}
	if pt == nil || ct == nil {
		return efRequire(efText(val["usage_missing_reason"]), "response_usage_reason")
	}
	return efRequire(val["usage_missing_reason"] == nil, "response_usage_reason")
}

func efValidateRunRowsAndCounts(
	run map[string]any,
	rows []any,
	expected []map[string]any,
	disabledReasons map[string]string,
) error {
	actual := map[string]int64{}
	for i, rawRow := range rows {
		row, err := efRequireFields(rawRow, []string{"request_id", "case_id", "status", "reason", "response"}, "row_fields")
		if err != nil {
			return err
		}
		if err := efRequire(row["request_id"] == expected[i]["request_id"], "request_order"); err != nil {
			return err
		}
		if err := efRequire(row["case_id"] == expected[i]["case_id"], "case_order"); err != nil {
			return err
		}
		st, okSt := row["status"].(string)
		if err := efRequire(okSt && efStatusSet[st], "request_status"); err != nil {
			return err
		}
		if st == "completed" {
			if err := efRequire(row["reason"] == nil, "completed_reason"); err != nil {
				return err
			}
			if err := efValidateResponse(row["response"]); err != nil {
				return err
			}
		} else {
			if err := efRequire(efText(row["reason"]), "request_missing_reason"); err != nil {
				return err
			}
			if err := efRequire(row["response"] == nil, "noncompleted_response"); err != nil {
				return err
			}
		}
		if rStr, okR := row["reason"].(string); okR {
			if prefix, blocked := disabledReasons[rStr]; blocked {
				return evidence.NewEvidenceError("engine_fit_" + prefix + "_override")
			}
		}
		actual[st]++
	}
	countKeys := append([]string{"planned"}, efStatuses...)
	counts, err := efRequireFields(run["counts"], countKeys, "counts_fields")
	if err != nil {
		return err
	}
	for _, k := range countKeys {
		if err := efRequire(efNumber(counts[k], true), "counts_type"); err != nil {
			return err
		}
	}
	planned, _ := strictInt(counts["planned"])
	if err := efRequire(planned == int64(len(rows)), "counts_planned"); err != nil {
		return err
	}
	for _, s := range efStatuses {
		c, _ := strictInt(counts[s])
		if err := efRequire(c == actual[s], "counts_mismatch"); err != nil {
			return err
		}
	}
	if run["completeness"] == "complete" {
		completed, _ := strictInt(counts["completed"])
		if err := efRequire(completed == int64(len(rows)), "false_complete"); err != nil {
			return err
		}
		return efRequire(run["stop_reason"] == nil, "complete_stop_reason")
	}
	return efRequire(efText(run["stop_reason"]), "incomplete_stop_reason")
}

func efAsAnySlice(v any) ([]any, bool) {
	switch s := v.(type) {
	case []any:
		return s, true
	case []map[string]any:
		out := make([]any, len(s))
		for i, m := range s {
			out[i] = m
		}
		return out, true
	default:
		return nil, false
	}
}

func efStringInSlice(target string, items []string) bool {
	for _, item := range items {
		if item == target {
			return true
		}
	}
	return false
}
