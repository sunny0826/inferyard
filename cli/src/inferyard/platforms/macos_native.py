"""Small, bounded macOS native queries shared by identity and resource collectors."""

import math
import subprocess
import uuid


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


def sysctl_string(key):
    """Read one bounded C string afresh; integer sysctl values are not text."""
    import ctypes

    if not isinstance(key, str) or not key or "\0" in key:
        return None
    try:
        name = key.encode("ascii")
        libc = ctypes.CDLL(None, use_errno=True)
        call = libc.sysctlbyname
        call.argtypes = [
            ctypes.c_char_p,
            ctypes.c_void_p,
            ctypes.POINTER(ctypes.c_size_t),
            ctypes.c_void_p,
            ctypes.c_size_t,
        ]
        call.restype = ctypes.c_int
        buffer = ctypes.create_string_buffer(4096)
        size = ctypes.c_size_t(len(buffer))
        if call(name, buffer, ctypes.byref(size), None, 0) != 0:
            return None
        if not 0 < size.value <= len(buffer):
            return None
        raw = buffer.raw[: size.value]
        if not raw.endswith(b"\0") or b"\0" in raw[:-1]:
            return None
        return raw[:-1].decode("utf-8").strip() or None
    except AttributeError, OSError, UnicodeError, ValueError:
        return None


def sysctl_int(key):
    """Read one 32-bit or 64-bit integer sysctl value without spawning /usr/sbin/sysctl."""
    import ctypes

    if not isinstance(key, str) or not key or "\0" in key:
        return None
    try:
        name = key.encode("ascii")
        libc = ctypes.CDLL(None, use_errno=True)
        call = libc.sysctlbyname
        call.argtypes = [
            ctypes.c_char_p,
            ctypes.c_void_p,
            ctypes.POINTER(ctypes.c_size_t),
            ctypes.c_void_p,
            ctypes.c_size_t,
        ]
        call.restype = ctypes.c_int
        buffer = ctypes.create_string_buffer(8)
        size = ctypes.c_size_t(len(buffer))
        if call(name, buffer, ctypes.byref(size), None, 0) != 0:
            return None
        if size.value in (4, 8):
            return int.from_bytes(buffer.raw[: size.value], "little", signed=False)
        return None
    except AttributeError, OSError, ValueError:
        return None


_STATIC_CACHE: dict[str, object] = {}


def cached_sysctl_string(key: str) -> str | None:
    if key not in _STATIC_CACHE:
        _STATIC_CACHE[key] = sysctl_string(key)
    val = _STATIC_CACHE[key]
    return val if isinstance(val, str) else None


def cached_sysctl_int(key: str) -> int | None:
    if key not in _STATIC_CACHE:
        _STATIC_CACHE[key] = sysctl_int(key)
    val = _STATIC_CACHE[key]
    return val if type(val) is int else None


_BOOT_ID_CACHE: dict[int, str] = {}


def boot_id():
    import ctypes

    cdll_id = id(ctypes.CDLL)
    cached = _BOOT_ID_CACHE.get(cdll_id)
    if cached is not None:
        return cached
    try:
        libc = ctypes.CDLL(None, use_errno=True)
        call = libc.sysctlbyname
        call.argtypes = [
            ctypes.c_char_p,
            ctypes.c_void_p,
            ctypes.POINTER(ctypes.c_size_t),
            ctypes.c_void_p,
            ctypes.c_size_t,
        ]
        call.restype = ctypes.c_int
        size = ctypes.c_size_t(128)
        buffer = ctypes.create_string_buffer(size.value)
        if call(b"kern.bootsessionuuid", buffer, ctypes.byref(size), None, 0) != 0:
            return None
        if not 0 < size.value <= len(buffer):
            return None
        value = buffer.raw[: size.value].rstrip(b"\0").decode("ascii")
    except AttributeError, OSError, UnicodeError:
        return None
    try:
        parsed = str(uuid.UUID(value)) if value else None
    except ValueError:
        return None
    if parsed is not None and len(_BOOT_ID_CACHE) < 4:
        _BOOT_ID_CACHE[cdll_id] = parsed
    return parsed


def microseconds(value):
    if isinstance(value, bool) or not isinstance(value, (int, float)):
        raise ValueError("invalid_native_time")
    if not math.isfinite(value) or value < 0:
        raise ValueError("invalid_native_time")
    return round(value * 1_000_000)


SWAP_IN_SOURCE = "host_statistics64:swapins"
SWAP_OUT_SOURCE = "host_statistics64:swapouts"
_HOST_VM_INFO64 = 4


def _host_vm_swap():
    """One host_statistics64 read of Swapins/Swapouts. Pageins are not swap."""
    import ctypes

    class _VmStatistics64(ctypes.Structure):
        _fields_ = [
            ("free_count", ctypes.c_uint),
            ("active_count", ctypes.c_uint),
            ("inactive_count", ctypes.c_uint),
            ("wire_count", ctypes.c_uint),
            ("zero_fill_count", ctypes.c_uint64),
            ("reactivations", ctypes.c_uint64),
            ("pageins", ctypes.c_uint64),
            ("pageouts", ctypes.c_uint64),
            ("faults", ctypes.c_uint64),
            ("cow_faults", ctypes.c_uint64),
            ("lookups", ctypes.c_uint64),
            ("hits", ctypes.c_uint64),
            ("purges", ctypes.c_uint64),
            ("purgeable_count", ctypes.c_uint),
            ("speculative_count", ctypes.c_uint),
            ("decompressions", ctypes.c_uint64),
            ("compressions", ctypes.c_uint64),
            ("swapins", ctypes.c_uint64),
            ("swapouts", ctypes.c_uint64),
            ("compressor_page_count", ctypes.c_uint),
            ("throttled_count", ctypes.c_uint),
            ("external_page_count", ctypes.c_uint),
            ("internal_page_count", ctypes.c_uint),
            ("total_uncompressed_pages_in_compressor", ctypes.c_uint64),
        ]

    libc = ctypes.CDLL(None)
    host = libc.mach_host_self
    host.argtypes = []
    host.restype = ctypes.c_uint
    stats_call = libc.host_statistics64
    stats_call.argtypes = [
        ctypes.c_uint,
        ctypes.c_int,
        ctypes.c_void_p,
        ctypes.POINTER(ctypes.c_uint),
    ]
    stats_call.restype = ctypes.c_int
    page_call = libc.host_page_size
    page_call.argtypes = [ctypes.c_uint, ctypes.POINTER(ctypes.c_size_t)]
    page_call.restype = ctypes.c_int
    host_port = host()
    stats = _VmStatistics64()
    count = ctypes.c_uint(ctypes.sizeof(stats) // ctypes.sizeof(ctypes.c_uint))
    try:
        if stats_call(host_port, _HOST_VM_INFO64, ctypes.byref(stats), ctypes.byref(count)) != 0:
            return None, None, None, None
        needed = (_VmStatistics64.swapouts.offset + ctypes.sizeof(ctypes.c_uint64)) // 4
        if count.value < needed:
            return None, None, None, None
        page = ctypes.c_size_t()
        if page_call(host_port, ctypes.byref(page)) != 0 or page.value <= 0:
            return None, None, None, None
        reclaimable = (
            int(stats.free_count) + int(stats.inactive_count) + int(stats.speculative_count)
        ) * int(page.value)
        return int(page.value), int(stats.swapins), int(stats.swapouts), reclaimable
    finally:
        _release_host_port(libc, host_port)


def _release_host_port(libc, host_port):
    import ctypes

    task = ctypes.c_uint.in_dll(libc, "mach_task_self_").value
    release = libc.mach_port_deallocate
    release.argtypes = [ctypes.c_uint, ctypes.c_uint]
    release.restype = ctypes.c_int
    release(task, host_port)


def vm_available_bytes() -> int | None:
    """Estimate reclaimable memory (free + inactive + speculative) without spawning vm_stat."""
    try:
        page_size, _, _, reclaimable = _host_vm_swap()
    except AttributeError, OSError, ValueError:
        return None
    if type(page_size) is not int or page_size <= 0 or type(reclaimable) is not int:
        return None
    return reclaimable if reclaimable >= 0 else None


def swap_snapshot():
    sources = {"pswpin": SWAP_IN_SOURCE, "pswpout": SWAP_OUT_SOURCE}
    result = {"pswpin": None, "pswpout": None, "page_size_bytes": None, "source": sources}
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


_LIBPROC_CHILDPIDS = None
_LIBPROC_LISTPIDS = None
_LIBPROC_PIDINFO = None
_PROC_UID_ONLY = 4
_PROC_PIDREGIONPATHINFO = 8
_REGION_PATH_INFO_SIZE = 1272


def uid_pids(uid: int | None = None) -> list[int] | None:
    """List PIDs owned by uid via XNU proc_listpids (~0.09 ms), skipping root/system EPERM."""
    global _LIBPROC_LISTPIDS
    import ctypes
    import os

    target_uid = os.getuid() if uid is None and hasattr(os, "getuid") else uid
    if type(target_uid) is not int or target_uid < 0:
        return None
    try:
        fn = _LIBPROC_LISTPIDS
        if fn is None:
            lib = ctypes.CDLL("/usr/lib/libproc.dylib", use_errno=True)
            fn = lib.proc_listpids
            fn.argtypes = [ctypes.c_uint32, ctypes.c_uint32, ctypes.c_void_p, ctypes.c_int]
            fn.restype = ctypes.c_int
            _LIBPROC_LISTPIDS = fn
        byte_hint = fn(_PROC_UID_ONLY, target_uid, None, 0)
        if byte_hint <= 0:
            return None
        count_cap = max(byte_hint // 4, 64) + 64
        buf = (ctypes.c_int * count_cap)()
        actual_bytes = fn(_PROC_UID_ONLY, target_uid, buf, ctypes.sizeof(buf))
        if actual_bytes <= 0:
            return None
        return [int(buf[i]) for i in range(actual_bytes // 4) if buf[i] > 0]
    except AttributeError, OSError:
        return None


def has_mapped_inode(pid: int, device: int, inode: int) -> bool | None:
    """Check if (device, inode) is mapped into pid via XNU PROC_PIDREGIONPATHINFO (~0.8 ms)."""
    global _LIBPROC_PIDINFO
    if type(pid) is not int or pid < 1 or type(inode) is not int or inode < 1:
        return None
    import ctypes
    import struct

    try:
        fn = _LIBPROC_PIDINFO
        if fn is None:
            lib = ctypes.CDLL("/usr/lib/libproc.dylib", use_errno=True)
            fn = lib.proc_pidinfo
            fn.argtypes = [
                ctypes.c_int,
                ctypes.c_int,
                ctypes.c_uint64,
                ctypes.c_void_p,
                ctypes.c_int,
            ]
            fn.restype = ctypes.c_int
            _LIBPROC_PIDINFO = fn
        buf = ctypes.create_string_buffer(_REGION_PATH_INFO_SIZE)
        addr = 0
        target_dev = int(device) & 0xFFFFFFFF
        saw_any = False
        while True:
            n = fn(pid, _PROC_PIDREGIONPATHINFO, addr, buf, _REGION_PATH_INFO_SIZE)
            if n <= 0:
                return False if saw_any else None
            saw_any = True
            pri_addr, pri_size = struct.unpack_from("<QQ", buf.raw, 80)
            (vst_dev,) = struct.unpack_from("<I", buf.raw, 96)
            (vst_ino,) = struct.unpack_from("<Q", buf.raw, 104)
            if vst_ino == inode and vst_dev == target_dev:
                return True
            next_addr = pri_addr + pri_size
            if next_addr <= addr:
                return False
            addr = next_addr
    except AttributeError, OSError, struct.error:
        return None


def child_pids(ppid: int) -> list[int] | None:
    """List direct child PIDs via XNU proc_listchildpids (~8 us vs ~7 ms full-table scan)."""
    global _LIBPROC_CHILDPIDS
    if type(ppid) is not int or ppid < 1:
        return None
    import ctypes

    try:
        fn = _LIBPROC_CHILDPIDS
        if fn is None:
            lib = ctypes.CDLL("/usr/lib/libproc.dylib", use_errno=True)
            fn = lib.proc_listchildpids
            fn.argtypes = [ctypes.c_int, ctypes.c_void_p, ctypes.c_int]
            fn.restype = ctypes.c_int
            _LIBPROC_CHILDPIDS = fn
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
