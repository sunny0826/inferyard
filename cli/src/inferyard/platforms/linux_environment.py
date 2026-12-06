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
                if (value := int(fields[1]) * 1024) >= 0:
                    return value
    except OSError, ValueError, IndexError:
        pass
    raise PreflightError("system_memory_unavailable")


def environment_snapshot(
    proc_root: Path = Path("/proc"), sys_root: Path = Path("/sys"), constants=None
) -> dict:
    from inferyard.platforms.environment_constants import base_environment_snapshot, constant_value

    if proc_root == Path("/proc") and sys_root == Path("/sys"):
        if platform.system() == "Darwin":
            from inferyard.platforms.macos_identity import environment_snapshot as macos_env

            return macos_env(constants=constants)
        if os.name == "nt":
            from inferyard.platforms.windows_identity import environment_snapshot as win_env

            return win_env(constants=constants)
    captured = constants or {}
    if constants is not None:
        model, flags = captured.get("cpu_model"), captured.get("cpu_flags")
        total, os_release = captured.get("memory_total_bytes"), captured.get("os_release")
        page_size = captured.get("page_size_bytes")
    else:
        cpu = (_read_optional(proc_root / "cpuinfo") or "").splitlines()
        model = next((ln.split(":", 1)[1].strip() for ln in cpu if ln.startswith("model name")), None)
        flags = next((ln.split(":", 1)[1].split() for ln in cpu if ln.startswith("flags")), None)
        mem = (_read_optional(proc_root / "meminfo") or "").splitlines()
        total = next((int(ln.split()[1]) * 1024 for ln in mem if ln.startswith("MemTotal:")), None)
        try:
            rel = platform.freedesktop_os_release()
            os_release = {k: rel[k] for k in ("ID", "VERSION_ID", "BUILD_ID") if rel.get(k)}
        except OSError:
            os_release = None
        page_size = os.sysconf("SC_PAGE_SIZE") if hasattr(os, "sysconf") else None
    swap = {
        k: int(v)
        for line in (_read_optional(proc_root / "vmstat") or "").splitlines()
        for k, v in [line.split()]
        if k in ("pswpin", "pswpout")
    }
    power = {
        entry.name: _read_optional(entry / "online")
        for entry in sorted((sys_root / "class/power_supply").glob("*"))
        if _read_optional(entry / "type") in ("Mains", "USB", "USB_C")
    }
    cpufreq = sys_root / "devices/system/cpu/cpu0/cpufreq"
    try:
        available = memory_available(proc_root)
    except PreflightError:
        available = None
    return base_environment_snapshot(
        constants,
        platform_value=constant_value(constants, "platform", platform.system),
        os_release=os_release,
        cpu_model=model,
        memory_total_bytes=total,
        mem_available_bytes=available,
        cpu_flags=flags,
        scaling_driver=_read_optional(cpufreq / "scaling_driver"),
        cpu_policies=cpu_policy_snapshot(sys_root),
        ac_sources=power,
        ac_online=any(v == "1" for v in power.values()) if power else None,
        profile=_read_optional(sys_root / "firmware/acpi/platform_profile"),
        governor=_read_optional(cpufreq / "scaling_governor"),
        epp=_read_optional(cpufreq / "energy_performance_preference"),
        swap_pages=swap,
        page_size_bytes=page_size,
        gpu={"backend": "not_used", "reason": "cpu_only_scope"},
    )
