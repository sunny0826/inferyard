package reporting

import (
	"math"

	"inferyard/internal/analysis"
	"inferyard/internal/evidence"
)

var (
	totalControlOrder    = []string{"off", "on", "on", "off"}
	totalControlCoverage = []string{
		"setup", "safety", "boundary", "periodic", "json_validation",
		"append", "snapshot", "flush", "fsync", "seal", "close",
	}
	totalControlV1Keys = map[string]bool{
		"schema_version": true, "definition": true, "case_ids": true,
		"tolerance_ratio": true, "max_wall_seconds": true, "max_guard_gap_ns": true,
		"tool_source_sha256": true, "config_sha256": true, "bundle_sha256": true,
		"guardian_policy_sha256": true,
	}
	totalControlV2Extra = []string{"trial_plan_path", "trial_plan_sha256", "trial_id"}
	liveLinuxGuardKeys  = []string{"platform", "kernel", "cpu_model", "ac_online", "governor", "epp"}
)

func validateTotalControlSpec(spec map[string]any) ([]string, bool, error) {
	if spec == nil {
		return nil, false, &evidence.ContractError{Field: "total_observer_control", Reason: "invalid type or non-finite number"}
	}
	isV2 := spec["definition"] == "total_observer_control.v2"
	expectedKeys := make(map[string]bool, len(totalControlV1Keys)+len(totalControlV2Extra))
	for k := range totalControlV1Keys {
		expectedKeys[k] = true
	}
	if isV2 {
		for _, k := range totalControlV2Extra {
			expectedKeys[k] = true
		}
	}
	for k := range expectedKeys {
		if _, ok := spec[k]; !ok {
			return nil, false, &evidence.ContractError{Field: "total_observer_control." + k, Reason: "required field missing"}
		}
	}
	for k := range spec {
		if !expectedKeys[k] {
			return nil, false, &evidence.ContractError{Field: "total_observer_control." + k, Reason: "unknown field"}
		}
	}
	if sv, ok := strictInt(spec["schema_version"]); !ok || sv != evidence.SchemaVersion {
		return nil, false, &evidence.ContractError{Field: "total_observer_control.schema_version", Reason: "must equal the fixed contract value"}
	}
	if !isV2 && spec["definition"] != "total_observer_control.v1" {
		return nil, false, &evidence.ContractError{Field: "total_observer_control.definition", Reason: "unsupported enum value"}
	}
	caseIDs, okCases := toStringSlice(spec["case_ids"])
	if !okCases || len(caseIDs) == 0 {
		return nil, false, &evidence.ContractError{Field: "total_observer_control.case_ids", Reason: "too few items"}
	}
	for _, cid := range caseIDs {
		if !isExtIdentifier(cid) {
			return nil, false, &evidence.ContractError{Field: "total_observer_control.case_ids", Reason: "invalid format"}
		}
	}
	tol, okTol := strictFiniteFloat(spec["tolerance_ratio"])
	if !okTol || tol < 0 || tol >= 1 {
		return nil, false, &evidence.ContractError{Field: "total_observer_control.tolerance_ratio", Reason: "violates bounds"}
	}
	if mw, okMW := strictFiniteFloat(spec["max_wall_seconds"]); !okMW || mw <= 0 {
		return nil, false, &evidence.ContractError{Field: "total_observer_control.max_wall_seconds", Reason: "violates exclusiveMinimum"}
	}
	if _, okGap := strictPosInt(spec["max_guard_gap_ns"]); !okGap {
		return nil, false, &evidence.ContractError{Field: "total_observer_control.max_guard_gap_ns", Reason: "violates minimum"}
	}
	for _, h := range []string{"tool_source_sha256", "config_sha256", "bundle_sha256", "guardian_policy_sha256"} {
		if !isExtHex64(spec[h]) {
			return nil, false, &evidence.ContractError{Field: "total_observer_control." + h, Reason: "invalid format"}
		}
	}
	if isV2 {
		if !isExtLabel(spec["trial_plan_path"]) {
			return nil, false, &evidence.ContractError{Field: "total_observer_control.trial_plan_path", Reason: "must not be empty"}
		}
		if !isExtHex64(spec["trial_plan_sha256"]) {
			return nil, false, &evidence.ContractError{Field: "total_observer_control.trial_plan_sha256", Reason: "invalid format"}
		}
		if !isExtIdentifier(spec["trial_id"]) {
			return nil, false, &evidence.ContractError{Field: "total_observer_control.trial_id", Reason: "invalid format"}
		}
	}
	seen := make(map[string]bool, len(caseIDs))
	for _, cid := range caseIDs {
		if seen[cid] {
			return nil, false, evidence.NewEvidenceError("total_control_spec_invalid")
		}
		seen[cid] = true
	}
	return caseIDs, isV2, nil
}

func expectedTotalCoverage(isV2 bool) []string {
	out := append([]string(nil), totalControlCoverage...)
	if isV2 {
		out = append(out, "offline_reconstruction")
	}
	return out
}

func liveGuardEnvValid(env any) bool {
	m, ok := env.(map[string]any)
	if !ok || m == nil {
		return false
	}
	if m["platform"] == "Darwin" {
		for _, f := range analysis.MacOSFields {
			if _, exists := m[f]; !exists {
				return false
			}
		}
		return analysis.ValidPowerPolicy(m["macos_power_policy"])
	}
	for _, f := range liveLinuxGuardKeys {
		if _, exists := m[f]; !exists {
			return false
		}
	}
	return true
}

// AssessTotalObserverControl validates and reduces total_observer_control.v1 and .v2 packets,
// matching cli/src/inferyard/extensions/total_observer_control.py:assess_total.
func AssessTotalObserverControl(
	spec map[string]any,
	arms []map[string]any,
	guard map[string]any,
	evidenceKind string,
) (map[string]any, error) {
	caseIDs, isV2, err := validateTotalControlSpec(spec)
	if err != nil {
		return nil, err
	}
	if evidenceKind != "fixture" && evidenceKind != "live" {
		return nil, evidence.NewEvidenceError("total_control_kind_invalid")
	}
	if len(arms) != 4 {
		return nil, evidence.NewEvidenceError("total_control_four_abba_arms_required")
	}
	for i, mode := range totalControlOrder {
		if arms[i] == nil || arms[i]["mode"] != mode {
			return nil, evidence.NewEvidenceError("total_control_four_abba_arms_required")
		}
	}
	protocolHash, err := canonicalDigest(spec)
	if err != nil {
		return nil, evidence.NewEvidenceError("total_control_spec_invalid")
	}
	if guard == nil {
		guard = map[string]any{}
	}
	if guard["policy_sha256"] != spec["guardian_policy_sha256"] {
		return nil, evidence.NewEvidenceError("total_control_guard_policy_mismatch")
	}

	reasons := map[string]struct{}{}
	maxGuardGap, _ := strictPosInt(spec["max_guard_gap_ns"])
	var samples []map[string]any
	if rawSamples, exists := guard["samples"]; exists {
		var okS bool
		samples, okS = strictMapSlice(rawSamples)
		if !okS {
			return nil, evidence.NewEvidenceError("total_control_guard_clock_invalid")
		}
	}
	if len(samples) < 2 {
		reasons["independent_guard_samples_missing"] = struct{}{}
	}
	var prevTS int64
	hasPrev := false
	envs := make([]any, 0, len(samples))
	for _, s := range samples {
		ts, okTS := strictNonNegInt(s["monotonic_ns"])
		if !okTS || (hasPrev && ts <= prevTS) {
			return nil, evidence.NewEvidenceError("total_control_guard_clock_invalid")
		}
		if hasPrev && ts-prevTS > maxGuardGap {
			reasons["independent_guard_gap"] = struct{}{}
		}
		prevTS, hasPrev = ts, true
		if s["safe"] != true {
			reasons["independent_guard_safety_not_verified"] = struct{}{}
		}
		envs = append(envs, s["environment_identity"])
	}
	envUnknown := len(envs) == 0
	for _, e := range envs {
		em, ok := e.(map[string]any)
		if !ok || len(em) == 0 {
			envUnknown = true
			break
		}
		for _, v := range em {
			if v == nil {
				envUnknown = true
				break
			}
		}
		if envUnknown {
			break
		}
	}
	if envUnknown {
		reasons["independent_guard_environment_unknown"] = struct{}{}
	} else {
		for _, e := range envs[1:] {
			if !evidence.ValuesEqual(e, envs[0]) {
				reasons["independent_guard_environment_changed"] = struct{}{}
				break
			}
		}
	}
	if evidenceKind == "live" {
		for _, e := range envs {
			if !liveGuardEnvValid(e) {
				reasons["independent_guard_environment_unknown"] = struct{}{}
				break
			}
		}
		policy := asMap(guard["policy"])
		polDig, pErr := canonicalDigest(policy)
		if policy == nil || pErr != nil || polDig != spec["guardian_policy_sha256"] {
			reasons["independent_guard_policy_not_authenticated"] = struct{}{}
		}
		if _, okT := strictPosInt(guard["process_start_ticks"]); !okT {
			reasons["independent_guard_process_identity_missing"] = struct{}{}
		}
	}

	coverage := expectedTotalCoverage(isV2)
	var firstSampleNS, lastSampleNS int64
	if len(samples) > 0 {
		firstSampleNS, _ = strictNonNegInt(samples[0]["monotonic_ns"])
		lastSampleNS, _ = strictNonNegInt(samples[len(samples)-1]["monotonic_ns"])
	}
	guardPID, guardPIDOK := strictInt(guard["pid"])
	armBegins := make([]int64, 4)
	armEnds := make([]int64, 4)
	armRows := make([][]map[string]any, 4)

	for idx, mode := range totalControlOrder {
		arm := arms[idx]
		for _, k := range []string{"tool_source_sha256", "config_sha256", "bundle_sha256"} {
			if arm[k] != spec[k] {
				return nil, evidence.NewEvidenceError("total_control_arm_identity_mismatch")
			}
		}
		if arm["protocol_sha256"] != protocolHash {
			return nil, evidence.NewEvidenceError("total_control_arm_identity_mismatch")
		}
		start, okS := strictInt(arm["begin_ns"])
		end, okE := strictInt(arm["after_close_ns"])
		if !okS || !okE || end <= start {
			return nil, evidence.NewEvidenceError("total_control_arm_window_invalid")
		}
		armBegins[idx], armEnds[idx] = start, end
		rows := []map[string]any{}
		if rawRows, exists := arm["requests"]; exists {
			var okR bool
			rows, okR = strictMapSlice(rawRows)
			if !okR {
				return nil, evidence.NewEvidenceError("total_control_case_order_mismatch")
			}
		}
		if len(rows) != len(caseIDs) {
			return nil, evidence.NewEvidenceError("total_control_case_order_mismatch")
		}
		for i, r := range rows {
			if !evidence.ValuesEqual(r["case_id"], caseIDs[i]) {
				return nil, evidence.NewEvidenceError("total_control_case_order_mismatch")
			}
		}
		armRows[idx] = rows
		if !evidence.ValuesEqual(arm["clock_id"], guard["clock_id"]) || !isTruthyVal(guard["clock_id"]) {
			reasons["independent_guard_clock_not_bound"] = struct{}{}
		}
		clientPID, clientPIDOK := strictInt(arm["client_pid"])
		if !guardPIDOK || !clientPIDOK || guardPID == clientPID {
			reasons["guard_not_independent_process"] = struct{}{}
		}
		wantCov := []string{}
		if mode == "on" {
			wantCov = coverage
		}
		if !evidence.ValuesEqual(arm["coverage"], wantCov) {
			reasons["total_observer_coverage_incomplete"] = struct{}{}
		}
		if isV2 && (arm["measurement_path"] != "run_trial.v1" || arm["trial_plan_sha256"] != spec["trial_plan_sha256"]) {
			reasons["total_control_formal_trial_path_not_bound"] = struct{}{}
		}
		if len(samples) == 0 || firstSampleNS > start || lastSampleNS < end {
			reasons["independent_guard_does_not_cover_full_arm"] = struct{}{}
		}
		if !isTruthyVal(arm["finalized"]) {
			reasons["total_control_arm_not_finalized"] = struct{}{}
		}
		var durSum int64
		for _, r := range rows {
			dur, okD := strictInt(r["duration_ns"])
			if r["state"] != "completed" || !okD || dur <= 0 || !isTruthyVal(r["output_sha256"]) {
				reasons["total_control_requests_incomplete"] = struct{}{}
			}
			if okD {
				durSum += dur
			}
		}
		if len(rows) > 0 && durSum > end-start {
			return nil, evidence.NewEvidenceError("total_control_request_duration_outside_arm")
		}
	}
	for i := 0; i+1 < 4; i++ {
		if armEnds[i] > armBegins[i+1] {
			return nil, evidence.NewEvidenceError("total_control_arm_overlap")
		}
	}
	maxWall, _ := strictFiniteFloat(spec["max_wall_seconds"])
	if float64(armEnds[3]-armBegins[0])/1e9 > maxWall {
		reasons["total_control_frozen_wall_budget_exceeded"] = struct{}{}
	}
	for i := range caseIDs {
		refOut := armRows[0][i]["output_sha256"]
		for a := 1; a < 4; a++ {
			if !evidence.ValuesEqual(armRows[a][i]["output_sha256"], refOut) {
				reasons["total_control_output_work_differs"] = struct{}{}
				break
			}
		}
	}

	pairs := []map[string]any{}
	if len(reasons) == 0 {
		for _, pairIdx := range [][2]int{{0, 1}, {3, 2}} {
			off, on := pairIdx[0], pairIdx[1]
			reqChanges := make([]float64, len(caseIDs))
			for i := range caseIDs {
				pDur, _ := strictInt(armRows[off][i]["duration_ns"])
				qDur, _ := strictInt(armRows[on][i]["duration_ns"])
				reqChanges[i] = float64(qDur-pDur) / float64(pDur)
			}
			fullA := armEnds[off] - armBegins[off]
			fullB := armEnds[on] - armBegins[on]
			pairs = append(pairs, map[string]any{
				"off_arm":                     off + 1,
				"on_arm":                      on + 1,
				"request_median_change_ratio": extFloatMedian(reqChanges),
				"full_lifecycle_change_ratio": float64(fullB-fullA) / float64(fullA),
			})
		}
	}
	tolFloat, _ := strictFiniteFloat(spec["tolerance_ratio"])
	within := len(pairs) > 0
	for _, p := range pairs {
		rm, _ := strictFiniteFloat(p["request_median_change_ratio"])
		fm, _ := strictFiniteFloat(p["full_lifecycle_change_ratio"])
		if math.Abs(rm) > tolFloat || math.Abs(fm) > tolFloat {
			within = false
			break
		}
	}
	sortedReasons := sortedSetKeys(reasons)
	return map[string]any{
		"definition":         spec["definition"],
		"evidence_kind":      evidenceKind,
		"valid_control":      len(sortedReasons) == 0,
		"within_tolerance":   within,
		"pairs":              pairs,
		"reasons":            sortedReasons,
		"hardware_qualified": evidenceKind == "live" && len(sortedReasons) == 0 && within,
		"tolerance_ratio":    spec["tolerance_ratio"],
		"limitations": []string{
			"shared_independent_guard_cost_is_common_not_estimated",
			"declared_cases_and_machine_only",
			"not_population_confidence",
			"direct_method_fraction_is_not_causal_slowdown",
		},
	}, nil
}
