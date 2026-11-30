"""Host environment snapshot dispatch and Linux /proc + /sys observation."""

from __future__ import annotations

import os
import platform
from pathlib import Path

from inferyard.errors import PreflightError
from inferyard.platforms.cpu_policy import snapshot as cpu_policy_snapshot


def _read_optional(path: Path) -> str | None:
    try:
        return path.read_text().strip()
    except OSError:
        return None


def memory_available(proc_root: Path = Path("/proc")) -> int:
    if platform.system() == "Darwin" and proc_root == Path("/proc"):
        from inferyard.platforms.macos_identity import memory_available as macos_memory

        return macos_memory()
    if os.name == "nt" and proc_root == Path("/proc"):
        from inferyard.platforms.windows_identity import memory_available as windows_memory

        return windows_memory()
    try:
        for line in (proc_root / "meminfo").read_text().splitlines():
            fields = line.split()
            if fields[0] == "MemAvailable:" and len(fields) == 3 and fields[2] == "kB":
                value = int(fields[1]) * 1024
                if value >= 0:
                    return value
    except OSError, ValueError, IndexError:
        pass
    raise PreflightError("system_memory_unavailable")


def environment_snapshot(
    proc_root: Path = Path("/proc"),
    sys_root: Path = Path("/sys"),
    constants=None,
) -> dict:
    from inferyard.platforms.environment_constants import apply_constants, constant_value

    if platform.system() == "Darwin" and proc_root == Path("/proc") and sys_root == Path("/sys"):
        from inferyard.platforms.macos_identity import (
            environment_snapshot as macos_environment,
        )

        return macos_environment(constants=constants)
    if os.name == "nt" and proc_root == Path("/proc") and sys_root == Path("/sys"):
        from inferyard.platforms.windows_identity import (
            environment_snapshot as windows_environment,
        )

        return windows_environment(constants=constants)
    captured = constants or {}
    if constants is not None:
        model, flags = captured.get("cpu_model"), captured.get("cpu_flags")
    else:
        cpu = _read_optional(proc_root / "cpuinfo") or ""
        model = next(
            (
                line.split(":", 1)[1].strip()
                for line in cpu.splitlines()
                if line.startswith("model name")
            ),
            None,
        )
        flags = next(
            (
                line.split(":", 1)[1].split()
                for line in cpu.splitlines()
                if line.startswith("flags")
            ),
            None,
        )
    mem = _read_optional(proc_root / "meminfo") or ""
    total = (
        captured.get("memory_total_bytes")
        if constants is not None
        else next(
            (
                int(line.split()[1]) * 1024
                for line in mem.splitlines()
                if line.startswith("MemTotal:")
            ),
            None,
        )
    )
    vmstat = _read_optional(proc_root / "vmstat") or ""
    swap = {
        key: int(value)
        for line in vmstat.splitlines()
        for key, value in [line.split()]
        if key in ("pswpin", "pswpout")
    }
    power = {}
    for entry in sorted((sys_root / "class/power_supply").glob("*")):
        if _read_optional(entry / "type") in ("Mains", "USB", "USB_C"):
            power[entry.name] = _read_optional(entry / "online")
    cpufreq = sys_root / "devices/system/cpu/cpu0/cpufreq"
    if constants is not None:
        os_release = captured.get("os_release")
    else:
        try:
            release = platform.freedesktop_os_release()
            os_release = {
                key: release[key] for key in ("ID", "VERSION_ID", "BUILD_ID") if release.get(key)
            }
        except OSError:
            os_release = None
    try:
        available = memory_available(proc_root)
    except PreflightError:
        available = None
    result = {
        "platform": constant_value(constants, "platform", platform.system),
        "architecture": constant_value(constants, "architecture", platform.machine),
        "kernel": constant_value(constants, "kernel", platform.release),
        "os_release": os_release,
        "cpu_flags": flags,
        "scaling_driver": _read_optional(cpufreq / "scaling_driver"),
        "cpu_policies": cpu_policy_snapshot(sys_root),
        "cpu_model": model,
        "memory_total_bytes": total,
        "logical_cpus": constant_value(constants, "logical_cpus", os.cpu_count),
        "mem_available_bytes": available,
        "ac_sources": power,
        "ac_online": any(v == "1" for v in power.values()) if power else None,
        "profile": _read_optional(sys_root / "firmware/acpi/platform_profile"),
        "governor": _read_optional(cpufreq / "scaling_governor"),
        "epp": _read_optional(cpufreq / "energy_performance_preference"),
        "swap_pages": swap,
        "page_size_bytes": (
            captured.get("page_size_bytes")
            if constants is not None
            else os.sysconf("SC_PAGE_SIZE")
            if hasattr(os, "sysconf")
            else None
        ),
        "gpu": {"backend": "not_used", "reason": "cpu_only_scope"},
    }
    return apply_constants(result, constants)
