package analysis

import (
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

func TestExternalCPUAndEnvironmentParity(t *testing.T) {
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

	brokenEnd := linuxSnapshot(1, 0, "powersave", 500000, 400000) // swap activity, gov changed, min>max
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
	parsed, raw := roundtripStrict(t, fixture)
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
	envBroken, err := AssessEnvironment(asMap(pm["linux_start"]), asMap(pm["broken_end"]), envObsP, asMap(pm["broken_cond"]), reqsP)
	if err != nil {
		t.Fatalf("AssessEnvironment broken: %v", err)
	}
	envMac, err := AssessEnvironment(asMap(pm["mac_start"]), asMap(pm["mac_end"]), []map[string]any{
		{"monotonic_ns": int64(1_200_000_000), "snapshot": asMap(pm["mac_start"])},
	}, asMap(pm["mac_cond"]), reqsP)
	if err != nil {
		t.Fatalf("AssessEnvironment mac: %v", err)
	}
	extMacRed, err := ReduceExternalCPU(asMapSlice(pm["ext_mac"]), asMap(cfgP["endpoint"]), 500)
	if err != nil {
		t.Fatalf("ReduceExternalCPU mac: %v", err)
	}
	extMacWin := AssessExternalCPUWindows(extMacRed, reqsP, polP)

	goOut := map[string]any{
		"mc_full":    mcFull,
		"mc_partial": mcPartial,
		"env_broken": envBroken,
		"env_mac":    envMac,
		"ext_mac":    extMacRed,
		"ext_mac_w":  extMacWin,
	}

	pyScript := `
import json, sys
from inferyard.analysis.environment import assess_environment, measurement_context
from inferyard.platforms.external_cpu import reduce_external_cpu, assess_windows
from inferyard.contracts.validation import json_bytes

d = json.loads(sys.stdin.read())

class FakeReads:
    def __init__(self, obs, logs, refs):
        self.obs, self.logs, self.refs = obs, logs, refs
    def has_observation(self, name, *, stage=None):
        return (name, stage) in self.obs
    def observation(self, name, *, stage=None):
        return self.obs[(name, stage)]
    def observation_reference(self, name, *, stage=None, key=None):
        return self.refs.get((name, stage))
    def checked_jsonl(self, name):
        return self.logs[name]
    def log_reference(self, name):
        return self.refs[name]
    def observation_member_sealed(self, name, manifest, *, stage=None):
        return f"environment.{stage}.json" in manifest
    def observation_file(self, name, *, stage=None):
        return f"environment.{stage}.json"

# Note: observation_sealed checks reads.layout_version == 2 or file in manifest_files
full_reads = FakeReads(
    {("environment", "start"): d["linux_start"], ("environment", "end"): d["linux_end"]},
    {"environment.jsonl": (d["env_obs"], []), "schedule.jsonl": (d["sched"], []), "external-cpu.jsonl": (d["ext_linux"], [])},
    {("environment", "start"): d["ref_start"], ("environment", "end"): d["ref_end"], "environment.jsonl": d["ref_env"], "schedule.jsonl": d["ref_sched"], "external-cpu.jsonl": d["ref_ext"]},
)
full_reads.layout_version = 1
full_manifest = {"environment.start.json": "1", "environment.end.json": "2", "environment.jsonl": "3", "schedule.jsonl": "4", "external-cpu.jsonl": "5"}

part_reads = FakeReads(
    {("environment", "end"): d["linux_end"]},
    {"environment.jsonl": (d["env_obs"], ["truncated_tail"])},
    {("environment", "end"): d["ref_end"], "environment.jsonl": d["ref_env"]},
)
part_reads.layout_version = 1
part_manifest = {"environment.end.json": "2", "environment.jsonl": "3"}

ext_mac = reduce_external_cpu(d["ext_mac"], d["config"]["endpoint"], 500)
out = {
    "mc_full": measurement_context(None, full_manifest, d["config"], d["reqs"], performance_policy=d["policy"], reads=full_reads),
    "mc_partial": measurement_context(None, part_manifest, d["config"], d["reqs"], performance_policy=None, reads=part_reads),
    "env_broken": assess_environment(d["linux_start"], d["broken_end"], d["env_obs"], d["broken_cond"], d["reqs"]),
    "env_mac": assess_environment(d["mac_start"], d["mac_end"], [{"monotonic_ns": 1_200_000_000, "snapshot": d["mac_start"]}], d["mac_cond"], d["reqs"]),
    "ext_mac": ext_mac,
    "ext_mac_w": assess_windows(ext_mac, d["reqs"], d["policy"]),
}
sys.stdout.buffer.write(json_bytes(out))
`
	assertParity(t, "external_cpu_and_environment", goOut, runPython(t, pyScript, raw))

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
