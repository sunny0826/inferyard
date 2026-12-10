package analysis

import (
	"slices"
	"sort"
	"strings"
)

// SampleTime returns the midpoint monotonic timestamp in nanoseconds matching Python floor division.
func SampleTime(sample map[string]any) int64 {
	start, _ := strictInt(sample["read_started_ns"])
	end, _ := strictInt(sample["read_finished_ns"])
	if start >= 0 && end >= 0 {
		return int64((uint64(start) + uint64(end)) >> 1)
	}
	sum := start + end
	if sum < 0 && sum%2 != 0 {
		return sum/2 - 1
	}
	return sum / 2
}

// SelectSamples filters and midpoint-sorts formal resource samples within a request window.
func SelectSamples(row map[string]any, samples []map[string]any, metric string, endpoint map[string]any) ([]map[string]any, int, []string) {
	selected := make([]map[string]any, 0)
	excluded := 0
	reasonSet := map[string]struct{}{}
	start, hasStart := strictInt(row["t_send_ns"])
	end, hasEnd := strictInt(row["t_terminal_ns"])
	reqID := row["request_id"]
	rowClock := row["clock_id"]

	for _, s := range samples {
		if asString(s["metric_name"]) != metric || !deepEqualJSON(s["request_id"], reqID) {
			continue
		}
		rs, okRS := strictInt(s["read_started_ns"])
		rf, okRF := strictInt(s["read_finished_ns"])
		if !hasStart || !hasEnd || asString(s["phase"]) != "formal" || !deepEqualJSON(s["clock_id"], rowClock) ||
			!okRS || !okRF || rs < start || rf > end {
			excluded++
			continue
		}
		if strings.HasPrefix(metric, "service_") &&
			(!deepEqualJSON(s["server_pid"], endpoint["server_pid"]) ||
				!deepEqualJSON(s["process_start_ticks"], endpoint["process_start_ticks"])) {
			reasonSet["source_changed"] = struct{}{}
			excluded++
			continue
		}
		if s["value"] == nil {
			reasonSet[asString(s["missing_reason"])] = struct{}{}
			excluded++
			continue
		}
		selected = append(selected, s)
	}
	slices.SortStableFunc(selected, func(a, b map[string]any) int {
		ta, tb := SampleTime(a), SampleTime(b)
		if ta < tb {
			return -1
		}
		if ta > tb {
			return 1
		}
		return 0
	})
	reasons := make([]string, 0, len(reasonSet))
	for r := range reasonSet {
		reasons = append(reasons, r)
	}
	sort.Strings(reasons)
	return selected, excluded, reasons
}

func spanCoverage(row map[string]any, selected []map[string]any) ([2]int64, *float64) {
	first, _ := strictInt(selected[0]["read_started_ns"])
	last, _ := strictInt(selected[0]["read_finished_ns"])
	for _, s := range selected[1:] {
		if rs, ok := strictInt(s["read_started_ns"]); ok && rs < first {
			first = rs
		}
		if rf, ok := strictInt(s["read_finished_ns"]); ok && rf > last {
			last = rf
		}
	}
	send, _ := strictInt(row["t_send_ns"])
	term, _ := strictInt(row["t_terminal_ns"])
	dur := term - send
	if dur > 0 {
		cov := float64(last-first) / float64(dur)
		return [2]int64{first, last}, &cov
	}
	return [2]int64{first, last}, nil
}

// CounterDelta computes a validated monotonic counter delta for service CPU or host swap.
func CounterDelta(row map[string]any, samples []map[string]any, metric string, endpoint map[string]any) map[string]any {
	selected, excluded, reasons := SelectSamples(row, samples, metric, endpoint)
	lims := []string{"counter_interval_uses_read_midpoints", "coverage_is_endpoint_span"}
	result := map[string]any{
		"value":                 nil,
		"interval":              nil,
		"coverage":              nil,
		"sample_count":          len(selected),
		"excluded":              excluded,
		"reason":                nil,
		"limitations":           lims,
		"scale":                 nil,
		"largest_sample_gap_ns": nil,
	}
	state := asString(row["execution_state"])
	if state != "completed" && state != "failed" {
		result["reason"] = "request_not_validly_executed"
		return result
	}
	if len(reasons) > 0 {
		result["limitations"] = append(lims, reasons...)
		result["reason"] = reasons[0]
		return result
	}
	if len(selected) < 2 {
		result["reason"] = "insufficient_counter_samples"
		return result
	}
	scaleKey := "page_size_bytes"
	if metric == "service_cpu_ticks" {
		scaleKey = "clock_ticks_per_second"
	}
	firstBoot := normalizeScalar(selected[0]["boot_id"])
	firstSrc := normalizeScalar(selected[0]["source"])
	firstScale := normalizeScalar(selected[0][scaleKey])
	if firstBoot == nil || firstSrc == nil || firstScale == nil {
		result["reason"] = "counter_source_or_scale_changed"
		return result
	}
	for _, s := range selected[1:] {
		if !deepEqualJSON(s["boot_id"], firstBoot) ||
			!deepEqualJSON(s["source"], firstSrc) ||
			!deepEqualJSON(s[scaleKey], firstScale) {
			result["reason"] = "counter_source_or_scale_changed"
			return result
		}
	}
	for i := 0; i+1 < len(selected); i++ {
		a, b := selected[i], selected[i+1]
		if compareNumeric(b["value"], a["value"]) < 0 {
			result["reason"] = "counter_reset"
			return result
		}
		if metric == "service_cpu_ticks" {
			rawA, rawB := asMap(a["raw_cpu"]), asMap(b["raw_cpu"])
			if compareNumeric(rawB["user_ticks"], rawA["user_ticks"]) < 0 ||
				compareNumeric(rawB["system_ticks"], rawA["system_ticks"]) < 0 {
				result["reason"] = "counter_reset"
				return result
			}
		}
	}
	for i := 0; i+1 < len(selected); i++ {
		aEnd, _ := strictInt(selected[i]["read_finished_ns"])
		bStart, _ := strictInt(selected[i+1]["read_started_ns"])
		if bStart < aEnd {
			result["reason"] = "overlapping_counter_reads"
			return result
		}
	}
	first, last := selected[0], selected[len(selected)-1]
	left, right := SampleTime(first), SampleTime(last)
	send, _ := strictInt(row["t_send_ns"])
	term, _ := strictInt(row["t_terminal_ns"])
	if right <= left || term <= send {
		result["reason"] = "nonpositive_counter_interval"
		return result
	}
	coverage := float64(right-left) / float64(term-send)
	var maxGap int64
	for i := 0; i+1 < len(selected); i++ {
		gap := SampleTime(selected[i+1]) - SampleTime(selected[i])
		if i == 0 || gap > maxGap {
			maxGap = gap
		}
	}
	result["value"] = subScalar(last["value"], first["value"])
	result["interval"] = []any{left, right}
	result["coverage"] = coverage
	result["scale"] = firstScale
	result["largest_sample_gap_ns"] = maxGap
	if coverage < 1.0 {
		result["limitations"] = append(lims, "partial_request_window")
	}
	return result
}

// BaselineRSS computes the pre-trial idle median service RSS matching resource_observations.baseline_rss.
func BaselineRSS(requests, samples []map[string]any, endpoint map[string]any) any {
	hasStart := false
	var firstStart int64
	clocks := map[string]struct{}{}
	for _, r := range requests {
		if s, ok := strictInt(r["t_send_ns"]); ok {
			if !hasStart || s < firstStart {
				firstStart = s
				hasStart = true
			}
		}
		if c := asString(r["clock_id"]); c != "" {
			clocks[c] = struct{}{}
		}
	}
	if !hasStart {
		return nil
	}
	values := []any{}
	for _, s := range samples {
		rf, okRF := strictInt(s["read_finished_ns"])
		_, clockOK := clocks[asString(s["clock_id"])]
		if asString(s["metric_name"]) == "service_rss" &&
			asString(s["phase"]) == "baseline" &&
			s["request_id"] == nil &&
			clockOK &&
			okRF && rf <= firstStart &&
			s["value"] != nil &&
			deepEqualJSON(s["server_pid"], endpoint["server_pid"]) &&
			deepEqualJSON(s["process_start_ticks"], endpoint["process_start_ticks"]) {
			values = append(values, s["value"])
		}
	}
	return pythonMedian(values)
}

// ReduceResources produces per-request C01-C06 resource summaries and baseline RSS.
func ReduceResources(requests, samples []map[string]any, config map[string]any) map[string]any {
	endpoint := asMap(config["endpoint"])
	baseline := BaselineRSS(requests, samples, endpoint)
	type idxKey struct {
		hasReq bool
		reqID  string
		metric string
	}
	indexed := map[idxKey][]map[string]any{}
	for _, s := range samples {
		k := idxKey{metric: asString(s["metric_name"])}
		if s["request_id"] != nil {
			k.hasReq = true
			k.reqID = asString(s["request_id"])
		}
		indexed[k] = append(indexed[k], s)
	}
	intervalMS, _ := strictInt(asMap(config["telemetry"])["interval_ms"])

	result := make([]map[string]any, 0, len(requests))
	for _, row := range requests {
		if !isTruthy(row["request_id"]) {
			continue
		}
		reqID := asString(row["request_id"])
		values := map[string]any{}
		state := asString(row["execution_state"])
		valid := state == "completed" || state == "failed"

		for _, spec := range []struct {
			metric  string
			code    string
			wantMax bool
		}{
			{"system_mem_available", "C01", false},
			{"service_rss", "C02", true},
		} {
			selected, excluded, reasons := SelectSamples(row, indexed[idxKey{true, reqID, spec.metric}], spec.metric, endpoint)
			usable := len(selected) > 0 && valid && !slices.Contains(reasons, "source_changed")
			var val, reason any
			if usable {
				vals := make([]any, len(selected))
				for i, s := range selected {
					vals[i] = s["value"]
				}
				val = extremumScalar(vals, spec.wantMax)
			} else if !valid {
				reason = "request_not_validly_executed"
			} else if slices.Contains(reasons, "source_changed") {
				reason = "source_changed"
			} else {
				reason = "no_resource_samples"
			}
			lims := make([]string, 0, 2+len(reasons))
			lims = append(lims, "sampled_extremum_not_instantaneous_peak")
			lims = append(lims, reasons...)
			item := map[string]any{
				"value":        val,
				"sample_count": len(selected),
				"excluded":     excluded,
				"reason":       reason,
				"limitations":  lims,
			}
			if usable {
				iv, cov := spanCoverage(row, selected)
				item["interval"] = []any{iv[0], iv[1]}
				if cov != nil {
					item["coverage"] = *cov
				} else {
					item["coverage"] = nil
				}
				item["limitations"] = append(lims, "coverage_is_sample_span_not_continuous_observation")
			}
			values[spec.code] = item
		}

		c02 := asMap(values["C02"])
		c03 := shallowCopyMap(c02)
		if c02["value"] != nil && baseline != nil {
			c03["value"] = subScalar(c02["value"], baseline)
		} else {
			c03["value"] = nil
		}
		if c02["reason"] != nil {
			c03["reason"] = c02["reason"]
		} else if baseline == nil {
			c03["reason"] = "baseline_missing"
		} else {
			c03["reason"] = nil
		}
		values["C03"] = c03

		cpu := CounterDelta(row, indexed[idxKey{true, reqID, "service_cpu_ticks"}], "service_cpu_ticks", endpoint)
		if cpu["value"] != nil {
			valF, _ := strictFiniteFloat(cpu["value"])
			scaleF, _ := strictFiniteFloat(cpu["scale"])
			cpu["value"] = valF / scaleF
		}
		if gap, ok := strictInt(cpu["largest_sample_gap_ns"]); ok && gap > intervalMS*2_000_000 {
			cpu["limitations"] = append(cpu["limitations"].([]string), "sampling_gap_exceeds_two_intervals")
		}
		values["C04"] = cpu

		c05 := shallowCopyMap(cpu)
		if cpu["value"] != nil {
			cpuF, _ := strictFiniteFloat(cpu["value"])
			iv := cpu["interval"].([]any)
			left, _ := strictInt(iv[0])
			right, _ := strictInt(iv[1])
			c05["value"] = ((cpuF * 1e9) / float64(right-left)) * 100.0
		} else {
			c05["value"] = nil
		}
		values["C05"] = c05

		values["C06"] = map[string]any{
			"system_swap_in":  CounterDelta(row, indexed[idxKey{true, reqID, "system_swap_in"}], "system_swap_in", endpoint),
			"system_swap_out": CounterDelta(row, indexed[idxKey{true, reqID, "system_swap_out"}], "system_swap_out", endpoint),
		}
		result = append(result, map[string]any{
			"request_id": row["request_id"],
			"category":   row["category"],
			"metrics":    values,
		})
	}
	return map[string]any{
		"baseline_rss_bytes": baseline,
		"requests":           result,
	}
}

func shallowCopyMap(m map[string]any) map[string]any {
	out := make(map[string]any, len(m))
	for k, v := range m {
		if s, ok := v.([]string); ok {
			cp := make([]string, len(s))
			copy(cp, s)
			out[k] = cp
			continue
		}
		out[k] = v
	}
	return out
}
