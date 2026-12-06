"""Contextual performance & descriptive comparisons; original run observations remain unchanged."""

from collections import defaultdict

from inferyard.analysis.comparison import quality_differences
from inferyard.analysis.comparison_helpers import trial_workload, verified_tokenizer_equal
from inferyard.analysis.environment import fields
from inferyard.contracts.format_versions import require_version
from inferyard.contracts.json_digest import is_finite
from inferyard.contracts.validation import json_bytes

_BLOCK_GAP_LIMITS = [
    "block_gaps_require_separate_predeclared_per_statistic_absolute_ms_tolerance",
    "equal_observed_channel_sequences_do_not_prove_equal_text_chunk_boundaries",
    "block_intervals_are_not_token_itl_or_independent_request_samples",
    "first_event_and_engine_rate_qualification_remain_separate",
    "resource_windows_remain_gated",
    "no_automatic_winner_causal_claim_or_population_confidence",
    "source_observation_eligibility_is_not_rewritten",
]
_RESOURCE_LIMITS = [
    "resource_differences_are_for_frozen_matched_observed_windows_only",
    "sample_span_coverage_is_not_continuous_observation_or_true_extrema",
    "host_memory_swap_sensors_are_not_model_exclusive_attribution",
    "cpu_observed_intervals_do_not_become_full_request_totals",
    "latency_and_engine_metrics_keep_their_separate_qualification_gates",
    "no_automatic_winner_causal_claim_or_population_confidence",
    "source_observation_eligibility_is_not_rewritten",
]


def metric_index(data):
    requests = {r["request_id"]: r for r in data.get("requests", [])}
    indexed = defaultdict(list)
    for m in data["summary"].get("metric_observations", []):
        if not m["metric_id"].startswith(("L", "C")):
            continue
        req_id = m.get("request_id")
        case = requests.get(req_id, {}).get("case_id") if req_id else None
        indexed[(m["metric_id"], m["statistic"], m["group"]["category"], case, m["source"])].append(m)
    return indexed


def _cohort(data, category, case, *, exact_case=False):
    return [
        r for r in data.get("requests", [])
        if r["category"] == category and ((r["case_id"] == case) if exact_case else (case is None or r["case_id"] == case))
    ]


def _perf_row(key, a, b, *, allowed, reasons, extra=None):
    code, statistic, category, case, source = key
    row = {
        "metric_id": code,
        "statistic": statistic,
        "category": category,
        "case_id": case,
        "source": source,
        "unit": a["unit"] if a else b["unit"] if b else None,
        "left": a["value"] if a and is_finite(a["value"]) else None,
        "right": b["value"] if b and is_finite(b["value"]) else None,
        "difference": b["value"] - a["value"] if allowed else None,
        "eligible": allowed,
        "reasons": reasons,
        "left_limits": a.get("limitations", []) if a else [],
        "right_limits": b.get("limitations", []) if b else [],
    }
    if extra:
        row.update(extra)
    return row


def performance_comparison(left, right, comparison, evidence, *, definition="phase2.v4"):
    require_version({"definition": definition}, "definition", ("phase2.v3", "phase2.v4"), "comparison")
    reasons = list(comparison["blockers"]) + [
        f"{c['field']}:{c['status']}"
        for c in comparison["conditions"]
        if c["impact"] == "performance" and c["status"] not in ("same", "allowed_difference")
    ]
    for side, data, proof in zip(("left", "right"), (left, right), evidence, strict=True):
        if proof["target_run_id"] != data["run"]["run_id"]:
            reasons.append(f"{side}:overhead_target_binding_mismatch")
        if proof["eligible"] is not True:
            reasons.append(f"{side}:overhead_evidence_not_qualified")
            reasons.extend(f"{side}:{r}" for r in proof["reasons"])
        if proof.get("total_observer_binding", {}).get("eligible") is not True:
            reasons.append(f"{side}:formal_trial_total_observer_not_qualified")
        if not data["summary"].get("measurement_context", {}).get("environment_qualification", {}).get("eligible"):
            reasons.append(f"{side}:environment_not_qualified")
        if trial_workload(data)["protocol"]["kind"] != "fixed":
            reasons.append(f"{side}:duration_cohort_comparison_pending")
    for field in fields([d.get("environment_start", {}) for d in (left, right)], include_policy=True):
        a, b = (d.get("environment_start", {}).get(field) for d in (left, right))
        if a is None or b is None or a != b:
            reasons.append(f"pair_environment_unknown_or_different:{field}")
    same_tokenizer = all(
        left["config"]["model"].get(k) is not None and left["config"]["model"][k] == right["config"]["model"].get(k)
        for k in ("local_path", "template_sha256")
    ) or verified_tokenizer_equal(left, right, comparison.get("quantization_qualification"))

    indices = [metric_index(d) for d in (left, right)]
    first_events = [p.get("assessment", {}).get("first_event_assessments", {}) for p in evidence]
    engine_rates = [p.get("assessment", {}).get("engine_rate_assessments", {}) for p in evidence]
    block_gaps = [p.get("assessment", {}).get("block_gap_assessments", {}) for p in evidence]
    resource_policies = [d["plan"]["experiment"].get("resource_comparison") for d in (left, right)]
    first_event_mode, engine_rate_mode, block_gap_mode = any(first_events), any(engine_rates), any(block_gaps)
    resource_mode = any(p is not None for p in resource_policies)

    rows = []
    for key in sorted(set(indices[0]) | set(indices[1]), key=str):
        groups = [idx.get(key, []) for idx in indices]
        metrics = [g[0] if len(g) == 1 else None for g in groups]
        local, resource_windows = ([] if all(len(g) == 1 for g in groups) else ["missing_or_ambiguous_metric_pair"]), []
        code, statistic, category, case, source = key
        if code in ("L01", "L02") and first_event_mode:
            assessments = [s.get(code, {}) for s in first_events]
            if any(a.get("passed") is not True for a in assessments):
                local.append("first_event_overhead_not_qualified_on_both_sides")
            if (
                any(a.get("definition") != "first_event_abba.v1" for a in assessments)
                or assessments[0].get("tolerance_ratio") is None
                or assessments[0].get("tolerance_ratio") != assessments[1].get("tolerance_ratio")
            ):
                local.append("first_event_overhead_contract_mismatch")
        elif code in ("L06", "L07") and engine_rate_mode:
            from inferyard.analysis.engine_overhead import pair_reasons
            from inferyard.contracts.engine_timing import DEFINITION

            cohorts = [_cohort(d, category, case) for d in (left, right)]
            local.extend(pair_reasons(code, [s.get(code, {}) for s in engine_rates], cohorts))
            if source != ("verified_engine_timings" if case is None else DEFINITION):
                local.append("engine_timing_source_not_verified")
        elif code == "L05" and block_gap_mode:
            from inferyard.analysis.block_overhead import pair_reasons

            cohorts = [_cohort(d, category, case, exact_case=True) for d in (left, right)]
            local.extend(pair_reasons(statistic, [s.get(statistic, {}) for s in block_gaps], cohorts))
            if case is None or source != "decoded_delta_arrivals":
                local.append("block_gap_requires_per_request_decoded_arrivals")
        elif code.startswith("C") and resource_mode:
            from inferyard.analysis.resource_comparison import compare_windows

            cohorts = [_cohort(d, category, case, exact_case=True) for d in (left, right)]
            refused, resource_windows = compare_windows(left, right, metrics, cohorts, resource_policies)
            local.extend(refused)
        elif code not in ("L03", "L04"):
            local.append("metric_specific_comparison_qualification_pending")
        if (code == "L04" or (engine_rate_mode and code in ("L06", "L07")) or (block_gap_mode and code == "L05")) and not same_tokenizer:
            local.append("tokenizer_identity_not_proven_equal")
        for idx_i, (data, metric) in enumerate(zip((left, right), metrics, strict=True)):
            if metric is None:
                continue
            if not is_finite(metric.get("value")) or metric.get("missing_reason") is not None:
                local.append("metric_missing_or_nonfinite")
            limits = metric.get("limitations", [])
            if any(x in limits for x in ("incomplete_trial_subset_only", "frozen_definition_differs_from_reducer")):
                local.append("metric_definition_or_completeness_limited")
            if not metric.get("comparison_eligible") and "performance_comparison_gate_pending" not in limits:
                local.append("metric_not_locally_eligible")
            cohort = _cohort(data, category, case)
            resource = code.startswith("C") and resource_mode
            expected_count = (
                (resource_windows[idx_i].get("samples") if len(resource_windows) == 2 else None)
                if resource
                else len(cohort)
            )
            if code == "L05" and block_gap_mode:
                from inferyard.analysis.block_overhead import projection

                expected_count = projection(cohort[0])["gap_count"] if len(cohort) == 1 else None
            if (
                not cohort or any(r["execution_state"] != "completed" for r in cohort)
                or metric.get("sample_count") != expected_count or (not resource and metric.get("excluded", 0) != 0)
            ):
                local.append("metric_cohort_incomplete")
            if code == "L04" and any(
                r.get("token_source") != "endpoint.usage" or r.get("token_scope") != "completion_tokens" for r in cohort
            ):
                local.append("output_token_scope_mismatch")
        a, b = metrics
        if a and b and any(a[k] != b[k] for k in ("definition_version", "unit", "layer", "source")):
            local.append("metric_definition_or_unit_mismatch")
        extra = {"resource_windows": resource_windows} if code.startswith("C") and resource_mode else None
        rows.append(_perf_row(key, a, b, allowed=not reasons and not local, reasons=sorted(set(local)), extra=extra))

    mode_def = (
        "contextual_resource_windows.v1" if resource_mode
        else "contextual_block_gap_comparison.v1" if block_gap_mode
        else "contextual_engine_rate_comparison.v1" if engine_rate_mode
        else "contextual_first_event_comparison.v1" if first_event_mode
        else "contextual_e2e_comparison.v1"
    )
    limits = (
        list(_RESOURCE_LIMITS) if resource_mode
        else list(_BLOCK_GAP_LIMITS) if block_gap_mode
        else [
            "engine_rates_and_first_events_require_separate_predeclared_overhead_qualification"
            if engine_rate_mode
            else "first_events_require_separate_predeclared_overhead_qualification"
            if first_event_mode
            else "only_e2e_and_same_tokenizer_e2e_output_rate_currently_qualified",
            "engine_rates_require_separate_predeclared_qualification_and_equal_processed_cache_work"
            if engine_rate_mode
            else "other_latency_components_engine_rates_and_resource_windows_remain_gated",
            *(["block_gaps_and_resource_windows_remain_gated"] if engine_rate_mode else []),
            "no_automatic_winner_causal_claim_or_population_confidence",
            "source_observation_eligibility_is_not_rewritten",
            "task_outputs_between_sides_may_differ",
        ]
    )
    return {
        "definition": mode_def,
        "prerequisites_eligible": not reasons,
        "eligible": any(r["eligible"] for r in rows),
        "blockers": sorted(set(reasons)),
        "differences": rows,
        "scope": "per_metric_descriptive_right_minus_left",
        "limitations": limits,
    }


def _tasks(data):
    cases = {c["case_id"]: c for c in data["bundle"]["cases"]}
    return {
        "cases": [cases[k] for k in data["selection"]["case_ids"]],
        "answer_policy": data["bundle"]["answer_policy"],
        "task_protocol": data["bundle"]["task_protocol"],
    }


def _paired_requests(left, right):
    def index(data):
        counts, rows = {}, {}
        for req in data.get("requests", []):
            case = req["case_id"]
            ord_i = counts.get(case, 0)
            counts[case] = ord_i + 1
            rows[case, ord_i] = req
        return rows

    a, b = index(left), index(right)
    return [
        {
            "case_id": case,
            "occurrence": ord_i,
            "left": a.get((case, ord_i), {}).get("score"),
            "right": b.get((case, ord_i), {}).get("score"),
            "execution_states": [idx.get((case, ord_i), {}).get("execution_state") for idx in (a, b)],
        }
        for case, ord_i in sorted(a.keys() | b.keys())
    ]


def _observed_performance(left, right, comparison):
    """Show paired values without manufacturing a performance qualification."""
    if "performance_analysis" in comparison:
        return comparison["performance_analysis"]["differences"]
    indices = [metric_index(d) for d in (left, right)]
    rows = []
    for key in sorted(indices[0].keys() | indices[1].keys(), key=str):
        groups = [idx.get(key, []) for idx in indices]
        if any(len(g) != 1 for g in groups):
            continue
        a, b = groups[0][0], groups[1][0]
        if any(a[f] != b[f] for f in ("definition_version", "source", "layer", "unit")):
            continue
        rows.append(
            _perf_row(
                key,
                a,
                b,
                allowed=False,
                reasons=["performance_evidence_not_supplied"],
                extra={"sample_counts": [a.get("sample_count"), b.get("sample_count")]},
            )
        )
    return rows


def observed_differences(left, right, comparison):
    pair = (left, right)
    task_match = json_bytes(_tasks(left)) == json_bytes(_tasks(right))
    counts = [d["summary"]["counts"] for d in pair]
    denom_match = all(counts[0].get(k) == counts[1].get(k) for k in ("planned", "valid_executed"))
    legacy_v3 = comparison.get("definition") == "phase2.v3"
    defs = [d["run"]["definition_versions"] for d in pair]
    tool_match = legacy_v3 or (bool(left["run"].get("tool_version")) and left["run"].get("tool_version") == right["run"].get("tool_version"))
    measurement = defs[0]["measurement"] == defs[1]["measurement"]
    scoring = defs[0]["scoring"] == defs[1]["scoring"]
    if legacy_v3:
        scoring = scoring and left["selection"]["scorer_sha256"] == right["selection"]["scorer_sha256"]
        if any("implementation_identity" in d["run"] for d in pair):
            scoped = {c["field"]: c["status"] == "same" for c in comparison["conditions"]}
            measurement = measurement and scoped.get("run.implementation_identity.measurement", False)
            scoring = scoring and scoped.get("run.implementation_identity.scoring", False)
    proto_match = all(c["status"] == "same" for c in comparison["conditions"] if c["field"] == "task_protocol")
    complete = all(d["summary"]["completeness"] == "complete" for d in pair)
    comp = [d["summary"]["completion_rate"] for d in pair]
    comp_ok = task_match and proto_match and tool_match and measurement and denom_match and all(c["value"] is not None for c in comp)
    qual_ok = task_match and proto_match and tool_match and scoring and denom_match and complete
    checks = [
        ("task_content_mismatch", task_match),
        ("task_protocol_mismatch", proto_match),
        ("denominator_mismatch", denom_match),
        *([] if legacy_v3 else [("tool_version_mismatch", tool_match)]),
        ("measurement_definition_mismatch", measurement),
        ("scoring_identity_mismatch", scoring),
        ("quality_incomplete", complete),
    ]
    return {
        "scope": "observed_samples_only_no_causal_attribution",
        "sample_scope": [
            {
                "run_id": d["run"]["run_id"],
                "case_ids": d["selection"]["case_ids"],
                "counts": d["summary"]["counts"],
                "completeness": d["summary"]["completeness"],
            }
            for d in pair
        ],
        "condition_differences": [c for c in comparison["conditions"] if c["status"] != "same"],
        "completion_rate": {
            "left": comp[0]["value"],
            "right": comp[1]["value"],
            "difference": comp[1]["value"] - comp[0]["value"] if comp_ok else None,
        },
        "quality": quality_differences(left, right, qual_ok),
        "per_case": _paired_requests(left, right),
        "performance": _observed_performance(left, right, comparison),
        "reasons": [name for name, ok in checks if not ok],
        "performance_requires_existing_metric_qualification": True,
    }
