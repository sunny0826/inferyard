package reporting

import (
	"math"
	"sort"

	"inferyard/internal/evidence"
)

// OverheadRequestProjection projects a trial request row for ABBA overhead evaluation,
// matching cli/src/inferyard/runtime/overhead_runner.py:request_projection.
func OverheadRequestProjection(row map[string]any, firstEvents, engineRates, blockGaps bool) map[string]any {
	var durationNS any
	leftRaw, rightRaw := row["t_send_ns"], row["t_terminal_ns"]
	if leftRaw != nil && rightRaw != nil {
		if l, okL := strictInt(leftRaw); okL {
			if r, okR := strictInt(rightRaw); okR {
				durationNS = r - l
			}
		} else if lf, okL := strictFiniteFloat(leftRaw); okL {
			if rf, okR := strictFiniteFloat(rightRaw); okR {
				durationNS = rf - lf
			}
		}
	}
	payload := map[string]any{
		"content":           row["content"],
		"reasoning":         row["reasoning"],
		"completion_tokens": row["completion_tokens"],
		"token_source":      row["token_source"],
		"token_scope":       row["token_scope"],
	}
	_, tokOK := strictNonNegInt(row["completion_tokens"])
	known := tokOK && isTruthyVal(row["token_source"]) && isTruthyVal(row["token_scope"])
	var outputIdentity any
	if known {
		if dig, err := canonicalDigest(payload); err == nil {
			outputIdentity = dig
		}
	}
	res := map[string]any{
		"case_id":         row["case_id"],
		"execution_state": row["execution_state"],
		"duration_ns":     durationNS,
		"output_identity": outputIdentity,
	}
	if firstEvents {
		res["first_event_ns"] = firstEventProjection(row)
	}
	if engineRates {
		res["engine_rates"] = engineRateProjection(row)
	}
	if blockGaps {
		res["block_gaps"] = blockGapProjection(row)
	}
	return res
}

func abbaPairMetrics[T any](
	arms [][]T,
	diffFn func(a, b T) float64,
	changesKey, medianKey string,
) ([]map[string]any, float64) {
	pairs := make([]map[string]any, 0, 2)
	worst := 0.0
	hasWorst := false
	for _, pairIdx := range [][2]int{{0, 1}, {3, 2}} {
		off, on := pairIdx[0], pairIdx[1]
		changes := make([]float64, len(arms[off]))
		for i := range arms[off] {
			changes[i] = diffFn(arms[off][i], arms[on][i])
		}
		med := extFloatMedian(changes)
		pairs = append(pairs, map[string]any{
			"off_run":  off + 1,
			"on_run":   on + 1,
			changesKey: floatsToAny(changes),
			medianKey:  med,
		})
		if absMed := math.Abs(med); !hasWorst || absMed > worst {
			worst, hasWorst = absMed, true
		}
	}
	return pairs, worst
}

// AssessOverhead evaluates four ABBA trials against a frozen overhead protocol,
// matching cli/src/inferyard/runtime/overhead_binding.py:assess_overhead.
func AssessOverhead(protocol map[string]any, trials []map[string]any) (map[string]any, error) {
	if err := ValidateOverheadProtocol(protocol); err != nil {
		return nil, err
	}
	lims := []string{
		"four_runs_not_population_confidence",
		"declared_workload_and_interval_only",
		"environment_comparability_is_a_separate_gate",
	}
	result := map[string]any{
		"protocol_sha256": protocol["protocol_sha256"],
		"status":          "incomplete",
		"passed":          false,
		"pairs":           []map[string]any{},
		"reasons":         []string{},
		"tolerance_ratio": protocol["tolerance_ratio"],
		"limitations":     lims,
	}
	switch protocol["kind"] {
	case "collector_overhead_abba.v2":
		result["measurement_scope"] = protocol["scope"]
		result["limitations"] = append(lims, "common_environment_observer_perturbation_not_measured")
	case "collector_overhead_abba.v3":
		result["measurement_scope"] = protocol["scope"]
		result["limitations"] = append(lims,
			"outside_request_guards_can_affect_cache_and_spacing",
			"baseline_environment_is_bracketed_not_continuously_observed",
			"outside_request_guard_cost_not_part_of_latency_perturbation",
		)
	}
	if len(trials) != 4 {
		result["reasons"] = []string{"four_completed_runs_required"}
		return result, nil
	}

	caseIDs, _ := toStringSlice(protocol["case_ids"])
	reasonSet := map[string]struct{}{}
	armReqs := make([][]map[string]any, 4)
	for i, mode := range OverheadOrder {
		t := trials[i]
		if t == nil || t["mode"] != mode || t["protocol_sha256"] != protocol["protocol_sha256"] {
			return nil, evidence.NewEvidenceError("overhead_trial_binding_mismatch")
		}
		if t["completed"] != true {
			reasonSet["overhead_run_not_finalized"] = struct{}{}
		}
		rows := asMapSlice(t["requests"])
		armReqs[i] = rows
		if len(rows) != len(caseIDs) {
			reasonSet["overhead_case_order_mismatch"] = struct{}{}
		} else {
			for ci, r := range rows {
				if !evidence.ValuesEqual(r["case_id"], caseIDs[ci]) {
					reasonSet["overhead_case_order_mismatch"] = struct{}{}
					break
				}
			}
		}
		for _, r := range rows {
			dur, okD := strictPosInt(r["duration_ns"])
			if r["execution_state"] != "completed" || !okD || dur <= 0 || !isTruthyVal(r["output_identity"]) {
				reasonSet["overhead_request_invalid_or_incomplete"] = struct{}{}
			}
		}
	}
	if len(reasonSet) > 0 {
		result["reasons"] = sortedSetKeys(reasonSet)
		return result, nil
	}
	for ci := range caseIDs {
		refOut := armReqs[0][ci]["output_identity"]
		for a := 1; a < 4; a++ {
			if !evidence.ValuesEqual(armReqs[a][ci]["output_identity"], refOut) {
				result["reasons"] = []string{"output_work_differs"}
				return result, nil
			}
		}
	}

	armsDur := make([][]int64, 4)
	for a := 0; a < 4; a++ {
		durs := make([]int64, len(caseIDs))
		for ci := range caseIDs {
			durs[ci], _ = strictInt(armReqs[a][ci]["duration_ns"])
		}
		armsDur[a] = durs
	}
	pairs, worst := abbaPairMetrics(armsDur, func(a, b int64) float64 {
		return float64(b-a) / float64(a)
	}, "case_relative_latency_changes", "median_relative_latency_change")
	tolFloat, _ := strictFiniteFloat(protocol["tolerance_ratio"])
	passed := worst <= tolFloat
	result["pairs"] = pairs
	result["status"] = "evaluated"
	result["passed"] = passed
	result["max_absolute_pair_median_change"] = worst
	if !passed {
		result["reasons"] = []string{"collector_perturbation_exceeds_frozen_tolerance"}
	}
	if _, ok := protocol["first_event_contract"]; ok {
		result["first_event_assessments"] = assessFirstEvent(protocol, trials)
	}
	if _, ok := protocol["engine_rate_contract"]; ok {
		result["engine_rate_assessments"] = assessEngineRates(protocol, trials)
	}
	if _, ok := protocol["block_gap_contract"]; ok {
		result["block_gap_assessments"] = assessBlockGaps(protocol, trials)
	}
	return result, nil
}

// OverheadCheckExitCode computes the CLI exit code (0 vs 3) for an overhead assessment result,
// matching cli/src/inferyard/application/overhead.py:47-57.
func OverheadCheckExitCode(result map[string]any) int {
	code := 3
	if ec, ok := strictInt(result["execution_exit_code"]); ok && ec != 0 {
		code = int(ec)
	} else if asBool(result["passed"]) {
		code = 0
	}
	if tb := asMap(result["target_binding"]); tb != nil && !asBool(tb["applicable"]) {
		code = 3
	}
	if eb := asMap(result["environment_binding"]); eb != nil && !asBool(eb["eligible"]) {
		code = 3
	}
	for _, key := range []string{"first_event_assessments", "engine_rate_assessments", "block_gap_assessments"} {
		if m := asMap(result[key]); m != nil {
			keys := make([]string, 0, len(m))
			for k := range m {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			for _, k := range keys {
				if item := asMap(m[k]); item != nil && !asBool(item["passed"]) {
					code = 3
				}
			}
		}
	}
	return code
}
