"""Client timing reductions; each request remains one observation, never one token."""

from __future__ import annotations

import math
from collections import Counter

from inferyard.contracts.engine_timing import engine_rates
from inferyard.contracts.json_digest import JSONRecord, is_nonneg_int


def distribution(values, excluded=0):
    values = sorted(values)
    count = len(values)
    return {
        "sample_count": count, "excluded": excluded, "min": values[0] if count else None,
        "p50": values[math.ceil(count * 0.5) - 1] if count else None,
        "p95": values[math.ceil(count * 0.95) - 1] if count >= 20 else None,
        "max": values[-1] if count else None, "quantile_method": "nearest_rank.phase2.v1",
        "p95_reason": "insufficient_samples" if count < 20 else None,
        "p95_exploratory": 20 <= count < 100,
    }


def request_timing(row):
    start, end = row.get("t_send_ns"), row.get("t_terminal_ns")
    valid = type(start) is int and type(end) is int and 0 <= start <= end
    result = {}
    for code, key, missing in (
        ("L01", "t_first_content_ns", "no_content_event"),
        ("L02", "t_first_answer_ns", "no_answer_event"),
        ("L03", "t_terminal_ns", "evidence_missing"),
    ):
        obs = row.get(key)
        ok = valid and type(obs) is int and start <= obs <= end
        result[code] = {
            "value": (obs - start) / 1e6 if ok else None, "unit": "ms",
            "reason": None if ok else missing if valid and obs is None else "invalid_timing",
        }
    tokens = row.get("completion_tokens")
    usage = row.get("token_source") == "endpoint.usage" and row.get("token_scope") == "completion_tokens"
    ok = valid and end > start and is_nonneg_int(tokens) and usage
    result["L04"] = {
        "value": tokens * 1e9 / (end - start) if ok else None, "unit": "token/s",
        "reason": None if ok else "usage_or_positive_duration_missing",
        "source": row.get("token_source"), "scope": row.get("token_scope"),
    }
    capture, arrivals = row.get("arrival_capture"), row.get("block_arrivals", [])
    reason = (
        "evidence_missing" if capture is None
        else "not_streaming" if not capture["streaming"]
        else "insufficient_blocks" if len(arrivals) < 2
        else None
    )
    intervals = (
        [(b["monotonic_ns"] - a["monotonic_ns"]) / 1e6 for a, b in zip(arrivals, arrivals[1:], strict=False)]
        if reason is None
        else []
    )
    result["L05"] = {
        "unit": "ms", "reason": reason, "intervals": intervals,
        "distribution": distribution(intervals), "source": "decoded_delta" if capture else None,
    }
    result.update(engine_rates(row))
    return result


def _metric_summary(code: str, timings: list[JSONRecord], total_rows: int) -> JSONRecord:
    vals = [t[code]["value"] for t in timings if t[code]["value"] is not None]
    reasons = Counter(str(t[code]["reason"]) for t in timings if t[code]["reason"])
    return {
        **distribution(vals, total_rows - len(vals)),
        "unit": "token/s" if code in ("L04", "L06", "L07") else "ms",
        "missing_reasons": dict(reasons),
    }


def _failed_first_events(failed: list[JSONRecord]) -> list[JSONRecord]:
    events: list[JSONRecord] = []
    for row in failed:
        timing = request_timing(row)
        events.append({"request_id": row["request_id"], "L01": timing["L01"], "L02": timing["L02"]})
    return events


def _category_performance(rows: list[JSONRecord]) -> JSONRecord:
    completed = [r for r in rows if r["execution_state"] == "completed"]
    failed = [r for r in rows if r["execution_state"] == "failed"]
    timings = [request_timing(r) for r in completed]
    metrics: JSONRecord = {
        code: _metric_summary(code, timings, len(rows))
        for code in ("L01", "L02", "L03", "L04", "L06", "L07")
    }
    metrics["L05"] = [{"request_id": r["request_id"], **t["L05"]} for r, t in zip(completed, timings, strict=True)]
    return {
        "metrics": metrics,
        "planned": len(rows),
        "completed": len(completed),
        "failed": len(failed),
        "timeout_count": sum(1 for r in failed if r.get("error_category") == "total_timeout"),
        "failure_categories": dict(Counter(str(r.get("error_category")) for r in failed)),
        "failed_first_events": _failed_first_events(failed),
    }


def summarize_performance(requests: list[JSONRecord]) -> JSONRecord:
    """Separate categories within this trial; do not pool failed requests into latency."""
    groups: JSONRecord = {}
    for category in sorted({str(r["category"]) for r in requests}):
        rows = [r for r in requests if r["category"] == category]
        groups[category] = _category_performance(rows)
    return groups
