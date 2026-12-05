"""Prism adfffbe41 timings mapping, not portable across engine builds.

server-common.h: n_gen_steps() excludes the first sampled token; t_gen_ms()
starts after that sample. prompt_n excludes cached tokens. Scope includes model
sampling (reasoning and special/stop tokens), not just visible answer text.
"""

import math

DEFINITION = "prism.adfffbe41.timings.v1"
# llama-server's streamed `timings` read with the same counts and formulas, for any llama.cpp
# build. Only L06/L07 accept it without a verified build; cache and context-speed analyses
# keep requiring the calibrated Prism definition.
SERVER_DEFINITION = "llama_cpp.server.timings.v1"
# Strata's native DONE generation count and decode interval define predicted_per_second.
# API predicted_n can additionally contain server-inserted template tokens and is not the rate numerator.
STRATA_DEFINITION = "strata.server.timings.v1"
DEFINITIONS = (DEFINITION, SERVER_DEFINITION, STRATA_DEFINITION)
COUNTS = ("cache_n", "prompt_n", "predicted_n")
DURATIONS = ("prompt_ms", "predicted_ms")


def capture_timings(raw, *, final, definition=DEFINITION):
    values = {key: None for key in (*COUNTS, *DURATIONS)}
    valid = type(raw) is dict
    if valid:
        valid = all(type(raw.get(k)) is int and 0 <= raw[k] <= 2**63 - 1 for k in COUNTS)
        valid = valid and all(
            type(raw.get(k)) in (int, float) and 0 <= raw[k] <= 1e15 and math.isfinite(raw[k])
            for k in DURATIONS
        )
    if valid:
        values = {key: raw[key] for key in values}
    result = {
        "definition": definition,
        "final": bool(final),
        "speculative": type(raw) is dict and any(k in raw for k in ("draft_n", "draft_n_accepted")),
        "missing_reason": None if valid else "invalid_engine_timings",
        **values,
    }
    if definition == STRATA_DEFINITION:
        rate = raw.get("predicted_per_second") if type(raw) is dict else None
        rate_valid = rate is None or (
            type(rate) in (int, float) and 0 <= rate <= 1e15 and math.isfinite(rate)
        )
        result["predicted_per_second"] = rate if rate_valid else None
        if not rate_valid:
            result["missing_reason"] = "invalid_engine_timings"
    return result


def engine_rates(row):
    records = row.get("engine_timings", [])
    final = [r for r in records if r["final"]]
    server = len(final) == 1 and final[0]["definition"] in (
        SERVER_DEFINITION,
        STRATA_DEFINITION,
    )
    reason = None
    if row.get("execution_state") != "completed":
        reason = "request_not_completed"
    elif not records:
        reason = "evidence_missing"
    elif not server and not row.get("engine_build_verified", False):
        reason = "engine_build_unverified"
    elif len(final) != 1:
        reason = "final_engine_timings_missing" if not final else "ambiguous_engine_timings"
    else:
        record = final[0]
        if record["definition"] not in DEFINITIONS:
            reason = "engine_timing_definition_unknown"
        elif record["missing_reason"]:
            reason = record["missing_reason"]
        elif record["speculative"] and record["definition"] != STRATA_DEFINITION:
            reason = "speculative_timing_scope_unverified"
    result = {}
    for code, count_key, duration_key in (
        ("L06", "prompt_n", "prompt_ms"),
        ("L07", "predicted_n", "predicted_ms"),
    ):
        missing, count, seconds = reason, None, None
        native_rate = None
        strata_decode = (
            code == "L07"
            and len(final) == 1
            and final[0]["definition"] == STRATA_DEFINITION
        )
        if missing is None:
            record = final[0]
            seconds = record[duration_key] / 1000
            if strata_decode:
                native_rate = record.get("predicted_per_second")
                if native_rate is None:
                    missing = "engine_decode_rate_missing"
                elif native_rate <= 0:
                    missing = "nonpositive_engine_decode_rate"
            else:
                count = record[count_key]
                if code == "L07":
                    count = max(0, count - 1)
                if count == 0:
                    missing = (
                        "no_uncached_prompt_tokens"
                        if code == "L06"
                        else "no_decode_steps_after_first_token"
                    )
                elif seconds <= 0:
                    missing = "nonpositive_engine_duration"
        value = None
        if missing is None:
            value = native_rate if strata_decode else count / seconds
        result[code] = {
            "value": value,
            "unit": "token/s",
            "reason": missing,
            "source": final[0]["definition"] if len(final) == 1 else DEFINITION,
            "processed_tokens": count,
            "duration_seconds": seconds,
            "cache_tokens": final[0]["cache_n"] if len(final) == 1 else None,
        }
    return result
