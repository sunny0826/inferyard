"""Stable SHA-256 over canonical JSON, shared types, version gates, and validation helpers."""

from __future__ import annotations

import math
from collections.abc import Mapping, Sequence
from typing import TypeGuard

from inferyard._io import sha256_bytes
from inferyard.contracts.validation import json_bytes
from inferyard.errors import ContractError, EvidenceError, UnsupportedFormat

type JSONValue = str | int | float | bool | None | Sequence[JSONValue] | Mapping[str, JSONValue]
type JSONRecord = dict[str, JSONValue]
type JSONRows = list[JSONRecord]

HEX_DIGITS = frozenset("0123456789abcdef")
SCORER_VERSION = "phase2.v1"

SOURCE = "macos.iokit.power-policy.v1"
LEGACY_SOURCE = "macos.pmset.power-policy.v1"
SOURCES = frozenset({SOURCE, LEGACY_SOURCE})

_BATCH_KEYS = {"schema_version", "plan_sha256", "diagnostic", "tool_source_sha256", "implementation_identity"}

WINDOWS_START_SOURCE = "GetProcessTimes:creation_FILETIME_100ns_since_1601"
WINDOWS_LISTENER_SOURCE = "GetExtendedTcpTable:owner_pid"
WINDOWS_SCOPE = {
    "processes": "bound_pid_and_observed_live_descendants_via_psutil_Process_children",
    "rss": "psutil:Windows:Process.memory_info:working_set_bytes; summed_shared_pages_may_be_counted_more_than_once",
    "cpu": "psutil:Windows:Process.cpu_times:user+system_seconds; cumulative_live_processes_excludes_exited_children",
    "memory_available": "GlobalMemoryStatusEx:ullAvailPhys; host_not_model_attribution",
    "process_start": WINDOWS_START_SOURCE,
}
WINDOWS_LIMITATIONS = (
    "model_binding_is_startup_file_not_observed_gpu_residency",
    "windows_cpu_temperature_not_collected",
    "windows_executable_hash_is_current_disk_file_not_loaded_image_bytes",
    "windows_gpu_backend_and_model_residency_not_independently_verified",
)


def digest(value, *, newline: bool = True) -> str:
    raw = json_bytes(value)
    return sha256_bytes(raw if newline else raw[:-1])


def is_hex(value, length: int = 64) -> bool:
    return type(value) is str and len(value) == length and all(c in HEX_DIGITS for c in value)


def is_finite(value) -> bool:
    try:
        return type(value) in (int, float) and math.isfinite(value)
    except OverflowError:
        return False


def is_nonneg_int(value: JSONValue, *, maximum: int | None = None) -> TypeGuard[int]:
    return type(value) is int and value >= 0 and (maximum is None or value <= maximum)


def require_contract(condition, path: str, reason: str) -> None:
    if not condition:
        raise ContractError(path, reason)


def check_contracts(checks, default_path: str | None = None) -> None:
    for item in checks:
        if len(item) == 2:
            cond, reason = item
            path = default_path
        else:
            cond, path, reason = item
        if not cond:
            raise ContractError(path, reason)


def require_version(value, key, supported, artifact) -> None:
    if type(value) is not dict or type(value.get(key)) is not type(supported[0]):
        raise EvidenceError("invalid_artifact_version")
    if value[key] not in supported:
        raise UnsupportedFormat(artifact, value[key], supported)


def require_current(value, artifact) -> None:
    """Admit only the active schema version and measured artifacts."""
    require_version(value, "schema_version", (3,), artifact)
    if value.get("origin") == "migrated":
        raise UnsupportedFormat(artifact + ".origin", "migrated", ("measured",))


def valid_power_policy(value) -> bool:
    return (
        isinstance(value, dict)
        and set(value) == {"source", "ac_online", "low_power_mode", "power_mode", "power_mode_supported"}
        and value["source"] in SOURCES
        and type(value["ac_online"]) is bool
        and type(value["low_power_mode"]) is int
        and value["low_power_mode"] in (0, 1)
        and type(value["power_mode_supported"]) is bool
        and (
            type(value["power_mode"]) is int and value["power_mode"] in (0, 1, 2)
            if value["power_mode_supported"]
            else value["power_mode"] == "unsupported"
        )
    )


def validate_batch_envelope(metadata: JSONRecord, expected_plan_sha256: str | None = None) -> None:
    """Reject malformed batch metadata before any run is trusted."""
    require_current(metadata, "batch")
    has_source, has_legacy = "tool_source_sha256" in metadata, "implementation_identity" in metadata
    if (
        type(metadata) is not dict
        or type(metadata.get("diagnostic")) is not bool
        or not is_hex(metadata.get("plan_sha256"))
        or not (has_source or has_legacy)
        or (has_source and not is_hex(metadata.get("tool_source_sha256")))
        or (has_legacy and type(metadata.get("implementation_identity")) is not dict)
        or set(metadata) - _BATCH_KEYS
        or (expected_plan_sha256 is not None and metadata["plan_sha256"] != expected_plan_sha256)
    ):
        raise EvidenceError("batch_plan_identity_mismatch")
