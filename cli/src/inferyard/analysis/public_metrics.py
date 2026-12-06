"""Allowlisted public metric projection & structural validation with explicit text redaction."""

import re
from collections.abc import Callable, Set

from inferyard.contracts.json_digest import digest as fingerprint
from inferyard.contracts.json_digest import is_finite, is_hex, is_nonneg_int
from inferyard.errors import EvidenceError
from inferyard.registry import catalogue

type JsonScalar = str | int | float | bool | None
type JsonNode = JsonScalar | list[JsonNode] | dict[str, JsonNode]
type JsonObject = dict[str, JsonNode]
type Number = Callable[[int | float | None], int | float | None]

MISSING_REASONS = frozenset(
    "quality_unscorable latency_missing failed arrival_capture_missing not_streaming insufficient_blocks".split()
)
MISSING_LIMIT = re.compile(r"missing:([a-z_]+):([0-9]+)\Z")
VOCABULARY = frozenset(
    "instruction extraction qa math classification structured performance "
    "observed derived missing not_applicable experiment request engine process system "
    "completion_rate timeout_rate failure_type_rate output_budget_exhaustion_rate "
    "pass_rate whole_case_pass_rate macro_f1 request_value failed_first_event "
    "min p50 p95 max within_request_min within_request_p50 within_request_p95 "
    "within_request_max observed_max observed_min none_observed total_timeout "
    "ratio count seconds ms ns bytes tokens tokens/s percent celsius Hz "
    "phase2.v1 phase2.v2 zero_denominator no_samples insufficient_samples "
    "no_valid_completed_samples request_not_completed sensor_evidence_unavailable "
    "request_not_validly_executed source_changed no_sensor_samples_in_window "
    "performance_task_without_quality_score client_monotonic_events "
    "decoded_delta_arrivals performance_comparison_gate_pending "
    "incomplete_trial_subset_only no_throttling_inference "
    "sampled_extremum_not_instantaneous_peak "
    "coverage_is_sample_span_not_continuous_observation nearest_rank.phase2.v1 "
    "exploratory_p95 not_token_itl repeated_probes_not_independent_cases "
    "requests_per_second goodput_per_second output_tokens_per_second token_itl "
    "service_queue_delay pooled_min pooled_p50 pooled_p95 pooled_max "
    "no_formal_requests terminal_window_unavailable no_completed_requests "
    "output_token_counts_incomplete goodput_indeterminable quality_not_applicable "
    "thresholds_not_preregistered arrival_capture_missing not_streaming "
    "insufficient_blocks latency_missing quality_unscorable "
    "no_token_level_event_source no_server_side_queue_events "
    "throughput_comparison_gate_pending serial_trial_no_concurrency "
    "sample_unit_is_block_interval_not_request arrival_timestamps_batched "
    "endpoint.usage/completion_tokens_over_batch_window".split()
)
NUMERIC = ("value", "sample_count", "numerator", "denominator", "excluded", "coverage_ratio")
TEXT = ("metric_id", "definition_version", "statistic", "unit", "layer", "source", "status", "missing_reason")
_ROW_KEYS = (
    set(NUMERIC)
    | set(TEXT)
    | {
        "observation_index",
        "request_identity_sha256",
        "group",
        "limitations",
        "source_comparison_eligible",
        "public_comparison_authorized",
        "sampled_span_ns",
    }
)


def is_reviewed(value: str, vocabulary: Set[str]) -> bool:
    """Accept exact vocabulary or reviewed reason:count missing compositions."""
    if value in vocabulary:
        return True
    match = MISSING_LIMIT.fullmatch(value)
    return bool(match and match[1] in MISSING_REASONS)


def _vocabulary() -> Set[str]:
    return VOCABULARY | {
        m[k] for m in catalogue("metrics")["items"] for k in ("metric_id", "unit", "layer", "source")
    }


def _public_label(value: str | None, vocabulary: Set[str]) -> dict[str, str | bool | None] | None:
    if value is None:
        return None
    reviewed = is_reviewed(value, vocabulary)
    return {"value": value if reviewed else None, "sha256": fingerprint(value), "redacted": not reviewed}


def project_metrics(rows: list[JsonObject], number: Number) -> JsonObject:
    vocab = _vocabulary()
    result = [
        {
            "observation_index": i,
            **{k: number(row[k]) for k in NUMERIC},
            **{k: _public_label(row[k], vocab) for k in TEXT},
            "request_identity_sha256": fingerprint(row["request_id"]) if row["request_id"] is not None else None,
            "group": {
                "workload_identity_sha256": fingerprint(row["group"]["workload_id"]) if row["group"]["workload_id"] is not None else None,
                "category": _public_label(row["group"]["category"], vocab),
                "error_category": _public_label(row["group"]["error_category"], vocab),
            },
            "limitations": [_public_label(v, vocab) for v in row["limitations"]],
            "source_comparison_eligible": row["comparison_eligible"],
            "public_comparison_authorized": False,
            "sampled_span_ns": number(row["sampled_end_ns"] - row["sampled_start_ns"])
            if row["sampled_start_ns"] is not None and row["sampled_end_ns"] is not None
            else None,
        }
        for i, row in enumerate(rows)
    ]
    return {
        "projection_version": "public-metrics.v1",
        "observation_count": len(result),
        "observations": result,
        "limitations": [
            "labels_outside_reviewed_vocabulary_are_redacted_with_hash",
            "hashes_are_linkable_not_anonymity_guarantees",
            "absolute_clock_values_and_raw_evidence_references_omitted",
            "source_eligibility_is_not_public_pair_comparison_authorization",
        ],
    }


def _require(condition: bool) -> None:
    if not condition:
        raise EvidenceError("public_metrics_inconsistent")


def _validate_label(value: JsonNode, vocab: Set[str]) -> None:
    if value is None:
        return
    _require(isinstance(value, dict) and set(value) == {"value", "sha256", "redacted"})
    _require(is_hex(value["sha256"]) and type(value["redacted"]) is bool)
    if value["redacted"]:
        _require(value["value"] is None)
    else:
        _require(isinstance(value["value"], str) and is_reviewed(value["value"], vocab))
        _require(value["sha256"] == fingerprint(value["value"]))


def validate_metrics(metrics: JsonObject) -> None:
    vocab = _vocabulary()
    _require(isinstance(metrics, dict) and metrics.get("projection_version") == "public-metrics.v1")
    rows = metrics.get("observations")
    _require(isinstance(rows, list) and type(metrics.get("observation_count")) is int and metrics["observation_count"] == len(rows))
    for i, row in enumerate(rows):
        _require(isinstance(row, dict) and set(row) == _ROW_KEYS)
        _require(type(row["observation_index"]) is int and row["observation_index"] == i)
        _require(all(row[k] is None or is_finite(row[k]) for k in (*NUMERIC, "sampled_span_ns")))
        _require(all(is_nonneg_int(row[k]) for k in ("sample_count", "excluded")))
        _require(all(row[k] is None or is_nonneg_int(row[k]) for k in ("numerator", "denominator", "sampled_span_ns")))
        _require(row["coverage_ratio"] is None or 0 <= row["coverage_ratio"] <= 1)
        for k in TEXT:
            _validate_label(row[k], vocab)
            if k != "missing_reason":
                _require(row[k] is not None)
        status = row["status"]["value"]
        _require(status in ("observed", "derived", "missing", "not_applicable"))
        missing = status in ("missing", "not_applicable")
        _require(missing == (row["value"] is None) and missing == (row["missing_reason"] is not None))
        _require(type(row["source_comparison_eligible"]) is bool and row["public_comparison_authorized"] is False)
        _require(not missing or not row["source_comparison_eligible"])
        _require(row["request_identity_sha256"] is None or is_hex(row["request_identity_sha256"]))
        group = row["group"]
        _require(isinstance(group, dict) and set(group) == {"workload_identity_sha256", "category", "error_category"})
        _require(group["workload_identity_sha256"] is None or is_hex(group["workload_identity_sha256"]))
        _validate_label(group["category"], vocab)
        _validate_label(group["error_category"], vocab)
        _require(isinstance(row["limitations"], list))
        for lim in row["limitations"]:
            _require(lim is not None)
            _validate_label(lim, vocab)
