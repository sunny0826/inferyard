package analysis

import (
	"slices"
	"strings"
	"testing"
)

func linuxSnapshot(swapIn, swapOut int, gov string, minFreq, maxFreq int) map[string]any {
	return map[string]any{
		"ac_online": true, "profile": "performance", "governor": gov, "epp": "performance",
		"scaling_driver": "amd-pstate-epp", "kernel": "6.12.0", "architecture": "x86_64",
		"cpu_model": "Ryzen", "logical_cpus": 4, "memory_total_bytes": 16_000_000_000,
		"swap_pages": map[string]any{"pswpin": swapIn, "pswpout": swapOut},
		"cpu_policies": map[string]any{
			"source":      "linux.sysfs.cpufreq.policy.v1",
			"online_cpus": []any{0, 1, 2, 3},
			"policies": []any{
				map[string]any{
					"policy_id": "policy0", "affected_cpus": []any{0, 1}, "related_cpus": []any{0, 1},
					"scaling_driver": "amd-pstate-epp", "scaling_governor": gov,
					"energy_performance_preference": "performance",
					"scaling_min_freq": minFreq, "scaling_max_freq": maxFreq,
				},
				map[string]any{
					"policy_id": "policy2", "affected_cpus": []any{2, 3}, "related_cpus": []any{2, 3},
					"scaling_driver": "amd-pstate-epp", "scaling_governor": gov,
					"energy_performance_preference": "performance",
					"scaling_min_freq": minFreq, "scaling_max_freq": maxFreq,
				},
			},
		},
	}
}

func macSnapshot(lpm int, mode any, supported bool) map[string]any {
	pol := map[string]any{
		"source":               PowerPolicySource,
		"ac_online":            true,
		"low_power_mode":       lpm,
		"power_mode":           mode,
		"power_mode_supported": supported,
	}
	return map[string]any{
		"platform": "Darwin", "ac_online": true, "profile": "macos-low-power:0",
		"macos_power_policy": pol, "kernel": "24.0.0", "architecture": "arm64",
		"cpu_model": "Apple M3", "logical_cpus": 8, "memory_total_bytes": 32_000_000_000,
		"swap_pages": map[string]any{"pswpin": 10, "pswpout": 20},
	}
}

func TestExternalCPUAndEnvironmentContracts(t *testing.T) {
	ep := map[string]any{"server_pid": 100, "process_start_ticks": 5000}
	linuxCond := map[string]any{
		"ac_online": true, "profile": "performance", "governor": "performance", "epp": "performance",
	}
	reqs := []map[string]any{
		{"request_id": "r1", "execution_state": "completed", "t_send_ns": 1_000_000_000, "t_terminal_ns": 1_500_000_000},
		{"request_id": "r2", "execution_state": "completed", "t_send_ns": 1_500_000_000, "t_terminal_ns": 2_000_000_000},
	}
	envObs := []map[string]any{
		{"monotonic_ns": 1_000_000_000, "snapshot": linuxSnapshot(0, 0, "performance", 400000, 4000000)},
		{"monotonic_ns": 1_500_000_000, "snapshot": linuxSnapshot(0, 0, "performance", 400000, 4000000)},
		{"monotonic_ns": 2_000_000_000, "snapshot": linuxSnapshot(0, 0, "performance", 400000, 4000000)},
	}
	extLinux := []map[string]any{
		{"source": ExternalCPULinuxSource, "phase": "formal", "request_id": "r1", "read_started_ns": 900_000_000, "read_finished_ns": 900_000_000, "server_pid": 100, "process_start_ticks": 5000, "boot_id": "boot1", "clock_ticks_per_second": 100, "host_ticks": []any{100, 0, 50, 800, 50, 0, 0, 0}, "service_ticks": 100, "missing_reason": nil},
		{"source": ExternalCPULinuxSource, "phase": "formal", "request_id": "r1", "read_started_ns": 1_500_000_000, "read_finished_ns": 1_500_000_000, "server_pid": 100, "process_start_ticks": 5000, "boot_id": "boot1", "clock_ticks_per_second": 100, "host_ticks": []any{140, 0, 60, 1000, 50, 0, 0, 0}, "service_ticks": 145, "missing_reason": nil},
		{"source": ExternalCPULinuxSource, "phase": "formal", "request_id": "r2", "read_started_ns": 2_100_000_000, "read_finished_ns": 2_100_000_000, "server_pid": 100, "process_start_ticks": 5000, "boot_id": "boot1", "clock_ticks_per_second": 100, "host_ticks": []any{180, 0, 70, 1200, 50, 0, 0, 0}, "service_ticks": 190, "missing_reason": nil},
	}
	extMac := []map[string]any{
		{"source": ExternalCPUMacOSSource, "phase": "formal", "request_id": "r1", "read_started_ns": 900_000_000, "read_finished_ns": 900_000_000, "server_pid": 100, "process_start_ticks": 5000, "boot_id": "mac1", "clock_ticks_per_second": ExternalCPUMacOSTicksPerSecond, "host_ticks": []any{1000, 0, 500, 8500}, "service_ticks": 1000, "missing_reason": nil},
		{"source": ExternalCPUMacOSSource, "phase": "formal", "request_id": "r1", "read_started_ns": 1_200_000_000, "read_finished_ns": 1_200_000_000, "server_pid": 100, "process_start_ticks": 5000, "boot_id": "mac1", "clock_ticks_per_second": ExternalCPUMacOSTicksPerSecond, "host_ticks": nil, "service_ticks": nil, "missing_reason": "source_unavailable"},
		{"source": ExternalCPUMacOSSource, "phase": "formal", "request_id": "r1", "read_started_ns": 1_400_000_000, "read_finished_ns": 1_400_000_000, "server_pid": 100, "process_start_ticks": 5000, "boot_id": "mac1", "clock_ticks_per_second": ExternalCPUMacOSTicksPerSecond, "host_ticks": []any{1200, 0, 600, 9200}, "service_ticks": 1150, "missing_reason": nil},
		{"source": ExternalCPUMacOSSource, "phase": "formal", "request_id": "r2", "read_started_ns": 1_600_000_000, "read_finished_ns": 1_600_000_000, "server_pid": 100, "process_start_ticks": 5000, "boot_id": "mac1", "clock_ticks_per_second": ExternalCPUMacOSTicksPerSecond, "host_ticks": []any{1300, 0, 650, 9500}, "service_ticks": 1280, "missing_reason": nil},
	}
	sched := []map[string]any{
		{"scheduled_ns": 1_000_000_000, "actual_ns": 1_005_000_000, "late_ns": 5_000_000, "collector_work_ns": 1_000_000},
		{"kind": "resource_boundary", "read_started_ns": 1_000_000_000, "read_finished_ns": 1_002_000_000},
		{"scheduled_ns": 1_500_000_000, "actual_ns": 1_510_000_000, "late_ns": 10_000_000, "collector_work_ns": 2_000_000},
	}
	policy := map[string]any{"max_external_cpu_percent": 10.0, "max_external_interval_seconds": 1.0}
	cfg := map[string]any{"conditions": linuxCond, "endpoint": ep, "telemetry": map[string]any{"interval_ms": 500}}

	macStart := macSnapshot(0, "unsupported", false)
	macEnd := macSnapshot(1, "unsupported", false)
	macCond := map[string]any{"ac_online": true, "macos_power_policy": macStart["macos_power_policy"]}

	brokenEnd := linuxSnapshot(1, 0, "powersave", 500000, 400000)
	brokenCond := map[string]any{"ac_online": true, "governor": "performance", "epp": "balance_performance", "require_epp_match": false}

	fixture := map[string]any{
		"linux_start": linuxSnapshot(0, 0, "performance", 400000, 4000000),
		"linux_end":   linuxSnapshot(0, 0, "performance", 400000, 4000000),
		"broken_end":  brokenEnd,
		"broken_cond": brokenCond,
		"env_obs":     envObs,
		"reqs":        reqs,
		"ext_linux":   extLinux,
		"ext_mac":     extMac,
		"sched":       sched,
		"policy":      policy,
		"config":      cfg,
		"mac_start":   macStart,
		"mac_end":     macEnd,
		"mac_cond":    macCond,
		"ref_start":   map[string]any{"path": "environment.start.json", "sha256": strings.Repeat("1", 64)},
		"ref_end":     map[string]any{"path": "environment.end.json", "sha256": strings.Repeat("2", 64)},
		"ref_env":     map[string]any{"path": "environment.jsonl", "sha256": strings.Repeat("3", 64)},
		"ref_sched":   map[string]any{"path": "schedule.jsonl", "sha256": strings.Repeat("4", 64)},
		"ref_ext":     map[string]any{"path": "external-cpu.jsonl", "sha256": strings.Repeat("5", 64)},
	}
	parsed, _ := roundtripStrict(t, fixture)
	pm := parsed.(map[string]any)
	cfgP := asMap(pm["config"])
	reqsP := asMapSlice(pm["reqs"])
	envObsP := asMapSlice(pm["env_obs"])
	schedP := asMapSlice(pm["sched"])
	polP := asMap(pm["policy"])

	mcFull, err := MeasurementContext(MeasurementContextInput{
		Start:             SealedArtifact{Sealed: true, Snapshot: asMap(pm["linux_start"]), EvidenceRef: asMap(pm["ref_start"])},
		End:               SealedArtifact{Sealed: true, Snapshot: asMap(pm["linux_end"]), EvidenceRef: asMap(pm["ref_end"])},
		EnvironmentLog:    SealedArtifact{Sealed: true, Records: envObsP, EvidenceRef: asMap(pm["ref_env"])},
		ScheduleLog:       SealedArtifact{Sealed: true, Records: schedP, EvidenceRef: asMap(pm["ref_sched"])},
		ExternalCPULog:    SealedArtifact{Sealed: true, Records: asMapSlice(pm["ext_linux"]), EvidenceRef: asMap(pm["ref_ext"])},
		Config:            cfgP,
		Requests:          reqsP,
		PerformancePolicy: polP,
	})
	if err != nil {
		t.Fatalf("MeasurementContext full: %v", err)
	}
	assertCanonicalValid(t, "mc_full", mcFull)
	if envMap := asMap(mcFull["environment"]); !asBool(envMap["stable_observed_environment"]) {
		t.Fatalf("expected mc_full environment.stable_observed_environment=true, got %#v", envMap)
	}
	if extMap := asMap(mcFull["external_cpu"]); extMap == nil || asInt64(extMap["valid_intervals"]) == 0 {
		t.Fatalf("unexpected mc_full external_cpu: %#v", extMap)
	}

	mcPartial, err := MeasurementContext(MeasurementContextInput{
		Start:          SealedArtifact{Sealed: false},
		End:            SealedArtifact{Sealed: true, Snapshot: asMap(pm["linux_end"]), EvidenceRef: asMap(pm["ref_end"])},
		EnvironmentLog: SealedArtifact{Sealed: true, Records: envObsP, TruncationIssues: []string{"truncated_tail"}, EvidenceRef: asMap(pm["ref_env"])},
		ScheduleLog:    SealedArtifact{Sealed: false},
		ExternalCPULog: SealedArtifact{Sealed: false},
		Config:         cfgP,
		Requests:       reqsP,
	})
	if err != nil {
		t.Fatalf("MeasurementContext partial: %v", err)
	}
	assertCanonicalValid(t, "mc_partial", mcPartial)
	if envMap := asMap(mcPartial["environment"]); asBool(envMap["stable_observed_environment"]) {
		t.Fatalf("expected mc_partial stable_observed_environment=false, got %#v", envMap)
	}

	envBroken, err := AssessEnvironment(asMap(pm["linux_start"]), asMap(pm["broken_end"]), envObsP, asMap(pm["broken_cond"]), reqsP)
	if err != nil {
		t.Fatalf("AssessEnvironment broken: %v", err)
	}
	assertCanonicalValid(t, "env_broken", envBroken)
	if asBool(envBroken["stable_observed_environment"]) {
		t.Fatalf("expected broken environment stable_observed_environment=false: %#v", envBroken)
	}
	reasons := asStringSlice(envBroken["reasons"])
	if len(reasons) == 0 || !slices.Contains(reasons, "system_swap_activity:pswpin") || !slices.Contains(reasons, "cpu_policy_changed") {
		t.Fatalf("expected system_swap_activity:pswpin and cpu_policy_changed in broken reasons, got %v", reasons)
	}

	envMac, err := AssessEnvironment(asMap(pm["mac_start"]), asMap(pm["mac_end"]), []map[string]any{
		{"monotonic_ns": int64(1_200_000_000), "snapshot": asMap(pm["mac_start"])},
	}, asMap(pm["mac_cond"]), reqsP)
	if err != nil {
		t.Fatalf("AssessEnvironment mac: %v", err)
	}
	assertCanonicalValid(t, "env_mac", envMac)
	if asBool(envMac["stable_observed_environment"]) {
		t.Fatalf("expected mac low_power_mode drift stable_observed_environment=false: %#v", envMac)
	}

	extMacRed, err := ReduceExternalCPU(asMapSlice(pm["ext_mac"]), asMap(cfgP["endpoint"]), 500)
	if err != nil {
		t.Fatalf("ReduceExternalCPU mac: %v", err)
	}
	assertCanonicalValid(t, "ext_mac", extMacRed)
	extMacWin := AssessExternalCPUWindows(extMacRed, reqsP, polP)
	assertCanonicalValid(t, "ext_mac_w", extMacWin)
	if asBool(extMacWin["all_requests_eligible"]) {
		t.Fatalf("expected mac external cpu window with source_unavailable gap to fail, got %#v", extMacWin)
	}

	// Verify exact EvidenceError codes on malformed offline artifacts.
	if _, err := AssessEnvironment(linuxSnapshot(0, 0, "performance", 400, 800), linuxSnapshot(0, 0, "performance", 400, 800), []map[string]any{
		{"monotonic_ns": 100, "snapshot": linuxSnapshot(0, 0, "performance", 400, 800)},
		{"monotonic_ns": 100, "snapshot": linuxSnapshot(0, 0, "performance", 400, 800)},
	}, linuxCond, reqs); err == nil || err.Error() != "environment_clock_not_increasing" {
		t.Fatalf("expected environment_clock_not_increasing, got %v", err)
	}
	if _, err := AssessSchedule([]map[string]any{{"kind": "resource_boundary", "read_started_ns": 200, "read_finished_ns": 100}}, 100); err == nil || err.Error() != "invalid_resource_boundary_schedule" {
		t.Fatalf("expected invalid_resource_boundary_schedule, got %v", err)
	}
	if _, err := ReduceExternalCPU([]map[string]any{
		{"source": ExternalCPULinuxSource, "read_started_ns": 10, "read_finished_ns": 20, "server_pid": 999, "process_start_ticks": 5000},
	}, ep, 100); err == nil || err.Error() != "external_cpu_process_binding_mismatch" {
		t.Fatalf("expected external_cpu_process_binding_mismatch, got %v", err)
	}
}
