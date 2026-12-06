"""Bounded, read-only macOS device queries; persist only public hardware fields."""

from pathlib import Path
import platform
import re
import subprocess

from inferyard.contracts.validation import strict_json_loads
from inferyard.platforms.macos_native import apple_display_device, infer_gpu_vendor


def query(arguments, *, timeout=2):
    try:
        result = subprocess.run(arguments, capture_output=True, text=True, timeout=timeout)
        return (None, "query_failed") if result.returncode else (result.stdout.strip(), None)
    except FileNotFoundError:
        return None, "command_not_found"
    except PermissionError:
        return None, "permission_denied"
    except subprocess.TimeoutExpired:
        return None, "probe_timeout"
    except OSError, UnicodeError:
        return None, "query_failed"


_DEFAULT_QUERY = query
_XCODE_CLT_CACHE: tuple[bool | None, str | None] | None = None
_CLT_CANDIDATES = (
    Path("/var/db/xcode_select_link"),
    Path("/Library/Developer/CommandLineTools"),
    Path("/Applications/Xcode.app/Contents/Developer"),
)


def is_default_query() -> bool:
    return query is _DEFAULT_QUERY


def _number(value):
    if isinstance(value, bool) or not isinstance(value, (str, int)):
        return None
    try:
        number = int(value)
        return number if number > 0 else None
    except TypeError, ValueError, OverflowError:
        return None


def available_memory(text):
    """Estimate reclaimable memory without double counting overlapping page counters."""
    header = re.search(r"page size of (\d+) bytes", text or "")
    if not header or not (page_size := _number(header[1])):
        return None
    counts = []
    for label in ("free", "inactive", "speculative"):
        match = re.search(rf"^Pages {label}:\s*(\d+)\.?\s*$", text, re.MULTILINE)
        if not match:
            return None
        try:
            counts.append(int(match[1]))
        except ValueError:
            return None
    return sum(counts) * page_size


def displays(text, *, unified_memory):
    try:
        rows = strict_json_loads(text)["SPDisplaysDataType"]
        if not isinstance(rows, list):
            raise ValueError
        devices = []
        for row in rows:
            if not isinstance(row, dict) or not isinstance(row.get("sppci_model"), str):
                continue
            metal = row.get("spdisplays_mtlgpufamilysupport", row.get("spdisplays_metal"))
            supported = None
            if isinstance(metal, str) and metal:
                low = metal.lower()
                if "unsupported" in low or "not supported" in low:
                    supported = False
                elif re.fullmatch(r"spdisplays_metal(?:[1-9]\d*|_supported)", low) or low.startswith("supported"):
                    supported = True
            vendor = infer_gpu_vendor(row.get("spdisplays_vendor"), row.get("sppci_model"))
            devices.append(
                apple_display_device(vendor, row["sppci_model"], _number(row.get("sppci_cores")), supported, unified_memory)
            )
        if not devices:
            raise ValueError
        return {"status": "observed", "source": "system_profiler", "devices": devices}
    except TypeError, ValueError, KeyError:
        return {"status": "unavailable", "reason": "invalid_output", "devices": []}


def arm64_capable() -> bool | None:
    if is_default_query():
        from inferyard.platforms.macos_native import cached_sysctl_int

        if (val := cached_sysctl_int("hw.optional.arm64")) in (0, 1):
            return val == 1
    text, reason = query(["/usr/sbin/sysctl", "-n", "hw.optional.arm64"])
    return (text == "1") if reason is None and text in ("0", "1") else None


def apple_gpu_snapshot(*, unified_memory: bool) -> dict:
    if is_default_query():
        from inferyard.platforms.macos_gpu_iokit import iokit_displays

        if (native := iokit_displays(unified_memory=unified_memory)) is not None:
            return native
    text, reason = query(
        ["/usr/sbin/system_profiler", "-json", "-detailLevel", "mini", "-timeout", "5", "SPDisplaysDataType"],
        timeout=6,
    )
    if reason:
        return {"status": "unavailable", "reason": reason, "devices": []}
    return displays(text, unified_memory=unified_memory)


def xcode_clt_installed() -> tuple[bool | None, str | None]:
    """Read-only check whether Apple Xcode Command Line Tools are installed."""
    global _XCODE_CLT_CACHE
    if is_default_query():
        if _XCODE_CLT_CACHE is not None:
            return _XCODE_CLT_CACHE
        for candidate in _CLT_CANDIDATES:
            try:
                if candidate.is_dir() and (candidate / "usr" / "bin").is_dir():
                    _XCODE_CLT_CACHE = (True, None)
                    return _XCODE_CLT_CACHE
            except OSError:
                continue
    text, reason = query(["/usr/bin/xcode-select", "-p"])
    if reason is None:
        res = (True, None) if bool(text) and Path(text).is_dir() else (False, "xcode_clt_missing")
    else:
        res = (False, "xcode_clt_missing") if reason == "query_failed" else (None, reason)
    if is_default_query():
        _XCODE_CLT_CACHE = res
    return res


def _finalize_snapshot(values: dict, sources: dict, missing: dict, available, avail_source: str, avail_reason: str):
    total = values["memory_total_bytes"]
    if available is not None and total is not None and available > total:
        available = None
    values["mem_available_bytes"] = available
    values["memory_available_is_estimate"] = True
    sources["memory_available_bytes"] = avail_source
    if available is None:
        missing["memory_available_bytes"] = avail_reason
    values["apple_gpu"] = apple_gpu_snapshot(unified_memory=values["apple_silicon"] is True)
    clt_ok, clt_reason = xcode_clt_installed()
    values["xcode_clt_installed"] = clt_ok
    sources["xcode_clt_installed"] = "xcode-select:-p"
    if clt_ok is None and clt_reason:
        missing["xcode_clt_installed"] = clt_reason
    return {**values, "sources": sources, "missing": missing}


def _record(values: dict, sources: dict, missing: dict, field: str, value, source: str, miss_reason: str):
    values[field], sources[field] = value, source
    if value is None:
        missing[field] = miss_reason


def _snapshot_via_query():
    values, sources, missing = {}, {}, {}
    fields = (
        ("cpu_model", "machdep.cpu.brand_string"),
        ("logical_cpus", "hw.logicalcpu"),
        ("physical_cpus", "hw.physicalcpu"),
        ("memory_total_bytes", "hw.memsize"),
        ("apple_silicon", "hw.optional.arm64"),
    )
    for field, key in fields:
        text, reason = query(["/usr/sbin/sysctl", "-n", key])
        if field == "apple_silicon":
            value = text == "1" if text in ("0", "1") else None
        else:
            value = (text if field == "cpu_model" else _number(text)) or None
        _record(values, sources, missing, field, value, "sysctl:" + key, reason or "invalid_output")
    text, reason = query(["/usr/bin/sw_vers", "-productVersion"])
    _record(values, sources, missing, "os_version", text or None, "sw_vers:productVersion", reason or "not_reported")
    vm_text, vm_reason = query(["/usr/bin/vm_stat"])
    batt_text, batt_reason = query(["/usr/bin/pmset", "-g", "batt"])
    ac = (
        True if batt_text and "'AC Power'" in batt_text
        else False if batt_text and "'Battery Power'" in batt_text
        else None
    )
    _record(values, sources, missing, "ac_online", ac, "pmset:batt", batt_reason or "not_reported")
    return _finalize_snapshot(
        values, sources, missing, available_memory(vm_text),
        "vm_stat:free+inactive+speculative", vm_reason or "invalid_output",
    )


def snapshot():
    if not is_default_query():
        return _snapshot_via_query()
    from inferyard.platforms.macos_native import cached_sysctl_int, cached_sysctl_string, vm_available_bytes
    from inferyard.platforms.power_macos import read_native

    values, sources, missing = {}, {}, {}
    _record(
        values, sources, missing, "cpu_model",
        cached_sysctl_string("machdep.cpu.brand_string"), "sysctl:machdep.cpu.brand_string", "not_reported",
    )
    for field, key in (
        ("logical_cpus", "hw.logicalcpu"),
        ("physical_cpus", "hw.physicalcpu"),
        ("memory_total_bytes", "hw.memsize"),
    ):
        num = cached_sysctl_int(key)
        _record(values, sources, missing, field, num if type(num) is int and num > 0 else None, "sysctl:" + key, "not_reported")
    arm = cached_sysctl_int("hw.optional.arm64")
    _record(values, sources, missing, "apple_silicon", (arm == 1) if arm in (0, 1) else None, "sysctl:hw.optional.arm64", "not_reported")
    os_ver = platform.mac_ver()[0] or cached_sysctl_string("kern.osproductversion")
    _record(values, sources, missing, "os_version", os_ver or None, "sw_vers:productVersion", "not_reported")
    ac_online, _ = read_native()
    _record(values, sources, missing, "ac_online", ac_online, "iokit:IOPSCopyPowerSourcesInfo", "not_reported")
    return _finalize_snapshot(
        values, sources, missing, vm_available_bytes(), "host_statistics64:free+inactive", "invalid_output"
    )
