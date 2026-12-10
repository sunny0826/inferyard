package analysis

import (
	"fmt"
	"sort"
)

// ThroughputLimits are the standard limitations attached to N01, N02, and N04 observations.
var ThroughputLimits = []string{"throughput_comparison_gate_pending", "serial_trial_no_concurrency"}

// ThroughputInput carries immutable trial context for N01/N02/N04 batch-window rates.
type ThroughputInput struct {
	Run        map[string]any
	WorkloadID string
	Evidence   []map[string]any
	Complete   bool
	Thresholds map[string]any
}

func throughputWindow(requests []map[string]any) (*float64, string) {
	var minSend, maxTerm int64
	hasSend, hasTerm := false, false
	for _, r := range requests {
		if s, ok := strictInt(r["t_send_ns"]); ok {
			if !hasSend || s < minSend {
				minSend = s
				hasSend = true
			}
		}
		if t, ok := strictInt(r["t_terminal_ns"]); ok {
			if !hasTerm || t > maxTerm {
				maxTerm = t
				hasTerm = true
			}
		}
	}
	if !hasSend {
		return nil, "no_formal_requests"
	}
	if !hasTerm || maxTerm <= minSend {
		return nil, "terminal_window_unavailable"
	}
	sec := float64(maxTerm-minSend) / 1e9
	return &sec, ""
}

func completionTokensForThroughput(row map[string]any) (int64, bool) {
	count, ok := strictInt(row["completion_tokens"])
	if !ok || count < 0 {
		return 0, false
	}
	if asString(row["token_source"]) != "endpoint.usage" || asString(row["token_scope"]) != "completion_tokens" {
		return 0, false
	}
	return count, true
}

func goodputCounts(completed []map[string]any, maximumMS float64) (int, map[string]int) {
	accepted := 0
	indet := map[string]int{}
	for _, row := range completed {
		state := asString(row["quality_state"])
		l03Val := asMap(RequestTiming(row)["L03"])["value"]
		lat, hasLat := strictFiniteFloat(l03Val)
		if state == "fail" || (hasLat && lat > maximumMS) {
			continue
		}
		if state == "pass" && hasLat {
			accepted++
		} else if state == "pass" {
			indet["latency_missing"]++
		} else {
			indet["quality_unscorable"]++
		}
	}
	return accepted, indet
}

// ThroughputObservations returns N01, N04, and N02 observations over the frozen trial window.
func ThroughputObservations(inputs ThroughputInput, requests []map[string]any) ([]map[string]any, error) {
	output, err := NewObservations(inputs.Run, inputs.WorkloadID, inputs.Evidence, inputs.Complete)
	if err != nil {
		return nil, err
	}
	seconds, winReason := throughputWindow(requests)
	completed := make([]map[string]any, 0, len(requests))
	sent := 0
	anyNotApplicable := false
	for _, r := range requests {
		if asString(r["execution_state"]) == "completed" {
			completed = append(completed, r)
		}
		if _, ok := strictInt(r["t_send_ns"]); ok {
			sent++
		}
		if asString(r["quality_state"]) == "not_applicable" {
			anyNotApplicable = true
		}
	}

	var n01Val any
	if seconds != nil && *seconds != 0 {
		n01Val = float64(len(completed)) / *seconds
	}
	output.Add("N01", "requests_per_second", n01Val, ObservationOpts{
		Count:      sent,
		Reason:     winReason,
		Comparison: boolPtr(false),
		Limits:     ThroughputLimits,
	})

	missingN := 0
	var tokenSum int64
	for _, r := range completed {
		if c, ok := completionTokensForThroughput(r); ok {
			tokenSum += c
		} else {
			missingN++
		}
	}
	n04Reason := ""
	switch {
	case winReason != "":
		n04Reason = winReason
	case missingN > 0:
		n04Reason = "output_token_counts_incomplete"
	case len(completed) == 0:
		n04Reason = "no_completed_requests"
	}
	var n04Val any
	if n04Reason == "" {
		n04Val = float64(tokenSum) / *seconds
	}
	n04Limits := append([]string{}, ThroughputLimits...)
	if missingN > 0 {
		n04Limits = append(n04Limits, "output_token_counts_incomplete")
	}
	output.Add("N04", "output_tokens_per_second", n04Val, ObservationOpts{
		Count:      len(completed) - missingN,
		Excluded:   missingN,
		Reason:     n04Reason,
		Source:     "endpoint.usage/completion_tokens_over_batch_window",
		Comparison: boolPtr(false),
		Limits:     n04Limits,
	})

	accepted := 0
	indet := map[string]int{}
	if inputs.Thresholds != nil {
		maxMS, _ := strictFiniteFloat(inputs.Thresholds["e2e_latency_ms_max"])
		accepted, indet = goodputCounts(completed, maxMS)
	}
	n02Reason := ""
	switch {
	case winReason != "":
		n02Reason = winReason
	case anyNotApplicable:
		n02Reason = "quality_not_applicable"
	case inputs.Thresholds == nil:
		n02Reason = "thresholds_not_preregistered"
	case len(indet) > 0:
		n02Reason = "goodput_indeterminable"
	}
	var n02Val any
	if n02Reason == "" {
		n02Val = float64(accepted) / *seconds
	}
	indetKeys := make([]string, 0, len(indet))
	for k := range indet {
		indetKeys = append(indetKeys, k)
	}
	sort.Strings(indetKeys)
	n02Limits := append([]string{}, ThroughputLimits...)
	for _, k := range indetKeys {
		n02Limits = append(n02Limits, fmt.Sprintf("missing:%s:%d", k, indet[k]))
	}
	output.Add("N02", "goodput_per_second", n02Val, ObservationOpts{
		Count:      sent,
		Reason:     n02Reason,
		Comparison: boolPtr(false),
		Limits:     n02Limits,
	})
	return output.Items, nil
}
