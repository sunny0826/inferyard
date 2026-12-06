"""S01 latency drift, S02 idle RSS, N03 placeholders, and pooled L05 block intervals."""

from collections import Counter

from inferyard.analysis.observations import Observations
from inferyard.analysis.performance import distribution, request_timing

type JsonScalar = str | int | float | bool | None
type JsonNode = JsonScalar | list[JsonNode] | dict[str, JsonNode]
type JsonObject = dict[str, JsonNode]

IDLE_SOURCE = "/proc/<pid>/status:VmRSS:cycle_confirmed_idle"
IDLE_MACOS_SOURCE = "psutil:Process.memory_info:rss:cycle_confirmed_idle"
N03_LIMITS = ("throughput_comparison_gate_pending",)
_S01_LIMITS = [
    "send_time_cohort_full_terminal_latency",
    "paired_by_case_not_pooled_composition",
    "window_interval_is_send_cohort_not_terminal_cutoff",
    "drift_is_not_causal_throttling_evidence",
]
_S02_LIMITS = [
    "same_probe_cycle_confirmed_idle",
    "not_evidence_of_memory_leak",
    "cache_and_retained_pools_not_excluded",
]


def latency_drift_observations(run, workload_id, duration, cases, evidence, *, complete):
    output = Observations(run, workload_id, evidence, complete=complete)
    closed, windows = duration.get("closed_ns"), duration.get("windows", [])
    baseline_obs = bool(windows and closed is not None and closed >= windows[0]["end_ns"])
    for window in windows:
        observed = closed is not None and closed >= window["end_ns"]
        for group in window["cases"]:
            cid = group["case_id"]
            cat = cases[cid]["category"]
            src = f"events.jsonl:case={cid}:window={window['index']}"
            enough = group["median_latency_ns"] is not None
            for stat, key, unit, div in (
                ("median_latency", "median_latency_ns", "ms", 1e6),
                ("median_difference_from_first_window", "latency_difference_ns", "ms", 1e6),
                ("relative_change_from_first_window", "latency_drift_ratio", "ratio", 1),
            ):
                value, reason = group[key], group["missing_reason"]
                if not observed or (stat != "median_latency" and not baseline_obs):
                    value, reason = None, "window_observation_incomplete"
                output.add(
                    "S01", stat, value / div if value is not None else None,
                    category=cat, source=src, count=group["completed_in_send_cohort"],
                    excluded=group["started"] - group["completed_in_send_cohort"],
                    unit=unit, reason=reason, comparison=False,
                    interval=(window["start_ns"], window["end_ns"]) if observed and enough else None,
                    limits=_S01_LIMITS,
                )
            valid = group["valid_executed"]
            output.add(
                "S01", "cohort_failure_rate", group["failed"] / valid if valid and observed else None,
                category=cat, unit="ratio", source=src, count=valid,
                numerator=group["failed"] if observed else None,
                denominator=valid if observed else None,
                excluded=group["started"] - valid,
                reason="window_observation_incomplete" if not observed else "zero_denominator",
                comparison=False, limits=["failure_denominator_completed_plus_failed"],
            )
    return output.items


def idle_rss_observations(run, workload, order, requests, samples, events, config, evidence, *, complete):
    output = Observations(run, workload, evidence, complete=complete)
    points, baseline, baseline_source = [], None, None
    for index in range(len(order) - 1, len(requests), len(order)):
        row = requests[index]
        cands = [s for s in samples if s["source"] in (IDLE_SOURCE, IDLE_MACOS_SOURCE) and s["request_id"] == row["request_id"]]
        value, reason, interval = None, "idle_cycle_sample_missing", None
        source = cands[0]["source"] if len(cands) == 1 else baseline_source or "cycle_confirmed_idle:source_unavailable"
        if len(cands) == 1:
            s = cands[0]
            idle = any(
                e["event_type"] == "idle_observed" and e["request_id"] == row["request_id"]
                and e["phase"] == "residual" and e["data"]["state"] == "idle"
                and e["monotonic_ns"] <= s["read_started_ns"]
                for e in events
            )
            if (
                idle and s["phase"] == "residual" and s["metric_name"] == "service_rss"
                and s["clock_id"] == row["clock_id"]
                and all(s[k] == config["endpoint"][k] for k in ("server_pid", "process_start_ticks"))
            ):
                value, reason = s["value"], s["missing_reason"]
                interval = (s["read_started_ns"], s["read_finished_ns"])
            else:
                reason = "idle_cycle_identity_or_idle_unverified"
        elif cands:
            reason = "duplicate_idle_cycle_samples"
        cycle = index // len(order)
        if cycle == 0:
            baseline = value
        if baseline_source is None and len(cands) == 1:
            baseline_source = source
        if baseline_source is not None and source != baseline_source:
            value, reason = None, "idle_cycle_source_changed"
        points.append({"cycle_index": cycle, "request_id": row["request_id"], "rss_bytes": value, "missing_reason": reason})
        for stat, measurement, missing in (
            ("observed_idle_rss", value, reason),
            (
                "difference_from_first_cycle",
                value - baseline if value is not None and baseline is not None else None,
                reason or ("first_cycle_baseline_missing" if baseline is None else None),
            ),
        ):
            output.add(
                "S02", stat, measurement, request=row["request_id"], source=source, unit="bytes",
                count=int(value is not None), reason=missing, interval=interval,
                comparison=False, limits=_S02_LIMITS,
            )
    if not points:
        output.add("S02", "observed_idle_rss", None, reason="no_complete_probe_cycle", comparison=False)
    return {"points": points, "first_cycle_rss_bytes": baseline}, output.items


def _pooled_reason(reasons: list[str | None], completed_count: int, interval_count: int) -> str | None:
    if interval_count:
        return None
    if not completed_count:
        return "no_completed_requests"
    captured = [r for r in reasons if r != "evidence_missing"]
    if not captured:
        return "arrival_capture_missing"
    return "not_streaming" if all(r == "not_streaming" for r in captured) else "insufficient_blocks"


def inter_token_observations(
    run: JsonObject, workload_id: str, requests: list[JsonObject], evidence: list[JsonObject], *, complete: bool
) -> list[JsonObject]:
    """Return N03 placeholders and the pooled L05 block-interval distribution."""
    output = Observations(run, workload_id, evidence, complete=complete)
    timing = [(r, request_timing(r)) for r in requests if r["execution_state"] == "completed"]
    for row, _ in timing:
        output.add("N03", "token_itl", None, request=row["request_id"], reason="no_token_level_event_source", comparison=False, limits=N03_LIMITS)
    output.add("N03", "service_queue_delay", None, reason="no_server_side_queue_events", comparison=False, limits=N03_LIMITS)
    reasons = [m["L05"]["reason"] for _, m in timing]
    intervals = [v for _, m in timing for v in m["L05"]["intervals"]]
    stats = distribution(intervals)
    reason = _pooled_reason(reasons, len(timing), len(intervals))
    missing = Counter("arrival_capture_missing" if r == "evidence_missing" else r for r in reasons if r is not None)
    failed = sum(r["execution_state"] == "failed" for r in requests)
    limits = [
        "sample_unit_is_block_interval_not_request",
        "not_token_itl",
        *(["arrival_timestamps_batched"] if any(v == 0 for v in intervals) else []),
        *([f"missing:failed:{failed}"] if failed else []),
        *(f"missing:{k}:{c}" for k, c in sorted(missing.items())),
    ]
    for stat in ("min", "p50", "p95", "max"):
        miss = "insufficient_samples" if reason is None and stat == "p95" and len(intervals) < 20 else reason
        output.add(
            "L05", f"pooled_{stat}", stats[stat] if intervals else None,
            count=len(intervals), excluded=0, reason=miss, source="decoded_delta_arrivals",
            limits=[*limits, *(["exploratory_p95"] if stat == "p95" and stats["p95_exploratory"] else [])],
        )
    return output.items
