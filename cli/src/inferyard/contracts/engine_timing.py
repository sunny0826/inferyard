"""Prism adfffbe41 timings mapping, not portable across engine builds."""

from __future__ import annotations

from collections.abc import Sequence
from typing import TYPE_CHECKING

from inferyard.contracts.json_digest import is_finite, is_nonneg_int

if TYPE_CHECKING:
    from inferyard.contracts.json_digest import JSONRecord, JSONValue

DEFINITION = "prism.adfffbe41.timings.v1"
SERVER_DEFINITION = "llama_cpp.server.timings.v1"
STRATA_DEFINITION = "strata.server.timings.v1"
OMLX_DEFINITION = "omlx.server.timings.v1"
DEFINITIONS = (DEFINITION, SERVER_DEFINITION, STRATA_DEFINITION, OMLX_DEFINITION)
_NATIVE_DECODE_DEFINITIONS = (STRATA_DEFINITION, OMLX_DEFINITION)
COUNTS = ("cache_n", "prompt_n", "predicted_n")
DURATIONS = ("prompt_ms", "predicted_ms")


_SERVER_DEFINITIONS = (SERVER_DEFINITION, STRATA_DEFINITION, OMLX_DEFINITION)


def _valid_raw_timings(raw: JSONValue) -> bool:
    return (
        type(raw) is dict
        and all(is_nonneg_int(raw.get(k), maximum=2**63 - 1) for k in COUNTS)
        and all(is_finite(raw.get(k)) and 0 <= raw[k] <= 1e15 for k in DURATIONS)
    )


def _attach_optional_rate(
    result: JSONRecord, raw: JSONValue, is_dict: bool, field: str
) -> None:
    rate = raw.get(field) if is_dict else None
    rate_ok = rate is None or (is_finite(rate) and 0 <= rate <= 1e15)
    result[field] = rate if rate_ok else None
    if not rate_ok:
        result["missing_reason"] = "invalid_engine_timings"


def capture_timings(
    raw: JSONValue, *, final: bool, definition: str = DEFINITION
) -> JSONRecord:
    is_dict = type(raw) is dict
    valid = _valid_raw_timings(raw)
    result: JSONRecord = {
        "definition": definition,
        "final": bool(final),
        "speculative": is_dict and any(k in raw for k in ("draft_n", "draft_n_accepted")),
        "missing_reason": None if valid else "invalid_engine_timings",
        **{k: raw[k] if valid else None for k in (*COUNTS, *DURATIONS)},
    }
    if definition in _NATIVE_DECODE_DEFINITIONS:
        _attach_optional_rate(result, raw, is_dict, "predicted_per_second")
    if definition == OMLX_DEFINITION:
        _attach_optional_rate(result, raw, is_dict, "prompt_per_second")
    return result


def _timing_record_reason(rec: JSONRecord | None, final: Sequence[JSONRecord]) -> str | None:
    if rec is None:
        return "final_engine_timings_missing" if not final else "ambiguous_engine_timings"
    if rec["definition"] not in DEFINITIONS:
        return "engine_timing_definition_unknown"
    if isinstance(missing_reason := rec["missing_reason"], str) and missing_reason:
        return missing_reason
    if rec["speculative"] and rec["definition"] != STRATA_DEFINITION:
        return "speculative_timing_scope_unverified"
    return None


def _timing_failure_reason(
    row: JSONRecord,
    records: Sequence[JSONRecord],
    final: Sequence[JSONRecord],
    rec: JSONRecord | None,
) -> str | None:
    if row.get("execution_state") != "completed":
        return "request_not_completed"
    if not records:
        return "evidence_missing"
    is_server = rec is not None and rec["definition"] in _SERVER_DEFINITIONS
    if not is_server and not row.get("engine_build_verified", False):
        return "engine_build_unverified"
    return _timing_record_reason(rec, final)


def _compute_strata_decode(rec: JSONRecord) -> tuple[float | None, str | None, None]:
    rate = rec.get("predicted_per_second")
    if rate is None:
        return None, "engine_decode_rate_missing", None
    if rate <= 0:
        return None, "nonpositive_engine_decode_rate", None
    return float(rate), None, None


def _compute_omlx_decode(
    rec: JSONRecord, count_key: str, seconds: float
) -> tuple[float | None, str | None, int | None]:
    rate = rec.get("predicted_per_second")
    if rate is not None:
        if rate <= 0:
            return None, "nonpositive_engine_decode_rate", None
        return float(rate), None, None
    count = int(rec[count_key])
    if count == 0:
        return None, "no_decode_steps_after_first_token", count
    if seconds <= 0:
        return None, "nonpositive_engine_duration", count
    return count / seconds, None, count


def _compute_standard_rate(
    code: str, rec: JSONRecord, count_key: str, seconds: float
) -> tuple[float | None, str | None, int]:
    raw_count = int(rec[count_key])
    count = max(0, raw_count - 1) if code == "L07" else raw_count
    if count == 0:
        missing = "no_uncached_prompt_tokens" if code == "L06" else "no_decode_steps_after_first_token"
        return None, missing, count
    if seconds <= 0:
        return None, "nonpositive_engine_duration", count
    return count / seconds, None, count


def _compute_omlx_prefill(
    rec: JSONRecord, count_key: str, seconds: float
) -> tuple[float | None, str | None, int]:
    count = int(rec[count_key])
    if count == 0:
        return None, "no_uncached_prompt_tokens", count
    rate = rec.get("prompt_per_second")
    if rate is not None:
        if rate <= 0:
            return None, "nonpositive_engine_duration", count
        return float(rate), None, count
    if seconds <= 0:
        return None, "nonpositive_engine_duration", count
    return count / seconds, None, count


def _dispatch_metric_rate(
    code: str, rec: JSONRecord, count_key: str, seconds: float
) -> tuple[float | None, str | None, int | None]:
    definition = rec["definition"]
    if code == "L06" and definition == OMLX_DEFINITION:
        return _compute_omlx_prefill(rec, count_key, seconds)
    if code == "L07" and definition == STRATA_DEFINITION:
        return _compute_strata_decode(rec)
    if code == "L07" and definition == OMLX_DEFINITION:
        return _compute_omlx_decode(rec, count_key, seconds)
    return _compute_standard_rate(code, rec, count_key, seconds)


def _compute_metric_rate(
    code: str, count_key: str, dur_key: str, rec: JSONRecord | None, reason: str | None
) -> JSONRecord:
    value = count = seconds = None
    missing = reason
    if missing is None and rec is not None:
        seconds = rec[dur_key] / 1000
        value, missing, count = _dispatch_metric_rate(code, rec, count_key, seconds)
    return {
        "value": value,
        "unit": "token/s",
        "reason": missing,
        "source": rec["definition"] if rec is not None else DEFINITION,
        "processed_tokens": count,
        "duration_seconds": seconds,
        "cache_tokens": rec["cache_n"] if rec is not None else None,
    }


def engine_rates(row: JSONRecord) -> dict[str, JSONRecord]:
    records = row.get("engine_timings", [])
    final = [r for r in records if r["final"]]
    rec = final[0] if len(final) == 1 else None
    reason = _timing_failure_reason(row, records, final, rec)
    return {
        code: _compute_metric_rate(code, count_key, dur_key, rec, reason)
        for code, count_key, dur_key in (
            ("L06", "prompt_n", "prompt_ms"),
            ("L07", "predicted_n", "predicted_ms"),
        )
    }
