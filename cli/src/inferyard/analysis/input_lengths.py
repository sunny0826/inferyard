"""Actual template-token cohorts, outcome/resource rollups, and position summaries."""

from collections import Counter, defaultdict

from inferyard.analysis.observations import Observations
from inferyard.analysis.performance import distribution
from inferyard.contracts.json_digest import is_hex, is_nonneg_int
from inferyard.contracts.schemas_common import EXECUTION_STATES
from inferyard.errors import EvidenceError
from inferyard.evidence.token_budgets import formal_budgets

TOKEN_SOURCE = "apply-template+tokenize:add_special,parse_special"
_DISPLAY_ORDER = ("completed", "failed", "invalid", "cancelled", "not_executed")
_STATES = tuple(sorted(EXECUTION_STATES, key=_DISPLAY_ORDER.index))
_RES_KEYS = ("metric_id", "definition_version", "statistic", "unit", "layer", "source")
_RES_LIMITS = {
    "distribution_of_per_request_resource_observations",
    "completed_and_failed_requests_included",
    "not_whole_cohort_continuous_resource_measurement",
    "no_cross_source_pooling",
    "nearest_rank.phase2.v1",
}
_POS_LIMITS = [
    "variants_are_not_independent_questions",
    "position_is_character_midpoint_in_frozen_body",
    "no_long_context_comprehension_generalization",
    "comparison_gate_pending",
]


def outcome_cohort(requests):
    states = Counter(r["execution_state"] for r in requests)
    failures = Counter(r.get("error_category") or "unknown" for r in requests if r["execution_state"] == "failed")
    excluded = Counter(
        (r["execution_state"], r.get("error_category") or "unknown")
        for r in requests
        if r["execution_state"] in ("invalid", "cancelled", "not_executed")
    )
    valid = [r for r in requests if r["execution_state"] in ("completed", "failed")]
    statuses = Counter(r["http_response"]["status_code"] for r in valid if r.get("http_response") is not None)
    unknown = len(valid) - sum(statuses.values())
    rejected = sum(c for st, c in statuses.items() if 400 <= st <= 499)
    return {
        "terminal_counts": {s: states[s] for s in _STATES},
        "failure_reasons": dict(sorted(failures.items())),
        "excluded_reasons": [{"state": s, "reason": r, "count": c} for (s, r), c in sorted(excluded.items())],
        "http_status_counts": {str(k): v for k, v in sorted(statuses.items())},
        "http_status_unknown_requests": unknown,
        "observed_http_4xx_requests": rejected,
        "rejected_requests": rejected if valid and not unknown else None,
        "rejection_missing_reason": None if valid and not unknown else "explicit_request_rejection_evidence_unavailable",
        "rejection_definition": "http_4xx_response_not_context_capacity_rejection",
        "limitations": [
            "http_error_timeout_and_transport_failure_do_not_prove_context_rejection",
            "cancelled_invalid_and_unexecuted_do_not_prove_model_capacity_limit",
            "completed_request_does_not_prove_long_context_comprehension",
        ],
    }


def resource_cohort(requests, observations):
    valid = {r["request_id"] for r in requests if r["request_id"] is not None and r["execution_state"] in ("completed", "failed")}
    groups = defaultdict(lambda: defaultdict(list))
    for item in observations:
        if item["request_id"] in valid and item["metric_id"].startswith("C"):
            groups[tuple(item[k] for k in _RES_KEYS)][item["request_id"]].append(item)
    series = []
    for key, by_req in sorted(groups.items()):
        values, reasons, limits = [], Counter(), set()
        for req in sorted(valid):
            matches = by_req.get(req, [])
            if len(matches) != 1:
                reasons["missing_observation" if not matches else "ambiguous_observation"] += 1
                continue
            item = matches[0]
            limits.update(item["limitations"])
            if item["value"] is None:
                reasons[item["missing_reason"] or "missing_reason_unspecified"] += 1
            else:
                values.append(item["value"])
        stats = distribution(values)
        series.append(
            {
                **dict(zip(_RES_KEYS, key, strict=True)),
                "valid_executed": len(valid),
                "observed_requests": len(values),
                "missing_requests": len(valid) - len(values),
                "missing_reasons": dict(sorted(reasons.items())),
                "min": stats["min"],
                "p50": stats["p50"],
                "max": stats["max"],
                "limitations": sorted(limits | _RES_LIMITS),
            }
        )
    return {
        "series": series,
        "status": "available" if series else "missing",
        "missing_reason": None if series else "no_resource_observations_for_valid_requests",
    }


def bind_token_counts(selected, budgets, output_budget, *, source=TOKEN_SOURCE):
    if budgets is None:
        return {}
    result = {}
    for cid, b in zip(selected, formal_budgets(budgets, selected), strict=True):
        if not isinstance(b, dict):
            raise EvidenceError("invalid_template_token_record")
        if (
            b.get("verification") == "verified" and b.get("source") == source
            and is_nonneg_int(b.get("input_tokens"))
            and type(b.get("output_budget")) is int and b["output_budget"] == output_budget
            and is_hex(b.get("template_prompt_sha256"))
        ):
            result[cid] = {
                "actual_input_tokens": b["input_tokens"],
                "template_prompt_sha256": b["template_prompt_sha256"],
            }
    return result


def input_length_summary(run, workload, requests, counts, evidence, *, complete, resources=(), source=TOKEN_SOURCE):
    output = Observations(run, workload["workload_id"], evidence, complete=complete)
    groups, repeated = defaultdict(list), workload["protocol"]["kind"] == "duration"
    limits = [
        "actual_template_token_cohorts_not_theoretical_context_limit",
        "acceptance_is_not_comprehension",
        "performance_comparison_pending",
        *(["repeated_probes_not_independent_cases"] if repeated else []),
    ]
    for row in requests:
        actual = counts.get(row["case_id"], {}).get("actual_input_tokens")
        groups[(row["category"], actual)].append(row)
        if row["request_id"] is not None:
            output.add(
                "X01", "actual_input_tokens", actual, unit="tokens", request=row["request_id"],
                category=row["category"], count=int(actual is not None), source=source,
                reason="verified_template_count_missing", comparison=False, limits=limits,
            )
    bins = []
    for (category, actual), rows in sorted(groups.items(), key=lambda item: str(item[0])):
        valid = [r for r in rows if r["execution_state"] in ("completed", "failed")]
        completed = [r for r in valid if r["execution_state"] == "completed"]
        unknown_scores = sum(
            (r.get("score") or {}).get("quality_state") not in ("pass", "fail")
            for r in completed
            if category not in ("performance", "svg")
        )
        passed = sum((r.get("score") or {}).get("quality_state") == "pass" for r in completed)
        times = [
            (r["t_terminal_ns"] - r["t_send_ns"]) / 1e6
            for r in completed
            if r.get("t_terminal_ns") is not None and r.get("t_send_ns") is not None
        ]
        observed = bool(valid) and complete
        quality_known = observed and not unknown_scores and category not in ("performance", "svg") and not repeated
        row = {
            "category": category,
            "actual_input_tokens": actual,
            "input_target_tokens": workload["input_target_tokens"],
            "output_budget_tokens": workload["output_budget_tokens"],
            "planned": None if repeated else len(rows),
            "attempts": len(rows),
            "valid_executed": len(valid),
            "completed": len(completed),
            "failed": len(valid) - len(completed),
            "excluded": len(rows) - len(valid),
            "unscorable_completed": unknown_scores,
            "completion_rate": len(completed) / len(valid) if observed else None,
            "quality_rate": passed / len(valid) if quality_known else None,
            "completed_latency_p50_ms": distribution(times)["p50"],
            "request_ids": [r["request_id"] for r in rows],
            "case_template_hashes": {r["case_id"]: counts.get(r["case_id"], {}).get("template_prompt_sha256") for r in rows},
            "limitations": limits,
            "resources": resource_cohort(rows, resources),
            "outcomes": outcome_cohort(rows),
        }
        bins.append(row)
        if actual is None:
            continue
        for stat, value, num in (("completion_rate", row["completion_rate"], len(completed)), ("quality_rate", row["quality_rate"], passed)):
            output.add(
                "X01", stat, value, category=category, count=len(valid),
                numerator=num if value is not None else None,
                denominator=len(valid) if value is not None else None,
                excluded=row["excluded"], comparison=False, limits=limits,
                reason="incomplete_or_unscorable_length_cohort",
                source=f"length_case_ledger:input={actual}:budget={workload['output_budget_tokens']}",
            )
    return {"bins": bins, "limitations": limits}, output.items


def check_input_target(workload, selected, counts):
    target, tolerance = workload["input_target_tokens"], workload.get("input_tolerance_tokens", 0)
    if target is None:
        return {"status": "not_requested", "target_tokens": None, "tolerance_tokens": tolerance, "cases": []}
    cases = [
        {
            "case_id": cid,
            "actual_input_tokens": (actual := counts.get(cid, {}).get("actual_input_tokens")),
            "status": "unverified" if actual is None else "matched" if abs(actual - target) <= tolerance else "mismatch",
        }
        for cid in selected
    ]
    status = (
        "unverified" if any(c["status"] == "unverified" for c in cases)
        else "mismatch" if any(c["status"] == "mismatch" for c in cases)
        else "matched"
    )
    return {"status": status, "target_tokens": target, "tolerance_tokens": tolerance, "cases": cases}


def position_pattern(record):
    size = record["body_end"] - record["body_start"]
    fractions = [((s["start"] + s["end"]) / 2 - record["body_start"]) / size for s in record["evidence_spans"]]
    return fractions, ["front" if f < 1 / 3 else "middle" if f < 2 / 3 else "back" for f in fractions]


def position_summary(run, workload, requests, counts, evidence, *, complete):
    if workload["purpose"] != "position":
        return None, []
    records = {r["case_id"]: r for r in workload["position_cases"]}
    output, groups, variants = Observations(run, workload["workload_id"], evidence, complete=complete), defaultdict(list), []
    for row in requests:
        rec = records[row["case_id"]]
        actual = counts.get(row["case_id"], {}).get("actual_input_tokens")
        fractions, positions = position_pattern(rec)
        groups[(rec["family_id"], rec["task_kind"], actual, tuple(positions), row["category"])].append(row)
        variants.append({
            "case_id": row["case_id"],
            "family_id": rec["family_id"],
            "prompt_sha256": rec["prompt_sha256"],
            "actual_input_tokens": actual,
            "position_fractions": fractions,
            "positions": positions,
        })
    bins = []
    for (family, task, actual, positions, category), rows in sorted(groups.items(), key=lambda item: str(item[0])):
        valid = [r for r in rows if r["execution_state"] in ("completed", "failed")]
        passed = sum(r["execution_state"] == "completed" and (r.get("score") or {}).get("quality_state") == "pass" for r in valid)
        unscorable = any(r["execution_state"] == "completed" and (r.get("score") or {}).get("quality_state") not in ("pass", "fail") for r in valid)
        known = complete and actual is not None and bool(valid) and not unscorable
        value = passed / len(valid) if known else None
        bins.append({
            "family_id": family, "task_kind": task, "actual_input_tokens": actual,
            "positions": list(positions), "category": category, "correct": passed,
            "valid_executed": len(valid), "excluded": len(rows) - len(valid), "value": value,
        })
        output.add(
            "X02", "position_family_quality_rate", value, category=category, count=len(valid),
            numerator=passed if known else None, denominator=len(valid) if known else None,
            excluded=len(rows) - len(valid), reason="incomplete_unscorable_or_unknown_input_length",
            comparison=False, limits=_POS_LIMITS,
            source=f"position_case_ledger:family={family}:kind={task}:tokens={actual}:positions={','.join(positions)}",
        )
    return {
        "family_count": len({r["family_id"] for r in records.values()}),
        "variant_count": len(records),
        "variants": variants,
        "bins": bins,
        "limitations": list(_POS_LIMITS),
    }, output.items
