"""Observed prompt reuse counts, separate from requested policy and qualification."""

from inferyard.contracts.cache_execution import request_value
from inferyard.contracts.engine_timing import DEFINITION
from inferyard.contracts.json_digest import is_nonneg_int

LIMITATIONS = [
    "includes_probe_and_warmup_history_not_independent_cases",
    "no_os_cache_or_causal_speedup_claim",
    "counts_are_engine_reported_not_retokenized_text",
]


def observe(records, state, build_verified, requested):
    final = [r for r in records if r.get("final") is True]
    rec = final[0] if len(final) == 1 else None
    reason = (
        "request_not_completed" if state != "completed"
        else "engine_build_unverified" if not build_verified
        else "final_engine_timings_missing" if not final
        else "ambiguous_engine_timings" if len(final) != 1
        else "engine_timing_definition_unknown" if rec.get("definition") != DEFINITION
        else rec["missing_reason"] if rec.get("missing_reason")
        else "speculative_timing_scope_unverified" if rec.get("speculative") is not False
        else "invalid_engine_counts"
        if any(not is_nonneg_int(rec.get(k), maximum=2**63 - 1) for k in ("cache_n", "prompt_n"))
        else None
    )
    cached = rec["cache_n"] if reason is None else None
    return {
        "requested_reuse": requested,
        "cached_prompt_tokens": cached,
        "processed_prompt_tokens": rec["prompt_n"] if reason is None else None,
        "reuse_observed": cached > 0 if cached is not None else None,
        "policy_consistent": (requested or cached == 0) if cached is not None else None,
        "missing_reason": reason,
        "source": DEFINITION,
    }


def cache_series(events, config, requests, *, build_verified):
    starts = [e for e in events if e["event_type"] == "request_started"]
    ends = {e["request_id"]: e["data"] for e in events if e["event_type"] == "request_finished"}
    timing = {}
    for event in events:
        if event["event_type"] == "engine_timings":
            timing.setdefault(event["request_id"], []).append(event["data"])
    rows = [
        {
            "ordinal": ordinal,
            "request_id": e["request_id"],
            "phase": e["phase"],
            "case_id": e["data"]["case_id"],
            "execution_state": (state := ends.get(e["request_id"], {}).get("execution_state", "unfinished")),
            **observe(timing.get(e["request_id"], []), state, build_verified, request_value(config, e["phase"], ordinal)),
        }
        for ordinal, e in enumerate(starts, 1)
    ]
    enabled = config["conditions"]["cache_policy"] == "enabled"
    rows.extend(
        {
            "ordinal": None,
            "request_id": req["request_id"],
            "phase": "formal",
            "case_id": req["case_id"],
            "execution_state": "not_executed",
            **observe([], "not_executed", build_verified, enabled),
        }
        for req in requests
        if req["execution_state"] == "not_executed"
    )
    known = [r for r in rows if r["missing_reason"] is None]
    consistent = (
        False if any(r["policy_consistent"] is False for r in rows)
        else True if rows and len(known) == len(rows)
        else None
    )
    return {
        "definition": "observed_prefix_reuse_sequence.v1",
        "rows": rows,
        "planned_formal_requests": len(requests),
        "started_requests": len(starts),
        "observed_requests": len(known),
        "missing_requests": len(rows) - len(known),
        "policy_consistent": consistent,
        "initial_no_reuse_observed": rows[0]["cached_prompt_tokens"] == 0 if starts and rows[0]["missing_reason"] is None else None,
        "comparison_eligible": False,
        "limitations": list(LIMITATIONS),
    }
