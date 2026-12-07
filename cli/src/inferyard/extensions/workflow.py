"""CLI freeze/run/replay for versioned extensions; live use is never implicit."""

from __future__ import annotations

import asyncio
from collections.abc import Callable
from dataclasses import dataclass
import multiprocessing as mp
import os
import shutil
import time
from copy import deepcopy
from pathlib import Path
from typing import TYPE_CHECKING

from inferyard.analysis.environment import fields as _env_fields
from inferyard.contracts.json_digest import digest

if TYPE_CHECKING:
    from inferyard.config.loader import LoadedConfig
    from inferyard.contracts.json_digest import JSONRecord, JSONRows
    from inferyard.platforms.telemetry import Sampler
from inferyard.contracts.redaction import Redactor
from inferyard.contracts.validation import json_bytes
from inferyard.errors import EvidenceError, PreflightError
from inferyard.evidence.storage import atomic_bytes, read_json, read_jsonl, sha256_file
from inferyard.extensions.closed_concurrency import ClientCapacity, run_closed, validate_spec as validate_closed
from inferyard.extensions.extension_evidence import ExtensionJournal, reduce_packet
from inferyard.extensions.extension_transport import ExtensionTransport
from inferyard.extensions.native_tools import run_tool_case, score_tool_case, validate_spec as validate_tools
from inferyard.extensions.total_control_runtime import execute_total, read_trial_plan
from inferyard.extensions.total_observer_control import validate_spec as validate_total
from inferyard.platforms.external_cpu import read_boot_id
from inferyard.platforms.identity import check_resources, environment_snapshot, process_start_ticks, static_preflight
from inferyard.platforms.platform_io import open_nofollow
from inferyard.platforms.resources import ResourceSampler
from inferyard.provenance import tool_source_hash
from inferyard.runtime.lock import HostLock
from inferyard.runtime.safety import SafetyGuard

POLICY = {"interval_seconds": 0.5, "max_external_cpu_percent": 20, "check_environment": True}


def _capture(path, config, policy, shutdown, unsafe, ready):
    guard = SafetyGuard(policy, config, environment_snapshot)
    with os.fdopen(open_nofollow(path, os.O_WRONLY | os.O_CREAT | os.O_EXCL), "wb") as stream:
        final = False
        while True:
            started, safe, reason = time.monotonic_ns(), True, None
            try:
                guard.check(periodic=True)
                if "output" in config:
                    env = (guard.last or {}).get("environment", {}) or {}
                    anc = Path(config["output"]["root"])
                    while not anc.exists():
                        anc = anc.parent
                    check_resources(config, env.get("mem_available_bytes"), shutil.disk_usage(anc).free)
            except PreflightError as exc:
                safe, reason = False, str(exc)
            except Exception:
                safe, reason = False, "independent_guard_source_unavailable"
            env = (guard.last or {}).get("environment", {}) or {}
            keys = _env_fields([env]) if env.get("platform") == "Darwin" else ("platform", "kernel", "cpu_model", "ac_online", "governor", "epp")
            row = {
                "monotonic_ns": started, "safe": safe, "reason": reason,
                "environment_identity": {k: env.get(k) for k in keys},
                "observation": guard.last, "read_finished_ns": time.monotonic_ns(),
            }
            stream.write(json_bytes(row))
            stream.flush()
            os.fsync(stream.fileno())
            if not safe:
                unsafe.set()
            ready.set()
            if final:
                break
            final = shutdown.wait(policy["interval_seconds"])
            if final and (rem := policy["interval_seconds"] - (time.monotonic_ns() - started) / 1e9) > 0:
                time.sleep(rem)


class IndependentGuard:
    def __init__(self, path, config, *, policy=None):
        self.path, self.config, self.policy = Path(path), config, dict(policy or POLICY)
        self.clock_id = read_boot_id() + ":CLOCK_MONOTONIC"
        ctx = mp.get_context("spawn")
        self.shutdown, self.unsafe, self.ready = (ctx.Event() for _ in range(3))
        self.process = ctx.Process(target=_capture, args=(str(self.path), config, self.policy, self.shutdown, self.unsafe, self.ready))

    def start(self):
        self.process.start()
        if not self.ready.wait(5) or not self.process.is_alive():
            self.close()
            raise EvidenceError("independent_guard_did_not_start")
        self.start_ticks = process_start_ticks(self.process.pid)
        return self

    def stopped(self):
        return self.unsafe.is_set() or not self.process.is_alive()

    def close(self):
        if self.process.pid is None:
            return
        self.shutdown.set()
        self.process.join(5)
        if self.process.is_alive():
            self.process.terminate()
            self.process.join(5)
            if self.process.is_alive():
                self.process.kill()
                self.process.join(2)
            raise EvidenceError("independent_guard_did_not_stop_cleanly")

    def evidence(self):
        rows, limitations = read_jsonl(self.path)
        if limitations or self.process.exitcode != 0:
            raise EvidenceError("independent_guard_evidence_incomplete")
        return {
            "pid": self.process.pid, "process_start_ticks": self.start_ticks, "clock_id": self.clock_id,
            "policy_sha256": digest(self.policy), "policy": self.policy, "samples": rows,
        }

VALIDATORS = {
    "closed_concurrency.v1": validate_closed, "native_tools.v1": validate_tools,
    "total_observer_control.v1": validate_total, "total_observer_control.v2": validate_total,
}


async def guarded(coroutine, stopped):
    task, cancel = asyncio.create_task(coroutine), asyncio.create_task(stopped.wait())
    try:
        done, _ = await asyncio.wait((task, cancel), return_when=asyncio.FIRST_COMPLETED)
        if cancel in done and stopped.is_set():
            raise asyncio.CancelledError()
        return task.result()
    finally:
        task.cancel()
        cancel.cancel()
        await asyncio.gather(task, cancel, return_exceptions=True)


def prepare_live_redactor(config, values, *, require_secret=True):
    name = config["endpoint"].get("api_key_env")
    secret = os.environ.get(name) if name else None
    if (require_secret or name) and not secret:
        raise EvidenceError("extension_credential_reference_unavailable")
    redactor = Redactor([secret] if secret else [])
    if any(redactor.clean(v) != v for v in values):
        raise EvidenceError("extension_sensitive_frozen_input")
    return secret, redactor


def write_live_snapshots(store, source_identity, plan, config, bundle, identity, extra=()):
    for name, val in (
        ("run.json", {"kind": "extension_packet.v2", "origin": "live_driver", "evidence_kind": "live", "tool_source_sha256": source_identity}),
        ("plan.json", plan),
        ("config.frozen.json", config),
        ("bundle.json", bundle),
        ("identity.json", identity),
        *extra,
    ):
        store.snapshot(name, val)


async def cancel_task(task):
    if task is not None:
        task.cancel()
        await asyncio.gather(task, return_exceptions=True)


def finalize_live_packet(store, lock, packet):
    summary = reduce_packet(packet)
    store.snapshot("packet.json", packet)
    store.snapshot("summary.json", summary)
    store.snapshot(
        "child-evidence.json",
        [{"path": str(p.parent.relative_to(store.path)), "manifest_sha256": sha256_file(p)} for p in sorted(store.path.glob("observer-arms/*/manifest.json"))],
    )
    store.seal()
    lock.clean()
    return store.path, summary


def write_stop_snapshot(store, drained, extra=None):
    store.snapshot(
        "stop.json",
        {"completed": False, "drain_confirmed": drained, "raw_events_preserved": True, "automatic_retries": 0, **(extra or {})},
    )
    store.seal()


def _validate_spec(spec):
    validator = VALIDATORS.get(spec.get("definition"))
    if validator is None:
        raise EvidenceError("extension_definition_not_supported")
    validator(spec)
    if spec["definition"] == "native_tools.v1" and spec["track"] != "capability_diagnostic":
        raise EvidenceError("formal_tool_scenarios_require_separate_reviewed_bundle")


def freeze(spec, loaded, out):
    source_identity = tool_source_hash()
    config, bundle, spec = loaded.config.to_dict(), loaded.bundle.to_dict(), deepcopy(spec)
    if spec.get("definition") in ("total_observer_control.v1", "total_observer_control.v2"):
        spec.update(tool_source_sha256=source_identity, config_sha256=digest(config), bundle_sha256=digest(bundle), guardian_policy_sha256=digest(POLICY))
    _validate_spec(spec)
    if spec["definition"] == "total_observer_control.v2":
        read_trial_plan(spec, config, bundle, digest)
    if spec["definition"] != "native_tools.v1" and not set(spec["case_ids"]) <= {c["case_id"] for c in bundle["cases"]}:
        raise EvidenceError("extension_case_absent_from_reviewed_bundle")
    plan = {
        "kind": "extension_plan.v1", "spec": spec,
        "config_sha256": digest(config), "bundle_sha256": digest(bundle), "tool_source_sha256": source_identity,
    }
    plan["plan_sha256"] = digest(plan)
    out.mkdir(parents=True, exist_ok=False)
    atomic_bytes(out / "plan.json", json_bytes(plan))
    return plan


def read_plan(path, loaded, *, source_identity=None):
    del source_identity
    plan = read_json(path)
    if plan.get("kind") != "extension_plan.v1" or plan.get("plan_sha256") != digest({k: v for k, v in plan.items() if k != "plan_sha256"}):
        raise EvidenceError("extension_plan_hash_mismatch")
    if plan.get("config_sha256") != digest(loaded.config.to_dict()) or plan.get("bundle_sha256") != digest(loaded.bundle.to_dict()):
        raise EvidenceError("extension_frozen_input_or_source_mismatch")
    _validate_spec(plan["spec"])
    return plan


@dataclass
class _LiveSession:
    store: ExtensionJournal
    lock: HostLock
    stopped: asyncio.Event
    adapter: ExtensionTransport | None = None
    guard: IndependentGuard | None = None
    guard_task: asyncio.Task[None] | None = None
    resource_task: asyncio.Task[None] | None = None
    resource_sampler: Sampler | None = None
    capacity: ClientCapacity | None = None
    unknown: bool = True


class _GuardedTotalAdapter:
    def __init__(self, adapter: ExtensionTransport, stopped: asyncio.Event) -> None:
        self._adapter = adapter
        self._stopped = stopped

    @property
    def record(self) -> Callable[[str, JSONRecord], None]:
        return self._adapter.record

    @record.setter
    def record(self, value: Callable[[str, JSONRecord], None]) -> None:
        self._adapter.record = value

    async def infer(self, case: str, slot: int) -> JSONRecord:
        return await guarded(self._adapter.infer(case, slot), self._stopped)

    async def wait_idle(self, slot: int, timeout: float) -> bool:
        return await self._adapter.wait_idle(slot, timeout)


async def _run_closed_mode(
    session: _LiveSession, spec: JSONRecord, config: JSONRecord, emit: Callable[[str, JSONRecord], None]
) -> tuple[JSONRows, JSONRecord]:
    assert session.adapter is not None
    sampler = ResourceSampler(session.store, config)
    sampler.set_phase("formal", None)
    session.resource_sampler = sampler

    async def resources() -> None:
        try:
            await sampler.run()
        except Exception:
            session.stopped.set()
            raise

    session.resource_task = asyncio.create_task(resources())
    capacity = ClientCapacity()
    session.capacity = capacity
    capacity.start()
    try:
        rows = await run_closed(spec, session.adapter, emit, stop=session.stopped)
    finally:
        capacity_proof = await capacity.close()
        session.capacity = None
    return rows, capacity_proof


async def _run_tools_mode(
    session: _LiveSession, spec: JSONRecord, emit: Callable[[str, JSONRecord], None]
) -> JSONRows:
    assert session.adapter is not None
    adapter = session.adapter
    rows: JSONRows = []
    for case in spec["cases"]:
        if session.stopped.is_set():
            row: JSONRecord = {
                "case_id": case["case_id"], "state": "not_executed", "error": "guardian_stopped",
                "replies": [], "executions": [],
            }
            row["checks"] = score_tool_case(case, row)
        else:
            async def chat(messages: JSONRows, tools: JSONRows) -> JSONRecord:
                return await guarded(adapter.completion(messages, tools=tools, stream=True), session.stopped)

            row = await run_tool_case(spec, case, chat, emit)
            if not await adapter.wait_idle(0, 5) or row["state"] == "cancelled":
                session.stopped.set()
        rows.append(row)
    return rows


async def _finish_live_resources(session: _LiveSession) -> None:
    if session.resource_task is None:
        return
    if session.resource_sampler is not None:
        session.resource_sampler.stopped = True
    session.resource_task.cancel()
    if isinstance((await asyncio.gather(session.resource_task, return_exceptions=True))[0], Exception):
        session.stopped.set()


async def _cleanup_live(session: _LiveSession) -> None:
    if session.capacity is not None:
        await session.capacity.close()
    if session.resource_task is not None:
        if session.resource_sampler is not None:
            session.resource_sampler.stopped = True
        await cancel_task(session.resource_task)
    await cancel_task(session.guard_task)
    if session.guard is not None and session.guard.process.is_alive():
        session.guard.close()
    if session.adapter is not None:
        if not session.store.sealed:
            try:
                session.unknown = not all(
                    [await session.adapter.wait_idle(i, 5) for i in range(session.adapter.concurrency)]
                )
            except (PreflightError, EvidenceError, OSError, TimeoutError, LookupError, ValueError):
                session.unknown = True
        await session.adapter.close()
    if not session.store.sealed:
        write_stop_snapshot(session.store, not session.unknown)
        if not session.unknown:
            session.lock.clean()
    session.store.close()


async def _start_live_guard(session: _LiveSession, config: JSONRecord) -> IndependentGuard:
    guard = IndependentGuard(session.store.path / "guardian.jsonl", config).start()
    session.guard = guard

    async def watch_guard() -> None:
        while not guard.stopped():
            await asyncio.sleep(0.02)
        session.stopped.set()

    session.guard_task = asyncio.create_task(watch_guard())
    if guard.stopped():
        raise EvidenceError("extension_independent_guard_stopped")
    return guard


async def _execute_live_mode(
    session: _LiveSession, spec: JSONRecord, config: JSONRecord, bundle: JSONRecord,
    emit: Callable[[str, JSONRecord], None],
) -> tuple[JSONRows, JSONRecord | None]:
    definition = spec["definition"]
    if definition == "closed_concurrency.v1":
        return await _run_closed_mode(session, spec, config, emit)
    if definition == "native_tools.v1":
        return await _run_tools_mode(session, spec, emit), None
    assert session.adapter is not None and session.guard is not None
    guarded_adapter = _GuardedTotalAdapter(session.adapter, session.stopped)
    rows = await execute_total(
        spec, guarded_adapter, session.store.path, config, bundle, session.guard,
        lambda arms: emit("control_checkpoint", {"arms": arms}),
    )
    return rows, None


async def live(plan: JSONRecord, loaded: LoadedConfig, out: Path) -> JSONRecord:
    source_identity = tool_source_hash()
    if os.name == "nt":
        raise PreflightError("windows_phase2_live_not_supported")
    spec, config, bundle = plan["spec"], loaded.config.to_dict(), loaded.bundle.to_dict()
    if spec["definition"] == "total_observer_control.v2":
        from inferyard.extensions.complete_control_workflow import live_complete

        return await live_complete(plan, loaded, out, source_identity=source_identity)
    secret, redactor = prepare_live_redactor(config, (plan, config, bundle), require_secret=True)
    with HostLock() as lock:
        if lock.state and lock.state.get("dirty"):
            raise EvidenceError("extension_host_dirty_requires_existing_recovery_flow")
        identity, _ = static_preflight(config)
        store = ExtensionJournal(out, redactor)
        session = _LiveSession(store=store, lock=lock, stopped=asyncio.Event())

        def emit(kind: str, data: JSONRecord) -> None:
            store.event(kind, "formal", data.get("request_id"), data)

        try:
            write_live_snapshots(store, source_identity, plan, config, bundle, identity)
            concurrency = int(spec.get("server_slots", 1))
            adapter = ExtensionTransport(
                config, bundle["cases"], answer_policy=bundle["answer_policy"],
                secret=secret, concurrency=concurrency, emit=emit,
            )
            session.adapter = adapter
            await adapter.verify(tools=spec["definition"] == "native_tools.v1")
            guard = await _start_live_guard(session, config)
            lock.dirty(store.run_id, config["endpoint"], "extension", kind="extension")
            await guarded(adapter.probe_cancellation(), session.stopped)
            rows, capacity_proof = await _execute_live_mode(session, spec, config, bundle, emit)
            session.unknown = not all([await adapter.wait_idle(i, 5) for i in range(concurrency)])
            await cancel_task(session.guard_task)
            guard.close()
            if guard.unsafe.is_set() or guard.process.exitcode != 0:
                session.stopped.set()
            await _finish_live_resources(session)
            definition = spec["definition"]
            packet: JSONRecord = {
                "spec": spec, "rows": rows, "evidence_kind": "live",
                **({"client_capacity": capacity_proof} if capacity_proof is not None else {}),
                **({"guard": guard.evidence()} if definition == "total_observer_control.v1" else {}),
            }
            if session.stopped.is_set() or session.unknown:
                raise EvidenceError("extension_safety_stop_or_drain_incomplete")
            return finalize_live_packet(store, lock, packet)
        finally:
            await _cleanup_live(session)
