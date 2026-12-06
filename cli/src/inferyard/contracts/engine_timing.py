"""Prism adfffbe41 timings mapping, not portable across engine builds."""

from inferyard.contracts.json_digest import is_finite, is_nonneg_int

DEFINITION = "prism.adfffbe41.timings.v1"
SERVER_DEFINITION = "llama_cpp.server.timings.v1"
STRATA_DEFINITION = "strata.server.timings.v1"
DEFINITIONS = (DEFINITION, SERVER_DEFINITION, STRATA_DEFINITION)
COUNTS = ("cache_n", "prompt_n", "predicted_n")
DURATIONS = ("prompt_ms", "predicted_ms")


def capture_timings(raw, *, final, definition=DEFINITION):
    is_dict = type(raw) is dict
    valid = (
        is_dict
        and all(is_nonneg_int(raw.get(k), maximum=2**63 - 1) for k in COUNTS)
        and all(is_finite(raw.get(k)) and 0 <= raw[k] <= 1e15 for k in DURATIONS)
    )
    result = {
        "definition": definition,
        "final": bool(final),
        "speculative": is_dict and any(k in raw for k in ("draft_n", "draft_n_accepted")),
        "missing_reason": None if valid else "invalid_engine_timings",
        **({k: raw[k] if valid else None for k in (*COUNTS, *DURATIONS)}),
    }
    if definition == STRATA_DEFINITION:
        rate = raw.get("predicted_per_second") if is_dict else None
        rate_ok = rate is None or (is_finite(rate) and 0 <= rate <= 1e15)
        result["predicted_per_second"] = rate if rate_ok else None
        if not rate_ok:
            result["missing_reason"] = "invalid_engine_timings"
    return result


def engine_rates(row):
    records = row.get("engine_timings", [])
    final = [r for r in records if r["final"]]
    rec = final[0] if len(final) == 1 else None
    server = rec is not None and rec["definition"] in (SERVER_DEFINITION, STRATA_DEFINITION)
    reason = (
        "request_not_completed" if row.get("execution_state") != "completed"
        else "evidence_missing" if not records
        else "engine_build_unverified" if not server and not row.get("engine_build_verified", False)
        else ("final_engine_timings_missing" if not final else "ambiguous_engine_timings") if rec is None
        else "engine_timing_definition_unknown" if rec["definition"] not in DEFINITIONS
        else rec["missing_reason"] if rec["missing_reason"]
        else "speculative_timing_scope_unverified" if rec["speculative"] and rec["definition"] != STRATA_DEFINITION
        else None
    )
    result = {}
    for code, count_key, dur_key in (("L06", "prompt_n", "prompt_ms"), ("L07", "predicted_n", "predicted_ms")):
        missing, count, seconds, native_rate = reason, None, None, None
        strata_decode = code == "L07" and rec is not None and rec["definition"] == STRATA_DEFINITION
        if missing is None:
            seconds = rec[dur_key] / 1000
            if strata_decode:
                native_rate = rec.get("predicted_per_second")
                if native_rate is None:
                    missing = "engine_decode_rate_missing"
                elif native_rate <= 0:
                    missing = "nonpositive_engine_decode_rate"
            else:
                count = max(0, rec[count_key] - 1) if code == "L07" else rec[count_key]
                if count == 0:
                    missing = "no_uncached_prompt_tokens" if code == "L06" else "no_decode_steps_after_first_token"
                elif seconds <= 0:
                    missing = "nonpositive_engine_duration"
        result[code] = {
            "value": (native_rate if strata_decode else count / seconds) if missing is None else None,
            "unit": "token/s",
            "reason": missing,
            "source": rec["definition"] if rec is not None else DEFINITION,
            "processed_tokens": count,
            "duration_seconds": seconds,
            "cache_tokens": rec["cache_n"] if rec is not None else None,
        }
    return result
