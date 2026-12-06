"""Rebuild the bounded, outside-request baseline environment qualification."""

from inferyard.analysis.environment import assess_environment
from inferyard.errors import EvidenceError
from inferyard.evidence.engine_capabilities import observation_sealed
from inferyard.evidence.trial_reads import environment_reads
from inferyard.platforms.boundary_observer import boundary_contract
from inferyard.platforms.external_cpu import reduce_external_cpu
from inferyard.platforms.external_cpu_windows import assess_windows

LIMITATIONS = [
    "bracketing_cpu_average_not_instantaneous_external_load",
    "environment_changes_between_boundaries_unknown",
    "guards_outside_latency_can_affect_cache_and_request_spacing",
    "no_periodic_sampler_schedule_claim_for_baseline_arm",
]


def _group_records(records):
    by_request, last = {}, -1
    for rec in records:
        start, end = rec.get("read_started_ns"), rec.get("read_finished_ns")
        if (
            type(start) is not int or type(end) is not int or start < max(0, last) or end < start
            or rec.get("boundary") not in ("before_send", "after_terminal")
            or not isinstance(rec.get("environment"), dict) or not isinstance(rec.get("cpu"), dict)
        ):
            raise EvidenceError("invalid_boundary_environment_record")
        last, cpu = end, rec["cpu"]
        c_start, c_end = cpu.get("read_started_ns"), cpu.get("read_finished_ns")
        if (
            cpu.get("phase") != rec.get("phase") or cpu.get("request_id") != rec.get("request_id")
            or type(c_start) is not int or type(c_end) is not int
            or not start <= c_start <= c_end <= end
        ):
            raise EvidenceError("boundary_cpu_observation_binding_mismatch")
        by_request.setdefault(rec.get("request_id"), []).append(rec)
    return by_request


def qualify_boundary_environment(root, data, sealed, *, reads=None):
    reads = environment_reads(root) if reads is None else reads
    if not (observation_sealed(reads, "boundary_observer", sealed) and "request-environment.jsonl" in sealed):
        return {"eligible": False, "reasons": ["boundary_environment_evidence_missing"], "evidence_refs": []}
    observed = reads.observation("boundary_observer")
    collector = observed.get("collector", "linux-resource.v2")
    if collector not in ("linux-resource.v2", "macos-resource.v1") or observed != boundary_contract(collector=collector):
        raise EvidenceError("boundary_observer_contract_mismatch")
    records, issues = reads.checked_jsonl("request-environment.jsonl")
    if issues:
        raise EvidenceError("invalid_boundary_environment_log")
    evidence = [reads.observation_reference("boundary_observer"), reads.log_reference("request-environment.jsonl")]
    by_request = _group_records(records)
    policy = data["plan"]["experiment"].get("performance_environment")
    reasons = set() if policy is not None else {"performance_environment_policy_missing"}
    observations, windows, requests = [], [], data["requests"]
    if not requests:
        reasons.add("request_execution_scope_incomplete")
    for req in requests:
        key = req["request_id"]
        if not isinstance(key, str) or not key:
            reasons.add(f"boundary_window_incomplete:{req.get('case_id') or 'not_executed'}")
            continue
        pair, left, right = by_request.get(key, []), req.get("t_send_ns"), req.get("t_terminal_ns")
        if (
            len(pair) != 2 or [r["boundary"] for r in pair] != ["before_send", "after_terminal"]
            or any(r["phase"] != "formal" for r in pair) or type(left) is not int or type(right) is not int
            or right <= left or req["execution_state"] not in ("completed", "failed")
        ):
            reasons.add(f"boundary_window_incomplete:{key}")
            continue
        if pair[0]["read_finished_ns"] > left or pair[1]["read_started_ns"] < right:
            reasons.add(f"boundary_observation_inside_request:{key}")
            continue
        observations.extend(
            {"monotonic_ns": (r["read_started_ns"] + r["read_finished_ns"]) // 2, "snapshot": r["environment"]}
            for r in pair
        )
        if policy is not None:
            interval_ms = max(1, int(policy["max_external_interval_seconds"] * 500))
            reduction = reduce_external_cpu([r["cpu"] for r in pair], data["config"]["endpoint"], interval_ms)
            window = assess_windows(reduction, [req], policy)["requests"][0]
            windows.append(window)
            if not window["eligible"]:
                reasons.update(f"{key}:{reason}" for reason in window["reasons"])
    endpoints = [
        reads.observation("environment", stage=s)
        if observation_sealed(reads, "environment", sealed, stage=s)
        else {}
        for s in ("start", "end")
    ]
    environment = assess_environment(
        endpoints[0], endpoints[1], observations, data["config"]["conditions"], []
    )
    reasons.update(environment["reasons"])
    return {
        "definition": "outside_request_environment_qualification.v1",
        "eligible": not reasons,
        "reasons": sorted(reasons),
        "evidence_refs": evidence,
        "request_windows": windows,
        "environment": environment,
        "limitations": list(LIMITATIONS),
    }
