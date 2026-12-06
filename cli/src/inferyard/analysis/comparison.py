"""Explicit frozen comparison modes; unknown evidence never grants eligibility."""

import math

from inferyard.analysis.comparison_helpers import (
    _get,
    _known,
    cache_qualification,
    comparable_arguments,
    legacy_role_identities,
    quantization_qualification,
    strip_flags,
    trial_workload,
)
from inferyard.contracts.engine_comparison import LEGACY_ENGINE_FIELDS, allowed_differences, engine_blockers
from inferyard.contracts.engine_profiles import is_local
from inferyard.contracts.format_versions import require_version
from inferyard.contracts.power_policy import valid_power_policy
from inferyard.errors import EvidenceError

FACTORS = {
    "cache_policy": ("conditions.cache_policy", ()),
    "threads": ("conditions.threads", ("-t", "--threads")),
    "threads_batch": ("conditions.threads_batch", ("-tb", "--threads-batch")),
    "context_size": ("conditions.context_size", ("-c", "--ctx-size")),
    "quantization": ("model.packing", ("-m", "--model")),
}
_COMMON_IDENTITY_PATHS = (
    "config.device",
    "config.engine.adapter",
    "config.engine.release",
    "config.engine.binary_sha256",
    "config.engine.backend",
    "identity.runtime_library_hashes",
    "environment_start.platform",
    "environment_start.architecture",
    "environment_start.cpu_model",
    "environment_start.kernel",
)
_LOCAL_PATHS = (
    "config.definition",
    "config.engine.family",
    "config.engine.installation_sha256",
    "config.model.kind",
    "config.model.local_path",
)
_EFFECTIVE_KEYS = (
    "seed",
    "temperature",
    "top_k",
    "top_p",
    "min_p",
    "presence_penalty",
    "repeat_penalty",
    "max_tokens",
)
_WORKLOAD_KEYS = (
    "purpose",
    "protocol",
    "input_target_tokens",
    "output_budget_tokens",
    "timeout_seconds",
)


def normalized_args(args, excluded=()):
    return strip_flags(comparable_arguments(args), excluded)


def _comparison_workload(workload):
    out = {k: workload[k] for k in _WORKLOAD_KEYS}
    out["input_tolerance_tokens"] = workload.get("input_tolerance_tokens", 0)
    out["position_cases"] = workload.get("position_cases", [])
    for optional in ("output_mode", "cache_protocol"):
        if optional in workload:
            out[optional] = workload[optional]
    out["repeat_case_orders"] = workload.get("repeat_case_orders", [])
    return out


def compare_trials(left, right, *, mode=None, performance_evidence=None, definition="phase2.v4"):
    require_version({"definition": definition}, "definition", ("phase2.v3", "phase2.v4"), "comparison")
    legacy_v3 = definition == "phase2.v3"
    declared = [d["plan"]["experiment"]["comparison"] for d in (left, right)]
    chosen = mode or (declared[0]["mode"] if declared[0] == declared[1] else "side-by-side")
    if chosen not in ("model", "config", "side-by-side", "engine"):
        raise EvidenceError("unsupported_comparison_mode")
    conditions, local_profile = [], any(is_local(d["config"]) for d in (left, right))
    engine_mode = chosen == "engine"
    engine_allowed = allowed_differences(left, right) if engine_mode else ()

    def check(field, a, b, *, allowed=False, impact="common"):
        if engine_mode and local_profile and field in LEGACY_ENGINE_FIELDS:
            return
        allowed = allowed or field in engine_allowed
        impact = (
            "quality" if field == "run.definition_versions.scoring"
            else "performance" if field == "run.definition_versions.measurement"
            else impact
        )
        state = (
            "unknown" if not (_known(a) and _known(b))
            else "same" if a == b
            else "allowed_difference" if allowed
            else "different"
        )
        conditions.append({"field": field, "left": a, "right": b, "status": state, "impact": impact})

    frozen = declared[0] == declared[1] and declared[0]["mode"] == chosen
    if chosen != "side-by-side" and not frozen:
        check("frozen_comparison_mode", declared[0], declared[1])
        check("requested_mode_matches_plan", chosen, None)
    factor = declared[0]["factor"] if chosen == "config" and frozen else None
    canonical = factor.removeprefix("conditions.") if isinstance(factor, str) else None
    factor_def = FACTORS.get(canonical) if chosen == "config" else None
    if chosen == "config" and factor_def is None:
        check("supported_config_factor", factor, None)
    allowed_path, excluded_args = factor_def or (None, ())
    quantization = chosen == "config" and canonical == "quantization"
    quantization_gate = quantization_qualification(left, right) if quantization else None
    if quantization_gate is not None:
        check("same_base_quantization", "verified" if quantization_gate["eligible"] else None, "verified")

    check(
        "safety_policy",
        *[
            {k: "disabled" if v is None else v for k, v in d["plan"]["experiment"].get("safety", {}).items()}
            or "disabled"
            for d in (left, right)
        ],
    )
    check(
        "performance_environment_policy",
        *[d["plan"]["experiment"].get("performance_environment", "not_frozen") for d in (left, right)],
        impact="performance",
    )
    check(
        "capacity_stop_policy",
        *[d["plan"]["experiment"].get("capacity_stop", "disabled") for d in (left, right)],
    )
    resource_policies = [d["plan"]["experiment"].get("resource_comparison") for d in (left, right)]
    if any(p is not None for p in resource_policies):
        check("resource_window_policy", *resource_policies, impact="performance")

    id_paths = (
        ("run.tool_version", "run.definition_versions", "run.tool_source_sha256",
         "selection.bundle_sha256", "selection.scorer_sha256", "selection.case_ids")
        if legacy_v3
        else ("run.tool_version", "run.definition_versions", "selection.bundle_sha256", "selection.case_ids")
    )
    for path in (*id_paths, *_COMMON_IDENTITY_PATHS):
        if legacy_v3 and path == "run.tool_source_sha256" and any("implementation_identity" in d["run"] for d in (left, right)):
            identities = [legacy_role_identities(d["run"].get("implementation_identity")) for d in (left, right)]
            if not all("implementation_identity" in d["run"] for d in (left, right)):
                check(
                    "run.identity_scheme",
                    *["implementation_identity" if "implementation_identity" in d["run"] else "tool_source_sha256" for d in (left, right)],
                )
            else:
                for role in ("measurement", "scoring"):
                    check(f"run.implementation_identity.{role}", *[i[role] for i in identities])
        elif path == "run.definition_versions":
            for comp in ("measurement", "scoring"):
                check(f"{path}.{comp}", _get(left, f"{path}.{comp}"), _get(right, f"{path}.{comp}"))
        else:
            check(path, _get(left, path), _get(right, path))
    if local_profile:
        for path in _LOCAL_PATHS:
            check(path, _get(left, path), _get(right, path))
    for key in ("repo", "revision", "local_path", "packing", "template_sha256"):
        if local_profile and key == "local_path":
            continue
        path = f"config.model.{key}"
        check(
            path,
            _get(left, path),
            _get(right, path),
            allowed=chosen == "model" or (quantization and key in ("repo", "revision", "local_path", "packing")),
        )
    darwin = all(d.get("environment_start", {}).get("platform") == "Darwin" for d in (left, right))
    for section in ("generation", "execution", "conditions", "telemetry"):
        a, b = left["config"][section], right["config"][section]
        for key in sorted(set(a) | set(b)):
            if section == "conditions" and darwin and key in ("governor", "epp", "require_epp_match"):
                continue
            path = f"{section}.{key}"
            impact = (
                "performance"
                if section == "telemetry" or key in ("ac_online", "profile", "governor", "epp", "background_load")
                else "common"
            )
            values = (a.get(key), b.get(key))
            if section == "conditions" and key == "macos_power_policy":
                values = tuple(
                    {**v, "power_mode": "not_supported"} if valid_power_policy(v) and not v["power_mode_supported"] else v
                    for v in values
                )
            check(f"config.{path}", *values, allowed=path == allowed_path, impact=impact)
    check(
        "config.engine.startup_args",
        normalized_args(left["config"]["engine"]["startup_args"], excluded_args),
        normalized_args(right["config"]["engine"]["startup_args"], excluded_args),
    )

    side_workloads = []
    for data, side in ((left, "left"), (right, "right")):
        check(f"{side}.identity_verified", _get(data, "identity.verification"), "verified")
        check(f"{side}.complete", data["summary"]["completeness"], "complete")
        workload = trial_workload(data)
        if canonical == "cache_policy" and chosen == "config":
            check(f"{side}.cache_sequence_evidence", cache_qualification(data, workload) or "verified", "verified")
        if workload["input_target_tokens"] is not None:
            check(f"{side}.input_target_match", _get(data, "summary.input_target_check.status"), "matched")
        side_workloads.append(_comparison_workload(workload))
        if side == "right":
            pair_w = [
                {**w, "input_target_tokens": "not_targeted" if w["input_target_tokens"] is None else w["input_target_tokens"]}
                for w in side_workloads
            ]
            check("task_protocol", *pair_w)
        effective = _get(data, "identity.effective_parameters.parameters")
        for key in () if (engine_mode and local_profile) or not effective else _EFFECTIVE_KEYS:
            obs = effective.get(key, {})
            req, actual = data["config"]["generation"].get(key), obs.get("effective")
            if (
                obs.get("verification") == "verified"
                and type(req) in (int, float) and type(actual) in (int, float)
                and math.isfinite(actual) and math.isclose(actual, req, rel_tol=1e-6, abs_tol=1e-6)
            ):
                actual = req
            check(f"{side}.effective.{key}", actual if obs.get("verification") == "verified" else None, req)

    blockers = [
        f"{c['field']}:{c['status']}"
        for c in conditions
        if c["impact"] == "common" and c["status"] not in ("same", "allowed_difference")
    ]
    if chosen == "side-by-side":
        blockers.append("side_by_side_has_no_controlled_deltas")
    if engine_mode:
        blockers.extend(engine_blockers(left, right))
    elif local_profile:
        blockers.append("local_engine_controlled_comparison_not_supported")
    if chosen == "config" and allowed_path and _get(left["config"], allowed_path) == _get(right["config"], allowed_path):
        blockers.append("declared_factor_did_not_change")

    common = not blockers
    quality_ready = common and not any(
        c["impact"] == "quality" and c["status"] not in ("same", "allowed_difference") for c in conditions
    )
    meas_fields = (
        ("run.definition_versions.measurement", "run.implementation_identity.measurement")
        if legacy_v3
        else ("run.definition_versions.measurement",)
    )
    completion_ready = common and not any(c["field"] in meas_fields and c["status"] != "same" for c in conditions)
    a, b = left["summary"]["completion_rate"]["value"], right["summary"]["completion_rate"]["value"]
    result = {
        "quality_differences": quality_differences(left, right, quality_ready),
        "mode": chosen,
        "factor": factor,
        "conditions": conditions,
        "eligibility": {"completion": completion_ready, "quality": quality_ready, "performance": False},
        "completion_rate_difference": b - a if completion_ready and a is not None and b is not None else None,
        "blockers": blockers,
        "limitations": [
            "performance_environment_and_overhead_binding_pending",
            "no_automatic_winner_or_causal_attribution",
        ],
    }
    if quantization_gate is not None:
        result["quantization_qualification"] = quantization_gate
    if performance_evidence is not None:
        from inferyard.analysis.performance_comparison import performance_comparison

        perf = performance_comparison(left, right, result, performance_evidence, definition=definition)
        result["performance_analysis"] = perf
        result["eligibility"]["performance"] = perf["eligible"]
        result["limitations"] = perf["limitations"]
    if chosen == "config" and canonical == "cache_policy":
        result["limitations"].extend([
            "cache_policy_difference_does_not_require_cache_hits",
            "ordered_probe_warmup_and_request_sequence_scope_only",
        ])
    from inferyard.analysis.performance_comparison import observed_differences

    result["definition"] = definition
    result["observed_differences"] = observed_differences(left, right, result)
    result["calibration_status"] = (
        [
            {
                "status": "qualified" if p["eligible"] else "limited",
                "reasons": p["reasons"],
                "incremental_diagnostic": p.get("incremental_diagnostic"),
            }
            for p in performance_evidence
        ]
        if performance_evidence is not None
        else [{"status": "not_supplied", "reasons": ["performance_evidence_not_supplied"]} for _ in (left, right)]
    )
    return result


def quality_differences(left, right, eligible):
    def index(data):
        return {
            (m["metric_id"], m["statistic"], m["group"]["category"]): m
            for m in data["summary"].get("metric_observations", [])
            if m["metric_id"].startswith("Q") and m["request_id"] is None
        }

    a, b = index(left), index(right)
    rows = []
    for key in sorted(set(a) | set(b), key=str):
        first, second = a.get(key), b.get(key)
        same = bool(
            first and second and all(first[k] == second[k] for k in ("definition_version", "unit", "source", "layer"))
        )
        known = same and first["value"] is not None and second["value"] is not None
        allowed = bool(
            eligible and known and first.get("comparison_eligible") is True and second.get("comparison_eligible") is True
        )
        rows.append(
            {
                "metric_id": key[0],
                "statistic": key[1],
                "category": key[2],
                "left": first["value"] if first else None,
                "right": second["value"] if second else None,
                "difference": second["value"] - first["value"] if allowed else None,
                "eligible": allowed,
                "unit": first["unit"] if same else None,
            }
        )
    return rows
