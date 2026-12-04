"""Read-only host admission checks evaluated before every matrix trial."""

from __future__ import annotations

import time
from collections.abc import Callable
from dataclasses import dataclass

GIB = 1024**3


def _host_dirty() -> bool:
    from inferyard.node.dirty_recovery import recovery_fields
    from inferyard.runtime.host_files import decode, read_bytes
    from inferyard.runtime.lock import STATE_PATH

    raw = read_bytes(STATE_PATH)
    if raw is None or decode(raw).get("dirty") is not True:
        return False
    # Allow auto-recovery when the recorded dirty service process is already gone.
    return not recovery_fields({})


def _available_ram() -> int:
    import psutil

    return int(psutil.virtual_memory().available)


def _free_vram() -> int | None:
    from inferyard.platforms.device_gpu import nvidia_snapshot

    snapshot = nvidia_snapshot()
    if snapshot["status"] != "observed":
        return None
    return max(int(device["memory_free_bytes"]) for device in snapshot["devices"])


def _process_names() -> set[str]:
    import psutil

    names = set()
    for process in psutil.process_iter(["name"]):
        name = (process.info.get("name") or "").lower()
        names.add(name.removesuffix(".exe"))
    return names


@dataclass(frozen=True, slots=True)
class Probes:
    host_dirty: Callable[[], bool] = _host_dirty
    available_ram: Callable[[], int] = _available_ram
    free_vram: Callable[[], int | None] = _free_vram
    process_names: Callable[[], set[str]] = _process_names
    sleep: Callable[[float], None] = time.sleep


def check_once(policy: dict, probes: Probes) -> str | None:
    """Return the first failing admission reason, or None when the host is admissible."""
    if probes.host_dirty():
        return "host_lock_dirty"
    forbidden = {name.lower().removesuffix(".exe") for name in policy.get("forbid_processes", ())}
    if forbidden & probes.process_names():
        return "residual_process"
    ram = policy.get("min_available_ram_gib")
    if ram is not None and probes.available_ram() < ram * GIB:
        return "available_ram_below_threshold"
    vram = policy.get("min_free_vram_gib")
    if vram is not None:
        free = probes.free_vram()
        if free is None:
            return "vram_unobservable"
        if free < vram * GIB:
            return "free_vram_below_threshold"
    return None


def admit(policy: dict, probes: Probes, *, attempts: int = 4, settle: float = 5.0) -> str | None:
    """Allow memory released by the previous trial to settle before refusing admission."""
    reason = None
    for attempt in range(attempts):
        reason = check_once(policy, probes)
        if reason is None or reason == "host_lock_dirty":
            return reason
        if attempt + 1 < attempts:
            probes.sleep(settle)
    return reason
