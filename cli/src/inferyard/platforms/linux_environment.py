"""Host environment snapshot dispatch, Linux /proc + /sys observation, and CPUFreq policies."""

from __future__ import annotations

import os
import platform
import re
from pathlib import Path

from inferyard.contracts.environment_admission import requires_match
from inferyard.errors import PreflightError

CPU_POLICY_FIELDS = (
    "scaling_driver", "scaling_governor", "energy_performance_preference",
    "scaling_min_freq", "scaling_max_freq",
)
_NUMERIC_POLICY_FIELDS = frozenset({"scaling_min_freq", "scaling_max_freq"})


def _read_optional(path: Path) -> str | None:
    try:
        return path.read_text().strip() or None
    except OSError, UnicodeError:
        return None


def cpu_list(text):
    if not isinstance(text, str) or not text.strip():
        return None
    values = set()
    for part in re.split(r"[\s,]+", text.strip()):
        if not re.fullmatch(r"[0-9]+(?:-[0-9]+)?", part):
            return None
        edges = [int(v) for v in part.split("-")]
        if edges[0] > edges[-1] or edges[-1] > 65535:
            return None
        values.update(range(edges[0], edges[-1] + 1))
    return sorted(values)


def cpu_policy_snapshot(sys_root: Path = Path("/sys")):
    root = sys_root / "devices/system/cpu"
    online = cpu_list(_read_optional(root / "online"))
    try:
        paths = sorted((root / "cpufreq").iterdir(), key=lambda p: p.name)
    except OSError:
        paths = []
    policies = []
    for path in paths:
        if not re.fullmatch(r"policy[0-9]+", path.name):
            continue
        item = {
            "policy_id": path.name,
            "affected_cpus": cpu_list(_read_optional(path / "affected_cpus")),
            "related_cpus": cpu_list(_read_optional(path / "related_cpus")),
        }
        for field in CPU_POLICY_FIELDS:
            value = _read_optional(path / field)
            if field in _NUMERIC_POLICY_FIELDS:
                value = int(value) if value and value.isascii() and value.isdecimal() else None
            item[field] = value
        policies.append(item)
    return {"source": "linux.sysfs.cpufreq.policy.v1", "online_cpus": online, "policies": policies}


def _valid_cpus(items):
    return (
        isinstance(items, list) and bool(items)
        and all(type(c) is int and 0 <= c <= 65535 for c in items)
        and items == sorted(set(items))
    )


def assess_cpu_policies(snapshots, conditions):
    reasons, baseline = set(), None
    for value in snapshots:
        if not isinstance(value, dict) or value.get("source") != "linux.sysfs.cpufreq.policy.v1":
            reasons.add("cpu_policy_inventory_missing")
            continue
        online, policies = value.get("online_cpus"), value.get("policies")
        if not _valid_cpus(online) or not isinstance(policies, list) or not policies:
            reasons.add("cpu_policy_inventory_incomplete")
            continue
        seen, covered = set(), set()
        for item in policies:
            if not isinstance(item, dict):
                reasons.add("cpu_policy_record_invalid")
                continue
            name = item.get("policy_id")
            if not isinstance(name, str) or not re.fullmatch(r"policy[0-9]+", name) or name in seen:
                reasons.add("cpu_policy_identity_invalid")
                continue
            seen.add(name)
            affected, related = item.get("affected_cpus"), item.get("related_cpus")
            if not _valid_cpus(affected) or not _valid_cpus(related):
                reasons.add("cpu_policy_membership_unknown")
            else:
                if covered.intersection(affected):
                    reasons.add("cpu_policy_membership_overlap")
                covered.update(affected)
                if not set(affected).issubset(related):
                    reasons.add("cpu_policy_membership_inconsistent")
            for field in CPU_POLICY_FIELDS:
                cur = item.get(field)
                ok = (type(cur) is int and cur > 0) if field in _NUMERIC_POLICY_FIELDS else (isinstance(cur, str) and bool(cur))
                if not ok:
                    reasons.add("cpu_policy_unknown:" + field)
            low, high = item.get("scaling_min_freq"), item.get("scaling_max_freq")
            if type(low) is int and type(high) is int and low > high:
                reasons.add("cpu_policy_frequency_limits_invalid")
            for field, frozen in (("scaling_governor", "governor"), ("energy_performance_preference", "epp")):
                if frozen in conditions and requires_match(conditions, frozen) and item.get(field) != conditions[frozen]:
                    reasons.add("cpu_policy_frozen_mismatch:" + frozen)
        if covered != set(online):
            reasons.add("cpu_policy_online_coverage_incomplete")
        canonical = {
            "online_cpus": online,
            "policies": sorted([p for p in policies if isinstance(p, dict)], key=lambda p: str(p.get("policy_id"))),
        }
        if baseline is None:
            baseline = canonical
        elif canonical != baseline:
            reasons.add("cpu_policy_changed")
    return {"complete_and_stable": bool(snapshots) and not reasons, "reasons": sorted(reasons), "snapshot_count": len(snapshots)}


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
            if fields[0] == "MemAvailable:" and len(fields) == 3 and fields[2] == "kB" and (value := int(fields[1]) * 1024) >= 0:
                return value
    except OSError, ValueError, IndexError:
        pass
    raise PreflightError("system_memory_unavailable")


def environment_snapshot(proc_root: Path = Path("/proc"), sys_root: Path = Path("/sys"), constants=None) -> dict:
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
        total, os_release, page_size = captured.get("memory_total_bytes"), captured.get("os_release"), captured.get("page_size_bytes")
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
        k: int(v) for line in (_read_optional(proc_root / "vmstat") or "").splitlines()
        for k, v in [line.split()] if k in ("pswpin", "pswpout")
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
        constants, platform_value=constant_value(constants, "platform", platform.system),
        os_release=os_release, cpu_model=model, memory_total_bytes=total,
        mem_available_bytes=available, cpu_flags=flags,
        scaling_driver=_read_optional(cpufreq / "scaling_driver"),
        cpu_policies=cpu_policy_snapshot(sys_root), ac_sources=power,
        ac_online=any(v == "1" for v in power.values()) if power else None,
        profile=_read_optional(sys_root / "firmware/acpi/platform_profile"),
        governor=_read_optional(cpufreq / "scaling_governor"),
        epp=_read_optional(cpufreq / "energy_performance_preference"), swap_pages=swap,
        page_size_bytes=page_size, gpu={"backend": "not_used", "reason": "cpu_only_scope"},
    )
