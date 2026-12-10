package analysis

import (
	"slices"
	"strings"
)

type perfMetricKey struct {
	code      string
	statistic string
	category  any
	caseID    any
	source    any
	sortKey   string
}

func indexPerfMetrics(td *TrialData) (map[string][]map[string]any, map[string]perfMetricKey) {
	reqByID := map[string]map[string]any{}
	for _, r := range td.Requests {
		if rid, ok := r["request_id"].(string); ok {
			reqByID[rid] = r
		}
	}
	indexed := map[string][]map[string]any{}
	keys := map[string]perfMetricKey{}
	for _, m := range asMapSlice(td.Summary["metric_observations"]) {
		code := asString(m["metric_id"])
		if !strings.HasPrefix(code, "L") && !strings.HasPrefix(code, "C") {
			continue
		}
		var caseVal any
		if isTruthy(m["request_id"]) {
			if req, ok := reqByID[asString(m["request_id"])]; ok {
				caseVal = req["case_id"]
			}
		}
		stat, cat, src := asString(m["statistic"]), asMap(m["group"])["category"], m["source"]
		sk := pythonTupleRepr(code, stat, cat, caseVal, src)
		indexed[sk] = append(indexed[sk], m)
		keys[sk] = perfMetricKey{
			code: code, statistic: stat, category: cat, caseID: caseVal, source: src, sortKey: sk,
		}
	}
	return indexed, keys
}

func perfCohort(td *TrialData, category, caseVal any, exactCase bool) []map[string]any {
	out := make([]map[string]any, 0)
	for _, r := range td.Requests {
		if !deepEqualJSON(r["category"], category) {
			continue
		}
		if exactCase {
			if !deepEqualJSON(r["case_id"], caseVal) {
				continue
			}
		} else if caseVal != nil && !deepEqualJSON(r["case_id"], caseVal) {
			continue
		}
		out = append(out, r)
	}
	return out
}

func perfRow(key perfMetricKey, a, b map[string]any, allowed bool, reasons []string, extra map[string]any) map[string]any {
	var unit, leftVal, rightVal, diff any
	if a != nil {
		unit = a["unit"]
		if IsFinite(a["value"]) {
			leftVal = a["value"]
		}
	} else if b != nil {
		unit = b["unit"]
	}
	if b != nil && IsFinite(b["value"]) {
		rightVal = b["value"]
	}
	if allowed {
		diff = subScalar(b["value"], a["value"])
	}
	leftLimits, rightLimits := []any{}, []any{}
	if a != nil {
		if s, ok := toAnySlice(a["limitations"]); ok {
			leftLimits = s
		}
	}
	if b != nil {
		if s, ok := toAnySlice(b["limitations"]); ok {
			rightLimits = s
		}
	}
	if reasons == nil {
		reasons = []string{}
	}
	row := map[string]any{
		"metric_id": key.code, "statistic": key.statistic, "category": key.category,
		"case_id": key.caseID, "source": key.source, "unit": unit,
		"left": leftVal, "right": rightVal, "difference": diff, "eligible": allowed,
		"reasons": reasons, "left_limits": leftLimits, "right_limits": rightLimits,
	}
	for k, v := range extra {
		row[k] = v
	}
	return row
}

func perfPrerequisites(left, right *TrialData, comparison map[string]any, perfEvidence []map[string]any) map[string]struct{} {
	reasonSet := map[string]struct{}{}
	for _, b := range stringSlice(comparison["blockers"]) {
		reasonSet[b] = struct{}{}
	}
	for _, c := range asMapSlice(comparison["conditions"]) {
		st := asString(c["status"])
		if asString(c["impact"]) == "performance" && st != "same" && st != "allowed_difference" {
			reasonSet[asString(c["field"])+":"+st] = struct{}{}
		}
	}
	sides := [2]struct {
		name string
		td   *TrialData
		ev   map[string]any
	}{{"left", left, perfEvidence[0]}, {"right", right, perfEvidence[1]}}
	for _, s := range sides {
		if !deepEqualJSON(s.ev["target_run_id"], s.td.Run["run_id"]) {
			reasonSet[s.name+":overhead_target_binding_mismatch"] = struct{}{}
		}
		if s.ev["eligible"] != true {
			reasonSet[s.name+":overhead_evidence_not_qualified"] = struct{}{}
			for _, r := range stringSlice(s.ev["reasons"]) {
				reasonSet[s.name+":"+r] = struct{}{}
			}
		}
		if asMap(s.ev["total_observer_binding"])["eligible"] != true {
			reasonSet[s.name+":formal_trial_total_observer_not_qualified"] = struct{}{}
		}
		envQual := asMap(asMap(s.td.Summary["measurement_context"])["environment_qualification"])
		if !isTruthy(envQual["eligible"]) {
			reasonSet[s.name+":environment_not_qualified"] = struct{}{}
		}
		if w, ok := trialWorkload(s.td); !ok || asString(asMap(w["protocol"])["kind"]) != "fixed" {
			reasonSet[s.name+":duration_cohort_comparison_pending"] = struct{}{}
		}
	}
	for _, f := range EnvironmentFields([]map[string]any{left.EnvironmentStart, right.EnvironmentStart}, true) {
		a, b := left.EnvironmentStart[f], right.EnvironmentStart[f]
		if a == nil || b == nil || !deepEqualJSON(a, b) {
			reasonSet["pair_environment_unknown_or_different:"+f] = struct{}{}
		}
	}
	return reasonSet
}

func checkSideMetrics(
	localSet map[string]struct{},
	dataPair [2]*TrialData,
	metricsPair [2]map[string]any,
	key perfMetricKey,
	resourceMode, blockGapMode bool,
	resWindows []map[string]any,
) {
	code := key.code
	for i := range 2 {
		metric := metricsPair[i]
		if metric == nil {
			continue
		}
		if !IsFinite(metric["value"]) || metric["missing_reason"] != nil {
			localSet["metric_missing_or_nonfinite"] = struct{}{}
		}
		lims := stringSlice(metric["limitations"])
		if slices.Contains(lims, "incomplete_trial_subset_only") || slices.Contains(lims, "frozen_definition_differs_from_reducer") {
			localSet["metric_definition_or_completeness_limited"] = struct{}{}
		}
		if !isTruthy(metric["comparison_eligible"]) && !slices.Contains(lims, "performance_comparison_gate_pending") {
			localSet["metric_not_locally_eligible"] = struct{}{}
		}
		cohort := perfCohort(dataPair[i], key.category, key.caseID, false)
		isRes := strings.HasPrefix(code, "C") && resourceMode
		var expectedCount any = len(cohort)
		if isRes {
			if len(resWindows) == 2 {
				expectedCount = resWindows[i]["samples"]
			} else {
				expectedCount = nil
			}
		}
		if code == "L05" && blockGapMode {
			if len(cohort) == 1 {
				expectedCount = blockGapProjection(cohort[0])["gap_count"]
			} else {
				expectedCount = nil
			}
		}
		incomplete := len(cohort) == 0 || !deepEqualJSON(metric["sample_count"], expectedCount)
		if !incomplete {
			for _, r := range cohort {
				if asString(r["execution_state"]) != "completed" {
					incomplete = true
					break
				}
			}
		}
		if !incomplete && !isRes && !deepEqualJSON(mapGetDefault(metric, "excluded", 0), 0) {
			incomplete = true
		}
		if incomplete {
			localSet["metric_cohort_incomplete"] = struct{}{}
		}
		if code == "L04" {
			for _, r := range cohort {
				if asString(r["token_source"]) != "endpoint.usage" || asString(r["token_scope"]) != "completion_tokens" {
					localSet["output_token_scope_mismatch"] = struct{}{}
					break
				}
			}
		}
	}
}
