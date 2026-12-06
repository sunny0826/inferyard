"""CLI freeze/run/replay for versioned extensions; live use is never implicit."""

import asyncio
import os
from copy import deepcopy

from inferyard.contracts.json_digest import digest
from inferyard.contracts.redaction import Redactor
from inferyard.contracts.validation import json_bytes
from inferyard.errors import EvidenceError, PreflightError
from inferyard.evidence.storage import atomic_bytes, read_json, sha256_file
from inferyard.extensions.closed_concurrency import ClientCapacity, run_closed, validate_spec as validate_closed
from inferyard.extensions.extension_evidence import ExtensionJournal, reduce_packet
from inferyard.extensions.extension_transport import ExtensionTransport
from inferyard.extensions.independent_guard import POLICY, IndependentGuard
from inferyard.extensions.native_tools import run_tool_case, score_tool_case, validate_spec as validate_tools
from inferyard.extensions.total_control_runtime import execute_total, read_trial_plan
from inferyard.extensions.total_observer_control import validate_spec as validate_total
from inferyard.platforms.identity import static_preflight
from inferyard.platforms.resources import ResourceSampler
from inferyard.provenance import tool_source_hash
from inferyard.runtime.lock import HostLock

VALIDATORS = {
    "closed_concurrency.v1": validate_closed,
    "native_tools.v1": validate_tools,
    "total_observer_control.v1": validate_total,
    "total_observer_control.v2": validate_total,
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


async def live(plan, loaded, out):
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
        adapter = guard = guard_task = resource_task = resource_sampler = capacity = None
        stopped, unknown = asyncio.Event(), True

        def emit(kind, data):
            store.event(kind, "formal", data.get("request_id"), data)

        try:
            write_live_snapshots(store, source_identity, plan, config, bundle, identity)
            concurrency = spec.get("server_slots", 1)
            adapter = ExtensionTransport(config, bundle["cases"], answer_policy=bundle["answer_policy"], secret=secret, concurrency=concurrency, emit=emit)
            await adapter.verify(tools=spec["definition"] == "native_tools.v1")
            guard = IndependentGuard(store.path / "guardian.jsonl", config).start()

            async def watch_guard():
                while not guard.stopped():
                    await asyncio.sleep(0.02)
                stopped.set()

            guard_task = asyncio.create_task(watch_guard())
            if guard.stopped():
                raise EvidenceError("extension_independent_guard_stopped")
            lock.dirty(store.run_id, config["endpoint"], "extension", kind="extension")
            await guarded(adapter.probe_cancellation(), stopped)
            definition = spec["definition"]
            if definition == "closed_concurrency.v1":
                resource_sampler = ResourceSampler(store, config)
                resource_sampler.set_phase("formal", None)

                async def resources():
                    try:
                        await resource_sampler.run()
                    except Exception:
                        stopped.set()
                        raise

                resource_task = asyncio.create_task(resources())
                capacity = ClientCapacity()
                capacity.start()
                try:
                    rows = await run_closed(spec, adapter, emit, stop=stopped)
                finally:
                    capacity_proof = await capacity.close()
                    capacity = None
            elif definition == "native_tools.v1":
                rows = []
                for case in spec["cases"]:
                    if stopped.is_set():
                        row = {"case_id": case["case_id"], "state": "not_executed", "error": "guardian_stopped", "replies": [], "executions": []}
                        row["checks"] = score_tool_case(case, row)
                    else:

                        async def chat(messages, tools):
                            return await guarded(adapter.completion(messages, tools=tools, stream=True), stopped)

                        row = await run_tool_case(spec, case, chat, emit)
                        if not await adapter.wait_idle(0, 5) or row["state"] == "cancelled":
                            stopped.set()
                    rows.append(row)
            else:

                class GuardedAdapter:
                    def __getattr__(self, name):
                        return getattr(adapter, name)

                    @property
                    def record(self):
                        return adapter.record

                    @record.setter
                    def record(self, value):
                        adapter.record = value

                    async def infer(self, case, slot):
                        return await guarded(adapter.infer(case, slot), stopped)

                rows = await execute_total(spec, GuardedAdapter(), store.path, config, bundle, guard, lambda arms: emit("control_checkpoint", {"arms": arms}))
            unknown = not all([await adapter.wait_idle(i, 5) for i in range(concurrency)])
            await cancel_task(guard_task)
            guard.close()
            if guard.unsafe.is_set() or guard.process.exitcode != 0:
                stopped.set()
            if resource_task:
                resource_sampler.stopped = True
                resource_task.cancel()
                if isinstance((await asyncio.gather(resource_task, return_exceptions=True))[0], Exception):
                    stopped.set()
            packet = {
                "spec": spec, "rows": rows, "evidence_kind": "live",
                **({"client_capacity": capacity_proof} if definition == "closed_concurrency.v1" else {}),
                **({"guard": guard.evidence()} if definition == "total_observer_control.v1" else {}),
            }
            if stopped.is_set() or unknown:
                raise EvidenceError("extension_safety_stop_or_drain_incomplete")
            return finalize_live_packet(store, lock, packet)
        finally:
            if capacity:
                await capacity.close()
            if resource_task:
                resource_sampler.stopped = True
                await cancel_task(resource_task)
            await cancel_task(guard_task)
            if guard and guard.process.is_alive():
                guard.close()
            if adapter:
                if not store.sealed:
                    try:
                        unknown = not all([await adapter.wait_idle(i, 5) for i in range(adapter.concurrency)])
                    except Exception:
                        unknown = True
                await adapter.close()
            if not store.sealed:
                write_stop_snapshot(store, not unknown)
                if not unknown:
                    lock.clean()
            store.close()
