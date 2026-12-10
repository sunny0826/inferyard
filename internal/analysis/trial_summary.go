package analysis

import "strings"

func trialCounts(requests []map[string]any) (map[string]any, int) {
	raw := map[string]int{}
	budgetExhausted := 0
	budgetExhaustedCompleted := 0
	budgetExhaustedOther := 0
	for _, r := range requests {
		st := asString(r["execution_state"])
		raw[st]++
		if isTruthy(r["budget_exhausted"]) {
			switch st {
			case "completed":
				budgetExhausted++
				budgetExhaustedCompleted++
			case "failed":
				budgetExhausted++
			default:
				budgetExhaustedOther++
			}
		}
	}
	validExecuted := raw["completed"] + raw["failed"]
	counts := map[string]any{
		"planned":                           len(requests),
		"executed":                          len(requests) - raw["not_executed"],
		"valid_executed":                    validExecuted,
		"budget_exhausted":                  budgetExhausted,
		"budget_exhausted_completed":        budgetExhaustedCompleted,
		"budget_exhausted_other_diagnostic": budgetExhaustedOther,
	}
	for _, s := range ExecutionStates {
		counts[s] = raw[s]
	}
	return counts, validExecuted
}

func scopeComplete(stopped string, validExecuted, total int, limits []string, window map[string]any) bool {
	if stopped != "plan_finished" || validExecuted != total {
		return false
	}
	for _, item := range limits {
		if strings.Contains(item, "truncated") {
			return false
		}
	}
	if window == nil {
		return true
	}
	return asBool(window["window_completed"]) && asBool(window["probe_coverage_complete"])
}

func trialComplete(run map[string]any, requests []map[string]any, scopeOK, evidenceOK bool) bool {
	if !scopeOK || !evidenceOK {
		return false
	}
	for _, r := range requests {
		qs := asString(r["quality_state"])
		if qs != "pass" && qs != "fail" && qs != "not_applicable" {
			return false
		}
	}
	return asString(run["relation"]) != "resume" && !asBool(run["diagnostic"]) && asString(run["kind"]) == "run"
}

// TrialSummary computes counts, completeness, scope_complete, and evidence_complete
// matching run_projection.trial_summary.
func TrialSummary(
	run map[string]any,
	requests []map[string]any,
	stopped string,
	limits []string,
	window map[string]any,
	duration map[string]any,
) map[string]any {
	counts, validExecuted := trialCounts(requests)
	scopeOK := scopeComplete(stopped, validExecuted, len(requests), limits, window)
	if window != nil {
		counts["planned"] = nil
		if duration == nil {
			counts["request_limit"] = nil
		} else {
			counts["request_limit"] = normalizeScalar(duration["max_requests"])
		}
	}
	evidenceOK := true
	for _, item := range limits {
		if strings.Contains(item, "truncated") || strings.Contains(item, "manifest_missing") {
			evidenceOK = false
			break
		}
	}
	complete := trialComplete(run, requests, scopeOK, evidenceOK)
	stopReason := stopped
	if stopReason == "" {
		stopReason = "run_stop_record_missing"
	}
	completeness := "incomplete"
	if complete {
		completeness = "complete"
	}
	out := map[string]any{
		"stop_reason":       stopReason,
		"counts":            counts,
		"completeness":      completeness,
		"scope_complete":    scopeOK,
		"evidence_complete": evidenceOK,
	}
	if window != nil {
		out["duration"] = window
	}
	return out
}
