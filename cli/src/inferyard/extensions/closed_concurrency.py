"""Separate closed-load protocol; the existing serial v1/v2 contract stays fixed."""

from __future__ import annotations

import asyncio
import os
import time
from collections import Counter, deque
from typing import TYPE_CHECKING

from inferyard.contracts.json_digest import is_nonneg_int
from inferyard.contracts.schemas_extensions import CLOSED_CONCURRENCY as SPEC
from inferyard.contracts.validation import validate_value
from inferyard.errors import ContractError, EvidenceError
from inferyard.platforms.external_cpu import read_boot_id
from inferyard.platforms.identity import process_start_ticks

if TYPE_CHECKING:
    from inferyard.contracts.json_digest import JSONRecord

_CAPACITY_INT_KEYS = (
    "begin_ns", "end_ns", "client_pid", "process_start_ticks",
    "process_cpu_ns", "event_loop_samples", "max_event_loop_lag_ns",
)
_STATES = ("completed", "failed", "cancelled", "invalid", "not_executed")


class ClientCapacity:
    """Conservative load-client capacity evidence over the complete closed cohort."""

    def __init__(self):
        self.begin, self.cpu_begin, self.lags, self.task = time.monotonic_ns(), time.process_time_ns(), [], None

    async def monitor(self):
        while True:
            expected = time.monotonic_ns() + 5_000_000
            await asyncio.sleep(0.005)
            self.lags.append(max(0, time.monotonic_ns() - expected))

    def start(self):
        self.task = asyncio.create_task(self.monitor())

    async def close(self) -> JSONRecord:
        if self.task is not None:
            self.task.cancel()
            await asyncio.gather(self.task, return_exceptions=True)
        return {
            "begin_ns": self.begin, "end_ns": time.monotonic_ns(), "client_pid": os.getpid(),
            "process_start_ticks": process_start_ticks(os.getpid()),
            "clock_id": read_boot_id() + ":CLOCK_MONOTONIC",
            "process_cpu_ns": time.process_time_ns() - self.cpu_begin,
            "event_loop_samples": len(self.lags),
            "max_event_loop_lag_ns": max(self.lags) if self.lags else None,
        }


def qualified(proof, window, spec):
    if (
        not proof or not window or not isinstance(proof.get("clock_id"), str) or not proof["clock_id"]
        or any(not is_nonneg_int(proof.get(k)) for k in _CAPACITY_INT_KEYS)
    ):
        return False
    span = proof["end_ns"] - proof["begin_ns"]
    return (
        span > 0 and proof["begin_ns"] <= window[0] <= window[1] <= proof["end_ns"]
        and proof["client_pid"] > 0 and proof["process_start_ticks"] > 0
        and proof["event_loop_samples"] >= 2
        and proof["process_cpu_ns"] / span <= spec["max_client_cpu_fraction"]
        and proof["max_event_loop_lag_ns"] <= spec["max_dispatch_delay_ns"]
    )


def validate_spec(spec):
    validate_value(spec, SPEC, "closed_concurrency")
    if len(set(spec["case_ids"])) != len(spec["case_ids"]):
        raise ContractError("closed_concurrency.case_ids", "duplicate case")
    if spec["concurrency"] > spec["server_slots"]:
        raise ContractError("closed_concurrency.concurrency", "exceeds frozen server slots")


def reduce_closed(spec, rows, *, evidence_kind="fixture", client_capacity=None):
    validate_spec(spec)
    if evidence_kind not in ("fixture", "live"):
        raise EvidenceError("invalid_extension_evidence_kind")
    if [r.get("case_id") for r in rows] != spec["case_ids"]:
        raise EvidenceError("closed_case_order_or_denominator_mismatch")
    events, windows, ids, delays, counts, good = [], [], set(), [], Counter(), 0
    for row in rows:
        state = row.get("state")
        if state not in _STATES:
            raise EvidenceError("closed_terminal_invalid")
        counts[state] += 1
        if state == "not_executed":
            if any(row.get(k) is not None for k in ("request_id", "slot_id", "send_ns", "end_ns")):
                raise EvidenceError("closed_unexecuted_has_request")
            continue
        req, start, end, slot = (row.get(k) for k in ("request_id", "send_ns", "end_ns", "slot_id"))
        if not isinstance(req, str) or not req or req in ids:
            raise EvidenceError("closed_request_identity_ambiguous")
        ids.add(req)
        if type(start) is not int or type(end) is not int or not 0 <= start < end or not is_nonneg_int(slot, maximum=spec["concurrency"] - 1):
            raise EvidenceError("closed_window_or_slot_invalid")
        delay = row.get("dispatch_delay_ns")
        if not is_nonneg_int(delay):
            raise EvidenceError("closed_dispatch_evidence_missing")
        delays.append(delay)
        if type(row.get("idle_confirmed")) is not bool or type(row.get("quality_pass")) not in (bool, type(None)):
            raise EvidenceError("closed_idle_or_quality_evidence_invalid")
        if state == "completed" and row.get("protocol_complete") is not True:
            raise EvidenceError("closed_completed_protocol_missing")
        drained_at = row.get("drain_end_ns")
        if type(drained_at) is not int or drained_at < end:
            raise EvidenceError("closed_drain_window_missing")
        events.extend(((start, 1, slot), (drained_at, -1, slot)))
        windows.append((start, drained_at))
        good += int(state == "completed" and end - start <= spec["latency_limit_ms"] * 1_000_000 and (not spec["require_quality"] or row["quality_pass"] is True))
    active, peak = set(), 0
    for _, change, slot in sorted(events):
        if change == 1:
            if slot in active:
                raise EvidenceError("closed_slot_overlap")
            active.add(slot)
            peak = max(peak, len(active))
        else:
            if slot not in active:
                raise EvidenceError("closed_terminal_without_active_slot")
            active.remove(slot)
    window = [min(a for a, _ in windows), max(b for _, b in windows)] if windows else None
    duration = (window[1] - window[0]) / 1e9 if window else None
    idle = all(r.get("idle_confirmed") is True for r in rows if r["state"] != "not_executed")
    client_ok = bool(delays) and max(delays) <= spec["max_dispatch_delay_ns"]
    complete = counts["not_executed"] == 0 and counts["invalid"] == 0 and idle
    capacity_ok = qualified(client_capacity, window, spec)
    return {
        "definition": spec["definition"],
        "evidence_kind": evidence_kind,
        "planned": len(rows),
        "counts": {s: counts[s] for s in _STATES},
        "observed_peak_inflight": peak,
        "window_seconds": duration,
        "N01_completed_requests_per_second": counts["completed"] / duration if duration else None,
        "N02_goodput_per_second": good / duration if duration else None,
        "goodput_numerator": good,
        "client_dispatch_qualified": client_ok,
        "client_capacity_qualified": capacity_ok,
        "drained": idle,
        "complete": complete,
        "hardware_qualified": evidence_kind == "live" and complete and client_ok and capacity_ok,
        "N03_token_ITL": None,
        "N03_missing_reason": "no_verified_per_token_events",
        "resource_window": window,
        "limitations": [
            "closed_finite_request_cohort",
            "shared_process_resources_not_attributed_to_overlapping_requests",
            "not_open_arrival_load",
        ],
    }


async def run_closed(spec, adapter, emit, *, stop=None, clock=time.monotonic_ns):
    """Adapter owns each slot/connection; cancellation must subsequently prove idle."""
    validate_spec(spec)
    stop = stop or asyncio.Event()
    queue = deque(enumerate(spec["case_ids"]))
    rows = [{"case_id": c, "state": "not_executed"} for c in spec["case_ids"]]
    slots = await adapter.slots()
    if len(slots) < spec["concurrency"] or any(s["is_processing"] for s in slots):
        raise EvidenceError("closed_verified_idle_slots_required")
    if [s.get("id") for s in slots[: spec["concurrency"]]] != list(range(spec["concurrency"])):
        raise EvidenceError("closed_slot_identity_invalid")

    async def worker(slot):
        available = clock()
        while queue and not stop.is_set():
            index, case = queue.popleft()
            start = clock()
            row = {
                "case_id": case, "request_id": f"closed-{index}", "slot_id": slot, "send_ns": start,
                "dispatch_delay_ns": max(0, start - available), "state": "invalid",
                "protocol_complete": False, "quality_pass": None, "idle_confirmed": False,
            }
            emit("request_started", row)
            task, cancel = asyncio.create_task(adapter.infer(case, slot)), asyncio.create_task(stop.wait())
            try:
                done, _ = await asyncio.wait([task, cancel], timeout=spec["timeout_seconds"], return_when=asyncio.FIRST_COMPLETED)
                if task in done:
                    row.update(task.result())
                    if row.get("state") != "completed":
                        stop.set()
                else:
                    row.update(state="cancelled" if stop.is_set() else "failed", error="cancelled" if stop.is_set() else "timeout")
                    stop.set()
            except asyncio.CancelledError:
                row.update(state="cancelled", error="caller_cancelled")
                stop.set()
            except Exception:
                row.update(state="failed", error="adapter_failure")
                stop.set()
            finally:
                task.cancel()
                cancel.cancel()
                try:
                    await asyncio.gather(task, cancel, return_exceptions=True)
                except asyncio.CancelledError:
                    pass
                row["end_ns"] = max(clock(), start + 1)
                try:
                    row["idle_confirmed"] = await adapter.wait_idle(slot, spec["drain_timeout_seconds"])
                except BaseException:
                    row["idle_confirmed"] = False
                if not row["idle_confirmed"]:
                    stop.set()
                row["drain_end_ns"] = max(clock(), row["end_ns"])
                rows[index] = row
                emit("request_finished", row)
                available = clock()

    tasks = [asyncio.create_task(worker(i)) for i in range(spec["concurrency"])]
    try:
        done, pending = await asyncio.wait(tasks, timeout=spec["max_wall_seconds"], return_when=asyncio.FIRST_EXCEPTION)
        first_exc = next((t.exception() for t in done if not t.cancelled() and t.exception() is not None), None)
        if pending:
            stop.set()
            await asyncio.gather(*pending, return_exceptions=True)
        first_exc = first_exc or next((t.exception() for t in tasks if t.done() and not t.cancelled() and t.exception() is not None), None)
        if first_exc is not None:
            raise first_exc
    finally:
        for t in tasks:
            if not t.done():
                t.cancel()
        await asyncio.gather(*tasks, return_exceptions=True)
    return rows
