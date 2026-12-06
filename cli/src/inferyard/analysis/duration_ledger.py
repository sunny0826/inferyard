"""Validate frozen duration windows and build send-time cohort summaries."""

from collections import Counter
from statistics import median

from inferyard.errors import EvidenceError


def summarize_windows(protocol, case_order, start_ns, requests):
    width, duration = int(protocol["window_seconds"] * 1e9), int(protocol["duration_seconds"] * 1e9)
    for bad, code in (
        (width <= 0 or duration <= 0 or not case_order, "invalid_duration_window"),
        (len(set(case_order)) != len(case_order), "duplicate_duration_probe"),
        (len({r["request_id"] for r in requests}) != len(requests), "duplicate_duration_attempt"),
        (any(r["case_id"] not in case_order for r in requests), "unknown_duration_probe"),
    ):
        if bad:
            raise EvidenceError(code)
    windows, baseline = [], {}
    for index, left in enumerate(range(start_ns, start_ns + duration, width)):
        right, groups = min(left + width, start_ns + duration), []
        for case in case_order:
            cands = [r for r in requests if r["case_id"] == case and r.get("t_send_ns") is not None and left <= r["t_send_ns"] < right]
            rows = [r for r in cands if r.get("t_terminal_ns") is not None and r["t_send_ns"] <= r["t_terminal_ns"]]
            completed = [r for r in rows if r["execution_state"] == "completed"]
            enough = len(completed) >= protocol["min_completed_per_case_per_window"]
            latency = median(r["t_terminal_ns"] - r["t_send_ns"] for r in completed) if enough else None
            if index == 0:
                baseline[case] = latency
            ref = baseline.get(case)
            groups.append(
                {
                    "case_id": case,
                    "started": len(cands),
                    "completed_in_send_cohort": len(completed),
                    "unfinished_or_invalid_timing": len(cands) - len(rows),
                    "cross_boundary_completed": sum(r["t_terminal_ns"] > right for r in completed),
                    "failed": sum(r["execution_state"] == "failed" for r in cands),
                    "valid_executed": sum(r["execution_state"] in ("completed", "failed") for r in cands),
                    "execution_states": dict(Counter(r["execution_state"] for r in cands)),
                    "median_latency_ns": latency,
                    "baseline_latency_ns": ref,
                    "latency_drift_ratio": latency / ref - 1 if latency is not None and ref else None,
                    "latency_difference_ns": latency - ref if latency is not None and ref is not None else None,
                    "missing_reason": "insufficient_completed_per_case" if not enough
                    else "initial_window_baseline_unavailable" if not ref else None,
                }
            )
        windows.append({"index": index, "start_ns": left, "end_ns": right, "full_width": right - left == width, "cases": groups})
    return {
        "windows": windows,
        "independent_cases": len(case_order),
        "limitations": [
            "repeated_probes_are_not_independent_cases",
            "send_time_cohorts_include_full_cross_window_latency",
            "observed_latency_drift_is_not_causal_throttling_evidence",
        ],
    }


def duration_summary(protocol, order, events, requests):
    starts = [e for e in events if e["event_type"] == "duration_started"]
    ends = [e for e in events if e["event_type"] == "duration_closed"]
    admissions = [e for e in events if e["event_type"] == "request_started" and e["phase"] == "formal"]
    if len(starts) > 1 or len(ends) > 1 or (ends and not starts) or (admissions and not starts):
        raise EvidenceError("invalid_duration_window_sequence")
    if not starts:
        return {"window_completed": False, "reason": "window_not_started", "windows": []}
    start = starts[0]["data"]
    left = start["start_ns"]
    deadline = left + int(protocol["duration_seconds"] * 1e9)
    drain = deadline + int(protocol["drain_timeout_seconds"] * 1e9)
    for bad, code in (
        (
            starts[0]["monotonic_ns"] != left or start["admission_deadline_ns"] != deadline
            or start["drain_deadline_ns"] != drain or start["request_limit"] != protocol["max_requests"],
            "duration_window_differs_from_protocol",
        ),
        (len(admissions) > protocol["max_requests"], "duration_request_limit_exceeded"),
        (any(e["seq"] <= starts[0]["seq"] or not left <= e["monotonic_ns"] < deadline for e in admissions), "duration_admission_outside_window"),
    ):
        if bad:
            raise EvidenceError(code)
    result = {
        **start,
        "admitted_requests": len(admissions),
        "window_completed": False,
        "reason": "window_close_missing",
        **summarize_windows(protocol, order, left, requests),
    }
    result["probe_coverage_complete"] = bool(result["windows"]) and all(
        c["median_latency_ns"] is not None for w in result["windows"] for c in w["cases"]
    )
    if not ends:
        return result
    end, data = ends[0], ends[0]["data"]
    if (
        end["seq"] <= starts[0]["seq"] or data["closed_ns"] != end["monotonic_ns"]
        or any(e["seq"] >= end["seq"] for e in admissions)
        or data["returned_requests"] > len(admissions)
        or data["completed_requests"] > data["returned_requests"]
    ):
        raise EvidenceError("invalid_duration_close")
    result.update(reason=data["reason"], closed_ns=data["closed_ns"])
    if data["reason"] == "duration_elapsed":
        keys = {e["request_id"] for e in admissions}
        if any(e["request_id"] in keys and e["seq"] >= end["seq"] for e in events):
            raise EvidenceError("duration_response_after_close")
        if (
            not deadline <= data["closed_ns"] <= drain
            or data["returned_requests"] != len(admissions)
            or data["completed_requests"] != sum(r["execution_state"] == "completed" for r in requests)
            or any(r["execution_state"] not in ("completed", "failed") for r in requests)
        ):
            raise EvidenceError("duration_success_without_complete_window")
        result["window_completed"] = True
    return result
