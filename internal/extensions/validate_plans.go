package extensions

import (
	"inferyard/internal/config"
	"inferyard/internal/evidence"
)

func readTrialPlan(spec, cfg, bundle map[string]any) (map[string]any, error) {
	resolved, err := evidence.ResolvePath(asString(spec["trial_plan_path"]))
	if err != nil {
		return nil, evidence.NewEvidenceError("invalid_json_evidence")
	}
	plan, err := evidence.ReadJSONObject(resolved)
	if err != nil {
		return nil, err
	}
	if err := evidence.RequireCore(plan, "plan"); err != nil {
		return nil, err
	}
	exp := asMap(plan["experiment"])
	trials, okT := strictMapSlice(plan["trials"])
	workloads, okW := strictMapSlice(asMap(exp)["workloads"])
	if !isHex64(plan["plan_sha256"]) || exp == nil || !okT || len(trials) == 0 || !okW || len(workloads) == 0 {
		return nil, &evidence.ContractError{Field: "plan", Reason: "invalid plan contract"}
	}
	computed, err := config.PlanHash(plan)
	if err != nil || computed != plan["plan_sha256"] {
		return nil, &evidence.ContractError{Field: "plan.plan_sha256", Reason: "content hash mismatch"}
	}
	if plan["plan_sha256"] != spec["trial_plan_sha256"] {
		return nil, evidence.NewEvidenceError("total_control_trial_plan_hash_mismatch")
	}
	trialID := asString(spec["trial_id"])
	var trial map[string]any
	for _, t := range trials {
		if asString(t["trial_id"]) == trialID {
			trial = t
			break
		}
	}
	if trial == nil {
		return nil, evidence.NewEvidenceError("trial_not_in_plan")
	}
	wid := asString(trial["workload_id"])
	var workload map[string]any
	for _, w := range workloads {
		if asString(w["workload_id"]) == wid {
			workload = w
			break
		}
	}
	if workload == nil {
		return nil, evidence.NewEvidenceError("trial_not_in_plan")
	}
	cfgDig, err := canonicalDigest(cfg)
	if err != nil {
		return nil, err
	}
	bndDig, err := canonicalDigest(bundle)
	if err != nil {
		return nil, err
	}
	proto := asMap(workload["protocol"])
	hasOutMode := workload["output_mode"] != nil && asString(workload["output_mode"]) != ""
	hasCache := workload["cache_protocol"] != nil && asString(workload["cache_protocol"]) != ""
	if asString(proto["kind"]) != "fixed" || hasOutMode || hasCache ||
		!evidence.ValuesEqual(trial["case_order"], spec["case_ids"]) ||
		asString(asMap(workload["config"])["sha256"]) != cfgDig ||
		asString(asMap(workload["bundle"])["sha256"]) != bndDig {
		return nil, evidence.NewEvidenceError("total_control_trial_inputs_mismatch")
	}
	return plan, nil
}

func readFrozenPlan(planPath string, loaded *config.LoadedConfig) (map[string]any, error) {
	resolved, err := evidence.ResolvePath(planPath)
	if err != nil {
		return nil, err
	}
	plan, err := evidence.ReadJSONObject(resolved)
	if err != nil {
		return nil, err
	}
	withoutHash := make(map[string]any, len(plan))
	for k, v := range plan {
		if k != "plan_sha256" {
			withoutHash[k] = v
		}
	}
	dig, dErr := canonicalDigest(withoutHash)
	if plan["kind"] != "extension_plan.v1" || dErr != nil || plan["plan_sha256"] != dig {
		return nil, evidence.NewEvidenceError("extension_plan_hash_mismatch")
	}
	cfgDig, err := canonicalDigest(loaded.Config)
	if err != nil {
		return nil, err
	}
	bndDig, err := canonicalDigest(loaded.Bundle)
	if err != nil {
		return nil, err
	}
	if plan["config_sha256"] != cfgDig || plan["bundle_sha256"] != bndDig {
		return nil, evidence.NewEvidenceError("extension_frozen_input_or_source_mismatch")
	}
	if err := validateExtensionSpec(asMap(plan["spec"])); err != nil {
		return nil, err
	}
	return plan, nil
}

func validateTotalControlSpec(spec map[string]any) error {
	if spec == nil {
		return &evidence.ContractError{Field: "total_observer_control", Reason: "invalid type or non-finite number"}
	}
	isV2 := spec["definition"] == "total_observer_control.v2"
	expected := make(map[string]bool, len(totalControlV1Keys)+len(totalControlV2Extra))
	for k := range totalControlV1Keys {
		expected[k] = true
	}
	if isV2 {
		for _, k := range totalControlV2Extra {
			expected[k] = true
		}
	}
	for k := range expected {
		if _, ok := spec[k]; !ok {
			return &evidence.ContractError{Field: "total_observer_control." + k, Reason: "required field missing"}
		}
	}
	for k := range spec {
		if !expected[k] {
			return &evidence.ContractError{Field: "total_observer_control." + k, Reason: "unknown field"}
		}
	}
	if sv, ok := strictInt64(spec["schema_version"]); !ok || sv != evidence.SchemaVersion {
		return &evidence.ContractError{Field: "total_observer_control.schema_version", Reason: "must equal the fixed contract value"}
	}
	if !isV2 && spec["definition"] != "total_observer_control.v1" {
		return &evidence.ContractError{Field: "total_observer_control.definition", Reason: "unsupported enum value"}
	}
	caseIDs, okCases := toStringSlice(spec["case_ids"])
	if !okCases || len(caseIDs) == 0 {
		return &evidence.ContractError{Field: "total_observer_control.case_ids", Reason: "too few items"}
	}
	seen := make(map[string]bool, len(caseIDs))
	for _, cid := range caseIDs {
		if !isIdentifier(cid) {
			return &evidence.ContractError{Field: "total_observer_control.case_ids", Reason: "invalid format"}
		}
		if seen[cid] {
			return evidence.NewEvidenceError("total_control_spec_invalid")
		}
		seen[cid] = true
	}
	if tol, ok := strictFiniteFloat(spec["tolerance_ratio"]); !ok || tol < 0 || tol >= 1 {
		return &evidence.ContractError{Field: "total_observer_control.tolerance_ratio", Reason: "violates bounds"}
	}
	if mw, ok := strictFiniteFloat(spec["max_wall_seconds"]); !ok || mw <= 0 {
		return &evidence.ContractError{Field: "total_observer_control.max_wall_seconds", Reason: "violates exclusiveMinimum"}
	}
	if _, ok := strictPosInt(spec["max_guard_gap_ns"]); !ok {
		return &evidence.ContractError{Field: "total_observer_control.max_guard_gap_ns", Reason: "violates minimum"}
	}
	for _, h := range []string{"tool_source_sha256", "config_sha256", "bundle_sha256", "guardian_policy_sha256"} {
		if !isHex64(spec[h]) {
			return &evidence.ContractError{Field: "total_observer_control." + h, Reason: "invalid format"}
		}
	}
	if isV2 {
		if !isLabel(spec["trial_plan_path"]) {
			return &evidence.ContractError{Field: "total_observer_control.trial_plan_path", Reason: "must not be empty"}
		}
		if !isHex64(spec["trial_plan_sha256"]) {
			return &evidence.ContractError{Field: "total_observer_control.trial_plan_sha256", Reason: "invalid format"}
		}
		if !isIdentifier(spec["trial_id"]) {
			return &evidence.ContractError{Field: "total_observer_control.trial_id", Reason: "invalid format"}
		}
	}
	return nil
}
