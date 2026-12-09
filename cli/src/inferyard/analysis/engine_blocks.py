"""Interleaved block verdict for the engine comparison mode (ADR 056)."""

from __future__ import annotations

import statistics
from collections.abc import Sequence

from inferyard.contracts.json_digest import JSONRecord, JSONValue
from inferyard.contracts.engine_profiles import CROSS_FORMAT_PAIRS, PENDING, TUNING_KEYS, observe
from inferyard.errors import EvidenceError

DEFINITION = "engine-comparison.v1"
MIN_BLOCKS = 3
METRICS = {
    "first_content_ms": False,
    "first_body_text_ms": False,
    "e2e_ms": False,
    "output_tokens_per_second": True,
    "client_decode_interval_ms": False,
}
METRIC_IDS = {
    "first_content_ms": "L01",
    "first_body_text_ms": "L09",
    "e2e_ms": "L03",
    "output_tokens_per_second": "L04",
    "client_decode_interval_ms": "L08",
}
SIDE_SCOPE = ("model", "engine", "generation", "conditions", "execution", "safety")
STRUCTURAL_COLD_CACHE = {
    "mlx-lm": "formal_server_no_prompt_cache_reuse",
    "omlx": "formal_server_no_prompt_cache_reuse",
}
CROSS_FORMAT_JUDGED = ("first_body_text_ms", "client_decode_interval_ms")
CROSS_FORMAT_DISPLAY = {
    "first_content_ms": "display_only_first_output_token_not_aligned",
    "e2e_ms": "display_only_output_length_unmatched",
    "output_tokens_per_second": "display_only_output_length_unmatched",
}


def _service(data):
    svc = data.get("identity", {}).get("local_engine", {}).get("binding", {}).get("service") or {}
    return (
        (svc["pid"], svc["start_ticks"])
        if type(svc.get("pid")) is int and svc.get("start_ticks") is not None
        else None
    )


def _side_scope(data):
    return (
        {key: data["config"].get(key) for key in SIDE_SCOPE},
        data["selection"]["bundle_sha256"],
        data["selection"]["case_ids"],
    )


def _structure(ordered, blockers):
    families = [d["config"]["engine"].get("family") for d in ordered]
    if any(a == b for a, b in zip(families, families[1:], strict=False)):
        blockers.append("blocks_not_interleaved")
    left = [d for d in ordered if d["config"]["engine"].get("family") == families[0]]
    right = [d for d in ordered if d["config"]["engine"].get("family") != families[0]]
    if len(left) != len(right) or len(left) < MIN_BLOCKS:
        blockers.append("insufficient_blocks")
    for side in (left, right):
        if any(_side_scope(d) != _side_scope(side[0]) for d in side[1:]):
            blockers.append("side_configuration_changed")
    services = [_service(d) for d in ordered]
    if any(s is None for s in services):
        blockers.append("block_service_unknown")
    elif len(set(services)) != len(services):
        blockers.append("block_service_not_replaced")
    return left, right


def _usage(row, field):
    value = (row.get("usage_detail") or {}).get(field)
    return value if type(value) is int else None


def _metrics(row):
    tokens = row["completion_tokens"]
    e2e = (row["t_terminal_ns"] - row["t_send_ns"]) / 1e6
    first, body = row.get("t_first_content_ns"), row.get("t_first_body_ns")
    ttft = (first - row["t_send_ns"]) / 1e6 if first is not None else None
    return {
        "first_content_ms": ttft,
        "first_body_text_ms": (body - row["t_send_ns"]) / 1e6 if body is not None else None,
        "e2e_ms": e2e,
        "output_tokens_per_second": tokens / (e2e / 1e3) if e2e > 0 else None,
        "client_decode_interval_ms": (e2e - ttft) / (tokens - 1)
        if ttft is not None and tokens > 1
        else None,
    }


def _pair_requests(left, right, blockers, mismatches, cache_evidence, cross_format, unmatched):
    rows = {r["plan_index"]: r for r in right["requests"]}
    pairs, excluded = [], {}
    for a in left["requests"]:
        b = rows.get(a["plan_index"])
        if b is None or b["case_id"] != a["case_id"]:
            blockers.append("request_order_differs")
            continue
        if a["execution_state"] != "completed" or b["execution_state"] != "completed":
            excluded["not_completed"] = excluded.get("not_completed", 0) + 1
            continue
        prompts = (_usage(a, "prompt_tokens"), _usage(b, "prompt_tokens"))
        if None in prompts:
            blockers.append("prompt_tokens_unobserved")
        elif prompts[0] != prompts[1]:
            blockers.append("prompt_tokens_differ")
            mismatches.append({"case_id": a["case_id"], "prompt_tokens": list(prompts)})
        for (side, data), row in zip((("left", left), ("right", right)), (a, b), strict=True):
            cached = _usage(row, "cached_tokens")
            structural = STRUCTURAL_COLD_CACHE.get(data["config"]["engine"].get("family"))
            if cached is None and structural is not None:
                cache_evidence[side].add(structural)
            elif cached is None:
                blockers.append(side + ".cold_cache_unverified")
            elif cached > 0:
                blockers.append(side + ".cache_hit_observed")
            else:
                cache_evidence[side].add("observed_zero_cached_tokens")
        counts = (a["completion_tokens"], b["completion_tokens"])
        if None in counts:
            excluded["output_tokens_unobserved"] = excluded.get("output_tokens_unobserved", 0) + 1
            continue
        if counts[0] != counts[1]:
            if not cross_format:
                excluded["output_tokens_differ"] = excluded.get("output_tokens_differ", 0) + 1
                continue
            unmatched["output_length_unmatched"] += 1
        pairs.append((_metrics(a), _metrics(b)))
    return pairs, excluded


def _tuning(left, right):
    a, b = observe(left["config"]), observe(right["config"])
    rows = [
        {
            "key": k,
            "left": a[k],
            "right": b[k],
            "status": "unknown"
            if a[k]["value"] is None or b[k]["value"] is None
            else "same"
            if a[k] == b[k]
            else "different",
        }
        for k in TUNING_KEYS
    ]
    scope = (
        "engine_implementation"
        if all(r["status"] == "same" for r in rows)
        else "product_configuration"
    )
    return rows, scope


def _verdict(metric, deltas, eligible, families):
    if not eligible:
        return "not_eligible"
    if not deltas or any(d is None or d == 0 for d in deltas):
        return "no_clear_difference"
    signs = {d > 0 for d in deltas}
    if len(signs) != 1:
        return "no_clear_difference"
    return families[1] if (signs.pop() == METRICS[metric]) else families[0]


def compare_blocks(blocks: list[JSONRecord]) -> JSONRecord:
    """Blocks are verified trial data carrying first_event_utc, in any order."""
    blockers: list[str] = []
    if any(not isinstance(d.get("first_event_utc"), str) for d in blocks):
        blockers.append("block_start_time_unknown")
        ordered = list(blocks)
    else:
        ordered = sorted(blocks, key=lambda d: str(d["first_event_utc"]))
    return _compare_ordered(ordered, blockers)


def compare_paired_blocks(blocks: list[JSONRecord]) -> JSONRecord:
    """Blocks arrive in verified frozen pair order: left, right, left, right."""
    return _compare_ordered(list(blocks), [])


def _block_medians(
    pairs: Sequence[tuple[dict[str, float | None], dict[str, float | None]]],
) -> dict[str, dict[str, float | None]]:
    medians: dict[str, dict[str, float | None]] = {}
    for metric in METRICS:
        joint = [
            (p[0][metric], p[1][metric])
            for p in pairs
            if p[0][metric] is not None and p[1][metric] is not None
        ]
        pair_med = [
            statistics.median(item[s] for item in joint) if joint else None for s in (0, 1)
        ]
        medians[metric] = {
            "left": pair_med[0],
            "right": pair_med[1],
            "difference": pair_med[1] - pair_med[0] if None not in pair_med else None,
        }
    return medians


def _evaluate_block_pairs(
    left: Sequence[JSONRecord],
    right: Sequence[JSONRecord],
    blockers: list[str],
    *,
    cross_format: bool,
) -> tuple[JSONValue, list[JSONRecord], list[JSONRecord], dict[str, set[str]]]:
    from inferyard.analysis.comparison import compare_trials

    conditions = None
    block_rows: list[JSONRecord] = []
    mismatches: list[JSONRecord] = []
    cache_evidence: dict[str, set[str]] = {"left": set(), "right": set()}
    for index, (a, b) in enumerate(zip(left, right, strict=False)):
        identity = compare_trials(a, b, mode="engine")
        if conditions is None:
            conditions = identity["conditions"]
        blockers.extend(x for x in identity["blockers"] if x not in PENDING)
        unmatched = {"output_length_unmatched": 0}
        pairs, excluded = _pair_requests(
            a, b, blockers, mismatches, cache_evidence, cross_format, unmatched
        )
        row: JSONRecord = {
            "block": index + 1,
            "run_ids": [a["run"]["run_id"], b["run"]["run_id"]],
            "paired_requests": len(pairs),
            "excluded": excluded,
            "medians": _block_medians(pairs),
        }
        if cross_format:
            row.update(unmatched)
        block_rows.append(row)
        if not pairs:
            blockers.append("block_without_paired_requests")
    return conditions, block_rows, mismatches, cache_evidence


def _build_verdicts(
    block_rows: Sequence[JSONRecord],
    judged: Sequence[str],
    eligible: bool,
    families: Sequence[str],
) -> dict[str, JSONRecord]:
    return {
        metric: {
            "metric_id": METRIC_IDS[metric],
            "higher_is_better": higher,
            "verdict": _verdict(
                metric,
                [row["medians"][metric]["difference"] for row in block_rows],
                eligible,
                families,
            )
            if metric in judged
            else CROSS_FORMAT_DISPLAY[metric],
        }
        for metric, higher in METRICS.items()
    }


def _comparison_limitations(scope: str, *, cross_format: bool) -> list[str]:
    limitations = [
        "client_timings_include_measurement_overhead",
        "effective_parameters_not_verified_native",
        "engine_reported_timings_not_used_for_verdict",
    ]
    if scope != "engine_implementation":
        limitations.append("engine_defaults_not_controlled")
    if cross_format:
        limitations.extend([
            "model_format_differs_not_attributable_to_engine",
            "decode_interval_not_matched_by_output_length",
            "first_content_token_not_aligned_across_formats",
        ])
    return limitations


def _compare_ordered(ordered: list[JSONRecord], blockers: list[str]) -> JSONRecord:
    left, right = _structure(ordered, blockers)
    if not left or not right:
        raise EvidenceError("engine_comparison_requires_two_families")
    families = [left[0]["config"]["engine"]["family"], right[0]["config"]["engine"]["family"]]
    cross_format = frozenset(families) in CROSS_FORMAT_PAIRS
    judged = CROSS_FORMAT_JUDGED if cross_format else tuple(METRICS)
    conditions, block_rows, mismatches, cache_evidence = _evaluate_block_pairs(
        left, right, blockers, cross_format=cross_format
    )
    blockers = list(dict.fromkeys(blockers))
    tuning, scope = _tuning(left[0], right[0])
    if cross_format:
        scope = "engine_and_model_format"
    eligible = not blockers
    return {
        "definition": DEFINITION,
        "families": families,
        "difference_direction": "right_minus_left",
        "block_order": [d["run"]["run_id"] for d in ordered],
        "conditions": conditions or [],
        "tuning": tuning,
        "scope": scope,
        "cache_evidence": {side: sorted(values) for side, values in cache_evidence.items()},
        "blocks": block_rows,
        "prompt_token_mismatches": mismatches,
        "verdicts": _build_verdicts(block_rows, judged, eligible, families),
        "eligible": eligible,
        "blockers": blockers,
        "limitations": _comparison_limitations(scope, cross_format=cross_format),
    }
