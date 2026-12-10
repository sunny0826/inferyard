package reporting

import (
	"slices"

	"inferyard/internal/analysis"
	"inferyard/internal/evidence"
	"inferyard/internal/scoring"
)

type publicCaseRef struct {
	index int
	sha   string
}

func workloadRecipe(
	data *analysis.TrialData,
	workload, trial map[string]any,
) (map[string]any, error) {
	bundleCases := asMapSlice(data.Bundle["cases"])
	cases := make(map[string]publicCaseRef, len(bundleCases))
	for i, c := range bundleCases {
		cid := asString(c["case_id"])
		sha, err := canonicalDigest(c)
		if err != nil {
			return nil, err
		}
		cases[cid] = publicCaseRef{index: i, sha: sha}
	}
	orderFn := func(raw any) ([]map[string]any, error) {
		ids, ok := publicStringSlice(raw)
		if !ok {
			return nil, evidence.NewEvidenceError("public_case_index_invalid")
		}
		out := make([]map[string]any, len(ids))
		for i, cid := range ids {
			ref, exists := cases[cid]
			if !exists {
				return nil, evidence.NewEvidenceError("public_case_index_invalid")
			}
			out[i] = map[string]any{
				"bundle_index": ref.index,
				"case_sha256":  ref.sha,
			}
		}
		return out, nil
	}

	protocol := asMap(workload["protocol"])
	recipe, err := publicNumericFields(
		workload,
		"repeats", "timeout_seconds", "overhead_budget_seconds",
		"input_target_tokens", "input_tolerance_tokens", "output_budget_tokens",
	)
	if err != nil {
		return nil, err
	}
	protoNums, err := publicNumericFields(
		protocol,
		"duration_seconds", "max_requests", "window_seconds",
		"min_completed_per_case_per_window", "drain_timeout_seconds",
	)
	if err != nil {
		return nil, err
	}
	for k, v := range protoNums {
		recipe[k] = v
	}
	repIdx, err := publicNumber(trial["repeat_index"])
	if err != nil {
		return nil, err
	}
	caseOrder, err := orderFn(trial["case_order"])
	if err != nil {
		return nil, err
	}
	trialWID := asString(trial["workload_id"])
	repeatOrders := make([]any, 0)
	for _, t := range asMapSlice(data.Plan["trials"]) {
		if asString(t["workload_id"]) != trialWID {
			continue
		}
		ord, err := orderFn(t["case_order"])
		if err != nil {
			return nil, err
		}
		repeatOrders = append(repeatOrders, ord)
	}
	posCases := make([]map[string]any, 0)
	for _, r := range asMapSlice(workload["position_cases"]) {
		cid := asString(r["case_id"])
		ref, exists := cases[cid]
		if !exists {
			return nil, evidence.NewEvidenceError("public_case_index_invalid")
		}
		famSHA, err := canonicalDigest(r["family_id"])
		if err != nil {
			return nil, err
		}
		row := make(map[string]any, len(r))
		for k, v := range r {
			if k == "case_id" || k == "family_id" {
				continue
			}
			row[k] = deepCopyValue(v)
		}
		row["bundle_index"] = ref.index
		row["family_id"] = "family-" + famSHA[:32]
		posCases = append(posCases, row)
	}
	recipe["protocol_kind"] = protocol["kind"]
	recipe["purpose"] = workload["purpose"]
	recipe["repeat_index"] = repIdx
	recipe["case_order"] = caseOrder
	recipe["repeat_case_orders"] = repeatOrders
	recipe["position_cases"] = posCases
	return recipe, nil
}

func optionalExperimentSections(experiment map[string]any) (map[string]any, error) {
	out := make(map[string]any)
	if rawEnv, exists := experiment["performance_environment"]; exists {
		envNums, err := publicNumericFields(
			asMap(rawEnv),
			"max_external_cpu_percent", "max_external_interval_seconds",
		)
		if err != nil {
			return nil, err
		}
		out["performance_environment"] = envNums
	}
	if capStop, exists := experiment["capacity_stop"]; exists {
		out["capacity_stop"] = deepCopyValue(capStop)
	}
	if rawThresh, exists := experiment["goodput_thresholds"]; exists && rawThresh != nil {
		thresh := asMap(rawThresh)
		e2eMax, err := publicNumber(thresh["e2e_latency_ms_max"])
		if err != nil {
			return nil, err
		}
		out["goodput_thresholds"] = map[string]any{
			"quality_state":      thresh["quality_state"],
			"e2e_latency_ms_max": e2eMax,
		}
	}
	return out, nil
}

// reproductionRecipe mirrors cli/src/inferyard/config/public_recipe.py:reproduction_recipe.
func reproductionRecipe(data *analysis.TrialData) (map[string]any, error) {
	cfg := data.Config
	experiment := asMap(data.Plan["experiment"])
	runTrialID := asString(data.Run["trial_id"])
	var trial map[string]any
	for _, t := range asMapSlice(data.Plan["trials"]) {
		if asString(t["trial_id"]) == runTrialID {
			trial = t
			break
		}
	}
	if trial == nil {
		return nil, evidence.NewEvidenceError("invalid_verify_artifact")
	}
	trialWID := asString(trial["workload_id"])
	var workload map[string]any
	for _, w := range asMapSlice(experiment["workloads"]) {
		if asString(w["workload_id"]) == trialWID {
			workload = w
			break
		}
	}
	if workload == nil {
		return nil, evidence.NewEvidenceError("invalid_verify_artifact")
	}

	required := make(map[string]any, 4)
	for _, pair := range [][2]string{
		{"generation", "stop"},
		{"execution", "probe_prompt"},
		{"execution", "warmup_prompt"},
		{"conditions", "background_load"},
	} {
		sha, err := canonicalDigest(asMap(cfg[pair[0]])[pair[1]])
		if err != nil {
			return nil, err
		}
		required[pair[0]+"."+pair[1]] = sha
	}

	choice := func(section, key string, allowed []string) (any, error) {
		val := asMap(cfg[section])[key]
		if s, ok := val.(string); ok && slices.Contains(allowed, s) {
			return s, nil
		}
		sha, err := canonicalDigest(val)
		if err != nil {
			return nil, err
		}
		required[section+"."+key] = sha
		return nil, nil
	}

	reasoningMode, err := choice("generation", "reasoning_mode", []string{"off", "on"})
	if err != nil {
		return nil, err
	}
	seedSupport, err := choice("generation", "seed_support", []string{"supported", "unsupported", "unknown"})
	if err != nil {
		return nil, err
	}
	cachePolicy, err := choice("conditions", "cache_policy", []string{"disabled", "enabled", "unknown"})
	if err != nil {
		return nil, err
	}
	profile, err := choice("conditions", "profile", []string{"balanced", "performance", "power-saver"})
	if err != nil {
		return nil, err
	}
	governor, err := choice("conditions", "governor", []string{
		"powersave", "performance", "schedutil", "ondemand", "conservative", "userspace",
	})
	if err != nil {
		return nil, err
	}
	epp, err := choice("conditions", "epp", []string{
		"performance", "balance_performance", "balance_power", "power", "default",
	})
	if err != nil {
		return nil, err
	}
	acOnline, err := strictPublicBool(asMap(cfg["conditions"])["ac_online"])
	if err != nil {
		return nil, err
	}
	modelLoaded, err := strictPublicBool(asMap(cfg["conditions"])["model_loaded"])
	if err != nil {
		return nil, err
	}
	execFields, err := publicNumericFields(
		asMap(cfg["execution"]),
		"concurrency", "repeats", "timeout_seconds", "warmup_count", "idle_wait_seconds",
	)
	if err != nil {
		return nil, err
	}
	telFields, err := publicNumericFields(asMap(cfg["telemetry"]), "interval_ms", "baseline_seconds")
	if err != nil {
		return nil, err
	}
	planExec, err := publicNumericFields(
		asMap(experiment["execution"]),
		"concurrency", "automatic_retries", "seed",
	)
	if err != nil {
		return nil, err
	}
	planExec["order"] = asMap(experiment["execution"])["order"]
	budgetFields, err := publicNumericFields(
		asMap(experiment["budget"]),
		"max_requests", "max_wall_seconds", "min_disk_bytes", "min_available_memory_bytes",
	)
	if err != nil {
		return nil, err
	}
	wRecipe, err := workloadRecipe(data, workload, trial)
	if err != nil {
		return nil, err
	}
	startup, err := portableStartup(cfg)
	if err != nil {
		return nil, err
	}

	defs := make(map[string]any)
	for k, v := range asMap(data.Run["definition_versions"]) {
		if s, ok := v.(string); ok && (s == "phase2.v1" || s == "phase2.v2" || s == scoring.ScorerVersion) {
			defs[k] = s
		}
	}

	var safetyVal any
	if rawSafety, exists := experiment["safety"]; exists {
		sMap := asMap(rawSafety)
		if sMap == nil {
			return nil, evidence.NewEvidenceError("invalid_public_boolean_field")
		}
		safetyObj, err := publicNumericFields(sMap, "interval_seconds", "max_external_cpu_percent")
		if err != nil {
			return nil, err
		}
		checkEnv, err := strictPublicBool(sMap["check_environment"])
		if err != nil {
			return nil, err
		}
		safetyObj["check_environment"] = checkEnv
		safetyVal = safetyObj
	}

	result := map[string]any{
		"generation": map[string]any{
			"reasoning_mode":       reasoningMode,
			"seed_support":         seedSupport,
			"stop_sequences_empty": isEmptyJSONList(asMap(cfg["generation"])["stop"]),
		},
		"conditions": map[string]any{
			"cache_policy": cachePolicy,
			"profile":      profile,
			"governor":     governor,
			"epp":          epp,
			"ac_online":    acOnline,
			"model_loaded": modelLoaded,
		},
		"execution":               execFields,
		"telemetry":               telFields,
		"plan_execution":          planExec,
		"budget":                  budgetFields,
		"workload":                wRecipe,
		"locally_required_sha256": required,
		"limitations": []string{
			"local_artifacts_required",
			"hashes_do_not_reveal_redacted_values",
			"device_and_environment_equivalence_not_proven",
		},
		"startup":     startup,
		"definitions": defs,
		"safety":      safetyVal,
	}
	optSections, err := optionalExperimentSections(experiment)
	if err != nil {
		return nil, err
	}
	for k, v := range optSections {
		result[k] = v
	}
	return result, nil
}
