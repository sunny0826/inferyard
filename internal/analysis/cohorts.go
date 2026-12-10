package analysis

import (
	"slices"
	"sort"
	"strconv"
	"strings"
)

var (
	resGroupKeys = []string{"metric_id", "definition_version", "statistic", "unit", "layer", "source"}
	resBaseLims  = []string{
		"distribution_of_per_request_resource_observations",
		"completed_and_failed_requests_included",
		"not_whole_cohort_continuous_resource_measurement",
		"no_cross_source_pooling",
		"nearest_rank.phase2.v1",
	}
)

// OutcomeCohort summarizes terminal execution counts, failures, exclusions, and HTTP 4xx rejections.
func OutcomeCohort(requests []map[string]any) map[string]any {
	states := map[string]int{}
	failures := map[string]int{}
	type exclKey struct {
		state  string
		reason string
	}
	excluded := map[exclKey]int{}
	validCount := 0
	statuses := map[int64]int{}

	for _, r := range requests {
		st := asString(r["execution_state"])
		states[st]++
		errCat := asString(r["error_category"])
		if errCat == "" {
			errCat = "unknown"
		}
		switch st {
		case "failed":
			failures[errCat]++
			validCount++
			if resp := asMap(r["http_response"]); resp != nil {
				if code, ok := strictInt(resp["status_code"]); ok {
					statuses[code]++
				}
			}
		case "completed":
			validCount++
			if resp := asMap(r["http_response"]); resp != nil {
				if code, ok := strictInt(resp["status_code"]); ok {
					statuses[code]++
				}
			}
		case "invalid", "cancelled", "not_executed":
			excluded[exclKey{state: st, reason: errCat}]++
		}
	}

	termCounts := make(map[string]any, len(ExecutionStates))
	for _, s := range ExecutionStates {
		termCounts[s] = states[s]
	}
	failOut := map[string]any{}
	for k, v := range failures {
		failOut[k] = v
	}
	exclKeys := make([]exclKey, 0, len(excluded))
	for k := range excluded {
		exclKeys = append(exclKeys, k)
	}
	slices.SortFunc(exclKeys, func(a, b exclKey) int {
		if a.state != b.state {
			return strings.Compare(a.state, b.state)
		}
		return strings.Compare(a.reason, b.reason)
	})
	exclOut := make([]map[string]any, 0, len(exclKeys))
	for _, k := range exclKeys {
		exclOut = append(exclOut, map[string]any{"state": k.state, "reason": k.reason, "count": excluded[k]})
	}

	knownStatuses := 0
	rejected := 0
	statusOut := map[string]any{}
	for code, cnt := range statuses {
		knownStatuses += cnt
		if code >= 400 && code <= 499 {
			rejected += cnt
		}
		statusOut[strconv.FormatInt(code, 10)] = cnt
	}
	unknown := validCount - knownStatuses
	var rejOut, rejReason any
	if validCount > 0 && unknown == 0 {
		rejOut = rejected
	} else {
		rejReason = "explicit_request_rejection_evidence_unavailable"
	}
	return map[string]any{
		"terminal_counts":              termCounts,
		"failure_reasons":              failOut,
		"excluded_reasons":             exclOut,
		"http_status_counts":           statusOut,
		"http_status_unknown_requests": unknown,
		"observed_http_4xx_requests":   rejected,
		"rejected_requests":            rejOut,
		"rejection_missing_reason":     rejReason,
		"rejection_definition":         "http_4xx_response_not_context_capacity_rejection",
		"limitations": []string{
			"http_error_timeout_and_transport_failure_do_not_prove_context_rejection",
			"cancelled_invalid_and_unexecuted_do_not_prove_model_capacity_limit",
			"completed_request_does_not_prove_long_context_comprehension",
		},
	}
}

// ResourceCohort summarizes per-request C* resource observations across valid executed requests.
func ResourceCohort(requests, observations []map[string]any) map[string]any {
	validSet := map[string]struct{}{}
	for _, r := range requests {
		if r["request_id"] == nil {
			continue
		}
		st := asString(r["execution_state"])
		if st == "completed" || st == "failed" {
			validSet[asString(r["request_id"])] = struct{}{}
		}
	}
	validSorted := make([]string, 0, len(validSet))
	for id := range validSet {
		validSorted = append(validSorted, id)
	}
	sort.Strings(validSorted)

	type groupKey [6]string
	groups := map[groupKey]map[string][]map[string]any{}
	for _, item := range observations {
		if item["request_id"] == nil {
			continue
		}
		reqID := asString(item["request_id"])
		if _, ok := validSet[reqID]; !ok {
			continue
		}
		if !strings.HasPrefix(asString(item["metric_id"]), "C") {
			continue
		}
		var gk groupKey
		for i, k := range resGroupKeys {
			gk[i] = asString(item[k])
		}
		byReq, ok := groups[gk]
		if !ok {
			byReq = map[string][]map[string]any{}
			groups[gk] = byReq
		}
		byReq[reqID] = append(byReq[reqID], item)
	}

	keys := make([]groupKey, 0, len(groups))
	for k := range groups {
		keys = append(keys, k)
	}
	slices.SortFunc(keys, func(a, b groupKey) int {
		for i := range a {
			if a[i] != b[i] {
				return strings.Compare(a[i], b[i])
			}
		}
		return 0
	})

	series := make([]map[string]any, 0, len(keys))
	for _, gk := range keys {
		byReq := groups[gk]
		values := []any{}
		reasons := map[string]int{}
		limSet := map[string]struct{}{}
		for _, lim := range resBaseLims {
			limSet[lim] = struct{}{}
		}
		for _, reqID := range validSorted {
			matches := byReq[reqID]
			if len(matches) != 1 {
				if len(matches) == 0 {
					reasons["missing_observation"]++
				} else {
					reasons["ambiguous_observation"]++
				}
				continue
			}
			item := matches[0]
			if rawLims, ok := toAnySlice(item["limitations"]); ok {
				for _, l := range rawLims {
					limSet[asString(l)] = struct{}{}
				}
			}
			if item["value"] == nil {
				mr := asString(item["missing_reason"])
				if mr == "" {
					mr = "missing_reason_unspecified"
				}
				reasons[mr]++
			} else {
				values = append(values, item["value"])
			}
		}
		stats := DistributionValues(values, 0)
		lims := make([]string, 0, len(limSet))
		for l := range limSet {
			lims = append(lims, l)
		}
		sort.Strings(lims)
		missOut := map[string]any{}
		for k, v := range reasons {
			missOut[k] = v
		}
		entry := map[string]any{
			"valid_executed":    len(validSet),
			"observed_requests": len(values),
			"missing_requests":  len(validSet) - len(values),
			"missing_reasons":   missOut,
			"min":               stats["min"],
			"p50":               stats["p50"],
			"max":               stats["max"],
			"limitations":       lims,
		}
		for i, k := range resGroupKeys {
			entry[k] = gk[i]
		}
		series = append(series, entry)
	}
	status := "missing"
	var missReason any = "no_resource_observations_for_valid_requests"
	if len(series) > 0 {
		status = "available"
		missReason = nil
	}
	return map[string]any{
		"series":         series,
		"status":         status,
		"missing_reason": missReason,
	}
}
