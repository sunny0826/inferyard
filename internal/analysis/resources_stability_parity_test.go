package analysis

import "testing"

func TestResourcesStabilityAndCohortsParity(t *testing.T) {
	endpoint := map[string]any{"server_pid": 4242, "process_start_ticks": 99999}
	config := map[string]any{"endpoint": endpoint, "telemetry": map[string]any{"interval_ms": 100}}
	requests := []map[string]any{
		{
			"request_id": "r1", "case_id": "c1", "category": "qa",
			"execution_state": "completed", "clock_id": "mono",
			"t_send_ns": 1_000_000_000, "t_terminal_ns": 2_000_000_000,
			"http_response":   map[string]any{"status_code": 200},
			"arrival_capture": map[string]any{"streaming": true},
			"block_arrivals": []any{
				map[string]any{"monotonic_ns": 1_100_000_000},
				map[string]any{"monotonic_ns": 1_100_000_000},
				map[string]any{"monotonic_ns": 1_300_000_000},
			},
		},
		{
			"request_id": "r2", "case_id": "c2", "category": "qa",
			"execution_state": "failed", "error_category": "http_429", "clock_id": "mono",
			"t_send_ns": 2_000_000_000, "t_terminal_ns": 3_000_000_000,
			"http_response": map[string]any{"status_code": 429},
		},
		{
			"request_id": "r3", "case_id": "c3", "category": "qa",
			"execution_state": "cancelled", "error_category": "user_cancel", "clock_id": "mono",
			"t_send_ns": 3_000_000_000, "t_terminal_ns": 3_500_000_000,
		},
	}
	samples := []map[string]any{
		{"metric_name": "service_rss", "phase": "baseline", "request_id": nil, "clock_id": "mono", "read_started_ns": 100, "read_finished_ns": 200, "value": 1000, "missing_reason": nil, "source": "proc:rss", "server_pid": 4242, "process_start_ticks": 99999},
		{"metric_name": "service_rss", "phase": "baseline", "request_id": nil, "clock_id": "mono", "read_started_ns": 300, "read_finished_ns": 400, "value": 2000, "missing_reason": nil, "source": "proc:rss", "server_pid": 4242, "process_start_ticks": 99999},
		{"metric_name": "system_mem_available", "phase": "formal", "request_id": "r1", "clock_id": "mono", "read_started_ns": 1_000_000_000, "read_finished_ns": 1_000_000_000, "value": 8000000, "missing_reason": nil, "source": "proc:meminfo"},
		{"metric_name": "system_mem_available", "phase": "formal", "request_id": "r1", "clock_id": "mono", "read_started_ns": 1_500_000_000, "read_finished_ns": 1_500_000_000, "value": 7500000, "missing_reason": nil, "source": "proc:meminfo"},
		{"metric_name": "service_rss", "phase": "formal", "request_id": "r1", "clock_id": "mono", "read_started_ns": 1_100_000_000, "read_finished_ns": 1_200_000_000, "value": 4000, "missing_reason": nil, "source": "proc:rss", "server_pid": 4242, "process_start_ticks": 99999},
		{"metric_name": "service_cpu_ticks", "phase": "formal", "request_id": "r1", "clock_id": "mono", "read_started_ns": 1_000_000_000, "read_finished_ns": 1_000_000_000, "value": 100, "missing_reason": nil, "server_pid": 4242, "process_start_ticks": 99999, "boot_id": "b1", "source": "proc", "clock_ticks_per_second": 100, "raw_cpu": map[string]any{"user_ticks": 80, "system_ticks": 20}},
		{"metric_name": "service_cpu_ticks", "phase": "formal", "request_id": "r1", "clock_id": "mono", "read_started_ns": 2_000_000_000, "read_finished_ns": 2_000_000_000, "value": 150, "missing_reason": nil, "server_pid": 4242, "process_start_ticks": 99999, "boot_id": "b1", "source": "proc", "clock_ticks_per_second": 100, "raw_cpu": map[string]any{"user_ticks": 120, "system_ticks": 30}},
		{"metric_name": "system_swap_in", "phase": "formal", "request_id": "r1", "clock_id": "mono", "read_started_ns": 1_100_000_000, "read_finished_ns": 1_100_000_000, "value": 5, "missing_reason": nil, "boot_id": "b1", "source": "vmstat", "page_size_bytes": 4096},
		{"metric_name": "system_swap_in", "phase": "formal", "request_id": "r1", "clock_id": "mono", "read_started_ns": 1_900_000_000, "read_finished_ns": 1_900_000_000, "value": 7, "missing_reason": nil, "boot_id": "b1", "source": "vmstat", "page_size_bytes": 4096},
		{"metric_name": "service_rss", "phase": "formal", "request_id": "r2", "clock_id": "mono", "read_started_ns": 2_100_000_000, "read_finished_ns": 2_200_000_000, "value": 5000, "missing_reason": nil, "source": "proc:rss", "server_pid": 9999, "process_start_ticks": 99999},
		{"metric_name": "service_cpu_ticks", "phase": "formal", "request_id": "r2", "clock_id": "mono", "read_started_ns": 2_100_000_000, "read_finished_ns": 2_100_000_000, "value": 200, "missing_reason": nil, "server_pid": 4242, "process_start_ticks": 99999, "boot_id": "b1", "source": "proc", "clock_ticks_per_second": 100, "raw_cpu": map[string]any{"user_ticks": 150, "system_ticks": 50}},
		{"metric_name": "service_cpu_ticks", "phase": "formal", "request_id": "r2", "clock_id": "mono", "read_started_ns": 2_200_000_000, "read_finished_ns": 2_200_000_000, "value": 190, "missing_reason": nil, "server_pid": 4242, "process_start_ticks": 99999, "boot_id": "b1", "source": "proc", "clock_ticks_per_second": 100, "raw_cpu": map[string]any{"user_ticks": 140, "system_ticks": 50}},
		{"metric_name": "temperature", "phase": "formal", "request_id": "r1", "clock_id": "mono", "read_started_ns": 1_200_000_000, "read_finished_ns": 1_250_000_000, "value": 65.5, "missing_reason": nil, "source": "hwmon:pkg", "semantics": "package_temp"},
		{"metric_name": "frequency", "phase": "formal", "request_id": "r1", "clock_id": "mono", "read_started_ns": 1_200_000_000, "read_finished_ns": 1_250_000_000, "value": 2400000, "missing_reason": nil, "source": "cpufreq:cpu0", "semantics": "scaling_cur_freq"},
		{"metric_name": "frequency", "phase": "formal", "request_id": "r1", "clock_id": "mono", "read_started_ns": 1_600_000_000, "read_finished_ns": 1_650_000_000, "value": 3200000, "missing_reason": nil, "source": "cpufreq:cpu0", "semantics": "scaling_cur_freq"},
		{"metric_name": "service_rss", "phase": "residual", "request_id": "r1", "clock_id": "mono", "read_started_ns": 2_010_000_000, "read_finished_ns": 2_020_000_000, "value": 3000, "missing_reason": nil, "source": IdleSource, "server_pid": 4242, "process_start_ticks": 99999},
		{"metric_name": "service_rss", "phase": "residual", "request_id": "r2", "clock_id": "mono", "read_started_ns": 3_010_000_000, "read_finished_ns": 3_020_000_000, "value": 3500, "missing_reason": nil, "source": IdleMacOSSource, "server_pid": 4242, "process_start_ticks": 99999},
	}
	events := []map[string]any{
		{"event_type": "idle_observed", "request_id": "r1", "phase": "residual", "monotonic_ns": 2_005_000_000, "data": map[string]any{"state": "idle"}},
		{"event_type": "idle_observed", "request_id": "r2", "phase": "residual", "monotonic_ns": 3_005_000_000, "data": map[string]any{"state": "idle"}},
	}
	duration := map[string]any{
		"closed_ns": 2_000_000_000,
		"windows": []any{
			map[string]any{"index": 0, "start_ns": 0, "end_ns": 1_000_000_000, "cases": []any{
				map[string]any{"case_id": "c1", "started": 2, "valid_executed": 2, "completed_in_send_cohort": 2, "failed": 0, "median_latency_ns": 500_000_000, "latency_difference_ns": 0, "latency_drift_ratio": 0.0, "missing_reason": nil},
			}},
			map[string]any{"index": 1, "start_ns": 1_000_000_000, "end_ns": 2_000_000_000, "cases": []any{
				map[string]any{"case_id": "c1", "started": 2, "valid_executed": 2, "completed_in_send_cohort": 1, "failed": 1, "median_latency_ns": 600_000_000, "latency_difference_ns": 100_000_000, "latency_drift_ratio": 0.2, "missing_reason": nil},
			}},
			map[string]any{"index": 2, "start_ns": 2_000_000_000, "end_ns": 3_000_000_000, "cases": []any{
				map[string]any{"case_id": "c1", "started": 1, "valid_executed": 0, "completed_in_send_cohort": 0, "failed": 0, "median_latency_ns": nil, "latency_difference_ns": nil, "latency_drift_ratio": nil, "missing_reason": "insufficient_samples"},
			}},
		},
	}
	casesMap := map[string]any{"c1": map[string]any{"case_id": "c1", "category": "qa"}}

	fixture := map[string]any{
		"run": sampleRun("phase2.v1"), "evidence": sampleEvidence(),
		"config": config, "requests": requests, "samples": samples,
		"events": events, "duration": duration, "cases_map": casesMap,
	}
	parsed, raw := roundtripStrict(t, fixture)
	pm := parsed.(map[string]any)
	run, ev, cfg := asMap(pm["run"]), asMapSlice(pm["evidence"]), asMap(pm["config"])
	reqs, samps, evs := asMapSlice(pm["requests"]), asMapSlice(pm["samples"]), asMapSlice(pm["events"])

	reduced, resObs, err := BuildResourceObservations(run, "wl-1", reqs, samps, cfg, ev, true)
	if err != nil {
		t.Fatalf("BuildResourceObservations: %v", err)
	}
	s01, err := LatencyDriftObservations(run, "wl-1", asMap(pm["duration"]), map[string]map[string]any{"c1": {"case_id": "c1", "category": "qa"}}, ev, false)
	if err != nil {
		t.Fatalf("LatencyDriftObservations: %v", err)
	}
	idleSum, idleObs, err := IdleRSSObservations(run, "wl-1", []string{"c1"}, reqs, samps, evs, cfg, ev, false)
	if err != nil {
		t.Fatalf("IdleRSSObservations: %v", err)
	}
	idleEmptySum, idleEmptyObs, err := IdleRSSObservations(run, "wl-1", []string{"c1", "c2", "c3", "c4"}, reqs, samps, evs, cfg, ev, false)
	if err != nil {
		t.Fatalf("IdleRSSObservations empty: %v", err)
	}
	interObs, err := InterTokenObservations(run, "wl-1", reqs, ev, true)
	if err != nil {
		t.Fatalf("InterTokenObservations: %v", err)
	}
	goOut := map[string]any{
		"reduced": reduced, "res_obs": resObs,
		"outcome": OutcomeCohort(reqs), "res_cohort": ResourceCohort(reqs, resObs),
		"s01": s01, "idle_sum": idleSum, "idle_obs": idleObs,
		"idle_empty_sum": idleEmptySum, "idle_empty_obs": idleEmptyObs, "inter_obs": interObs,
	}

	pyScript := `
import json, sys
from inferyard.analysis.resource_observations import build_resource_observations
from inferyard.analysis.input_lengths import outcome_cohort, resource_cohort
from inferyard.analysis.stability_observations import latency_drift_observations, idle_rss_observations, inter_token_observations
from inferyard.contracts.validation import json_bytes

d = json.loads(sys.stdin.read())
reduced, res_obs = build_resource_observations(d["run"], "wl-1", d["requests"], d["samples"], d["config"], d["evidence"], complete=True)
s01 = latency_drift_observations(d["run"], "wl-1", d["duration"], d["cases_map"], d["evidence"], complete=False)
idle_sum, idle_obs = idle_rss_observations(d["run"], "wl-1", ["c1"], d["requests"], d["samples"], d["events"], d["config"], d["evidence"], complete=False)
idle_e_sum, idle_e_obs = idle_rss_observations(d["run"], "wl-1", ["c1", "c2", "c3", "c4"], d["requests"], d["samples"], d["events"], d["config"], d["evidence"], complete=False)
inter = inter_token_observations(d["run"], "wl-1", d["requests"], d["evidence"], complete=True)
out = {
    "reduced": reduced, "res_obs": res_obs,
    "outcome": outcome_cohort(d["requests"]),
    "res_cohort": resource_cohort(d["requests"], res_obs),
    "s01": s01, "idle_sum": idle_sum, "idle_obs": idle_obs,
    "idle_empty_sum": idle_e_sum, "idle_empty_obs": idle_e_obs,
    "inter_obs": inter,
}
sys.stdout.buffer.write(json_bytes(out))
`
	assertParity(t, "resources_stability_cohorts", goOut, runPython(t, pyScript, raw))

	oddRed, oddObs, err := BuildResourceObservations(
		sampleRun("phase2.v1"), "wl-1",
		[]map[string]any{{"request_id": "r1", "category": "qa", "execution_state": "completed", "clock_id": "mono", "t_send_ns": 500, "t_terminal_ns": 1000}},
		[]map[string]any{
			{"metric_name": "service_rss", "phase": "baseline", "request_id": nil, "clock_id": "mono", "read_started_ns": 10, "read_finished_ns": 20, "value": 1000, "missing_reason": nil, "source": "proc", "server_pid": 4242, "process_start_ticks": 99999},
			{"metric_name": "service_rss", "phase": "baseline", "request_id": nil, "clock_id": "mono", "read_started_ns": 30, "read_finished_ns": 40, "value": 1500, "missing_reason": nil, "source": "proc", "server_pid": 4242, "process_start_ticks": 99999},
			{"metric_name": "service_rss", "phase": "baseline", "request_id": nil, "clock_id": "mono", "read_started_ns": 50, "read_finished_ns": 60, "value": 2000, "missing_reason": nil, "source": "proc", "server_pid": 4242, "process_start_ticks": 99999},
		},
		config, sampleEvidence(), true,
	)
	if err != nil {
		t.Fatalf("odd baseline resources: %v", err)
	}
	if v, ok := oddRed["baseline_rss_bytes"].(int64); !ok || v != 1500 {
		t.Fatalf("expected int64(1500) odd baseline median, got %T(%v)", oddRed["baseline_rss_bytes"], oddRed["baseline_rss_bytes"])
	}
	sensorUnavail := 0
	for _, o := range oddObs {
		if (o["metric_id"] == "C07" || o["metric_id"] == "C08") && o["missing_reason"] == "sensor_evidence_unavailable" {
			sensorUnavail++
		}
	}
	if sensorUnavail != 2 {
		t.Fatalf("expected 2 sensor_evidence_unavailable observations, got %d", sensorUnavail)
	}
}
