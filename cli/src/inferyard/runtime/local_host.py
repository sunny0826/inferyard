"""Local-engine scope ownership, safety-profile admission, and service reuse/replacement checks."""

from hashlib import sha256

from inferyard.contracts.validation import json_bytes
from inferyard.errors import PreflightError


def require_gone(service, process_start):
    processes = [
        (service["pid"], service["start_ticks"]),
        *((item["pid"], item["start_ticks"]) for item in service["workers"]),
    ]
    for pid, started in processes:
        try:
            alive = process_start(pid) == started
        except PreflightError as exc:
            if str(exc) != "service_process_unavailable":
                raise
            alive = False
        if alive:
            raise PreflightError("previous_local_process_still_alive")


def admit(lock, config, bundle, identity, process_start):
    _ = process_start
    scope = {key: config[key] for key in ("model", "engine", "generation", "conditions")}
    scope["bundle"] = bundle
    service = identity["local_engine"]["binding"]["service"]
    current = {
        "definition": "local-host-service.v1",
        "scope_sha256": sha256(json_bytes(scope)).hexdigest(),
        "service": service,
    }
    state = getattr(lock, "state", None)
    previous = lock.local_service or (state.get("local_service") if state else None)
    if (
        previous is not None
        and config["engine"].get("family") == "lmstudio"
        and previous.get("scope_sha256") != current["scope_sha256"]
        and previous.get("service", {}).get("pid") == service["pid"]
        and previous.get("service", {}).get("start_ticks") == service["start_ticks"]
    ):
        raise PreflightError("local_scope_requires_new_service_process")
    lock.local_service = current
    if state is not None and not state.get("dirty") and hasattr(lock, "write"):
        lock.write({**state, "local_service": current})


def safety_policy(plan, config):
    policy = plan["experiment"].get("safety")
    required = config["safety"]
    if (
        policy is None
        or policy["interval_seconds"] > required["interval_seconds"]
        or (required["check_environment"] and policy["check_environment"] is not True)
    ):
        raise PreflightError("local_engine_safety_policy_required")
    for workload in plan["experiment"]["workloads"]:
        if (
            workload["protocol"]["kind"] != "fixed"
            or workload.get("input_target_tokens") is not None
            or workload.get("cache_protocol") is not None
            or workload.get("output_mode") == "strict_fixed_length"
        ):
            raise PreflightError("local_engine_protocol_not_supported")
    return policy


def same_process(old, new):
    return all(old[key] == new[key] for key in ("server_pid", "process_start_ticks"))


def reuse_allowed(previous, config):
    old = previous["config"]
    return (
        not config["execution"].get("require_fresh_process", False)
        and not old["execution"].get("require_fresh_process", False)
        and all(old[section] == config[section] for section in ("model", "engine", "generation"))
        and all(
            old["conditions"].get(key) == config["conditions"].get(key)
            for key in ("context_size", "threads", "threads_batch", "cache_policy")
        )
        and old["endpoint"]["url"] == config["endpoint"]["url"]
    )


def require_transition(previous, config, process_start, *, reason, serial_continuation=False):
    old, new = previous["config"]["endpoint"], config["endpoint"]
    if same_process(old, new):
        if not reuse_allowed(previous, config):
            raise PreflightError(reason)
        if not serial_continuation and not previous.get("service_drain"):
            raise PreflightError("service_reuse_drain_evidence_missing")
        return "same_process"
    try:
        alive = process_start(old["server_pid"]) == old["process_start_ticks"]
    except PreflightError as exc:
        if str(exc) != "service_process_unavailable":
            raise
        alive = False
    if alive:
        raise PreflightError("previous_service_still_alive")
    if previous["config"].get("definition") == "local-engine-config.v1":
        workers = (
            previous.get("identity", {})
            .get("local_engine", {})
            .get("binding", {})
            .get("service", {})
            .get("workers")
        )
        if workers is None:
            raise PreflightError("previous_local_workers_unverified")
        for worker in workers:
            try:
                if process_start(worker["pid"]) == worker["start_ticks"]:
                    raise PreflightError("previous_service_worker_still_alive")
            except PreflightError as exc:
                if str(exc) != "service_process_unavailable":
                    raise
    return "replaced_process"


def record_reuse(store, previous, config, lock, *, serial_continuation=False):
    if previous is None:
        return
    reused = same_process(previous["config"]["endpoint"], config["endpoint"])
    if reused and not serial_continuation and lock.state and lock.state.get("dirty"):
        raise PreflightError("dirty_service_requires_bound_recovery")
    if reused and not serial_continuation and not previous.get("service_drain"):
        raise PreflightError("service_reuse_drain_evidence_missing")
    store.observe(
        "service_reuse",
        {
            "definition": "service-reuse.v1",
            "previous_run_id": previous["run"]["run_id"],
            "transition": "same_process" if reused else "replaced_process",
            "serial_continuation": serial_continuation,
            "cache_state": "unknown",
            "warmup_count": config["execution"]["warmup_count"],
            "fresh_probe_required": True,
            "previous_drain": previous.get("service_drain") if reused else None,
        },
        stage="prepare",
    )
