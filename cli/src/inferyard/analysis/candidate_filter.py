"""Threshold filtering of measured candidates; unknown evidence never passes."""

from jsonschema import Draft202012Validator

from inferyard import SCHEMA_VERSION
from inferyard.contracts.json_digest import is_finite
from inferyard.errors import EvidenceError

SELECTOR_KEYS = (
    "metric_id",
    "statistic",
    "category",
    "error_category",
    "source",
    "unit",
    "definition_version",
)
CONSTRAINT = {
    "type": "object",
    "additionalProperties": False,
    "required": [*SELECTOR_KEYS, "operator", "threshold"],
    "properties": {
        **{k: {"type": "string", "minLength": 1} for k in SELECTOR_KEYS},
        "category": {"type": ["string", "null"]},
        "error_category": {"type": ["string", "null"]},
        "operator": {"enum": ["<=", ">="]},
        "threshold": {"type": "number"},
        "aggregation": {"enum": ["all_requests"]},
    },
}
SPEC_SCHEMA = {
    "type": "object",
    "additionalProperties": False,
    "required": ["version", "reference", "candidates", "constraints"],
    "properties": {
        "version": {"const": 1},
        "reference": {"type": "string", "minLength": 1},
        "candidates": {"type": "array", "maxItems": 1000, "uniqueItems": True, "items": {"type": "string", "minLength": 1}},
        "constraints": {"type": "array", "minItems": 1, "maxItems": 100, "items": CONSTRAINT},
        "comparisons": {"type": "object", "additionalProperties": {"type": "string", "minLength": 1}},
    },
}
finite_number = is_finite


def _meets(value, constraint):
    return value <= constraint["threshold"] if constraint["operator"] == "<=" else value >= constraint["threshold"]


def validate_spec(spec):
    if not Draft202012Validator(SPEC_SCHEMA).is_valid(spec):
        raise EvidenceError("candidate_filter_spec_invalid")
    if any(not is_finite(c["threshold"]) for c in spec["constraints"]):
        raise EvidenceError("candidate_filter_threshold_not_finite")
    if set(spec.get("comparisons", {})) - set(spec["candidates"]):
        raise EvidenceError("comparison_for_unknown_candidate")
    if any(
        c.get("aggregation") == "all_requests"
        and (c["metric_id"] not in {f"C0{i}" for i in range(1, 9)} or c["error_category"] is not None)
        for c in spec["constraints"]
    ):
        raise EvidenceError("all_requests_requires_resource_metric_without_error_category")


def contextual_metric_eligible(metric, comparison, *, case_id=None):
    """A pair-wide permission never grants permission to every metric."""
    analysis = comparison.get("performance_analysis", {})
    if not analysis.get("prerequisites_eligible") or analysis.get("blockers") or metric["group"].get("error_category") is not None:
        return False
    rows = [
        row for row in analysis.get("differences", [])
        if row.get("case_id") == case_id and row.get("category") == metric["group"].get("category")
        and all(row.get(k) == metric.get(k) for k in ("metric_id", "statistic", "source", "unit"))
    ]
    return len(rows) == 1 and rows[0].get("eligible") is True and rows[0].get("right") == metric["value"]


def _evaluate_all_requests(data, comparison, constraint):
    category = constraint["category"]
    requests = [r for r in data.get("requests", []) if category is None or r["category"] == category]
    complete = data["summary"]["completeness"] == "complete"
    ids = [(r.get("request_id"), r["case_id"]) for r in requests]
    unique = len({r[0] for r in ids}) == len(ids) and len({r[1] for r in ids}) == len(ids)
    outcomes = []
    for req in requests:
        matches = [
            m for m in data["summary"].get("metric_observations", [])
            if req.get("request_id") is not None and m.get("request_id") == req["request_id"]
            and m["group"].get("category") == req["category"] and m["group"].get("error_category") is None
            and all(m.get(k) == constraint[k] for k in ("metric_id", "statistic", "source", "unit", "definition_version"))
        ]
        metric = matches[0] if len(matches) == 1 else None
        value = metric.get("value") if metric else None
        reason = (
            "incomplete_trial" if not complete
            else "duplicate_request_or_case_scope" if not unique
            else "request_not_completed" if req["execution_state"] != "completed"
            else ("metric_missing" if not matches else "ambiguous_metric") if metric is None
            else "metric_value_unknown" if not is_finite(value) or metric.get("missing_reason") is not None
            else "metric_not_comparable" if not contextual_metric_eligible(metric, comparison, case_id=req["case_id"])
            else None
        )
        outcomes.append({
            "request_id": req.get("request_id"),
            "case_id": req["case_id"],
            "category": req["category"],
            "execution_state": req["execution_state"],
            "value": value if is_finite(value) else None,
            "status": "unknown" if reason else "pass" if _meets(value, constraint) else "fail",
            "reason": reason,
        })
    counts = {s: sum(r["status"] == s for r in outcomes) for s in ("pass", "fail", "unknown")}
    known = bool(outcomes) and counts["unknown"] == 0
    is_le = constraint["operator"] == "<="
    return {
        "constraint": constraint,
        "value": (max if is_le else min)(r["value"] for r in outcomes) if known else None,
        "status": "fail" if counts["fail"] else "unknown" if not known else "pass",
        "reason": "no_planned_requests_in_scope" if not outcomes else "one_or_more_requests_unknown" if counts["unknown"] else None,
        "aggregation": {
            "definition": "resource_all_requests.v1",
            "operation": "max_of_request_observations" if is_le else "min_of_request_observations",
            "planned_requests": len(requests),
            "counts": counts,
            "requests": outcomes,
            "scope": "selected_category_or_all_categories_qualified_observed_windows_only",
            "limitations": [
                "no_sum_of_partial_cpu_or_host_swap_windows",
                "not_continuous_resource_bound",
                "no_missing_request_exclusion",
            ],
        },
    }


def evaluate_candidate(data, comparison, constraints):
    """Use an exact trial-level observation; never pool samples or choose duplicates."""
    rows = []
    for c in constraints:
        if c.get("aggregation") == "all_requests":
            rows.append(_evaluate_all_requests(data, comparison, c))
            continue
        matches = [
            m for m in data["summary"].get("metric_observations", [])
            if m["request_id"] is None
            and all((m["group"].get(k) if k in ("category", "error_category") else m.get(k)) == c[k] for k in SELECTOR_KEYS)
        ]
        metric = matches[0] if len(matches) == 1 else None
        value = metric["value"] if metric else None
        kind = "quality" if c["metric_id"].startswith("Q") else "completion" if c["metric_id"].startswith("R") else "performance"
        perf_ok = kind == "performance" and contextual_metric_eligible(metric, comparison) if metric is not None else False
        reason = (
            "incomplete_trial" if data["summary"]["completeness"] != "complete"
            else ("metric_missing" if not matches else "ambiguous_metric") if len(matches) != 1
            else "metric_value_unknown" if not is_finite(value)
            else "metric_not_comparable"
            if (kind == "performance" and "performance_analysis" in comparison and not perf_ok)
            or (metric.get("comparison_eligible") is not True and not perf_ok)
            else "candidate_not_comparable_to_reference" if not comparison["eligibility"][kind]
            else None
        )
        rows.append({
            "constraint": c,
            "value": value,
            "status": "unknown" if reason else "pass" if _meets(value, c) else "fail",
            "reason": reason,
        })
    matched = bool(rows) and all(r["status"] == "pass" for r in rows)
    return {
        "matched": matched,
        "constraints": rows,
        "comparison": comparison,
        "status": "pass" if matched else "fail" if any(r["status"] == "fail" for r in rows) else "unknown",
    }


def candidate_document(spec, reference_ref, candidates):
    """Assemble the filtered result from already verified candidate data."""
    resource_scope = any(c.get("aggregation") == "all_requests" for c in spec["constraints"])
    return {
        "schema_version": SCHEMA_VERSION,
        "format_version": 1,
        "spec": spec,
        "reference": reference_ref,
        "candidates": candidates,
        "matched_run_ids": [r["source"]["run_id"] for r in candidates if r["matched"]],
        "limitations": [
            "measured_candidates_only",
            "no_automatic_ranking_or_recommendation",
            "thresholds_are_user_criteria_not_pre_registered_acceptance",
            *(
                ["all_request_resource_constraints_apply_only_to_qualified_observed_windows_not_continuous_limits"]
                if resource_scope
                else []
            ),
        ],
    }
