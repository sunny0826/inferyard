"""Versioned, narrow reuse of verified total-observer evidence for comparison v3."""

from copy import deepcopy
from pathlib import Path

from inferyard.analysis.comparison_helpers import comparable_arguments, legacy_role_identities
from inferyard.analysis.environment import fields
from inferyard.errors import EvidenceError
from inferyard.evidence.source_locations import resolve_source
from inferyard.evidence.storage import local_file, read_json, read_jsonl, sha256_file
from inferyard.evidence.trial_evidence import TrialEvidence
from inferyard.extensions.extension_evidence import verify_packet
from inferyard.runtime.overhead_binding import workload_identity
from inferyard.runtime.overhead_runner import read_overhead, request_projection


def clock_span(root):
    records, issues = read_jsonl(local_file(root, "request-environment.jsonl"))
    events, ev_issues = read_jsonl(local_file(root, "events.jsonl"))
    if issues or ev_issues:
        raise EvidenceError("performance_chronology_log_invalid")
    boots = {r.get("cpu", {}).get("boot_id") for r in records}
    boot = next(iter(boots)) if len(boots) == 1 else None
    known = isinstance(boot, str) and bool(boot) and bool(events)
    return {
        "boot_id": boot if known else None,
        "start_ns": min((e["monotonic_ns"] for e in events), default=None),
        "end_ns": max((e["monotonic_ns"] for e in events), default=None),
    }


def config_domain(config):
    """Drop explicit locators only; measured content and loading/generation stay bound."""
    value, paths = deepcopy(config), []
    for sec, keys in (("model", ("local_path", "template_path", "display_name")), ("engine", ("binary_path", "runtime_library_manifest")), ("bundle", ("path",))):
        for k in keys:
            if isinstance((old := value[sec].pop(k, None)), str) and k != "display_name":
                paths.append(old)
    for k in ("output", "endpoint", "quantization_artifact_binding"):
        value.pop(k, None)
    value["engine"]["startup_args"] = [
        "<bound-asset>" if a in paths
        else f"{a.split('=', 1)[0]}=<bound-asset>" if "=" in a and a.split("=", 1)[1] in paths
        else a
        for a in comparable_arguments(value["engine"]["startup_args"])
    ]
    return value


def workload_domain(data):
    value = deepcopy(workload_identity(data))
    for k in ("config", "bundle"):
        value["workload"].pop(k, None)
    value["definition_versions"].pop("comparison", None)
    return value


def domain_reasons(control, data, control_metadata, *, legacy_source_binding=False):
    reasons = []
    if legacy_source_binding:
        ids = [legacy_role_identities(d["run"].get("implementation_identity"))["measurement"] for d in (control, data)]
        if ids[0] is None or ids[0] != ids[1]:
            reasons.append("total_control_measurement_identity_unknown_or_different")
    else:
        vers = [d["run"].get("tool_version") for d in (control, data)]
        if not vers[0] or vers[0] != vers[1]:
            reasons.append("total_control_tool_version_unknown_or_different")
        meas = [d["run"].get("definition_versions", {}).get("measurement") for d in (control, data)]
        if meas[0] is None or meas[0] != meas[1]:
            reasons.append("total_control_measurement_identity_unknown_or_different")
    c_id, d_id = control_metadata.get("identity", {}), data.get("identity", {})
    reasons.extend(
        msg
        for bad, msg in (
            (config_domain(control["config"]) != config_domain(data["config"]), "total_control_target_loading_or_request_config_mismatch"),
            (control["bundle"] != data["bundle"] or workload_domain(control) != workload_domain(data), "total_control_target_workload_mismatch"),
            (c_id.get("verification") != "verified" or d_id.get("verification") != "verified", "total_control_execution_identity_unverified"),
            (c_id.get("runtime_library_hashes") != d_id.get("runtime_library_hashes"), "total_control_runtime_libraries_differ"),
        )
        if bad
    )
    envs = [control_metadata.get("environment_start", {}), data.get("environment_start", {})]
    reasons.extend(
        f"total_control_environment_unknown_or_different:{f}"
        for f in fields(envs, include_policy=True)
        if envs[0].get(f) is None or envs[0].get(f) != envs[1].get(f)
    )
    for item in (control, data):
        if item["summary"].get("measurement_context", {}).get("environment_qualification", {}).get("eligible") is not True:
            reasons.append("total_control_environment_not_qualified")
    return reasons


def load_total_applicability(overhead, target, *, data, source_roots=(), legacy_source_binding=False):
    path = local_file(overhead, "total-control-binding.json")
    if not path.is_file():
        return {"eligible": False, "reasons": ["formal_trial_total_observer_evidence_missing"]}
    ref = read_json(path)
    if (
        not isinstance(ref, dict) or set(ref) != {"definition", "path", "manifest_sha256"}
        or ref["definition"] != "total_observer_binding.v1"
        or not isinstance(ref["path"], str) or not Path(ref["path"]).is_absolute()
    ):
        raise EvidenceError("total_control_binding_reference_invalid")
    root = resolve_source(overhead, ref["path"], source_roots) if source_roots else Path(ref["path"])
    if sha256_file(local_file(root, "manifest.json")) != ref["manifest_sha256"]:
        raise EvidenceError("total_control_binding_manifest_mismatch")
    verified_trials = {}
    assessment = verify_packet(root, verified_trials=verified_trials)
    packet = read_json(local_file(root, "packet.json"))
    spec, arms, guard = packet["spec"], packet["rows"], packet.get("guard", {})
    expected = [request_projection(r) for r in data["requests"]]
    clock = clock_span(target)
    reasons = [
        msg
        for bad, msg in (
            (spec["definition"] != "total_observer_control.v2", "formal_trial_total_observer_protocol_required"),
            (packet["evidence_kind"] != "live" or assessment.get("hardware_qualified") is not True, "full_lifecycle_observer_not_qualified"),
            ([r["case_id"] for r in expected] != spec["case_ids"], "total_control_target_case_order_mismatch"),
            (any(r["execution_state"] != "completed" or r["output_identity"] is None for r in expected), "total_control_target_execution_incomplete"),
            (len(arms) != 4 or any([r["output_sha256"] for r in a["requests"]] != [r["output_identity"] for r in expected] for a in arms), "total_control_target_output_work_differs"),
            (clock["boot_id"] is None or guard.get("clock_id") != clock["boot_id"] + ":CLOCK_MONOTONIC", "total_control_cross_boot_or_unknown_not_qualified"),
            (clock["start_ns"] is None or any(a["after_close_ns"] >= clock["start_ns"] for a in arms), "total_control_not_before_target"),
            (len(verified_trials) != 2, "total_control_verified_on_arms_required"),
        )
        if bad
    ]
    target_collector = TrialEvidence(target).observation("collector")
    if target_collector is None:
        raise EvidenceError("total_control_target_collector_missing")
    for rel, (control, meta) in verified_trials.items():
        reasons.extend(domain_reasons(control, data, meta, legacy_source_binding=legacy_source_binding))
        coll = TrialEvidence(root / rel).observation("collector")
        if coll is None:
            raise EvidenceError("total_control_arm_collector_missing")
        if any(coll.get(k) != target_collector.get(k) for k in ("collector", "sensors", "interval_ms")):
            reasons.append("total_control_target_collector_mismatch")
    return {
        "definition": "total-observer-applicability.v2",
        "eligible": not reasons,
        "reasons": sorted(set(reasons)),
        "tolerance_ratio": spec["tolerance_ratio"],
        "assessment": assessment,
        "source": {**ref, "binding_sha256": sha256_file(path)},
        "limitations": [
            "same_boot_preceding_calibration_only",
            "exact_observed_output_work_only",
            "baseline_response_preservation_is_not_zero_cost",
            "common_independent_guard_and_dirty_lock_cost_not_estimated",
        ],
    }


def load_performance_evidence_v3(root, target, *, data, reference, source_roots=(), legacy_source_binding=False):
    total = load_total_applicability(
        root, target, data=data, legacy_source_binding=legacy_source_binding,
        **({"source_roots": source_roots} if source_roots else {}),
    )
    incremental, assessment, qualified = {"status": "not_supplied"}, {}, {}
    if (root / "protocol.json").exists():
        assessment = read_overhead(root, target=target, target_data=data, legacy_source_binding=legacy_source_binding)
        incremental = {
            "status": "passed" if assessment["passed"] else "limited",
            "assessment": assessment,
            "protocol_sha256": sha256_file(local_file(root, "protocol.json")),
            "trials_sha256": sha256_file(local_file(root, "trials.json")),
        }
    if assessment and assessment["passed"] and assessment["target_binding"]["applicable"] and assessment["environment_binding"]["eligible"]:
        clock = clock_span(target)
        arms = [clock_span(local_file(root, e["path"])) for e in read_json(local_file(root, "trials.json"))]
        if (
            clock["boot_id"] and clock["start_ns"] is not None and len(arms) == 4
            and all(a["boot_id"] == clock["boot_id"] and a["end_ns"] is not None and a["end_ns"] < clock["start_ns"] for a in arms)
        ):
            qualified = assessment
    manifest_path, expected = local_file(target, "manifest.json"), reference.get("manifest_sha256")
    if (expected is None and manifest_path.exists()) or (expected is not None and (not manifest_path.is_file() or sha256_file(manifest_path) != expected)):
        raise EvidenceError("performance_target_changed_during_read")
    return {
        "eligible": total["eligible"],
        "reasons": total["reasons"],
        "target_run_id": data["run"]["run_id"],
        "target_manifest_sha256": expected,
        "tolerance_ratio": total.get("tolerance_ratio"),
        "source": {"path": str(root.resolve())},
        "assessment": qualified,
        "incremental_diagnostic": incremental,
        "total_observer_binding": total,
    }
