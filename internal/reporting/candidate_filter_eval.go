package reporting

import (
	"strings"

	"inferyard/internal/analysis"
	"inferyard/internal/evidence"
)

var candidateSelectorKeys = []string{
	"metric_id",
	"statistic",
	"category",
	"error_category",
	"source",
	"unit",
	"definition_version",
}

var allRequestsMatchKeys = []string{
	"metric_id",
	"statistic",
	"source",
	"unit",
	"definition_version",
}

type nullableStringKey struct {
	present bool
	value   string
}

func makeNullableStringKey(v any) nullableStringKey {
	if s, ok := v.(string); ok {
		return nullableStringKey{present: true, value: s}
	}
	return nullableStringKey{}
}

func meetsThresholdFloat(val float64, constraint map[string]any) bool {
	threshold, _ := strictFiniteFloat(constraint["threshold"])
	if asString(constraint["operator"]) == "<=" {
		return val <= threshold
	}
	return val >= threshold
}

func evaluateCandidate(
	data *analysis.TrialData,
	comparison map[string]any,
	constraints []map[string]any,
) map[string]any {
	observations := asMapSlice(data.Summary["metric_observations"])
	complete := asString(data.Summary["completeness"]) == "complete"
	_, hasPerfAnalysis := comparison["performance_analysis"]
	eligibility := asMap(comparison["eligibility"])

	rows := make([]map[string]any, 0, len(constraints))
	for _, c := range constraints {
		if asString(c["aggregation"]) == "all_requests" {
			rows = append(rows, evaluateAllRequests(data, comparison, c, observations, complete))
			continue
		}
		matches := matchTrialObservations(observations, c)
		var metric map[string]any
		var value any
		if len(matches) == 1 {
			metric = matches[0]
			value = metric["value"]
		}
		metricID := asString(c["metric_id"])
		kind := "performance"
		if strings.HasPrefix(metricID, "Q") {
			kind = "quality"
		} else if strings.HasPrefix(metricID, "R") {
			kind = "completion"
		}
		perfOK := kind == "performance" && metric != nil && analysis.ContextualMetricEligible(comparison, metric, "")
		valFloat, valFinite := strictFiniteFloat(value)

		var reason any
		switch {
		case !complete:
			reason = "incomplete_trial"
		case len(matches) == 0:
			reason = "metric_missing"
		case len(matches) > 1:
			reason = "ambiguous_metric"
		case !valFinite:
			reason = "metric_value_unknown"
		case (kind == "performance" && hasPerfAnalysis && !perfOK) ||
			(metric["comparison_eligible"] != true && !perfOK):
			reason = "metric_not_comparable"
		case !asBool(eligibility[kind]):
			reason = "candidate_not_comparable_to_reference"
		}

		status := "fail"
		if reason != nil {
			status = "unknown"
		} else if meetsThresholdFloat(valFloat, c) {
			status = "pass"
		}
		rows = append(rows, map[string]any{
			"constraint": c,
			"value":      value,
			"status":     status,
			"reason":     reason,
		})
	}

	matched := len(rows) > 0
	anyFail := false
	for _, r := range rows {
		st := asString(r["status"])
		if st != "pass" {
			matched = false
		}
		if st == "fail" {
			anyFail = true
		}
	}
	overall := "unknown"
	if matched {
		overall = "pass"
	} else if anyFail {
		overall = "fail"
	}
	return map[string]any{
		"matched":     matched,
		"constraints": rows,
		"comparison":  comparison,
		"status":      overall,
	}
}

func matchTrialObservations(observations []map[string]any, c map[string]any) []map[string]any {
	matches := []map[string]any{}
	for _, m := range observations {
		if m["request_id"] != nil {
			continue
		}
		grp := asMap(m["group"])
		ok := true
		for _, k := range candidateSelectorKeys {
			var mv any
			if k == "category" || k == "error_category" {
				mv = grp[k]
			} else {
				mv = m[k]
			}
			if !evidence.ValuesEqual(mv, c[k]) {
				ok = false
				break
			}
		}
		if ok {
			matches = append(matches, m)
		}
	}
	return matches
}

func evaluateAllRequests(
	data *analysis.TrialData,
	comparison map[string]any,
	constraint map[string]any,
	observations []map[string]any,
	complete bool,
) map[string]any {
	category := constraint["category"]
	requests := make([]map[string]any, 0, len(data.Requests))
	for _, r := range data.Requests {
		if category == nil || evidence.ValuesEqual(r["category"], category) {
			requests = append(requests, r)
		}
	}

	seenReq := make(map[nullableStringKey]bool, len(requests))
	seenCase := make(map[nullableStringKey]bool, len(requests))
	unique := true
	for _, r := range requests {
		rk := makeNullableStringKey(r["request_id"])
		ck := makeNullableStringKey(r["case_id"])
		if seenReq[rk] || seenCase[ck] {
			unique = false
		}
		seenReq[rk] = true
		seenCase[ck] = true
	}

	outcomes := make([]map[string]any, 0, len(requests))
	passCnt, failCnt, unknownCnt := 0, 0, 0
	for _, req := range requests {
		matches := matchRequestObservations(observations, req, constraint)
		var metric map[string]any
		var rawVal any
		if len(matches) == 1 {
			metric = matches[0]
			rawVal = metric["value"]
		}
		valFloat, valFinite := strictFiniteFloat(rawVal)

		var reason any
		switch {
		case !complete:
			reason = "incomplete_trial"
		case !unique:
			reason = "duplicate_request_or_case_scope"
		case asString(req["execution_state"]) != "completed":
			reason = "request_not_completed"
		case metric == nil && len(matches) == 0:
			reason = "metric_missing"
		case metric == nil:
			reason = "ambiguous_metric"
		case !valFinite || metric["missing_reason"] != nil:
			reason = "metric_value_unknown"
		case !analysis.ContextualMetricEligible(comparison, metric, asString(req["case_id"])):
			reason = "metric_not_comparable"
		}

		var outVal any
		if valFinite {
			outVal = rawVal
		}
		status := "fail"
		if reason != nil {
			status = "unknown"
			unknownCnt++
		} else if meetsThresholdFloat(valFloat, constraint) {
			status = "pass"
			passCnt++
		} else {
			failCnt++
		}
		outcomes = append(outcomes, map[string]any{
			"request_id":      req["request_id"],
			"case_id":         req["case_id"],
			"category":        req["category"],
			"execution_state": req["execution_state"],
			"value":           outVal,
			"status":          status,
			"reason":          reason,
		})
	}

	known := len(outcomes) > 0 && unknownCnt == 0
	isLE := asString(constraint["operator"]) == "<="
	var aggVal any
	if known {
		bestVal := outcomes[0]["value"]
		bestF, _ := strictFiniteFloat(bestVal)
		for _, r := range outcomes[1:] {
			f, _ := strictFiniteFloat(r["value"])
			if (isLE && f > bestF) || (!isLE && f < bestF) {
				bestF = f
				bestVal = r["value"]
			}
		}
		aggVal = bestVal
	}

	aggStatus := "pass"
	if failCnt > 0 {
		aggStatus = "fail"
	} else if !known {
		aggStatus = "unknown"
	}
	var aggReason any
	if len(outcomes) == 0 {
		aggReason = "no_planned_requests_in_scope"
	} else if unknownCnt > 0 {
		aggReason = "one_or_more_requests_unknown"
	}
	opName := "min_of_request_observations"
	if isLE {
		opName = "max_of_request_observations"
	}
	return map[string]any{
		"constraint": constraint,
		"value":      aggVal,
		"status":     aggStatus,
		"reason":     aggReason,
		"aggregation": map[string]any{
			"definition":       "resource_all_requests.v1",
			"operation":        opName,
			"planned_requests": len(requests),
			"counts":           map[string]any{"pass": passCnt, "fail": failCnt, "unknown": unknownCnt},
			"requests":         outcomes,
			"scope":            "selected_category_or_all_categories_qualified_observed_windows_only",
			"limitations": []string{
				"no_sum_of_partial_cpu_or_host_swap_windows",
				"not_continuous_resource_bound",
				"no_missing_request_exclusion",
			},
		},
	}
}

func matchRequestObservations(
	observations []map[string]any,
	req, constraint map[string]any,
) []map[string]any {
	reqID := req["request_id"]
	if reqID == nil {
		return nil
	}
	matches := []map[string]any{}
	for _, m := range observations {
		if !evidence.ValuesEqual(m["request_id"], reqID) {
			continue
		}
		grp := asMap(m["group"])
		if !evidence.ValuesEqual(grp["category"], req["category"]) || grp["error_category"] != nil {
			continue
		}
		ok := true
		for _, k := range allRequestsMatchKeys {
			if !evidence.ValuesEqual(m[k], constraint[k]) {
				ok = false
				break
			}
		}
		if ok {
			matches = append(matches, m)
		}
	}
	return matches
}

func candidateDocument(
	spec map[string]any,
	referenceRef map[string]any,
	candidates []map[string]any,
) map[string]any {
	resourceScope := false
	for _, c := range asMapSlice(spec["constraints"]) {
		if asString(c["aggregation"]) == "all_requests" {
			resourceScope = true
			break
		}
	}
	matchedRunIDs := []any{}
	for _, r := range candidates {
		if asBool(r["matched"]) {
			matchedRunIDs = append(matchedRunIDs, asMap(r["source"])["run_id"])
		}
	}
	limitations := []string{
		"measured_candidates_only",
		"no_automatic_ranking_or_recommendation",
		"thresholds_are_user_criteria_not_pre_registered_acceptance",
	}
	if resourceScope {
		limitations = append(
			limitations,
			"all_request_resource_constraints_apply_only_to_qualified_observed_windows_not_continuous_limits",
		)
	}
	return map[string]any{
		"schema_version":  analysis.SchemaVersion,
		"format_version":  1,
		"spec":            spec,
		"reference":       referenceRef,
		"candidates":      candidates,
		"matched_run_ids": matchedRunIDs,
		"limitations":     limitations,
	}
}
