"""Batch-window throughput observations; one reduced series per metric group."""

from collections import Counter
from dataclasses import dataclass

from inferyard.analysis.observations import Observations
from inferyard.analysis.performance import request_timing
from inferyard.contracts.json_digest import is_nonneg_int

type JsonScalar = str | int | float | bool | None
type JsonNode = JsonScalar | list[JsonNode] | dict[str, JsonNode]
type JsonObject = dict[str, JsonNode]
type Window = tuple[float | None, str | None]

THROUGHPUT_LIMITS = ("throughput_comparison_gate_pending", "serial_trial_no_concurrency")


@dataclass(frozen=True)
class ThroughputInput:
    """Immutable trial context for the three batch-window rates."""

    run: JsonObject
    workload_id: str
    evidence: list[JsonObject]
    complete: bool
    thresholds: JsonObject | None


def _window(requests: list[JsonObject]) -> Window:
    sends = [r["t_send_ns"] for r in requests if type(r.get("t_send_ns")) is int]
    terms = [r["t_terminal_ns"] for r in requests if type(r.get("t_terminal_ns")) is int]
    if not sends:
        return None, "no_formal_requests"
    if not terms or max(terms) <= min(sends):
        return None, "terminal_window_unavailable"
    return (max(terms) - min(sends)) / 1e9, None


def _completion_tokens(row: JsonObject) -> int | None:
    count = row.get("completion_tokens")
    usage = row.get("token_source") == "endpoint.usage" and row.get("token_scope") == "completion_tokens"
    return count if usage and is_nonneg_int(count) else None


def _goodput_counts(completed: list[JsonObject], maximum_ms: float) -> tuple[int, Counter[str]]:
    accepted, indet = 0, Counter()
    for row in completed:
        state, latency = row.get("quality_state"), request_timing(row)["L03"]["value"]
        if state == "fail" or (latency is not None and latency > maximum_ms):
            continue
        if state == "pass" and latency is not None:
            accepted += 1
        else:
            indet["latency_missing" if state == "pass" else "quality_unscorable"] += 1
    return accepted, indet


def throughput_observations(inputs: ThroughputInput, requests: list[JsonObject]) -> list[JsonObject]:
    """Return N01/N02/N04 observations over the frozen trial window."""
    output = Observations(inputs.run, inputs.workload_id, inputs.evidence, complete=inputs.complete)
    seconds, win_reason = _window(requests)
    completed = [r for r in requests if r["execution_state"] == "completed"]
    sent = sum(type(r.get("t_send_ns")) is int for r in requests)

    output.add(
        "N01", "requests_per_second", len(completed) / seconds if seconds else None,
        count=sent, reason=win_reason, comparison=False, limits=THROUGHPUT_LIMITS,
    )

    counts = [_completion_tokens(r) for r in completed]
    missing_n = sum(c is None for c in counts)
    n04_reason = (
        win_reason if win_reason is not None
        else "output_token_counts_incomplete" if missing_n
        else "no_completed_requests" if not completed
        else None
    )
    output.add(
        "N04", "output_tokens_per_second",
        sum(c for c in counts if c is not None) / seconds if n04_reason is None else None,
        count=len(counts) - missing_n, excluded=missing_n, reason=n04_reason,
        source="endpoint.usage/completion_tokens_over_batch_window", comparison=False,
        limits=[*THROUGHPUT_LIMITS, *(["output_token_counts_incomplete"] if missing_n else [])],
    )

    accepted, indet = (
        _goodput_counts(completed, inputs.thresholds["e2e_latency_ms_max"])
        if inputs.thresholds is not None
        else (0, Counter())
    )
    n02_reason = (
        win_reason if win_reason is not None
        else "quality_not_applicable" if any(r.get("quality_state") == "not_applicable" for r in requests)
        else "thresholds_not_preregistered" if inputs.thresholds is None
        else "goodput_indeterminable" if indet
        else None
    )
    output.add(
        "N02", "goodput_per_second", accepted / seconds if n02_reason is None else None,
        count=sent, reason=n02_reason, comparison=False,
        limits=[*THROUGHPUT_LIMITS, *(f"missing:{k}:{c}" for k, c in sorted(indet.items()))],
    )
    return output.items
