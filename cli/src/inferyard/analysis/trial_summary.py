"""Shared execution counts, rate helpers, and completeness for full and projected ledgers."""

from __future__ import annotations

from collections import Counter

from inferyard.contracts.schemas_common import EXECUTION_STATES

STATES = EXECUTION_STATES


def rate(numerator, denominator, excluded=0, reason=None):
    reason = reason or ("zero_denominator" if denominator == 0 else None)
    return {
        "numerator": numerator,
        "denominator": denominator,
        "excluded": excluded,
        "value": numerator / denominator if reason is None else None,
        "reason": reason,
    }


def trial_summary(run, requests, stopped, limits, window, duration):
    raw = Counter(r["execution_state"] for r in requests)
    counts = {s: raw[s] for s in STATES}
    valid_states = ("completed", "failed")
    counts.update(
        planned=len(requests),
        executed=len(requests) - counts["not_executed"],
        valid_executed=counts["completed"] + counts["failed"],
        budget_exhausted=sum(bool(r.get("budget_exhausted")) for r in requests if r["execution_state"] in valid_states),
        budget_exhausted_completed=sum(bool(r.get("budget_exhausted")) for r in requests if r["execution_state"] == "completed"),
        budget_exhausted_other_diagnostic=sum(bool(r.get("budget_exhausted")) for r in requests if r["execution_state"] not in valid_states),
    )
    scope_complete = (
        stopped == "plan_finished"
        and counts["valid_executed"] == len(requests)
        and not any("truncated" in item for item in limits)
    )
    if window is not None:
        scope_complete &= window["window_completed"] and window.get("probe_coverage_complete", False)
        counts["planned"] = None
        counts["request_limit"] = duration["max_requests"]
    quality_ready = all(r["quality_state"] in ("pass", "fail", "not_applicable") for r in requests)
    evidence_complete = not any("truncated" in item or "manifest_missing" in item for item in limits)
    complete = (
        scope_complete and quality_ready and evidence_complete
        and run["relation"] != "resume" and not run["diagnostic"] and run["kind"] == "run"
    )
    return {
        "stop_reason": stopped or "run_stop_record_missing",
        "counts": counts,
        "completeness": "complete" if complete else "incomplete",
        "scope_complete": scope_complete,
        "evidence_complete": evidence_complete,
        **({"duration": window} if window is not None else {}),
    }
