"""Shared trial lifecycle stages, wall-clock profile, and duration driver."""

import asyncio
import time
from collections.abc import Callable
from dataclasses import dataclass

from inferyard.contracts.engine_profiles import observes_before_idle
from inferyard.errors import EvidenceError, PreflightError
from inferyard.evidence.journal import TrialJournal
from inferyard.evidence.token_budgets import probe_budget
from inferyard.runtime.service_observation import clean_observed, observation_manifest, observe_service


@dataclass(frozen=True)
class SingleProfile:
    store: TrialJournal
    kind: str
    secret: str | None
    started_at: float
    allowed_seconds: float
    review: Callable
    sleep: Callable = asyncio.sleep
    monotonic: Callable = time.monotonic


class TrialDeadline:
    def __init__(self, started_at, allowed_seconds, *, profile=None):
        self.started_at, self.allowed_seconds, self.profile = started_at, allowed_seconds, profile
        self.current = asyncio.current_task()
        self.prior_cancellations = self.current.cancelling()
        self.expired, self.execution = False, None
        self.reason = "single_wall_budget_exhausted" if profile else "trial_wall_budget_exhausted"

    def expire(self):
        self.expired = True
        if self.execution is not None:
            self.execution.cancellation_reason = self.reason

    def check(self):
        clock = self.profile.monotonic if self.profile else time.monotonic
        if clock() - self.started_at >= self.allowed_seconds:
            self.expire()
            raise asyncio.CancelledError

    async def wait(self):
        clock = self.profile.monotonic if self.profile else time.monotonic
        sleep = self.profile.sleep if self.profile else asyncio.sleep
        await sleep(max(0, self.allowed_seconds - (clock() - self.started_at)))
        if self.profile is None or self.current.cancelling() == self.prior_cancellations:
            self.expire()
            self.current.cancel()


@dataclass
class InitialIdle:
    pending: bool = False


async def run_duration(protocol, case_order, request, emit, *, clock=time.monotonic_ns):
    if protocol["kind"] != "duration" or not case_order:
        raise EvidenceError("duration_protocol_required")
    if len(set(case_order)) != len(case_order) or set(case_order) != set(protocol["case_ids"]):
        raise EvidenceError("duration_case_order_mismatch")
    start = clock()
    deadline = start + int(protocol["duration_seconds"] * 1e9)
    drain_deadline = deadline + int(protocol["drain_timeout_seconds"] * 1e9)
    if deadline <= start or drain_deadline <= deadline:
        raise EvidenceError("duration_below_clock_resolution")
    state = {
        "start_ns": start, "admission_deadline_ns": deadline,
        "drain_deadline_ns": drain_deadline, "request_limit": protocol["max_requests"],
    }
    emit("duration_started", state)
    completed, started, reason = 0, 0, "interrupted"
    try:
        while clock() < deadline:
            if started >= protocol["max_requests"]:
                reason = "request_limit_reached"
                break
            timeout = asyncio.timeout(max(0, drain_deadline - clock()) / 1e9)
            try:
                async with timeout:
                    result = await request(started, case_order[started % len(case_order)], deadline, drain_deadline)
            except TimeoutError:
                if not timeout.expired():
                    raise
                reason = "drain_deadline_exceeded"
                break
            if result is None:
                if clock() < deadline:
                    raise EvidenceError("duration_request_skipped_before_deadline")
                reason = "duration_elapsed"
                break
            started += 1
            completed += result["execution_state"] == "completed"
            if clock() > drain_deadline:
                reason = "drain_deadline_exceeded"
                break
        else:
            reason = "duration_elapsed"
    finally:
        emit("duration_closed", {
            "reason": reason, "returned_requests": started,
            "completed_requests": completed, "closed_ns": clock(),
        })
    return {
        **state, "reason": reason, "returned_requests": started,
        "completed_requests": completed,
        "window_completed": reason == "duration_elapsed" and clock() >= deadline,
    }


async def prepare_service(
    adapter, config, store, lock, *, recovery_confirm=None, recovery_note=None, single_kind=None, idle_state=None,
):
    pre_idle_props = None
    if observes_before_idle(config["engine"]["adapter"]):
        pre_idle_props = await adapter.verify_properties(config)
        store.observe("service_properties", pre_idle_props, stage="pre_idle")
        store.observe("engine_capabilities", adapter.capability_evidence, stage="pre_idle")
    recovery = lock.verify_manual_recovery(recovery_confirm, recovery_note, config["endpoint"]) if recovery_confirm else None
    old_state = lock.state
    if old_state and old_state.get("dirty") and not recovery and (
        (old_state.get("server_pid"), old_state.get("process_start_ticks"))
        != (config["endpoint"]["server_pid"], config["endpoint"]["process_start_ticks"])
    ):
        raise PreflightError("dirty_service_requires_bound_recovery")
    if idle_state is not None:
        idle_state.pending = True
    if not await observe_service(adapter, config["execution"]["idle_wait_seconds"], store):
        if not old_state or not old_state.get("dirty"):
            lock.dirty(store.run_id, config["endpoint"], "initial_idle_unknown", **({"kind": single_kind} if single_kind is not None else {}))
        raise PreflightError("initial_service_not_idle")
    recovery = clean_observed(lock, adapter, store, recovery=recovery) or recovery
    if idle_state is not None:
        idle_state.pending = False
    if recovery:
        store.observe("recovery", recovery, stage="post_idle")
    if pre_idle_props is None:
        store.observe("service_properties", await adapter.verify_properties(config), stage="post_idle")


async def probe_service(
    execution, adapter, config, store, budgets, identity, *, output_budget_tokens=None, check_budget=None
):
    for stream in (False, True):
        response = await execution.one("probe", config["execution"]["probe_prompt"], stream=stream)
        if response["execution_state"] != "completed":
            raise PreflightError("protocol_probe_failed")
        effective = await adapter.verify_effective(config, probe_budget(budgets)["input_tokens"], adapter.last_state)
        if output_budget_tokens is not None and store.strict_output:
            from inferyard.evidence.fixed_output import verify_probe

            effective["strict_output"] = verify_probe(effective, response, output_budget_tokens)
        store.observe("effective_parameters", effective, stage="stream" if stream else "ordinary")
        identity["effective_parameters"] = effective
        if check_budget is not None:
            check_budget()


async def warmup_and_baseline(execution, config, sampler, *, sleep=asyncio.sleep):
    del sleep
    for _ in range(config["execution"]["warmup_count"]):
        if (await execution.one("warmup", config["execution"]["warmup_prompt"]))["execution_state"] != "completed":
            raise PreflightError("warmup_failed")
    sampler.set_phase("baseline")


async def run_formal(execution, store, cases, *, duration_protocol=None, capacity_stop=None):
    if duration_protocol:
        by_id = {case["case_id"]: case for case in cases}

        async def request(index, cid, deadline, drain):
            del drain
            execution.cancellation_reason = "duration_window_interrupted"
            return await execution.one("formal", by_id[cid]["prompt"], index=index, admission_deadline_ns=deadline)

        def emit(kind, data):
            store.event(kind, "formal", None, data, monotonic_ns=data["start_ns" if kind == "duration_started" else "closed_ns"])

        window = await run_duration(duration_protocol, store.selected, request, emit)
        if not window["window_completed"]:
            raise PreflightError(window["reason"])
    else:
        for index, case in enumerate(cases):
            terminal = await execution.one("formal", case["prompt"], index=index)
            if capacity_stop == "first_failed_request" and terminal["execution_state"] == "failed":
                raise PreflightError("capacity_scan_failed_request")


def seal_stopped(store, adapter, reason):
    store.event("run_stopped", "finalizing", None, {"reason": reason})
    store.seal(extra) if (extra := observation_manifest(adapter)) else store.seal()
