"""ABBA overhead protocol freezing/assessment and exact observed-workload applicability binding."""

import hashlib
import math
from importlib import import_module
from statistics import median

from inferyard import SCHEMA_VERSION
from inferyard.contracts.validation import json_bytes
from inferyard.errors import EvidenceError
from inferyard.evidence.journal import trial_for
from inferyard.evidence.storage import sha256_file
from inferyard.evidence.trial_evidence import TrialEvidence, verify_reference
from inferyard.platforms.boundary_observer import boundary_contract
from inferyard.platforms.environment_observer import observer_contract

ORDER = ("off", "on", "on", "off")
_HEX = set("0123456789abcdef")
_EXTRA_CONTRACTS = (
    ("first_event_contract", "first_event_assessments", "first_event_overhead", "first_event_overhead_requires_boundary_observer"),
    ("engine_rate_contract", "engine_rate_assessments", "engine_overhead", "engine_rate_overhead_requires_boundary_observer"),
    ("block_gap_contract", "block_gap_assessments", "block_overhead", "block_gap_overhead_requires_boundary_observer"),
)
_PROTOCOL_KEYS = (
    "case_ids", "interval_ms", "tolerance_ratio", "max_wall_seconds",
    "config_sha256", "bundle_sha256", "tool_source_sha256",
)


def freeze_protocol(
    *, case_ids, interval_ms, tolerance_ratio, max_wall_seconds,
    config_sha256, bundle_sha256, tool_source_sha256,
    common_observer=False, boundary_observer=False,
    first_event_tolerance_ratio=None, engine_rate_tolerance_ratio=None,
    block_gap_tolerance_ms=None, resource_collector="linux-resource.v2",
):
    if resource_collector not in ("linux-resource.v2", "macos-resource.v1"):
        raise EvidenceError("unsupported_overhead_collector")
    if not case_ids or len(set(case_ids)) != len(case_ids) or any(type(c) is not str or not c for c in case_ids):
        raise EvidenceError("overhead_requires_unique_frozen_cases")
    if type(interval_ms) is not int or interval_ms <= 0:
        raise EvidenceError("invalid_overhead_interval")
    if type(tolerance_ratio) not in (int, float) or not math.isfinite(tolerance_ratio) or not 0 <= tolerance_ratio < 1:
        raise EvidenceError("invalid_overhead_tolerance")
    if type(max_wall_seconds) not in (int, float) or not math.isfinite(max_wall_seconds) or max_wall_seconds <= 0:
        raise EvidenceError("invalid_overhead_wall_budget")
    if any(type(h) is not str or len(h) != 64 or not (set(h) <= _HEX) for h in (config_sha256, bundle_sha256, tool_source_sha256)):
        raise EvidenceError("invalid_overhead_identity")
    if type(common_observer) is not bool or type(boundary_observer) is not bool or (common_observer and boundary_observer):
        raise EvidenceError("invalid_overhead_observer_mode")
    protocol = {
        "schema_version": SCHEMA_VERSION, "kind": "collector_overhead_abba.v1",
        "order": list(ORDER), "case_ids": list(case_ids), "interval_ms": interval_ms,
        "tolerance_ratio": tolerance_ratio, "max_wall_seconds": max_wall_seconds,
        "config_sha256": config_sha256, "bundle_sha256": bundle_sha256, "tool_source_sha256": tool_source_sha256,
        "statistic": "max_absolute_adjacent_pair_case_median_relative_latency_change",
        "output_policy": "identical_content_reasoning_and_token_counts_per_case",
        "scope": "declared_workload_and_interval_only",
    }
    if resource_collector != "linux-resource.v2":
        protocol["resource_collector"] = resource_collector
    if common_observer:
        protocol.update(
            kind="collector_overhead_abba.v2",
            observer=observer_contract(interval_ms, collector=resource_collector),
            scope="incremental_resource_collection_with_common_environment_observer",
        )
    if boundary_observer:
        protocol.update(
            kind="collector_overhead_abba.v3",
            boundary_observer=boundary_contract(collector=resource_collector),
            scope="full_in_request_collection_with_shared_outside_request_guards",
        )
    for (contract_key, _, mod_name, err_reason), val in zip(
        _EXTRA_CONTRACTS, (first_event_tolerance_ratio, engine_rate_tolerance_ratio, block_gap_tolerance_ms), strict=True
    ):
        if val is not None:
            if not boundary_observer:
                raise EvidenceError(err_reason)
            protocol[contract_key] = import_module(f"inferyard.analysis.{mod_name}").contract(val)
    return {**protocol, "protocol_sha256": hashlib.sha256(json_bytes(protocol)).hexdigest()}


def validate_protocol(protocol):
    try:
        expected = freeze_protocol(
            **{key: protocol[key] for key in _PROTOCOL_KEYS},
            resource_collector=protocol.get("resource_collector", "linux-resource.v2"),
            common_observer=protocol.get("kind") == "collector_overhead_abba.v2",
            boundary_observer=protocol.get("kind") == "collector_overhead_abba.v3",
            block_gap_tolerance_ms=(protocol.get("block_gap_contract") or {}).get("tolerance_ms"),
            engine_rate_tolerance_ratio=(protocol.get("engine_rate_contract") or {}).get("tolerance_ratio"),
            first_event_tolerance_ratio=(protocol.get("first_event_contract") or {}).get("tolerance_ratio"),
        )
    except (KeyError, TypeError, AttributeError) as exc:
        raise EvidenceError("invalid_overhead_protocol") from exc
    if protocol != expected:
        raise EvidenceError("overhead_protocol_mismatch")


def assess_overhead(protocol, trials):
    validate_protocol(protocol)
    result = {
        "protocol_sha256": protocol["protocol_sha256"], "status": "incomplete", "passed": False,
        "pairs": [], "reasons": [], "tolerance_ratio": protocol["tolerance_ratio"],
        "limitations": [
            "four_runs_not_population_confidence",
            "declared_workload_and_interval_only",
            "environment_comparability_is_a_separate_gate",
        ],
    }
    if protocol["kind"] == "collector_overhead_abba.v2":
        result["measurement_scope"] = protocol["scope"]
        result["limitations"].append("common_environment_observer_perturbation_not_measured")
    elif protocol["kind"] == "collector_overhead_abba.v3":
        result["measurement_scope"] = protocol["scope"]
        result["limitations"].extend([
            "outside_request_guards_can_affect_cache_and_spacing",
            "baseline_environment_is_bracketed_not_continuously_observed",
            "outside_request_guard_cost_not_part_of_latency_perturbation",
        ])
    if len(trials) != 4:
        result["reasons"].append("four_completed_runs_required")
        return result
    for mode, trial in zip(ORDER, trials, strict=True):
        if trial.get("mode") != mode or trial.get("protocol_sha256") != protocol["protocol_sha256"]:
            raise EvidenceError("overhead_trial_binding_mismatch")
        if trial.get("completed") is not True:
            result["reasons"].append("overhead_run_not_finalized")
        rows = trial.get("requests", [])
        if [r.get("case_id") for r in rows] != protocol["case_ids"]:
            result["reasons"].append("overhead_case_order_mismatch")
        for row in rows:
            dur = row.get("duration_ns")
            if row.get("execution_state") != "completed" or type(dur) is not int or dur <= 0 or not row.get("output_identity"):
                result["reasons"].append("overhead_request_invalid_or_incomplete")
    if result["reasons"]:
        result["reasons"] = sorted(set(result["reasons"]))
        return result
    if any(len({t["requests"][i]["output_identity"] for t in trials}) != 1 for i in range(len(protocol["case_ids"]))):
        result["reasons"].append("output_work_differs")
        return result
    for off, on in ((0, 1), (3, 2)):
        changes = [
            (b["duration_ns"] - a["duration_ns"]) / a["duration_ns"]
            for a, b in zip(trials[off]["requests"], trials[on]["requests"], strict=True)
        ]
        result["pairs"].append({
            "off_run": off + 1, "on_run": on + 1,
            "case_relative_latency_changes": changes, "median_relative_latency_change": median(changes),
        })
    worst = max(abs(pair["median_relative_latency_change"]) for pair in result["pairs"])
    result.update(status="evaluated", passed=worst <= protocol["tolerance_ratio"], max_absolute_pair_median_change=worst)
    if not result["passed"]:
        result["reasons"].append("collector_perturbation_exceeds_frozen_tolerance")
    for contract_key, assess_key, mod_name, _ in _EXTRA_CONTRACTS:
        if contract_key in protocol:
            result[assess_key] = import_module(f"inferyard.analysis.{mod_name}").assess(protocol, trials)
    return result


def sealed_observation(evidence, kind, *, stage="prepare"):
    value = evidence.observation(kind, stage=stage)
    ref = evidence.observation_reference(kind, stage=stage) if value is not None else None
    if ref is None or evidence.manifest is None or ref["path"] not in evidence.manifest["files"]:
        raise EvidenceError("overhead_" + kind + "_unsealed")
    verify_reference(evidence.root, ref, reads=evidence)
    return value


def workload_identity(data):
    plan = data["plan"]
    trial = trial_for(plan, data["run"]["trial_id"])
    exp = plan["experiment"]
    workload = next(row for row in exp["workloads"] if row["workload_id"] == trial["workload_id"])
    return {
        "workload": workload,
        "definition_versions": exp["definition_versions"],
        "performance_environment": exp.get("performance_environment"),
        "capacity_stop": exp.get("capacity_stop"),
        "safety": exp.get("safety"),
        **({"resource_comparison": exp["resource_comparison"]} if "resource_comparison" in exp else {}),
    }


def bind_target(
    root, data, protocol, arm_identity, arm_requests, result, collector, *,
    reads=None, arm_tool_version=None, legacy_source_binding=False,
):
    """Caller supplies independently replayed target and ABBA evidence."""
    from inferyard.runtime.overhead_runner import request_projection

    evidence = reads if reads is not None else TrialEvidence(root)
    if evidence.root != root.resolve() or evidence.projection:
        raise EvidenceError("invalid_evidence_reference")
    reasons = ["overhead_preflight_not_passed"] if not result["passed"] else []
    for kind in ("config", "bundle"):
        verify_reference(root, evidence.input_reference(kind), reads=evidence)
        if evidence.input_digest(kind) != protocol[kind + "_sha256"]:
            reasons.append("target_" + kind + "_mismatch")
    if legacy_source_binding:
        if data["run"].get("tool_source_sha256") != protocol["tool_source_sha256"]:
            reasons.append("target_tool_mismatch")
    else:
        tv = data["run"].get("tool_version")
        if not tv or (arm_tool_version is not None and tv != arm_tool_version):
            reasons.append("target_tool_mismatch")
    if workload_identity(data) != arm_identity:
        reasons.append("target_workload_mismatch")
    rows = [request_projection(row) for row in data["requests"]]
    if [r["case_id"] for r in rows] != protocol["case_ids"]:
        reasons.append("target_case_order_mismatch")
    if data["summary"]["stop_reason"] != "plan_finished" or any(r["execution_state"] != "completed" for r in rows):
        reasons.append("target_execution_incomplete")
    if [r["output_identity"] for r in rows] != [r["output_identity"] for r in arm_requests]:
        reasons.append("target_output_work_differs")
    if collector.get("collector") != protocol.get("resource_collector", "linux-resource.v2"):
        reasons.append("target_collector_mismatch")
    for pkind, kind, reason in (
        ("collector_overhead_abba.v2", "observer", "target_common_observer_mismatch"),
        ("collector_overhead_abba.v3", "boundary_observer", "target_boundary_observer_mismatch"),
    ):
        if protocol.get("kind") == pkind and (
            not evidence.has_observation(kind, stage="prepare") or sealed_observation(evidence, kind) != protocol[kind]
        ):
            reasons.append(reason)
    return {
        "definition": "exact_observed_workload_overhead_binding.v1",
        "applicable": not reasons,
        "reasons": sorted(reasons),
        "target_run_id": data["run"]["run_id"],
        "target_manifest_sha256": sha256_file(root / "manifest.json"),
        "protocol_sha256": protocol["protocol_sha256"],
        "performance_comparison_eligible": False,
        "limitations": [
            "exact_config_includes_service_process_identity",
            "no_extrapolation_to_different_workloads_or_duration_protocols",
            "environment_and_pair_comparability_require_separate_qualification",
        ],
    }
