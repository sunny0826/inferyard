package analysis

import (
	"bytes"
	"math"

	"inferyard/internal/contracts/canonicaljson"
)

func resourceWindow(td *TrialData, row, metric, policy map[string]any) map[string]any {
	reasons := map[string]struct{}{}
	code, stat := asString(metric["metric_id"]), asString(metric["statistic"])
	if !resourceStats[code][stat] {
		return map[string]any{"reasons": []string{"resource_statistic_unsupported"}}
	}
	name := resourceNames[code]
	if code == "C06" {
		name = ""
		for _, cand := range []string{"system_swap_in", "system_swap_out"} {
			if stat == cand+"_pages" || stat == cand+"_bytes" {
				name = cand
				break
			}
		}
	}
	if name == "" {
		return map[string]any{"reasons": []string{"resource_statistic_unsupported"}}
	}
	collector := td.ResourceCollector
	if collector == nil {
		collector = map[string]any{}
	}
	cid := asString(collector["collector"])
	if cid != "linux-resource.v2" && cid != "macos-resource.v1" {
		reasons["resource_collector_unsealed_or_unknown"] = struct{}{}
	}
	sources := linuxResourceSources
	if cid == "macos-resource.v1" {
		sources = macosResourceSources
	}
	intervalMSRaw := asMap(td.Config["telemetry"])["interval_ms"]
	if !deepEqualJSON(collector["interval_ms"], intervalMSRaw) {
		reasons["resource_collector_interval_mismatch"] = struct{}{}
	}
	sensor := code == "C07" || code == "C08"
	counter := code == "C04" || code == "C05" || code == "C06"
	samples := td.Samples
	if sensor {
		filtered := make([]map[string]any, 0, len(td.Samples))
		for _, s := range td.Samples {
			if deepEqualJSON(s["source"], metric["source"]) {
				filtered = append(filtered, s)
			}
		}
		samples = filtered
	}
	selected, excluded, missing := SelectSamples(row, samples, name, asMap(td.Config["endpoint"]))
	if len(missing) > 0 {
		reasons["resource_samples_missing_or_source_changed"] = struct{}{}
	}
	if !deepEqualJSON(metric["sample_count"], len(selected)) || !deepEqualJSON(metric["excluded"], excluded) {
		reasons["resource_sample_accounting_mismatch"] = struct{}{}
	}
	if len(selected) < 2 {
		reasons["resource_window_insufficient_samples"] = struct{}{}
		return map[string]any{"reasons": sortedKeys(reasons)}
	}
	identMap := map[string][]any{}
	for _, s := range selected {
		tup := []any{s["source"], s["unit"], s["semantics"], s["clock_ticks_per_second"], s["page_size_bytes"]}
		raw, _ := canonicaljson.MarshalCompact(tup)
		identMap[string(raw)] = tup
	}
	var identity any
	if len(identMap) != 1 {
		reasons["resource_source_or_semantics_changed"] = struct{}{}
	} else {
		var only []any
		for _, v := range identMap {
			only = v
		}
		identity = only
		if !sensor {
			src := asString(only[0])
			if cid == "macos-resource.v1" && macosSwapSources[name] != nil {
				if !macosSwapSources[name][src] {
					reasons["resource_source_unknown"] = struct{}{}
				}
			} else if src != sources[name] {
				reasons["resource_source_unknown"] = struct{}{}
			}
		}
	}
	if sensor {
		var abort bool
		identity, abort = checkResourceSensor(collector, selected, metric, name, identity, reasons)
		if abort {
			reasons["resource_sensor_identity_unverified"] = struct{}{}
			return map[string]any{"reasons": sortedKeys(reasons)}
		}
	}
	if counter {
		checkResourceCounter(code, cid, collector, selected, reasons)
	}
	times := make([]int64, len(selected))
	for i, s := range selected {
		times[i] = SampleTime(s)
	}
	for i := 0; i+1 < len(selected); i++ {
		aEnd, _ := strictInt(selected[i]["read_finished_ns"])
		bStart, _ := strictInt(selected[i+1]["read_started_ns"])
		if bStart < aEnd {
			reasons["resource_reads_overlap"] = struct{}{}
			break
		}
	}
	var maxGap int64
	for i := 0; i+1 < len(times); i++ {
		if d := times[i+1] - times[i]; i == 0 || d > maxGap {
			maxGap = d
		}
	}
	intervalMSF, _ := strictFiniteFloat(intervalMSRaw)
	maxGapInt, _ := strictFiniteFloat(policy["max_sample_gap_intervals"])
	if float64(maxGap) > intervalMSF*1e6*maxGapInt {
		reasons["resource_sampling_gap_exceeds_frozen_limit"] = struct{}{}
	}
	var leftNS, rightNS int64
	if counter {
		leftNS, rightNS = times[0], times[len(times)-1]
	} else {
		leftNS, _ = strictInt(selected[0]["read_started_ns"])
		rightNS, _ = strictInt(selected[0]["read_finished_ns"])
		for _, s := range selected[1:] {
			if rs, ok := strictInt(s["read_started_ns"]); ok && rs < leftNS {
				leftNS = rs
			}
			if rf, ok := strictInt(s["read_finished_ns"]); ok && rf > rightNS {
				rightNS = rf
			}
		}
	}
	sendNS, _ := strictInt(row["t_send_ns"])
	termNS, _ := strictInt(row["t_terminal_ns"])
	duration := termNS - sendNS
	if duration <= 0 {
		reasons["resource_request_duration_invalid"] = struct{}{}
		return map[string]any{"reasons": sortedKeys(reasons)}
	}
	coverage := float64(rightNS-leftNS) / float64(duration)
	offsets := []float64{
		float64(leftNS-sendNS) / float64(duration),
		float64(rightNS-sendNS) / float64(duration),
	}
	if !deepEqualJSON(metric["sampled_start_ns"], leftNS) ||
		!deepEqualJSON(metric["sampled_end_ns"], rightNS) ||
		!deepEqualJSON(metric["coverage_ratio"], coverage) {
		reasons["resource_window_recomputation_mismatch"] = struct{}{}
	}
	minCov, _ := strictFiniteFloat(policy["min_coverage_ratio"])
	if !(0 <= offsets[0] && offsets[0] <= offsets[1] && offsets[1] <= 1) || coverage < minCov {
		reasons["resource_coverage_below_frozen_limit"] = struct{}{}
	}
	if code == "C03" && !resourceBaseline(td, policy) {
		reasons["resource_idle_baseline_incomplete"] = struct{}{}
	}
	if stat == "full_request_cpu_seconds" && coverage != 1.0 {
		reasons["resource_full_request_boundaries_not_covered"] = struct{}{}
	}
	return map[string]any{
		"reasons": sortedKeys(reasons), "identity": identity,
		"offsets": []any{offsets[0], offsets[1]}, "coverage": coverage,
		"samples": len(selected), "excluded": excluded, "max_gap_ns": maxGap,
	}
}

func compareResourceWindows(
	left, right *TrialData,
	metrics [2]map[string]any,
	cohorts [2][]map[string]any,
	policies [2]map[string]any,
) ([]string, []map[string]any) {
	if policies[0] == nil || policies[1] == nil || !deepEqualJSON(policies[0], policies[1]) {
		return []string{"resource_window_policy_missing_or_different"}, []map[string]any{}
	}
	if len(cohorts[0]) != 1 || len(cohorts[1]) != 1 || metrics[0] == nil || metrics[1] == nil {
		return []string{"resource_requires_one_request_per_case"}, []map[string]any{}
	}
	w0 := resourceWindow(left, cohorts[0][0], metrics[0], policies[0])
	w1 := resourceWindow(right, cohorts[1][0], metrics[1], policies[0])
	windows := []map[string]any{w0, w1}
	reasonSet := map[string]struct{}{}
	for _, w := range windows {
		for _, r := range stringSlice(w["reasons"]) {
			reasonSet[r] = struct{}{}
		}
	}
	off0, ok0 := toAnySlice(w0["offsets"])
	off1, ok1 := toAnySlice(w1["offsets"])
	if ok0 && ok1 && len(off0) == 2 && len(off1) == 2 {
		maxDiff, _ := strictFiniteFloat(policies[0]["max_window_offset_difference"])
		for i := range 2 {
			a, _ := strictFiniteFloat(off0[i])
			b, _ := strictFiniteFloat(off1[i])
			if math.Abs(a-b) > maxDiff {
				reasonSet["resource_observed_windows_not_matched"] = struct{}{}
				break
			}
		}
		if w0["identity"] == nil {
			reasonSet["resource_pair_source_identity_or_semantics_different"] = struct{}{}
		} else {
			b0, err0 := canonicaljson.MarshalCompact(w0["identity"])
			b1, err1 := canonicaljson.MarshalCompact(w1["identity"])
			if err0 != nil || err1 != nil || !bytes.Equal(b0, b1) {
				reasonSet["resource_pair_source_identity_or_semantics_different"] = struct{}{}
			}
		}
	}
	return sortedKeys(reasonSet), windows
}
