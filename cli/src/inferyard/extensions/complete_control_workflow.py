"""Own only the control evidence and host lock; the service is externally managed."""

import asyncio

from inferyard.errors import EvidenceError, PreflightError
from inferyard.extensions.extension_evidence import ExtensionJournal
from inferyard.extensions.independent_guard import IndependentGuard
from inferyard.extensions.total_control_runtime import execute_complete, read_trial_plan
from inferyard.platforms.identity import static_preflight
from inferyard.provenance import tool_source_hash
from inferyard.registry import adapter_factory
from inferyard.runtime.lock import HostLock
from inferyard.runtime.service_observation import clean_observed, native
from inferyard.runtime.trial_runner import TrialDependencies


async def live_complete(plan, loaded, out, *, source_identity=None):
    from inferyard.extensions.workflow import (
        cancel_task,
        digest,
        finalize_live_packet,
        prepare_live_redactor,
        write_live_snapshots,
        write_stop_snapshot,
    )

    source_identity = source_identity or tool_source_hash()
    config, bundle, spec = loaded.config.to_dict(), loaded.bundle.to_dict(), plan["spec"]
    trial_plan = read_trial_plan(spec, config, bundle, digest)
    secret, redactor = prepare_live_redactor(config, (plan, config, bundle, trial_plan), require_secret=False)
    with HostLock() as lock:
        if lock.state and lock.state.get("dirty"):
            raise EvidenceError("extension_host_dirty_requires_existing_recovery_flow")
        identity, _ = static_preflight(config)
        store, guard, watch = ExtensionJournal(out, redactor), None, None
        adapter_type = adapter_factory(config["engine"]["adapter"])
        try:
            write_live_snapshots(store, source_identity, plan, config, bundle, identity, extra=(("measurement-plan.json", trial_plan),))
            guard = IndependentGuard(store.path / "guardian.jsonl", config).start()
            if guard.stopped():
                raise EvidenceError("extension_independent_guard_stopped")
            current = asyncio.current_task()

            async def watch_guard():
                while not guard.stopped():
                    await asyncio.sleep(0.02)
                current.cancel()

            watch = asyncio.create_task(watch_guard())
            arms = await execute_complete(
                spec, trial_plan, loaded, store, lock, guard,
                dependencies=TrialDependencies(adapter=adapter_type), source_identity=source_identity,
            )
            await cancel_task(watch)
            guard.close()
            if guard.unsafe.is_set() or guard.process.exitcode != 0:
                raise EvidenceError("extension_safety_stop_or_drain_incomplete")
            return finalize_live_packet(store, lock, {"spec": spec, "rows": arms, "evidence_kind": "live", "guard": guard.evidence()})
        finally:
            await cancel_task(watch)
            if guard and guard.process.is_alive():
                guard.close()
            if not store.sealed:
                adapter, drained = adapter_type(config["endpoint"]["url"], secret=secret), False
                try:
                    if native(adapter):
                        await adapter.discover(config)
                        ready = await adapter.wait_ready(5)
                    else:
                        ready = await adapter.wait_idle(5)
                    if ready:
                        old = lock.state
                        if old and old.get("dirty") and (old.get("server_pid"), old.get("process_start_ticks")) != (
                            config["endpoint"].get("server_pid"), config["endpoint"].get("process_start_ticks")
                        ):
                            raise PreflightError("dirty_service_requires_bound_recovery")
                        clean_observed(lock, adapter, store)
                        drained = True
                except Exception:
                    drained = False
                finally:
                    await adapter.close()
                write_stop_snapshot(store, drained, {"guardian": guard.evidence() if guard and guard.process.exitcode == 0 else None})
            store.close()
