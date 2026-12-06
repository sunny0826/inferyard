"""X03 observations for separately frozen natural and strict output protocols."""

from collections import Counter

from inferyard.analysis.observations import Observations
from inferyard.contracts.fixed_output import enabled
from inferyard.contracts.json_digest import is_nonneg_int

_NATURAL_LIMITS = [
    "natural_stop_protocol",
    "early_eos_is_not_execution_failure",
    "token_scope_and_performance_comparison_pending",
]
_STRICT_LIMITS = [
    "strict_fixed_length_protocol",
    "target_equals_frozen_output_budget",
    "sampled_completion_tokens_not_visible_text_tokens",
    "performance_comparison_pending",
]


def _known_completion(row):
    return (
        is_nonneg_int(row.get("completion_tokens"))
        and row.get("token_source") == "endpoint.usage"
        and row.get("token_scope") == "completion_tokens"
    )


def target_rate(rows, target, complete):
    valid = [r for r in rows if r["execution_state"] in ("completed", "failed")]
    known = all(_known_completion(r) for r in valid)
    reached = sum(
        r["execution_state"] == "completed"
        and r.get("completion_tokens") == target
        and r.get("raw_finish_reason") == "length"
        for r in valid
    )
    return {
        "value": reached / len(valid) if complete and valid and known else None,
        "count": len(valid),
        "numerator": reached if known else None,
        "denominator": len(valid),
        "excluded": len(rows) - len(valid),
        "reason": "incomplete_or_terminal_output_count_unknown",
    }


def output_budget_observations(run, workload, cases, requests, evidence, *, complete):
    output = Observations(run, workload["workload_id"], evidence, complete=complete)
    strict = enabled(workload)
    limits = (
        list(_STRICT_LIMITS)
        if strict
        else [*_NATURAL_LIMITS, *(["repeated_probes_not_independent_cases"] if workload["protocol"]["kind"] == "duration" else [])]
    )
    by_id = {c["case_id"]: c for c in cases}

    def add(stat, value, category, **kw):
        return output.add("X03", stat, value, category=category, comparison=False, limits=limits, **kw)

    for category in sorted({r["category"] for r in requests}):
        rows = [r for r in requests if r["category"] == category]
        valid = [r for r in rows if r["execution_state"] in ("completed", "failed")]
        den, excl = len(valid), len(rows) - len(valid)
        reasons = Counter(r.get("raw_finish_reason") or "unreported" for r in valid)
        for reason, count in sorted(reasons.items()):
            add(
                "finish_reason_rate", count / den, category,
                count=den, numerator=count, denominator=den, excluded=excl,
                source=f"length_case_ledger:finish={reason}",
            )
        if not reasons:
            add(
                "finish_reason_rate", None, category,
                count=0, numerator=0, denominator=0, excluded=excl,
                reason="no_valid_executed_requests",
            )
        exhausted = sum(r.get("budget_exhausted") is True for r in valid)
        known_ends = all(type(r.get("budget_exhausted")) is bool for r in valid)
        add(
            "output_budget_exhaustion_rate",
            exhausted / den if den and known_ends else None,
            category, count=den, numerator=exhausted if known_ends else None,
            denominator=den if known_ends else None, excluded=excl,
            reason="terminal_budget_state_unknown",
        )
        if strict:
            add("strict_fixed_length_target_rate", category=category, **target_rate(rows, workload["output_budget_tokens"], complete))
        else:
            add(
                "strict_fixed_length_target_rate", None, category,
                count=0, reason="strict_fixed_length_protocol_not_enabled", not_applicable=True,
            )
        for row in rows:
            if row["request_id"] is None:
                continue
            req = row["request_id"]
            known = row["execution_state"] in ("completed", "failed") and _known_completion(row)
            actual = row["completion_tokens"] if known else None
            target = workload["output_budget_tokens"] if strict else by_id[row["case_id"]]["rules"].get("output_target_tokens")
            add(
                "actual_output_tokens", actual, category, request=req, unit="tokens",
                count=int(known), reason="terminal_token_count_or_scope_unknown",
                source="endpoint.usage:completion_tokens",
            )
            add(
                "output_budget_tokens", workload["output_budget_tokens"], category,
                request=req, unit="tokens", count=1, source="frozen_workload",
            )
            add(
                "declared_output_target_tokens", target, category, request=req, unit="tokens",
                count=int(target is not None), reason="no_output_target_declared",
                not_applicable=target is None, source="frozen_strict_workload" if strict else "frozen_case",
            )
            add(
                "observed_target_reached",
                int(actual >= target) if known and target is not None else None,
                category, request=req, unit="boolean", count=int(known and target is not None),
                reason="no_output_target_declared" if target is None else "terminal_token_count_or_scope_unknown",
                not_applicable=target is None,
            )
    return output.items
