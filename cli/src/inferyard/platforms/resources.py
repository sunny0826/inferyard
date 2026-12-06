"""Native resource collector selection and Linux /proc CPU/swap counter readers."""

from __future__ import annotations

import sys
from pathlib import Path

from inferyard.errors import PreflightError
from inferyard.platforms.identity import process_start_ticks


def resource_collector_id(*, proc_root=Path("/proc")):
    if sys.platform == "darwin" and proc_root == Path("/proc"):
        return "macos-resource.v1"
    if sys.platform == "win32" and proc_root == Path("/proc"):
        return "windows-resource.v1"
    if sys.platform.startswith("linux") or proc_root != Path("/proc"):
        return "linux-resource.v2"
    raise PreflightError("resource_collector_platform_unsupported")


def read_cpu(pid, ticks, proc_root):
    raw = (proc_root / str(pid) / "stat").read_text().rsplit(")", 1)[1].split()
    if int(raw[19]) != ticks:
        raise PreflightError("source_changed")
    user, system = int(raw[11]), int(raw[12])
    if min(user, system) < 0:
        raise ValueError("negative CPU counter")
    if process_start_ticks(pid, proc_root) != ticks:
        raise PreflightError("source_changed")
    return {"user_ticks": user, "system_ticks": system}


def read_swap(entries, key):
    values = [int(parts[1]) for parts in entries if len(parts) == 2 and parts[0] == key]
    if len(values) != 1 or values[0] < 0:
        raise ValueError("invalid swap counter")
    return values[0]


def ResourceSampler(store, config, **kwargs):
    from inferyard.platforms.environment_observer import RESOURCE_SAMPLERS

    collector = resource_collector_id(proc_root=kwargs.get("proc_root", Path("/proc")))
    return RESOURCE_SAMPLERS[collector](store, config, **kwargs)
