"""All-observer ABBA contract with a common independent safety/environment guard."""

import asyncio
import os
import time
from statistics import median

from inferyard.contracts.json_digest import digest
from inferyard.contracts.schemas_extensions import TOTAL_OBSERVER_CONTROL as SPEC
from inferyard.contracts.schemas_extensions import TOTAL_TRIAL_CONTROL
from inferyard.contracts.validation import validate_value
from inferyard.errors import EvidenceError

ORDER = ("off", "on", "on", "off")
COVERAGE = (
    "setup", "safety", "boundary", "periodic", "json_validation",
    "append", "snapshot", "flush", "fsync", "seal", "close",
)


def validate_spec(spec):
    validate_value(spec, TOTAL_TRIAL_CONTROL if spec.get("definition") == "total_observer_control.v2" else SPEC, "total_observer_control")
    if len(set(spec["case_ids"])) != len(spec["case_ids"]) or spec["tolerance_ratio"] >= 1:
        raise EvidenceError("total_control_spec_invalid")


def _expected_coverage(spec):
    return [*COVERAGE, *(["offline_reconstruction"] if spec["definition"] == "total_observer_control.v2" else [])]


def assess_total(spec, arms, guard, *, evidence_kind="fixture"):
    validate_spec(spec)
    reasons, pairs = set(), []
    if evidence_kind not in ("fixture", "live"):
        raise EvidenceError("total_control_kind_invalid")
    if len(arms) != 4 or [a.get("mode") for a in arms] != list(ORDER):
        raise EvidenceError("total_control_four_abba_arms_required")
    protocol_hash = digest(spec)
    if guard.get("policy_sha256") != spec["guardian_policy_sha256"]:
        raise EvidenceError("total_control_guard_policy_mismatch")
    samples = guard.get("samples", [])
    if len(samples) < 2:
        reasons.add("independent_guard_samples_missing")
    prev = None
    for s in samples:
        ts = s.get("monotonic_ns")
        if type(ts) is not int or ts < 0 or (prev is not None and ts <= prev):
            raise EvidenceError("total_control_guard_clock_invalid")
        if prev is not None and ts - prev > spec["max_guard_gap_ns"]:
            reasons.add("independent_guard_gap")
        prev = ts
        if s.get("safe") is not True:
            reasons.add("independent_guard_safety_not_verified")
    envs = [s.get("environment_identity") for s in samples]
    if not envs or any(not isinstance(e, dict) or not e or any(v is None for v in e.values()) for e in envs):
        reasons.add("independent_guard_environment_unknown")
    elif any(e != envs[0] for e in envs[1:]):
        reasons.add("independent_guard_environment_changed")
    if evidence_kind == "live":
        from inferyard.analysis.environment import MACOS_FIELDS
        from inferyard.contracts.power_policy import valid_power_policy

        req = {"platform", "kernel", "cpu_model", "ac_online", "governor", "epp"}
        if any(
            not isinstance(e, dict)
            or not (set(MACOS_FIELDS) <= set(e) and valid_power_policy(e.get("macos_power_policy")) if e.get("platform") == "Darwin" else req <= set(e))
            for e in envs
        ):
            reasons.add("independent_guard_environment_unknown")
        policy = guard.get("policy")
        if not isinstance(policy, dict) or digest(policy) != spec["guardian_policy_sha256"]:
            reasons.add("independent_guard_policy_not_authenticated")
        if type(guard.get("process_start_ticks")) is not int or guard["process_start_ticks"] <= 0:
            reasons.add("independent_guard_process_identity_missing")
    coverage = _expected_coverage(spec)
    for mode, arm in zip(ORDER, arms, strict=True):
        if any(arm.get(k) != spec[k] for k in ("tool_source_sha256", "config_sha256", "bundle_sha256")) or arm.get("protocol_sha256") != protocol_hash:
            raise EvidenceError("total_control_arm_identity_mismatch")
        start, end = arm.get("begin_ns"), arm.get("after_close_ns")
        if type(start) is not int or type(end) is not int or end <= start:
            raise EvidenceError("total_control_arm_window_invalid")
        rows = arm.get("requests", [])
        if [r.get("case_id") for r in rows] != spec["case_ids"]:
            raise EvidenceError("total_control_case_order_mismatch")
        for bad, msg in (
            (arm.get("clock_id") != guard.get("clock_id") or not guard.get("clock_id"), "independent_guard_clock_not_bound"),
            (type(guard.get("pid")) is not int or type(arm.get("client_pid")) is not int or guard["pid"] == arm["client_pid"], "guard_not_independent_process"),
            (arm.get("coverage") != (coverage if mode == "on" else []), "total_observer_coverage_incomplete"),
            (spec["definition"] == "total_observer_control.v2" and (arm.get("measurement_path") != "run_trial.v1" or arm.get("trial_plan_sha256") != spec["trial_plan_sha256"]), "total_control_formal_trial_path_not_bound"),
            (not samples or samples[0]["monotonic_ns"] > start or samples[-1]["monotonic_ns"] < end, "independent_guard_does_not_cover_full_arm"),
            (not arm.get("finalized"), "total_control_arm_not_finalized"),
            (any(r.get("state") != "completed" or type(r.get("duration_ns")) is not int or r["duration_ns"] <= 0 or not r.get("output_sha256") for r in rows), "total_control_requests_incomplete"),
        ):
            if bad:
                reasons.add(msg)
        if rows and sum(r.get("duration_ns", 0) for r in rows) > end - start:
            raise EvidenceError("total_control_request_duration_outside_arm")
    if any(a["after_close_ns"] > b["begin_ns"] for a, b in zip(arms, arms[1:], strict=False)):
        raise EvidenceError("total_control_arm_overlap")
    if (arms[-1]["after_close_ns"] - arms[0]["begin_ns"]) / 1e9 > spec["max_wall_seconds"]:
        reasons.add("total_control_frozen_wall_budget_exceeded")
    if any(len({a["requests"][i].get("output_sha256") for a in arms}) != 1 for i in range(len(spec["case_ids"]))):
        reasons.add("total_control_output_work_differs")
    if not reasons:
        for off, on in ((0, 1), (3, 2)):
            a, b = arms[off], arms[on]
            req_changes = [(q["duration_ns"] - p["duration_ns"]) / p["duration_ns"] for p, q in zip(a["requests"], b["requests"], strict=True)]
            full_a, full_b = a["after_close_ns"] - a["begin_ns"], b["after_close_ns"] - b["begin_ns"]
            pairs.append({
                "off_arm": off + 1, "on_arm": on + 1,
                "request_median_change_ratio": median(req_changes),
                "full_lifecycle_change_ratio": (full_b - full_a) / full_a,
            })
    within = bool(pairs) and all(abs(p[k]) <= spec["tolerance_ratio"] for p in pairs for k in ("request_median_change_ratio", "full_lifecycle_change_ratio"))
    return {
        "definition": spec["definition"],
        "evidence_kind": evidence_kind,
        "valid_control": not reasons,
        "within_tolerance": within,
        "pairs": pairs,
        "reasons": sorted(reasons),
        "hardware_qualified": evidence_kind == "live" and not reasons and within,
        "tolerance_ratio": spec["tolerance_ratio"],
        "limitations": [
            "shared_independent_guard_cost_is_common_not_estimated",
            "declared_cases_and_machine_only",
            "not_population_confidence",
            "direct_method_fraction_is_not_causal_slowdown",
        ],
    }


async def run_total(spec, workload, observer_factory, guard, *, clock=time.monotonic_ns, arm_sink=None):
    """Executable four-arm driver; guard lives in another OS process in live mode."""
    validate_spec(spec)
    arms, protocol_hash, coverage = [], digest(spec), _expected_coverage(spec)
    async with asyncio.timeout(spec["max_wall_seconds"]):
        for mode in ORDER:
            if guard.stopped():
                break
            arm = {
                "mode": mode, "client_pid": os.getpid(), "clock_id": guard.clock_id, "begin_ns": clock(),
                "finalized": False, "requests": [], "protocol_sha256": protocol_hash,
                "coverage": coverage if mode == "on" else [],
                **{k: spec[k] for k in ("tool_source_sha256", "config_sha256", "bundle_sha256")},
            }
            arms.append(arm)
            if arm_sink:
                arm_sink(arms)
            observer = observer_factory(mode)
            try:
                await observer.open()
                arm["requests"] = await workload(observer)
            finally:
                await observer.close()
                arm["after_close_ns"] = clock()
                if hasattr(observer, "deferred_evidence"):
                    arm.update(observer.deferred_evidence())
                if arm_sink:
                    arm_sink(arms)
            arm["finalized"] = True
            if arm_sink:
                arm_sink(arms)
    return arms
