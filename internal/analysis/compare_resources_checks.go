package analysis

import (
	"slices"

	"inferyard/internal/contracts/canonicaljson"
)

var (
	resourceNames = map[string]string{
		"C01": "system_mem_available", "C02": "service_rss", "C03": "service_rss",
		"C04": "service_cpu_ticks", "C05": "service_cpu_ticks",
		"C07": "temperature", "C08": "frequency",
	}
	linuxResourceSources = map[string]string{
		"system_mem_available": "/proc/meminfo:MemAvailable",
		"service_rss":          "/proc/<pid>/status:VmRSS",
		"service_cpu_ticks":    "/proc/<pid>/stat:utime+stime",
		"system_swap_in":       "/proc/vmstat:pswpin",
		"system_swap_out":      "/proc/vmstat:pswpout",
	}
	macosResourceSources = map[string]string{
		"system_mem_available": "psutil:virtual_memory:available",
		"service_rss":          "psutil:Process.memory_info:rss",
		"service_cpu_ticks":    "psutil:Process.cpu_times:user+system",
		"system_swap_in":       "host_statistics64:swapins",
		"system_swap_out":      "host_statistics64:swapouts",
	}
	macosSwapSources = map[string]map[string]bool{
		"system_swap_in":  {"vm_stat:Swapins": true, "host_statistics64:swapins": true},
		"system_swap_out": {"vm_stat:Swapouts": true, "host_statistics64:swapouts": true},
	}
	resourceStats = map[string]map[string]bool{
		"C01": {"observed_min": true},
		"C02": {"observed_peak": true},
		"C03": {"peak_minus_idle_baseline": true},
		"C04": {"observed_cpu_seconds": true, "full_request_cpu_seconds": true},
		"C05": {"observed_single_core_percent": true},
		"C06": {
			"system_swap_in_pages": true, "system_swap_in_bytes": true,
			"system_swap_out_pages": true, "system_swap_out_bytes": true,
		},
		"C07": {"observed_max": true},
		"C08": {"observed_min": true, "observed_max": true},
	}
)

func resourceBaseline(td *TrialData, policy map[string]any) bool {
	collector := td.ResourceCollector
	sources := linuxResourceSources
	if collector != nil && asString(collector["collector"]) == "macos-resource.v1" {
		sources = macosResourceSources
	}
	endpoint := asMap(td.Config["endpoint"])
	starts := []int64{}
	clocks := map[string]bool{}
	for _, r := range td.Requests {
		if s, ok := strictInt(r["t_send_ns"]); ok {
			starts = append(starts, s)
		}
		if c := asString(r["clock_id"]); c != "" {
			clocks[c] = true
		}
	}
	if len(starts) == 0 {
		return false
	}
	minStart := slices.Min(starts)
	samples := []map[string]any{}
	for _, s := range td.Samples {
		if asString(s["metric_name"]) == "service_rss" && asString(s["phase"]) == "baseline" && s["request_id"] == nil {
			samples = append(samples, s)
		}
	}
	minBase, _ := strictInt(policy["min_baseline_samples"])
	if int64(len(samples)) < minBase {
		return false
	}
	for _, s := range samples {
		rf, okRF := strictInt(s["read_finished_ns"])
		if s["value"] == nil || s["missing_reason"] != nil ||
			asString(s["source"]) != sources["service_rss"] || asString(s["unit"]) != "bytes" ||
			!clocks[asString(s["clock_id"])] || !okRF || rf > minStart ||
			!deepEqualJSON(s["server_pid"], endpoint["server_pid"]) ||
			!deepEqualJSON(s["process_start_ticks"], endpoint["process_start_ticks"]) {
			return false
		}
	}
	times := make([]int64, len(samples))
	for i, s := range samples {
		times[i] = SampleTime(s)
	}
	slices.Sort(times)
	if len(times) < 2 {
		return false
	}
	var maxGap int64
	for i := 0; i+1 < len(times); i++ {
		if d := times[i+1] - times[i]; i == 0 || d > maxGap {
			maxGap = d
		}
	}
	tel := asMap(td.Config["telemetry"])
	baseSec, _ := strictFiniteFloat(tel["baseline_seconds"])
	minCov, _ := strictFiniteFloat(policy["min_coverage_ratio"])
	intervalMS, _ := strictFiniteFloat(tel["interval_ms"])
	maxGapInt, _ := strictFiniteFloat(policy["max_sample_gap_intervals"])
	return float64(times[len(times)-1]-times[0]) >= baseSec*1e9*minCov &&
		float64(maxGap) <= intervalMS*1e6*maxGapInt
}

func checkResourceSensor(
	collector map[string]any,
	selected []map[string]any,
	metric map[string]any,
	name string,
	identity any,
	reasons map[string]struct{},
) (any, bool) {
	sensors := asMap(collector["sensors"])
	rawSources, ok := toAnySlice(sensors["sources"])
	if !ok {
		return nil, true
	}
	metaRows := []map[string]any{}
	for _, raw := range rawSources {
		s, okS := raw.(map[string]any)
		if !okS {
			return nil, true
		}
		if deepEqualJSON(s["source"], metric["source"]) && asString(s["metric_name"]) == name {
			metaRows = append(metaRows, s)
		}
	}
	if len(metaRows) != 1 || !isTruthy(metaRows[0]["identity"]) || isTruthy(metaRows[0]["missing_reason"]) ||
		metaRows[0]["semantics"] == nil || metaRows[0]["unit"] == nil || metaRows[0]["scale"] == nil {
		reasons["resource_sensor_identity_unverified"] = struct{}{}
		return nil, false
	}
	meta := metaRows[0]
	for _, s := range selected {
		if !deepEqualJSON(s["semantics"], meta["semantics"]) || !deepEqualJSON(s["unit"], meta["unit"]) {
			reasons["resource_sensor_semantics_mismatch"] = struct{}{}
			break
		}
	}
	return []any{identity, meta["identity"], meta["scale"]}, false
}

func checkResourceCounter(
	code, collectorID string,
	collector map[string]any,
	selected []map[string]any,
	reasons map[string]struct{},
) {
	scaleKey := "clock_ticks_per_second"
	if code == "C06" {
		scaleKey = "page_size_bytes"
	}
	seenClocks := map[string]bool{}
	hasNilClock := false
	for _, s := range selected {
		b, sc := s["boot_id"], s[scaleKey]
		if b == nil || sc == nil {
			hasNilClock = true
		}
		raw, _ := canonicaljson.MarshalCompact([]any{b, sc})
		seenClocks[string(raw)] = true
	}
	if len(seenClocks) != 1 || hasNilClock {
		reasons["resource_counter_identity_or_scale_unknown"] = struct{}{}
	}
	for _, s := range selected {
		if !deepEqualJSON(s["boot_id"], collector["boot_id"]) ||
			!deepEqualJSON(s[scaleKey], collector[scaleKey]) ||
			asString(s["collector"]) != collectorID {
			reasons["resource_counter_collector_binding_mismatch"] = struct{}{}
			break
		}
	}
	expectedScope, scopeKey := "bound_pid_all_threads_excludes_child_processes", "cpu_scope"
	if code == "C06" {
		scopeKey = "swap_scope"
		if collectorID == "macos-resource.v1" {
			expectedScope = "host_swap_excludes_compression_not_model_attribution"
		} else {
			expectedScope = "host_including_swap_and_zram_not_model_attribution"
		}
	}
	if code != "C06" && collectorID == "macos-resource.v1" && !deepEqualJSON(collector["clock_ticks_per_second"], int64(1_000_000)) {
		reasons["resource_counter_identity_or_scale_unknown"] = struct{}{}
	}
	if asString(collector[scopeKey]) != expectedScope {
		reasons["resource_counter_scope_unknown"] = struct{}{}
	}
}
