package reporting

import (
	"math"
	"regexp"
	"strings"

	"inferyard/internal/contracts/canonicaljson"
	"inferyard/internal/evidence"
)

var (
	efResourceFields = []string{
		"phase", "memory_available_bytes", "process_tree_rss_bytes",
		"process_tree_cpu_seconds", "process_count", "scope", "missing_reasons",
	}
	efResourceMeasures = map[string]bool{
		"memory_available_bytes":   true,
		"process_tree_rss_bytes":   true,
		"process_tree_cpu_seconds": true,
		"process_count":            true,
	}
	efResourceMaxKeys = map[string]bool{
		"phase": true, "memory_available_bytes": true, "process_tree_rss_bytes": true,
		"process_tree_cpu_seconds": true, "process_count": true, "scope": true,
		"missing_reasons": true, "temperature_samples": true,
		"temperature_missing_reason": true, "idle": true, "disk_free_bytes": true,
	}
	efTempSampleFields = []string{
		"collector", "server_pid", "process_start_ticks", "phase", "request_id",
		"metric_name", "source", "unit", "semantics", "raw_value", "value",
		"missing_reason", "read_started_ns", "read_finished_ns",
	}
	efIdleRequired = map[string][]string{
		"vllm":      {"vllm:num_requests_running", "vllm:num_requests_waiting"},
		"llama-cpp": {"llamacpp:requests_processing", "llamacpp:requests_deferred"},
		"mlx-lm":    {"engine_fit:num_requests_running", "engine_fit:num_requests_waiting", "engine_fit:poisoned"},
	}
	efWinScope = map[string]string{
		"processes":        "bound_pid_and_observed_live_descendants_via_psutil_Process_children",
		"rss":              "psutil:Windows:Process.memory_info:working_set_bytes; summed_shared_pages_may_be_counted_more_than_once",
		"cpu":              "psutil:Windows:Process.cpu_times:user+system_seconds; cumulative_live_processes_excludes_exited_children",
		"memory_available": "GlobalMemoryStatusEx:ullAvailPhys; host_not_model_attribution",
		"process_start":    efWinStartSource,
	}
	efWinGPURe = regexp.MustCompile(`\Anvidia-smi:gpu:(?:0|[1-9][0-9]{0,4}):temperature\.gpu\z`)
)

func efValidateResources(raw any, requestIDs []string, engine string, macos, windows bool) error {
	values, ok := efAsAnySlice(raw)
	if err := efRequire(ok, "resources_type"); err != nil {
		return err
	}
	phases := make(map[string]bool, 1+3*len(requestIDs))
	phases["before_run"] = true
	for _, r := range requestIDs {
		phases["before:"+r] = true
		phases["after:"+r] = true
		phases["stop:"+r] = true
	}
	for _, item := range values {
		if err := efValidateResourceEntry(item, phases, engine, macos, windows); err != nil {
			return err
		}
	}
	return nil
}

func efValidateResourceEntry(raw any, phases map[string]bool, engine string, macos, windows bool) error {
	val, ok := raw.(map[string]any)
	if !ok || val == nil {
		return evidence.NewEvidenceError("engine_fit_resource_fields")
	}
	for _, reqKey := range efResourceFields {
		if _, exists := val[reqKey]; !exists {
			return evidence.NewEvidenceError("engine_fit_resource_fields")
		}
	}
	for k := range val {
		if !efResourceMaxKeys[k] {
			return evidence.NewEvidenceError("engine_fit_resource_fields")
		}
	}
	phase, okPhase := val["phase"].(string)
	if err := efRequire(okPhase && phases[phase], "resource_phase"); err != nil {
		return err
	}
	scope, okScope := val["scope"].(map[string]any)
	if err := efRequire(okScope && len(scope) > 0, "resource_scope"); err != nil {
		return err
	}
	for k, v := range scope {
		if err := efRequire(efText(k) && (efText(v) || efNumber(v, true)), "resource_scope"); err != nil {
			return err
		}
	}
	if err := efValidateResourceMeasures(val); err != nil {
		return err
	}
	if windows {
		if err := efValidateWindowsResource(val, scope); err != nil {
			return err
		}
	}
	_, hasTS := val["temperature_samples"]
	_, hasTMR := val["temperature_missing_reason"]
	if hasTS || hasTMR {
		if err := efRequire(hasTS && hasTMR, "temperature_fields"); err != nil {
			return err
		}
		if err := efValidateTemperatures(val, macos, windows); err != nil {
			return err
		}
	}
	if idleVal, hasIdle := val["idle"]; hasIdle {
		if err := efValidateIdle(idleVal, engine); err != nil {
			return err
		}
	}
	if diskVal, hasDisk := val["disk_free_bytes"]; hasDisk {
		return efRequire(efNumber(diskVal, true), "disk_free_bytes")
	}
	return nil
}

func efValidateResourceMeasures(val map[string]any) error {
	reasons, ok := val["missing_reasons"].(map[string]any)
	if err := efRequire(ok && reasons != nil, "resource_reasons"); err != nil {
		return err
	}
	for k := range reasons {
		if err := efRequire(efResourceMeasures[k], "resource_reason_fields"); err != nil {
			return err
		}
	}
	for key := range efResourceMeasures {
		observed := val[key]
		isInt := key != "process_tree_cpu_seconds"
		if err := efRequire(observed == nil || efNumber(observed, isInt), "resource_value"); err != nil {
			return err
		}
		if observed == nil {
			if err := efRequire(efText(reasons[key]), "resource_missing_reason"); err != nil {
				return err
			}
		} else if rVal, exists := reasons[key]; exists && rVal != nil {
			return evidence.NewEvidenceError("engine_fit_resource_unexpected_reason")
		}
	}
	return nil
}

func efValidateWindowsResource(val, scope map[string]any) error {
	if len(scope) != len(efWinScope) {
		return evidence.NewEvidenceError("engine_fit_windows_resource_scope")
	}
	for k, want := range efWinScope {
		if got, ok := scope[k].(string); !ok || got != want {
			return evidence.NewEvidenceError("engine_fit_windows_resource_scope")
		}
	}
	_, hasTS := val["temperature_samples"]
	_, hasTMR := val["temperature_missing_reason"]
	if err := efRequire(hasTS && hasTMR, "temperature_fields"); err != nil {
		return err
	}
	m1 := val["process_tree_rss_bytes"] == nil
	m2 := val["process_tree_cpu_seconds"] == nil
	m3 := val["process_count"] == nil
	allMiss, noneMiss := m1 && m2 && m3, !m1 && !m2 && !m3
	if err := efRequire(allMiss || noneMiss, "windows_partial_process_tree"); err != nil {
		return err
	}
	if noneMiss {
		pc, _ := strictInt(val["process_count"])
		return efRequire(pc >= 1, "windows_process_count")
	}
	return nil
}

func efValidateTemperatures(val map[string]any, macos, windows bool) error {
	samples, ok := efAsAnySlice(val["temperature_samples"])
	if err := efRequire(ok && (!windows || len(samples) > 0), "temperature_samples"); err != nil {
		return err
	}
	expectedCollector, expectedSemantics := "linux-sensors.v2", "thermal_zone_reported"
	if windows {
		expectedCollector, expectedSemantics = "windows-nvidia-temperature.v1", "gpu_temperature_reported"
	} else if macos {
		expectedCollector, expectedSemantics = "macos-smc.v1", "smc_key_reported"
	}
	observed := false
	seen := make(map[string]bool)
	for _, rawSample := range samples {
		sample, err := efRequireFields(rawSample, efTempSampleFields, "temperature_sample")
		if err != nil {
			return err
		}
		if err := efRequire(sample["metric_name"] == "temperature" && sample["unit"] == "celsius", "temperature_unit"); err != nil {
			return err
		}
		src, okSrcStr := sample["source"].(string)
		sourceOK := efText(sample["source"]) && (!macos || strings.HasPrefix(src, "AppleSMC:"))
		if windows {
			sourceOK = okSrcStr && (src == "nvidia-smi:unavailable" || efWinGPURe.MatchString(src))
		}
		if err := efRequire(sample["collector"] == expectedCollector && sample["semantics"] == expectedSemantics && sourceOK, "temperature_source"); err != nil {
			return err
		}
		if windows {
			if err := efRequire(!seen[src], "temperature_duplicate_source"); err != nil {
				return err
			}
			seen[src] = true
		}
		attrOK := sample["server_pid"] == nil && sample["process_start_ticks"] == nil &&
			sample["request_id"] == nil && sample["phase"] == "engine_fit"
		if err := efRequire(attrOK, "temperature_attribution"); err != nil {
			return err
		}
		startNS, okS := strictInt(sample["read_started_ns"])
		finishNS, okF := strictInt(sample["read_finished_ns"])
		if err := efRequire(okS && okF && startNS >= 0 && finishNS >= startNS, "temperature_clock"); err != nil {
			return err
		}
		if err := efValidateTempSampleValue(sample, src, macos, windows, &observed); err != nil {
			return err
		}
	}
	if windows && seen["nvidia-smi:unavailable"] {
		if err := efRequire(len(samples) == 1, "temperature_source"); err != nil {
			return err
		}
	}
	if observed {
		return efRequire(val["temperature_missing_reason"] == nil, "temperature_missing_reason")
	}
	return efRequire(efText(val["temperature_missing_reason"]), "temperature_missing_reason")
}

func efValidateTempSampleValue(sample map[string]any, src string, macos, windows bool, observed *bool) error {
	rawVal, measure := sample["raw_value"], sample["value"]
	if measure == nil {
		return efRequire(rawVal == nil && efText(sample["missing_reason"]), "temperature_missing")
	}
	if windows {
		rawF, okR := efStrictFiniteFloat(rawVal)
		measF, okM := efStrictFiniteFloat(measure)
		ok := src != "nvidia-smi:unavailable" && okR && okM && efAbsNumber(measure) &&
			measF >= -273.15 && measF <= 200 && rawF == measF
		if err := efRequire(ok, "temperature_value"); err != nil {
			return err
		}
	} else {
		measF, okM := efStrictFiniteFloat(measure)
		if err := efRequire(okM && efAbsNumber(measure), "temperature_value"); err != nil {
			return err
		}
		if macos {
			rawF, okR := efStrictFiniteFloat(rawVal)
			if err := efRequire(okR && rawF >= -273.15 && rawF <= 200 && measF == rawF, "temperature_conversion"); err != nil {
				return err
			}
		} else {
			rawI, okR := strictInt(rawVal)
			if err := efRequire(okR && rawI >= -273150 && measF == float64(rawI)*0.001, "temperature_conversion"); err != nil {
				return err
			}
		}
	}
	if err := efRequire(sample["missing_reason"] == nil, "temperature_reason"); err != nil {
		return err
	}
	*observed = true
	return nil
}

func efValidateIdle(raw any, engine string) error {
	val, err := efRequireFields(raw, []string{"idle", "source", "values"}, "idle_fields")
	if err != nil {
		return err
	}
	idleFlag, okIdle := val["idle"].(bool)
	if err := efRequire(okIdle && val["source"] == "/metrics", "idle_source"); err != nil {
		return err
	}
	required, okEng := efIdleRequired[engine]
	if !okEng {
		return evidence.NewEvidenceError("engine_fit_idle_metric")
	}
	allowed := make(map[string]bool, len(required)+1)
	for _, m := range required {
		allowed[m] = true
	}
	if engine == "vllm" {
		allowed["vllm:num_requests_swapped"] = true
	}
	rows, okRows := efAsAnySlice(val["values"])
	if err := efRequire(okRows, "idle_values"); err != nil {
		return err
	}
	identities := make(map[string]bool, len(rows))
	labelsByMetric := make(map[string]map[string]bool)
	allZero := true
	for _, rawRow := range rows {
		row, err := efRequireFields(rawRow, []string{"metric", "labels", "value"}, "idle_metric_fields")
		if err != nil {
			return err
		}
		metric, okM := row["metric"].(string)
		if err := efRequire(okM && allowed[metric], "idle_metric"); err != nil {
			return err
		}
		labels, okL := row["labels"].(map[string]any)
		if err := efRequire(okL && labels != nil, "idle_labels"); err != nil {
			return err
		}
		for k, v := range labels {
			if _, okStr := v.(string); !efText(k) || !okStr {
				return evidence.NewEvidenceError("engine_fit_idle_labels")
			}
		}
		labelBytes, err := canonicaljson.MarshalCompact(labels)
		if err != nil {
			return evidence.NewEvidenceError("engine_fit_idle_labels")
		}
		labelKey := string(labelBytes)
		ident := metric + "\x00" + labelKey
		if err := efRequire(!identities[ident], "idle_duplicate_series"); err != nil {
			return err
		}
		identities[ident] = true
		if labelsByMetric[metric] == nil {
			labelsByMetric[metric] = make(map[string]bool)
		}
		labelsByMetric[metric][labelKey] = true
		obs := row["value"]
		obsF, okF := efStrictFiniteFloat(obs)
		if err := efRequire(efNumber(obs, false) && okF && math.Trunc(obsF) == obsF, "idle_metric_value"); err != nil {
			return err
		}
		if obsF != 0 {
			allZero = false
		}
	}
	for _, m := range required {
		if err := efRequire(len(labelsByMetric[m]) > 0, "idle_missing_metrics"); err != nil {
			return err
		}
	}
	firstSet := labelsByMetric[required[0]]
	for _, m := range required[1:] {
		if !efStringSetEqual(firstSet, labelsByMetric[m]) {
			return evidence.NewEvidenceError("engine_fit_idle_series_mismatch")
		}
	}
	return efRequire(idleFlag == allZero, "idle_value_mismatch")
}

func efStringSetEqual(a, b map[string]bool) bool {
	if len(a) != len(b) {
		return false
	}
	for k := range a {
		if !b[k] {
			return false
		}
	}
	return true
}
