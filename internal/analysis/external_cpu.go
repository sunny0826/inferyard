package analysis

import (
	"slices"
	"sort"
)

// External CPU source constants matching inferyard.platforms.external_cpu.
const (
	ExternalCPULinuxSource         = "linux.proc.host_minus_bound_pid.v1"
	ExternalCPUMacOSSource         = "macos.psutil.host_minus_bound_pid.v1"
	ExternalCPUMacOSTicksPerSecond = 1_000_000
)

// ReduceExternalCPU validates external-cpu.jsonl records and computes interval host-minus-service CPU%.
func ReduceExternalCPU(records []map[string]any, endpoint map[string]any, intervalMS int64) (map[string]any, error) {
	source := ExternalCPULinuxSource
	if len(records) > 0 && records[0] != nil {
		if s, ok := records[0]["source"].(string); ok {
			source = s
		} else {
			source = ""
		}
	}
	macos := source == ExternalCPUMacOSSource
	intervals := make([]map[string]any, 0, len(records))
	var previous map[string]any
	var prevHost []int64
	var prevService int64
	lastStart := int64(-1)
	validValues := []float64{}

	for _, row := range records {
		if row == nil || (source != ExternalCPULinuxSource && source != ExternalCPUMacOSSource) ||
			asString(row["source"]) != source {
			return nil, &EvidenceError{Code: "invalid_external_cpu_record"}
		}
		rs, okRS := strictInt(row["read_started_ns"])
		rf, okRF := strictInt(row["read_finished_ns"])
		if !okRS || !okRF || rs < 0 || rf < 0 || rf < rs || rs < lastStart {
			return nil, &EvidenceError{Code: "invalid_external_cpu_record"}
		}
		lastStart = rs
		if !deepEqualJSON(row["server_pid"], endpoint["server_pid"]) ||
			!deepEqualJSON(row["process_start_ticks"], endpoint["process_start_ticks"]) {
			return nil, &EvidenceError{Code: "external_cpu_process_binding_mismatch"}
		}

		rawHost := row["host_ticks"]
		rawService := row["service_ticks"]
		known := rawHost != nil || rawService != nil
		var host []int64
		var service int64
		if known {
			expectedLen := 8
			if macos {
				expectedLen = 4
			}
			hostSlice, okSlice := toAnySlice(rawHost)
			if !okSlice || len(hostSlice) != expectedLen {
				return nil, &EvidenceError{Code: "invalid_external_cpu_counters"}
			}
			host = make([]int64, expectedLen)
			for i, rawV := range hostSlice {
				v, okV := strictInt(rawV)
				if !okV || v < 0 {
					return nil, &EvidenceError{Code: "invalid_external_cpu_counters"}
				}
				host[i] = v
			}
			svc, okSvc := strictInt(rawService)
			boot, okBoot := row["boot_id"].(string)
			hz, okHZ := strictInt(row["clock_ticks_per_second"])
			if !okSvc || svc < 0 || row["missing_reason"] != nil || !okBoot || boot == "" ||
				!okHZ || hz <= 0 || (macos && hz != ExternalCPUMacOSTicksPerSecond) {
				return nil, &EvidenceError{Code: "invalid_external_cpu_counters"}
			}
			service = svc
		}

		reason := "baseline_only"
		var val, leftOut any
		at := int64((uint64(rs) + uint64(rf)) >> 1)
		if !known {
			reason = asString(row["missing_reason"])
			if reason == "" {
				reason = "source_unavailable"
			}
		} else if previous != nil {
			prevRS, _ := strictInt(previous["read_started_ns"])
			prevRF, _ := strictInt(previous["read_finished_ns"])
			left := int64((uint64(prevRS) + uint64(prevRF)) >> 1)
			leftOut = left
			if previous["host_ticks"] == nil {
				reason = "previous_sample_missing"
			} else if !deepEqualJSON(row["boot_id"], previous["boot_id"]) ||
				!deepEqualJSON(row["clock_ticks_per_second"], previous["clock_ticks_per_second"]) {
				reason = "counter_identity_changed"
			} else if at <= left {
				reason = "nonpositive_interval"
			} else if at-left > intervalMS*2_000_000 {
				reason = "sampling_gap"
			} else {
				deltas := make([]int64, len(host))
				var total int64
				regressed := false
				for i := range host {
					deltas[i] = host[i] - prevHost[i]
					if deltas[i] < 0 {
						regressed = true
					}
					total += deltas[i]
				}
				serviceDelta := service - prevService
				if serviceDelta < 0 {
					regressed = true
				}
				busy := total - deltas[3]
				if !macos {
					busy -= deltas[4]
				}
				switch {
				case regressed:
					reason = "counter_regression"
				case total == 0:
					reason = "zero_host_interval"
				case serviceDelta > busy:
					reason = "host_process_counter_skew"
				default:
					pct := float64(busy-serviceDelta) / float64(total) * 100.0
					val = pct
					validValues = append(validValues, pct)
					reason = ""
				}
			}
		}

		intervals = append(intervals, map[string]any{
			"start_ns":       leftOut,
			"end_ns":         at,
			"value_percent":  val,
			"missing_reason": strOrNil(reason),
			"phase":          row["phase"],
			"request_id":     row["request_id"],
		})
		previous = row
		prevHost = host
		prevService = service
	}

	var maxPct any
	if len(validValues) > 0 {
		m := validValues[0]
		for _, v := range validValues[1:] {
			if v > m {
				m = v
			}
		}
		maxPct = m
	}
	thirdLimit := "iowait_excluded_guest_not_double_counted"
	if macos {
		thirdLimit = "darwin_user_nice_system_idle_seconds_converted_to_microseconds"
	}
	return map[string]any{
		"source":               source,
		"intervals":            intervals,
		"sample_count":         len(records),
		"valid_intervals":      len(validValues),
		"observed_max_percent": maxPct,
		"comparison_eligible":  false,
		"limitations": []string{
			"host_capacity_percent_not_single_core_percent",
			"host_busy_minus_bound_pid_includes_collector_kernel_and_other_work",
			thirdLimit,
			"service_children_not_subtracted",
			"sequential_reads_not_atomic_no_negative_clamping",
			"request_coverage_and_frozen_threshold_assessed_separately",
		},
	}, nil
}

// AssessExternalCPUWindows evaluates external CPU coverage and tolerances over each request window.
func AssessExternalCPUWindows(reduction map[string]any, requests []map[string]any, policy map[string]any) map[string]any {
	intervals := asMapSlice(reduction["intervals"])
	rows := make([]map[string]any, 0, len(requests))
	allEligible := len(requests) > 0

	var maxIntervalNS float64
	var maxCPUPct float64
	if policy != nil {
		sec, _ := strictFiniteFloat(policy["max_external_interval_seconds"])
		maxIntervalNS = sec * 1e9
		maxCPUPct, _ = strictFiniteFloat(policy["max_external_cpu_percent"])
	}

	type span struct {
		a, b int64
	}
	for _, req := range requests {
		left, okL := strictInt(req["t_send_ns"])
		right, okR := strictInt(req["t_terminal_ns"])
		reasonSet := map[string]struct{}{}
		values := []float64{}
		spans := []span{}
		if policy == nil {
			reasonSet["external_load_tolerance_not_frozen"] = struct{}{}
		}
		var coverage int64
		var durationOut, covRatioOut any
		if !okL || !okR || right <= left {
			reasonSet["request_interval_unavailable"] = struct{}{}
		} else {
			dur := right - left
			durationOut = dur
			for _, iv := range intervals {
				if iv["start_ns"] == nil || iv["value_percent"] == nil {
					continue
				}
				a, _ := strictInt(iv["start_ns"])
				b, _ := strictInt(iv["end_ns"])
				if b <= left || a >= right {
					continue
				}
				if policy != nil && float64(b-a) > maxIntervalNS {
					reasonSet["external_load_interval_too_wide"] = struct{}{}
					continue
				}
				pct, _ := strictFiniteFloat(iv["value_percent"])
				values = append(values, pct)
				sa := a
				if left > sa {
					sa = left
				}
				sb := b
				if right < sb {
					sb = right
				}
				spans = append(spans, span{a: sa, b: sb})
			}
			slices.SortFunc(spans, func(x, y span) int {
				if x.a != y.a {
					if x.a < y.a {
						return -1
					}
					return 1
				}
				if x.b < y.b {
					return -1
				}
				if x.b > y.b {
					return 1
				}
				return 0
			})
			cursor := left
			for _, sp := range spans {
				start := cursor
				if sp.a > start {
					start = sp.a
				}
				if sp.b > start {
					coverage += sp.b - start
				}
				if sp.b > cursor {
					cursor = sp.b
				}
			}
			if coverage != dur {
				reasonSet["external_load_request_coverage_incomplete"] = struct{}{}
			}
			if policy != nil {
				for _, v := range values {
					if v > maxCPUPct {
						reasonSet["external_load_frozen_tolerance_exceeded"] = struct{}{}
						break
					}
				}
			}
			covRatioOut = float64(coverage) / float64(dur)
		}
		reasons := make([]string, 0, len(reasonSet))
		for r := range reasonSet {
			reasons = append(reasons, r)
		}
		sort.Strings(reasons)
		eligible := len(reasons) == 0
		if !eligible {
			allEligible = false
		}
		var maxObs any
		if len(values) > 0 {
			m := values[0]
			for _, v := range values[1:] {
				if v > m {
					m = v
				}
			}
			maxObs = m
		}
		rows = append(rows, map[string]any{
			"request_id":           req["request_id"],
			"execution_state":      req["execution_state"],
			"covered_ns":           coverage,
			"duration_ns":          durationOut,
			"coverage_ratio":       covRatioOut,
			"observed_max_percent": maxObs,
			"observed_intervals":   len(values),
			"eligible":             eligible,
			"reasons":              reasons,
		})
	}
	var polOut any
	if policy != nil {
		polOut = policy
	}
	return map[string]any{
		"policy":                polOut,
		"requests":              rows,
		"all_requests_eligible": allEligible,
		"limitations": []string{
			"threshold_applies_to_bracketing_interval_averages_not_instantaneous_load",
			"cross_request_intervals_are_not_independent_observations",
			"not_full_environment_or_performance_comparison_authorization",
		},
	}
}
