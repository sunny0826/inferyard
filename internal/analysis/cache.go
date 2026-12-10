package analysis

import (
	"math"

	"inferyard/internal/contracts/timing"
)

// CacheLimitations lists standard limitations attached to observed_prefix_reuse_sequence.v1.
var CacheLimitations = []string{
	"includes_probe_and_warmup_history_not_independent_cases",
	"no_os_cache_or_causal_speedup_claim",
	"counts_are_engine_reported_not_retokenized_text",
}

// RequestCacheValue mirrors inferyard.contracts.engine_profiles.request_value.
func RequestCacheValue(config map[string]any, _ string, ordinal int) bool {
	return asString(asMap(config["conditions"])["cache_policy"]) == "enabled" && ordinal != 1
}

// ObserveCache evaluates prefix-cache reuse counters for one request's engine_timings events.
func ObserveCache(records []map[string]any, state string, buildVerified, requested bool) map[string]any {
	final := make([]map[string]any, 0, len(records))
	for _, r := range records {
		if b, ok := r["final"].(bool); ok && b {
			final = append(final, r)
		}
	}
	var rec map[string]any
	if len(final) == 1 {
		rec = final[0]
	}

	reason := ""
	switch {
	case state != "completed":
		reason = "request_not_completed"
	case !buildVerified:
		reason = "engine_build_unverified"
	case len(final) == 0:
		reason = "final_engine_timings_missing"
	case len(final) != 1:
		reason = "ambiguous_engine_timings"
	case asString(rec["definition"]) != timing.Definition:
		reason = "engine_timing_definition_unknown"
	case isTruthy(rec["missing_reason"]):
		reason = asString(rec["missing_reason"])
	case !isStrictFalse(rec["speculative"]):
		reason = "speculative_timing_scope_unverified"
	case !IsNonNegInt(rec["cache_n"], math.MaxInt64) || !IsNonNegInt(rec["prompt_n"], math.MaxInt64):
		reason = "invalid_engine_counts"
	}

	var cached, processed, reuseObserved, policyConsistent any
	if reason == "" {
		c, _ := strictInt(rec["cache_n"])
		p, _ := strictInt(rec["prompt_n"])
		cached = c
		processed = p
		reuseObserved = c > 0
		policyConsistent = requested || c == 0
	}
	return map[string]any{
		"requested_reuse":         requested,
		"cached_prompt_tokens":    cached,
		"processed_prompt_tokens": processed,
		"reuse_observed":          reuseObserved,
		"policy_consistent":       policyConsistent,
		"missing_reason":          strOrNil(reason),
		"source":                  timing.Definition,
	}
}

func isStrictFalse(v any) bool {
	b, ok := v.(bool)
	return ok && !b
}

// CacheSeries builds the observed_prefix_reuse_sequence.v1 summary matching cache_observations.cache_series.
func CacheSeries(events []map[string]any, config map[string]any, requests []map[string]any, buildVerified bool) map[string]any {
	starts := make([]map[string]any, 0)
	ends := map[string]map[string]any{}
	timingsByReq := map[string][]map[string]any{}
	for _, ev := range events {
		switch asString(ev["event_type"]) {
		case "request_started":
			starts = append(starts, ev)
		case "request_finished":
			ends[asString(ev["request_id"])] = asMap(ev["data"])
		case "engine_timings":
			reqID := asString(ev["request_id"])
			timingsByReq[reqID] = append(timingsByReq[reqID], asMap(ev["data"]))
		}
	}

	rows := make([]map[string]any, 0, len(starts)+len(requests))
	for i, ev := range starts {
		ordinal := i + 1
		reqID := asString(ev["request_id"])
		state := "unfinished"
		if endData, ok := ends[reqID]; ok && endData["execution_state"] != nil {
			state = asString(endData["execution_state"])
		}
		obs := ObserveCache(timingsByReq[reqID], state, buildVerified, RequestCacheValue(config, asString(ev["phase"]), ordinal))
		row := map[string]any{
			"ordinal":         ordinal,
			"request_id":      ev["request_id"],
			"phase":           ev["phase"],
			"case_id":         asMap(ev["data"])["case_id"],
			"execution_state": state,
		}
		for k, v := range obs {
			row[k] = v
		}
		rows = append(rows, row)
	}

	enabled := asString(asMap(config["conditions"])["cache_policy"]) == "enabled"
	for _, req := range requests {
		if asString(req["execution_state"]) != "not_executed" {
			continue
		}
		obs := ObserveCache(nil, "not_executed", buildVerified, enabled)
		row := map[string]any{
			"ordinal":         nil,
			"request_id":      req["request_id"],
			"phase":           "formal",
			"case_id":         req["case_id"],
			"execution_state": "not_executed",
		}
		for k, v := range obs {
			row[k] = v
		}
		rows = append(rows, row)
	}

	knownCount := 0
	anyInconsistent := false
	for _, r := range rows {
		if r["missing_reason"] == nil {
			knownCount++
		}
		if b, ok := r["policy_consistent"].(bool); ok && !b {
			anyInconsistent = true
		}
	}
	var consistent any
	if anyInconsistent {
		consistent = false
	} else if len(rows) > 0 && knownCount == len(rows) {
		consistent = true
	}

	var initialNoReuse any
	if len(starts) > 0 && rows[0]["missing_reason"] == nil {
		c, _ := strictInt(rows[0]["cached_prompt_tokens"])
		initialNoReuse = c == 0
	}
	return map[string]any{
		"definition":                "observed_prefix_reuse_sequence.v1",
		"rows":                      rows,
		"planned_formal_requests":   len(requests),
		"started_requests":          len(starts),
		"observed_requests":         knownCount,
		"missing_requests":          len(rows) - knownCount,
		"policy_consistent":         consistent,
		"initial_no_reuse_observed": initialNoReuse,
		"comparison_eligible":       false,
		"limitations":               append([]string{}, CacheLimitations...),
	}
}
