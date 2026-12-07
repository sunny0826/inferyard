"""Small, bounded macOS native queries shared by identity and resource collectors."""

from __future__ import annotations

import math
import subprocess
import uuid
from typing import TYPE_CHECKING

if TYPE_CHECKING:
    from inferyard.contracts.json_digest import JSONRecord

SWAP_IN_SOURCE = "host_statistics64:swapins"
SWAP_OUT_SOURCE = "host_statistics64:swapouts"
_HOST_VM_INFO64 = 4
_PROC_UID_ONLY = 4
_PROC_PIDREGIONPATHINFO = 8
_REGION_PATH_INFO_SIZE = 1272
_CF_UTF8 = 0x08000100
_STATIC_CACHE: dict[str, object] = {}
_BOOT_ID_CACHE: dict[int, str] = {}
_LIBPROC_FNS: dict[str, object] = {}
_GPU_VENDORS = (
    ("apple", ("apple", "agx")), ("amd", ("amd", "radeon", "0x1002")),
    ("intel", ("intel", "0x8086")), ("nvidia", ("nvidia", "geforce", "0x10de")),
)


def psutil_module():
    import psutil

    return psutil


def query(arguments, *, timeout=2):
    try:
        result = subprocess.run(arguments, capture_output=True, text=True, timeout=timeout)
        return result.stdout.strip() if result.returncode == 0 else None
    except OSError, UnicodeError, subprocess.TimeoutExpired:
        return None


def sysctl_text(key):
    return query(["/usr/sbin/sysctl", "-n", key])


def bind_signatures(lib, signatures: dict[str, tuple[list, object]]):
    for name, (argtypes, restype) in signatures.items():
        fn = getattr(lib, name)
        fn.argtypes, fn.restype = argtypes, restype
    return lib


def load_cf_iokit(cf_sigs: dict, iokit_sigs: dict):
    import ctypes

    core = bind_signatures(
        ctypes.CDLL("/System/Library/Frameworks/CoreFoundation.framework/CoreFoundation"), cf_sigs,
    )
    iokit = bind_signatures(
        ctypes.CDLL("/System/Library/Frameworks/IOKit.framework/IOKit"), iokit_sigs,
    )
    return core, iokit


def cf_cstr(core, ref, *, errors: str = "strict", strip: bool = False) -> str | None:
    import ctypes

    if not ref:
        return None
    buf = ctypes.create_string_buffer(256)
    if not core.CFStringGetCString(ref, buf, 256, _CF_UTF8):
        return None
    text = buf.value.decode("utf-8", errors=errors)
    return (text.strip() or None) if strip else text


def infer_gpu_vendor(*texts: object) -> str | None:
    combined = " ".join(str(t or "") for t in texts).lower()
    for vendor, needles in _GPU_VENDORS:
        if any(needle in combined for needle in needles):
            return vendor
    return None


def apple_display_device(
    vendor: str | None, name: str, cores: int | None, supported: bool | None, unified_memory: bool
) -> dict:
    missing = {
        "memory_total_bytes": "shared_host_memory" if unified_memory else "not_measured",
        "memory_free_bytes": "not_measured",
    }
    if vendor is None:
        missing["vendor"] = "not_reported"
    if cores is None:
        missing["cores"] = "not_reported"
    if supported is None:
        missing["metal_supported"] = "not_reported"
    return {
        "vendor": vendor, "name": name, "cores": cores, "metal_supported": supported,
        "memory_kind": "shared_host" if unified_memory else "unmeasured",
        "memory_total_bytes": None, "memory_free_bytes": None, "missing": missing,
    }


def _sysctl_raw(key: str, buf_size: int) -> bytes | None:
    import ctypes

    if not isinstance(key, str) or not key or "\0" in key:
        return None
    try:
        libc = ctypes.CDLL(None, use_errno=True)
    except OSError, TypeError:
        return None
    call = libc.sysctlbyname
    call.argtypes = [
        ctypes.c_char_p, ctypes.c_void_p, ctypes.POINTER(ctypes.c_size_t), ctypes.c_void_p,
        ctypes.c_size_t,
    ]
    call.restype = ctypes.c_int
    buf = ctypes.create_string_buffer(buf_size)
    size = ctypes.c_size_t(buf_size)
    if call(key.encode("ascii"), buf, ctypes.byref(size), None, 0) != 0:
        return None
    return buf.raw[: size.value] if 0 < size.value <= buf_size else None


def sysctl_string(key):
    """Read one bounded C string afresh; integer sysctl values are not text."""
    try:
        raw = _sysctl_raw(key, 4096)
        if not raw or not raw.endswith(b"\0") or b"\0" in raw[:-1]:
            return None
        return raw[:-1].decode("utf-8").strip() or None
    except AttributeError, OSError, UnicodeError, ValueError:
        return None


def sysctl_int(key):
    """Read one 32-bit or 64-bit integer sysctl value without spawning /usr/sbin/sysctl."""
    try:
        raw = _sysctl_raw(key, 8)
        return int.from_bytes(raw, "little", signed=False) if raw and len(raw) in (4, 8) else None
    except AttributeError, OSError, ValueError:
        return None


def cached_sysctl_string(key: str) -> str | None:
    val = _STATIC_CACHE.setdefault(key, sysctl_string(key)) if key not in _STATIC_CACHE else _STATIC_CACHE[key]
    return val if isinstance(val, str) else None


def cached_sysctl_int(key: str) -> int | None:
    val = _STATIC_CACHE.setdefault(key, sysctl_int(key)) if key not in _STATIC_CACHE else _STATIC_CACHE[key]
    return val if type(val) is int else None


def boot_id():
    import ctypes

    cdll_id = id(ctypes.CDLL)
    if (cached := _BOOT_ID_CACHE.get(cdll_id)) is not None:
        return cached
    try:
        raw = _sysctl_raw("kern.bootsessionuuid", 128)
        value = raw.rstrip(b"\0").decode("ascii") if raw else ""
        parsed = str(uuid.UUID(value)) if value else None
    except AttributeError, OSError, UnicodeError, ValueError:
        return None
    if parsed is not None and len(_BOOT_ID_CACHE) < 4:
        _BOOT_ID_CACHE[cdll_id] = parsed
    return parsed


def microseconds(value):
    if isinstance(value, bool) or not isinstance(value, (int, float)) or not math.isfinite(value) or value < 0:
        raise ValueError("invalid_native_time")
    return round(value * 1_000_000)


def _host_vm_swap() -> tuple[int | None, int | None, int | None, int | None]:
    """One host_statistics64 read of Swapins/Swapouts. Pageins are not swap."""
    import ctypes

    c_u32, c_u64 = ctypes.c_uint, ctypes.c_uint64

    class _VmStatistics64(ctypes.Structure):
        _fields_ = [
            ("free_count", c_u32), ("active_count", c_u32), ("inactive_count", c_u32),
            ("wire_count", c_u32), ("zero_fill_count", c_u64), ("reactivations", c_u64),
            ("pageins", c_u64), ("pageouts", c_u64), ("faults", c_u64), ("cow_faults", c_u64),
            ("lookups", c_u64), ("hits", c_u64), ("purges", c_u64), ("purgeable_count", c_u32),
            ("speculative_count", c_u32), ("decompressions", c_u64), ("compressions", c_u64),
            ("swapins", c_u64), ("swapouts", c_u64), ("compressor_page_count", c_u32),
            ("throttled_count", c_u32), ("external_page_count", c_u32),
            ("internal_page_count", c_u32), ("total_uncompressed_pages_in_compressor", c_u64),
        ]

    try:
        raw_libc = ctypes.CDLL(None)
    except OSError, TypeError:
        return None, None, None, None
    libc = bind_signatures(
        raw_libc,
        {
            "mach_host_self": ([], c_u32),
            "host_statistics64": ([c_u32, ctypes.c_int, ctypes.c_void_p, ctypes.POINTER(c_u32)], ctypes.c_int),
            "host_page_size": ([c_u32, ctypes.POINTER(ctypes.c_size_t)], ctypes.c_int),
            "mach_port_deallocate": ([c_u32, c_u32], ctypes.c_int),
        },
    )
    host_port = libc.mach_host_self()
    stats = _VmStatistics64()
    count = c_u32(ctypes.sizeof(stats) // ctypes.sizeof(c_u32))
    try:
        if libc.host_statistics64(host_port, _HOST_VM_INFO64, ctypes.byref(stats), ctypes.byref(count)) != 0:
            return None, None, None, None
        needed = (_VmStatistics64.swapouts.offset + ctypes.sizeof(c_u64)) // 4
        page = ctypes.c_size_t()
        if count.value < needed or libc.host_page_size(host_port, ctypes.byref(page)) != 0 or page.value <= 0:
            return None, None, None, None
        reclaimable = (int(stats.free_count) + int(stats.inactive_count)) * int(page.value)
        return int(page.value), int(stats.swapins), int(stats.swapouts), reclaimable
    finally:
        libc.mach_port_deallocate(c_u32.in_dll(libc, "mach_task_self_").value, host_port)


def vm_available_bytes() -> int | None:
    """Estimate reclaimable memory (free + inactive; Darwin free_count includes speculative)."""
    try:
        page_size, _, _, reclaimable = _host_vm_swap()
    except AttributeError, OSError, ValueError:
        return None
    if type(page_size) is not int or page_size <= 0 or type(reclaimable) is not int or reclaimable < 0:
        return None
    return reclaimable


def swap_snapshot() -> JSONRecord:
    result: JSONRecord = {
        "pswpin": None, "pswpout": None, "page_size_bytes": None,
        "source": {"pswpin": SWAP_IN_SOURCE, "pswpout": SWAP_OUT_SOURCE},
    }
    try:
        page_size, swapins, swapouts, _ = _host_vm_swap()
    except AttributeError, OSError, ValueError:
        return result
    if type(page_size) is not int or page_size <= 0:
        return result
    result["page_size_bytes"] = page_size
    for key, value in (("pswpin", swapins), ("pswpout", swapouts)):
        if type(value) is int and value >= 0:
            result[key] = value
    return result


def _libproc_fn(name: str, argtypes: list):
    import ctypes

    if (fn := _LIBPROC_FNS.get(name)) is None:
        lib = ctypes.CDLL("/usr/lib/libproc.dylib", use_errno=True)
        fn = getattr(lib, name)
        fn.argtypes, fn.restype = argtypes, ctypes.c_int
        _LIBPROC_FNS[name] = fn
    return fn


def uid_pids(uid: int | None = None) -> list[int] | None:
    """List PIDs owned by uid via XNU proc_listpids (~0.09 ms), skipping root/system EPERM."""
    import ctypes
    import os

    target_uid = os.getuid() if uid is None and hasattr(os, "getuid") else uid
    if type(target_uid) is not int or target_uid < 0:
        return None
    try:
        fn = _libproc_fn("proc_listpids", [ctypes.c_uint32, ctypes.c_uint32, ctypes.c_void_p, ctypes.c_int])
        if (byte_hint := fn(_PROC_UID_ONLY, target_uid, None, 0)) <= 0:
            return None
        buf = (ctypes.c_int * (max(byte_hint // 4, 64) + 64))()
        actual = fn(_PROC_UID_ONLY, target_uid, buf, ctypes.sizeof(buf))
        return [int(buf[i]) for i in range(actual // 4) if buf[i] > 0] if actual > 0 else None
    except AttributeError, OSError:
        return None


def has_mapped_inode(pid: int, device: int, inode: int) -> bool | None:
    """Check if (device, inode) is mapped into pid via XNU PROC_PIDREGIONPATHINFO (~0.8 ms)."""
    if type(pid) is not int or pid < 1 or type(inode) is not int or inode < 1:
        return None
    import ctypes
    import struct

    try:
        fn = _libproc_fn(
            "proc_pidinfo",
            [ctypes.c_int, ctypes.c_int, ctypes.c_uint64, ctypes.c_void_p, ctypes.c_int],
        )
        buf = ctypes.create_string_buffer(_REGION_PATH_INFO_SIZE)
        addr, target_dev, saw_any = 0, int(device) & 0xFFFFFFFF, False
        while True:
            if fn(pid, _PROC_PIDREGIONPATHINFO, addr, buf, _REGION_PATH_INFO_SIZE) <= 0:
                return False if saw_any else None
            saw_any = True
            pri_addr, pri_size, vst_dev, vst_ino = struct.unpack_from("<QQI4xQ", buf.raw, 80)
            if vst_ino == inode and vst_dev == target_dev:
                return True
            if pri_addr + pri_size <= addr:
                return False
            addr = pri_addr + pri_size
    except AttributeError, OSError, struct.error:
        return None


def child_pids(ppid: int) -> list[int] | None:
    """List direct child PIDs via XNU proc_listchildpids (~8 us vs ~7 ms full-table scan)."""
    if type(ppid) is not int or ppid < 1:
        return None
    import ctypes

    try:
        fn = _libproc_fn("proc_listchildpids", [ctypes.c_int, ctypes.c_void_p, ctypes.c_int])
        capacity = 128
        while capacity <= 65536:
            buf = (ctypes.c_int * capacity)()
            count = fn(ppid, buf, ctypes.sizeof(buf))
            if count < 0:
                return None
            if count < capacity:
                return [int(buf[i]) for i in range(count) if buf[i] > 0]
            capacity *= 2
        return None
    except AttributeError, OSError:
        return None
