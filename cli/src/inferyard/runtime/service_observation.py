"""Separate native serial-client admission from verified engine-wide release."""

from inferyard.adapters.requests import idle_evidence
from inferyard.errors import PreflightError

# Families whose idle queue read reflects aborted requests (verified on llama.cpp). vLLM
# publishes scheduler gauges only after a step, so an interrupted prefill can still read idle.
LIVE_QUEUE_FAMILIES = ("llama-cpp",)


def native(adapter):
    return getattr(adapter, "observation_mode", None) == "native"


async def observe_service(adapter, seconds, store, phase="probe", key=None):
    if native(adapter):
        return await adapter.wait_ready(
            seconds,
            observe=lambda state, data: store.event("native_observed", phase, key, data),
        )
    return await adapter.wait_idle(
        seconds,
        observe=lambda state, data: store.event(
            "idle_observed", phase, key, idle_evidence(adapter, state, data)
        ),
    )


def clean_observed(lock, adapter, store, *, run_id=None, key=None, recovery=None):
    if not native(adapter):
        lock.clean()
        return
    if not lock.state or not lock.state.get("dirty"):
        return
    if recovery and recovery["old_process_gone"]:
        lock.write(
            {
                **lock.state,
                "dirty": False,
                "completion_scope": "process_replacement",
                **(
                    {"local_service": lock.local_service}
                    if lock.local_service is not None
                    else {}
                ),
            }
        )
        return
    if (
        run_id is None
        and getattr(adapter, "local_profile", False)
        and getattr(adapter, "queue_ready", False)
        and not adapter.native_uncertain
        and (adapter.capability_evidence or {}).get("family") in LIVE_QUEUE_FAMILIES
    ):
        # Pre-run admission: the bound local engine reported an empty queue for the same
        # incarnation that went dirty, so a restart is not required to continue.
        cleared = {
            "dirty_token": lock.state["dirty_token"],
            "old_run_id": lock.state["run_id"],
            "old_process_gone": False,
            "completion_scope": "native_queue_idle",
        }
        lock.write(
            {
                **lock.state,
                "dirty": False,
                "completion_scope": "native_queue_idle",
                **({"local_service": lock.local_service} if lock.local_service else {}),
            }
        )
        return cleared
    state = adapter.last_state
    if (
        run_id is not None
        and lock.state["run_id"] == run_id
        and lock.state["request_id"] == key
        and state is not None
        and state.done
        and state.finish_reason in ("stop", "length")
        and not adapter.native_uncertain
        and (
            getattr(adapter, "local_profile", False) is False
            or getattr(adapter, "queue_ready", False)
        )
    ):
        store.observe(
            "native_clean_receipt",
            {
                "run_id": run_id,
                "request_id": key,
                "client_request_id": state.request_id,
                "dirty_token": lock.state["dirty_token"],
                "completion_scope": "client_http",
                "basis": "validated_http_response_and_closed_context",
                "finish_reason": state.finish_reason,
                "missing_reason": "native_lifecycle_unavailable",
            },
            stage="client_complete",
            key=key,
        )
        lock.write(
            {
                **lock.state,
                "dirty": False,
                "completion_scope": "client_http",
            }
        )
        return
    raise PreflightError("native_dirty_requires_bound_recovery")


def observation_manifest(adapter):
    value = getattr(adapter, "capability_evidence", None) if adapter else None
    return {"engine_observation": value} if value is not None else {}
