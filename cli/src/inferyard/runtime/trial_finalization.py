"""Seal trial evidence while preserving single and batch cleanup differences."""

import asyncio
import time

from inferyard import SCHEMA_VERSION
from inferyard.errors import ContractError, EvidenceError
from inferyard.contracts.error_reasons import safe_reason
from inferyard.runtime.trial_lifecycle import seal_stopped


async def finish_trial(
    store,
    adapter,
    sampler,
    sampler_task,
    identity,
    environment,
    code,
    reason,
    *,
    lock,
    locked,
    safety,
    started_at,
    allowed_seconds,
    single=False,
):
    if sampler:
        if not single:
            sampler.set_phase("finalizing")
        sampler.stopped = True
    if single and sampler_task and not sampler_task.done():
        sampler_task.cancel()
    if sampler_task:
        if single:
            results = await asyncio.gather(sampler_task, return_exceptions=True)
            if code == 0 and any(isinstance(result, Exception) for result in results):
                code, reason = 4, "sampler_failed"
        else:
            try:
                await sampler_task
            except asyncio.CancelledError:
                if code == 0 and not (sampler and sampler.stopped):
                    code, reason = 4, "sampler_failed"
            except Exception:
                if code == 0:
                    code, reason = 4, "sampler_failed"
    if adapter:
        try:
            await adapter.close()
        except Exception:
            if code == 0:
                code, reason = 4, "adapter_cleanup_failed"
    if single:
        try:
            seal_trial(store, adapter, identity, environment, reason, single=True)
        except (EvidenceError, OSError, ContractError) as exc:
            if code == 0:
                code, reason = 4, safe_reason(exc, "evidence_io_error")
        try:
            store.close()
        except EvidenceError as exc:
            if code == 0:
                code, reason = 4, safe_reason(exc, "evidence_io_error")
        if locked:
            lock.__exit__(None, None, None)
    else:
        try:
            seal_trial(
                store,
                adapter,
                identity,
                environment,
                reason,
                safety=safety,
                started_at=started_at,
                allowed_seconds=allowed_seconds,
            )
        except (EvidenceError, OSError, ContractError) as exc:
            if code == 0:
                code, reason = 4, safe_reason(exc, "evidence_io_error")
        finally:
            try:
                store.close()
            except EvidenceError as exc:
                if code == 0:
                    code, reason = 4, safe_reason(exc, "evidence_io_error")
            finally:
                if locked:
                    lock.__exit__(None, None, None)
    return code, reason


def seal_trial(
    store,
    adapter,
    identity,
    environment,
    reason,
    *,
    single=False,
    safety=None,
    started_at=None,
    allowed_seconds=None,
):
    if not single or not store.sealed:
        if safety is not None:
            if hasattr(safety, "finalize_last"):
                safety.finalize_last()
            store.observe(
                "safety_check",
                {
                    "stop_reason": reason if reason != "plan_finished" else None,
                    "last": safety.last,
                },
                stage="finalizing",
            )
        if not store.has_observation("identity"):
            store.observe("identity", identity, stage="finalizing")
        if not single or not store.has_observation("environment", stage="end"):
            store.observe("environment", environment(), stage="end")
        if not single:
            store.observe(
                "execution_budget",
                {
                    "schema_version": SCHEMA_VERSION,
                    "run_id": store.run_id,
                    "allocated_seconds": allowed_seconds,
                    "elapsed_seconds": time.monotonic() - started_at,
                    "includes": "preflight_through_cleanup_excludes_final_seal",
                },
                stage="finalizing",
            )
        seal_stopped(store, adapter, (reason or "tool_interrupted") if single else reason)
