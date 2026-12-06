"""Evidence-backed environment identity, stability, and collector schedule diagnostics."""

from inferyard.contracts.environment_admission import requires_match
from inferyard.errors import EvidenceError
from inferyard.evidence.engine_capabilities import observation_sealed
from inferyard.evidence.trial_reads import environment_reads
from inferyard.platforms.cpu_policy import assess as assess_cpu_policies
from inferyard.platforms.external_cpu import reduce_external_cpu
from inferyard.platforms.external_cpu_windows import assess_windows

LINUX_FIELDS = (
    "ac_online",
    "profile",
    "governor",
    "epp",
    "scaling_driver",
    "kernel",
    "architecture",
    "cpu_model",
    "logical_cpus",
    "memory_total_bytes",
)
MACOS_FIELDS = (
    "platform",
    "ac_online",
    "profile",
    "macos_power_policy",
    "kernel",
    "architecture",
    "cpu_model",
    "logical_cpus",
    "memory_total_bytes",
)
FIELDS = LINUX_FIELDS


def fields(snapshots, *, include_policy=False):
    if any(s.get("platform") == "Darwin" for s in snapshots):
        return MACOS_FIELDS
    return (*LINUX_FIELDS, "cpu_policies") if include_policy else LINUX_FIELDS


def assess_environment(start, end, observations, conditions, requests):
    reasons = set()
    if not start or not end:
        reasons.add("environment_endpoints_missing")
    snapshots, times = [start], []
    for item in observations:
        if (
            type(item.get("monotonic_ns")) is not int
            or item["monotonic_ns"] < 0
            or type(item.get("snapshot")) is not dict
        ):
            raise EvidenceError("invalid_environment_observation")
        times.append(item["monotonic_ns"])
        snapshots.append(item["snapshot"])
    snapshots.append(end)
    if not times:
        reasons.add("environment_timeline_missing")
    if any(b <= a for a, b in zip(times, times[1:], strict=False)):
        raise EvidenceError("environment_clock_not_increasing")
    for field in fields(snapshots):
        values = [s.get(field) for s in snapshots]
        if any(v is None for v in values):
            reasons.add("environment_unknown:" + field)
        elif any(v != values[0] for v in values[1:]):
            reasons.add("environment_changed:" + field)
        if (
            field in conditions
            and requires_match(conditions, field)
            and any(v != conditions[field] for v in values)
        ):
            reasons.add("frozen_environment_mismatch:" + field)
    for field in ("pswpin", "pswpout"):
        values = [s.get("swap_pages", {}).get(field) for s in snapshots]
        if any(type(v) is not int or v < 0 for v in values):
            reasons.add("swap_counter_unknown:" + field)
        elif any(b < a for a, b in zip(values, values[1:], strict=False)):
            reasons.add("swap_counter_reset:" + field)
        elif values[-1] > values[0]:
            reasons.add("system_swap_activity:" + field)
    gaps = []
    for row in requests:
        left, right = row.get("t_send_ns"), row.get("t_terminal_ns")
        if left is None or right is None:
            continue
        inside = [t for t in times if left <= t <= right]
        points = [left, *inside, right]
        gap = max((b - a for a, b in zip(points, points[1:], strict=False)), default=0)
        gaps.append(gap)
        if not inside and not any(abs(t - left) <= 1_000_000_000 for t in times):
            reasons.add("environment_request_window_unobserved")
        if gap > 2_000_000_000:
            reasons.add("environment_sampling_gap")
    if any(s.get("platform") == "Darwin" for s in snapshots):
        from inferyard.platforms.power_macos import assess

        policies = assess([s.get("macos_power_policy") for s in snapshots], conditions)
    else:
        policies = assess_cpu_policies([s.get("cpu_policies") for s in snapshots], conditions)
    reasons.update(policies["reasons"])
    return {
        "cpu_policies": policies,
        "stable_observed_environment": not reasons,
        "reasons": sorted(reasons),
        "observation_count": len(times),
        "largest_request_gap_ns": max(gaps, default=None),
        "limitations": [
            "changes_between_observations_unknown",
            "cpu_policy_inventory_missing_or_incomplete"
            if not policies["complete_and_stable"]
            else "cpu_policies_observed_not_atomic",
            "external_load_not_fully_observed",
        ],
        "comparison_eligible": False,
    }


def assess_schedule(records, interval_ms):
    periodic, boundaries = [], []
    for row in records:
        if row.get("kind") == "resource_boundary":
            left, right = row.get("read_started_ns"), row.get("read_finished_ns")
            if type(left) is not int or type(right) is not int or left < 0 or right < left:
                raise EvidenceError("invalid_resource_boundary_schedule")
            boundaries.append(right - left)
            continue
        if any(
            type(row.get(k)) is not int or row[k] < 0
            for k in ("scheduled_ns", "actual_ns", "late_ns", "collector_work_ns")
        ):
            raise EvidenceError("invalid_collector_schedule")
        periodic.append(row)
    return {
        "periodic_samples": len(periodic),
        "boundary_samples": len(boundaries),
        "max_work_ns": max((r["collector_work_ns"] for r in periodic), default=None),
        "max_late_ns": max((r["late_ns"] for r in periodic), default=None),
        "work_exceeds_interval_count": sum(
            r["collector_work_ns"] > interval_ms * 1_000_000 for r in periodic
        ),
        "boundary_work_ns": sum(boundaries),
        "overhead_gate": "not_verified",
        "limitations": [
            "schedule_cost_is_not_workload_perturbation",
            "frozen_abba_overhead_experiment_required",
        ],
    }


def environment_qualification(environment, external_requests, schedule, requests, interval_ms):
    """Environmental prerequisite only; workload comparability and overhead are separate."""
    reasons = set(environment["reasons"])
    for cond, msg in (
        (not environment["stable_observed_environment"], "environment_not_stable_and_complete"),
        (not environment["cpu_policies"]["complete_and_stable"], "cpu_policy_qualification_failed"),
        (not external_requests["all_requests_eligible"], "external_load_qualification_failed"),
        (
            not requests or any(r["execution_state"] not in ("completed", "failed") for r in requests),
            "request_execution_scope_incomplete",
        ),
        (schedule["periodic_samples"] == 0, "collector_schedule_missing"),
        (bool(schedule["work_exceeds_interval_count"]), "collector_work_exceeds_interval"),
        (
            schedule["max_late_ns"] is None or schedule["max_late_ns"] > interval_ms * 2_000_000,
            "collector_schedule_lateness_unknown_or_excessive",
        ),
    ):
        if cond:
            reasons.add(msg)
    for row in external_requests["requests"]:
        reasons.update(row["reasons"])
    return {
        "definition": "observed_environment_qualification.v1",
        "eligible": not reasons,
        "reasons": sorted(reasons),
        "request_count": len(requests),
        "limitations": [
            "sampled_conditions_not_proof_of_continuous_stationarity",
            "external_load_is_bracketing_interval_average",
            "environment_prerequisite_not_pair_comparison_authorization",
            "matching_workload_collector_overhead_evidence_still_required",
        ],
    }


def measurement_context(
    root, manifest_files, config, requests, *, performance_policy=None, reads=None
):
    reads = reads if reads is not None else environment_reads(root)
    evidence, missing, data = [], [], {}
    for name in ("start", "end", "environment.jsonl", "schedule.jsonl"):
        endpoint = name in ("start", "end")
        sealed = (
            observation_sealed(reads, "environment", manifest_files, stage=name)
            if endpoint
            else name in manifest_files
        )
        if not sealed:
            missing.append("unsealed_or_missing:" + (f"environment.{name}.json" if endpoint else name))
            data[name] = {} if endpoint else []
            continue
        if endpoint:
            data[name] = reads.observation("environment", stage=name)
            if type(data[name]) is not dict:
                raise EvidenceError("invalid_environment_snapshot")
            evidence.append(reads.observation_reference("environment", stage=name))
        else:
            data[name], truncated = reads.checked_jsonl(name)
            missing.extend(name + ":" + issue for issue in truncated)
            evidence.append(reads.log_reference(name))
    environment = assess_environment(
        data["start"], data["end"], data["environment.jsonl"], config["conditions"], requests
    )
    environment["reasons"] = sorted(set(environment["reasons"] + missing))
    environment["stable_observed_environment"] &= not missing
    external = []
    if "external-cpu.jsonl" in manifest_files:
        external, issues = reads.checked_jsonl("external-cpu.jsonl")
        if issues:
            raise EvidenceError("invalid_external_cpu_jsonl")
        evidence.append(reads.log_reference("external-cpu.jsonl"))
    interval_ms = config["telemetry"]["interval_ms"]
    external = reduce_external_cpu(external, config["endpoint"], interval_ms)
    external_requests = assess_windows(external, requests, performance_policy)
    schedule = assess_schedule(data["schedule.jsonl"], interval_ms)
    return {
        "environment_qualification": environment_qualification(
            environment, external_requests, schedule, requests, interval_ms
        ),
        "external_cpu": external,
        "external_cpu_requests": external_requests,
        "environment": environment,
        "collector_schedule": schedule,
        "evidence_refs": evidence,
        "performance_comparison_eligible": False,
    }
