"""Command-local batch state, duration-window cohorts, and shared trial count/rate summaries."""

from __future__ import annotations

import hashlib
import os
from collections import Counter
from collections.abc import Sequence
from statistics import median
from typing import TYPE_CHECKING

from inferyard.contracts.schemas_common import EXECUTION_STATES

if TYPE_CHECKING:
    from inferyard.contracts.json_digest import JSONRecord
from inferyard.contracts.validation import strict_json_loads, validate_document
from inferyard.errors import ContractError, EvidenceError, UnsupportedFormat
from inferyard.evidence.event_ledger import (
    PROJECTION_EVENTS, reduce_events, service_drain, validate_capacity_stop,
)
from inferyard.evidence.storage import require_core, local_file
from inferyard.evidence.lab import verify_lab
from inferyard.evidence.reference import require_current_sources
from inferyard.evidence.trial_evidence import TrialEvidence, cached_projection_evidence

STATES = EXECUTION_STATES
_FIELDS = ("case_id", "execution_state", "category", "quality_state", "score", "t_send_ns", "t_terminal_ns")


def rate(numerator, denominator, excluded=0, reason=None):
    reason = reason or ("zero_denominator" if denominator == 0 else None)
    return {"numerator": numerator, "denominator": denominator, "excluded": excluded, "value": numerator / denominator if reason is None else None, "reason": reason}


def _trial_counts(requests: list[JSONRecord]) -> tuple[JSONRecord, int]:
    raw = Counter(r["execution_state"] for r in requests)
    valid_states = ("completed", "failed")
    valid_executed = raw["completed"] + raw["failed"]
    counts: JSONRecord = {
        **{s: raw[s] for s in STATES},
        "planned": len(requests),
        "executed": len(requests) - raw["not_executed"],
        "valid_executed": valid_executed,
        "budget_exhausted": sum(1 for r in requests if r["execution_state"] in valid_states and r.get("budget_exhausted")),
        "budget_exhausted_completed": sum(1 for r in requests if r["execution_state"] == "completed" and r.get("budget_exhausted")),
        "budget_exhausted_other_diagnostic": sum(1 for r in requests if r["execution_state"] not in valid_states and r.get("budget_exhausted")),
    }
    return counts, valid_executed


def _scope_complete(
    stopped: str | None, valid_executed: int, total: int, limits: Sequence[str], window: JSONRecord | None
) -> bool:
    if stopped != "plan_finished" or valid_executed != total or any("truncated" in item for item in limits):
        return False
    if window is None:
        return True
    return bool(window["window_completed"] and window.get("probe_coverage_complete", False))


def _trial_complete(run: JSONRecord, requests: list[JSONRecord], scope_ok: bool, evidence_ok: bool) -> bool:
    if not (scope_ok and evidence_ok):
        return False
    quality_ready = all(r["quality_state"] in ("pass", "fail", "not_applicable") for r in requests)
    return bool(quality_ready and run["relation"] != "resume" and not run["diagnostic"] and run["kind"] == "run")


def trial_summary(
    run: JSONRecord, requests: list[JSONRecord], stopped: str | None,
    limits: Sequence[str], window: JSONRecord | None, duration: JSONRecord | None,
) -> JSONRecord:
    counts, valid_executed = _trial_counts(requests)
    scope_complete = _scope_complete(stopped, valid_executed, len(requests), limits, window)
    if window is not None:
        counts["planned"] = None
        counts["request_limit"] = None if duration is None else duration["max_requests"]
    evidence_complete = not any("truncated" in item or "manifest_missing" in item for item in limits)
    complete = _trial_complete(run, requests, scope_complete, evidence_complete)
    return {
        "stop_reason": stopped or "run_stop_record_missing", "counts": counts,
        "completeness": "complete" if complete else "incomplete",
        "scope_complete": scope_complete, "evidence_complete": evidence_complete,
        **({"duration": window} if window is not None else {}),
    }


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
            groups.append({
                "case_id": case, "started": len(cands), "completed_in_send_cohort": len(completed),
                "unfinished_or_invalid_timing": len(cands) - len(rows),
                "cross_boundary_completed": sum(r["t_terminal_ns"] > right for r in completed),
                "failed": sum(r["execution_state"] == "failed" for r in cands),
                "valid_executed": sum(r["execution_state"] in ("completed", "failed") for r in cands),
                "execution_states": dict(Counter(r["execution_state"] for r in cands)),
                "median_latency_ns": latency, "baseline_latency_ns": ref,
                "latency_drift_ratio": latency / ref - 1 if latency is not None and ref else None,
                "latency_difference_ns": latency - ref if latency is not None and ref is not None else None,
                "missing_reason": "insufficient_completed_per_case" if not enough else "initial_window_baseline_unavailable" if not ref else None,
            })
        windows.append({"index": index, "start_ns": left, "end_ns": right, "full_width": right - left == width, "cases": groups})
    return {
        "windows": windows, "independent_cases": len(case_order),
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
        **start, "admitted_requests": len(admissions), "window_completed": False,
        "reason": "window_close_missing", **summarize_windows(protocol, order, left, requests),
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
            not deadline <= data["closed_ns"] <= drain or data["returned_requests"] != len(admissions)
            or data["completed_requests"] != sum(r["execution_state"] == "completed" for r in requests)
            or any(r["execution_state"] not in ("completed", "failed") for r in requests)
        ):
            raise EvidenceError("duration_success_without_complete_window")
        result["window_completed"] = True
    return result


def _manifest(root, reads):
    if reads.manifest is None and "manifest.json" not in reads.errors:
        return ["manifest_missing_unsealed_run"]
    if "manifest.json" in reads.errors:
        raise reads.errors["manifest.json"]
    m = reads.manifest
    if type(m) is not dict or m.get("sealed") is not True or type(m.get("files")) is not dict:
        raise EvidenceError("invalid_manifest")
    for name, info in m["files"].items():
        if name == "manifest.json" or type(info) is not dict:
            raise EvidenceError("invalid_manifest_entry")
        path = local_file(root, name)
        if name not in ("summary.json", "report.html") and (not path.is_file() or path.stat().st_size != info.get("bytes")):
            raise EvidenceError("original_evidence_hash_mismatch")
    require_core(m, "manifest")
    try:
        validate_document("manifest", m)
    except ContractError as exc:
        raise EvidenceError("invalid_manifest") from exc
    if "requests.jsonl" in m["files"]:
        raise UnsupportedFormat("run.source", "requests.jsonl", ("events.jsonl",))
    return []


def _events(root, reads, retained, tails):
    digest, size, corrupt = hashlib.sha256(), 0, False
    try:
        with local_file(root, "events.jsonl").open("rb") as stream:
            for line in stream:
                digest.update(line)
                if not line.endswith(b"\n"):
                    tails.append(f"truncated_tail_at_byte:{size}")
                else:
                    try:
                        record = strict_json_loads(line.decode("utf-8"))
                        if type(record) is not dict:
                            raise ContractError("record", "invalid_jsonl_record")
                    except UnicodeError, ContractError:
                        corrupt = True
                    else:
                        if not corrupt:
                            if type(record.get("event_type")) is str and record["event_type"] in PROJECTION_EVENTS:
                                retained.append(record)
                            yield record
                size += len(line)
    except OSError as exc:
        raise EvidenceError("corrupt_jsonl_evidence") from exc
    reads.hashes["events.jsonl"], reads.sizes["events.jsonl"] = digest.hexdigest(), size
    if corrupt:
        info = (reads.manifest or {}).get("files", {}).get("events.jsonl")
        if info and (info["sha256"] != digest.hexdigest() or info["bytes"] != size):
            raise EvidenceError("original_evidence_hash_mismatch")
        raise EvidenceError("corrupt_jsonl_evidence")


def _memory_tail(root):
    try:
        with local_file(root, "memory.jsonl").open("rb") as stream:
            if stream.seek(0, os.SEEK_END):
                stream.seek(-1, os.SEEK_END)
                if stream.read(1) != b"\n":
                    return ["memory_truncated_tail"]
    except OSError as exc:
        raise EvidenceError("corrupt_jsonl_evidence") from exc
    return []


def _project_rows(requests):
    return [{k: row[k] for k in _FIELDS if k in row} for row in requests]


def read_run_projection(root):
    from inferyard.analysis.ledger import _inputs, preload_inputs, read_trial

    root = root.resolve()
    reads = cached_projection_evidence(root)
    preload_inputs(reads)
    limits = _manifest(root, reads)
    files = reads.manifest["files"] if reads.manifest is not None else {}
    require_current_sources(root, files)
    documents, limits, _, workload = _inputs(root, reads, limits)
    if documents["config"].get("definition") == "local-engine-config.v1":
        meta = {}
        data = read_trial(root, metadata=meta, _reads=reads._reads)
        return {**data, "identity": meta["identity"], "manifest_sealed": meta["manifest"] is not None, "service_drain": meta.get("service_drain")}
    if reads.errors:
        raise next(iter(reads.errors.values()))
    run, selection = documents["run"], documents["selection"]
    duration = workload["protocol"] if workload["protocol"]["kind"] == "duration" else None
    retained, tails = [], []
    requests, _, stopped = reduce_events(
        _events(root, reads, retained, tails), run, selection,
        {c["case_id"]: c for c in documents["bundle"]["cases"]}, duration=duration, _projection=True,
    )
    validate_capacity_stop(documents["plan"]["experiment"], requests, stopped)
    window = duration_summary(duration, selection["case_ids"], retained, requests) if duration else None
    summary = trial_summary(run, requests, stopped, limits + tails + _memory_tail(root), window, duration)
    _, obs = verify_lab(root, documents["config"], documents["bundle"], retained, reads=reads, _projection=True)
    return {
        **documents, "requests": _project_rows(requests), "summary": summary,
        "events_sha256": reads.hashes["events.jsonl"], "manifest_sealed": reads.manifest is not None,
        "service_drain": service_drain(retained, sealed="events.jsonl" in files, truncated=bool(tails), observation=obs),
    }


def read_unsealed_trial(root):
    """Project an unsealed or actively running trial without finalized seal observations."""
    from inferyard.analysis.ledger import _inputs, preload_inputs, validate_samples

    root = root.resolve()
    reads = TrialEvidence(root, projection=True)
    preload_inputs(reads)
    limits = _manifest(root, reads)
    require_current_sources(root, {})
    documents, limits, _, workload = _inputs(root, reads, limits)
    reads.check_input_errors()
    reads._observations.scan()
    reads._prepared.scan()
    if reads.errors:
        raise next(iter(reads.errors.values()))
    run, selection = documents["run"], documents["selection"]
    duration = workload["protocol"] if workload["protocol"]["kind"] == "duration" else None
    retained, tails = [], []
    events = _events(root, reads, retained, tails) if reads.exists("events.jsonl") else ()
    requests, clock, stopped = reduce_events(
        events, run, selection, {c["case_id"]: c for c in documents["bundle"]["cases"]}, duration=duration, _projection=True,
    )
    validate_capacity_stop(documents["plan"]["experiment"], requests, stopped)
    window = duration_summary(duration, selection["case_ids"], retained, requests) if duration else None
    mem_tails = []
    if reads.exists("memory.jsonl"):
        samples, mem_tails = reads.checked_jsonl("memory.jsonl")
        validate_samples(samples, run, clock)
    container_tails = [f"{name}:{tail}" for name, items in reads.container_tails.items() for tail in items]
    return {
        **documents, "requests": _project_rows(requests),
        "summary": trial_summary(run, requests, stopped, limits + tails + mem_tails + container_tails, window, duration),
    }
