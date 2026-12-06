"""Copy run-start identity fields into later periodic snapshots."""

import os
import platform
from copy import deepcopy

CONSTANT_FIELDS = (
    "platform",
    "kernel",
    "architecture",
    "cpu_model",
    "logical_cpus",
    "memory_total_bytes",
    "os_release",
    "cpu_flags",
    "boot_id",
    "page_size_bytes",
    "gpu",
    "evidence_durability",
)


def capture_constants(snapshot):
    """Keep the start snapshot's constant fields, including an observed null."""
    if not isinstance(snapshot, dict):
        return None
    return deepcopy({key: snapshot[key] for key in CONSTANT_FIELDS if key in snapshot})


def apply_constants(snapshot, constants):
    """Copy only constants present at start, including null; never invent keys."""
    if constants is None:
        return snapshot
    for key in CONSTANT_FIELDS:
        if key in constants:
            snapshot[key] = deepcopy(constants[key])
        else:
            snapshot.pop(key, None)
    return snapshot


def constant_value(constants, key, read):
    """Avoid reading constants solely to discard or overwrite them later."""
    return constants.get(key) if constants is not None else read()


def base_environment_snapshot(
    constants,
    *,
    platform_value,
    os_release,
    cpu_model,
    memory_total_bytes,
    mem_available_bytes,
    **overrides,
):
    """Assemble the common host-environment snapshot schema and apply start constants."""
    result = {
        "platform": platform_value,
        "architecture": constant_value(constants, "architecture", platform.machine),
        "kernel": constant_value(constants, "kernel", platform.release),
        "os_release": os_release,
        "cpu_flags": None,
        "scaling_driver": None,
        "cpu_policies": {"policies": [], "status": "unavailable"},
        "cpu_model": cpu_model,
        "memory_total_bytes": memory_total_bytes,
        "logical_cpus": constant_value(constants, "logical_cpus", os.cpu_count),
        "mem_available_bytes": mem_available_bytes,
        "ac_sources": {},
        "ac_online": None,
        "profile": None,
        "governor": None,
        "epp": None,
        "swap_pages": {},
        "page_size_bytes": None,
        "gpu": {"backend": "not_observed", "reason": "backend_requires_service_binding"},
        **overrides,
    }
    return apply_constants(result, constants)


_PERIODIC_OMITTED_FIELDS = frozenset(
    {"cpu_flags", "os_release", "gpu", "mem_available_bytes", "page_size_bytes"}
)


def periodic_environment(snapshot: dict) -> dict:
    """Keep identity, policy, counters and source/read metadata without mutating input."""
    return {key: value for key, value in snapshot.items() if key not in _PERIODIC_OMITTED_FIELDS}


def sensor_sample(
    collector: str,
    phase,
    request_id,
    metric_name: str,
    source: str,
    unit: str,
    semantics: str,
    raw_value,
    value,
    missing_reason,
    started_ns: int,
    finished_ns: int,
) -> dict:
    return {
        "collector": collector,
        "server_pid": None,
        "process_start_ticks": None,
        "phase": phase,
        "request_id": request_id,
        "metric_name": metric_name,
        "source": source,
        "unit": unit,
        "semantics": semantics,
        "raw_value": raw_value,
        "value": value,
        "missing_reason": missing_reason,
        "read_started_ns": started_ns,
        "read_finished_ns": finished_ns,
    }
