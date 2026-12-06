"""Native macOS IOKit IOAccelerator queries without spawning system_profiler."""

from __future__ import annotations

from copy import deepcopy

from inferyard.platforms.macos_native import (
    apple_display_device,
    cf_cstr,
    infer_gpu_vendor,
    load_cf_iokit,
)

_GPU_CACHE: dict[bool, dict] = {}


def _load_frameworks():
    import ctypes as c

    return load_cf_iokit(
        {
            "CFStringCreateWithCString": ([c.c_void_p, c.c_char_p, c.c_uint32], c.c_void_p),
            "CFStringGetCString": ([c.c_void_p, c.c_char_p, c.c_long, c.c_uint32], c.c_bool),
            "CFDataGetLength": ([c.c_void_p], c.c_long),
            "CFDataGetBytePtr": ([c.c_void_p], c.c_void_p),
            "CFGetTypeID": ([c.c_void_p], c.c_ulong),
            "CFStringGetTypeID": ([], c.c_ulong),
            "CFDataGetTypeID": ([], c.c_ulong),
            "CFNumberGetTypeID": ([], c.c_ulong),
            "CFNumberGetValue": ([c.c_void_p, c.c_int, c.c_void_p], c.c_bool),
            "CFRelease": ([c.c_void_p], None),
        },
        {
            "IOServiceMatching": ([c.c_char_p], c.c_void_p),
            "IOServiceGetMatchingServices": ([c.c_uint32, c.c_void_p, c.POINTER(c.c_uint32)], c.c_int),
            "IOIteratorNext": ([c.c_uint32], c.c_uint32),
            "IOObjectRelease": ([c.c_uint32], c.c_int),
            "IORegistryEntrySearchCFProperty": (
                [c.c_uint32, c.c_char_p, c.c_void_p, c.c_void_p, c.c_uint32],
                c.c_void_p,
            ),
        },
    )


def _search_property(core, iokit, entry: int, name: str):
    import ctypes

    key = core.CFStringCreateWithCString(None, name.encode("utf-8"), 0x08000100)
    if not key:
        return None
    try:
        ref = iokit.IORegistryEntrySearchCFProperty(entry, b"IOService", key, None, 0)
        if not ref:
            ref = iokit.IORegistryEntrySearchCFProperty(entry, b"IOService", key, None, 3)
        if not ref:
            return None
        try:
            tid = core.CFGetTypeID(ref)
            if tid == core.CFStringGetTypeID():
                return cf_cstr(core, ref, errors="replace", strip=True)
            if tid == core.CFDataGetTypeID():
                length = core.CFDataGetLength(ref)
                if not 0 < length <= 4096:
                    return None
                raw = ctypes.string_at(core.CFDataGetBytePtr(ref), length)
                if name == "gpu-core-count" and length in (4, 8):
                    val = int.from_bytes(raw, "little", signed=False)
                    return val if val > 0 else None
                return raw.rstrip(b"\x00").decode("utf-8", errors="replace").strip() or None
            if tid == core.CFNumberGetTypeID():
                val = ctypes.c_longlong()
                return int(val.value) if core.CFNumberGetValue(ref, 11, ctypes.byref(val)) else None
            return None
        finally:
            core.CFRelease(ref)
    finally:
        core.CFRelease(key)


def iokit_displays(*, unified_memory: bool) -> dict | None:
    """Read macOS GPUs from IOKit IOAccelerator; returns None only if IOKit cannot be called."""
    key = bool(unified_memory)
    if key in _GPU_CACHE:
        return deepcopy(_GPU_CACHE[key])
    import ctypes

    try:
        core, iokit = _load_frameworks()
        matching = iokit.IOServiceMatching(b"IOAccelerator")
        iterator = ctypes.c_uint32()
        if not matching or iokit.IOServiceGetMatchingServices(0, matching, ctypes.byref(iterator)) != 0:
            return None
        devices: list[dict] = []
        try:
            while entry := iokit.IOIteratorNext(iterator.value):
                try:
                    model = _search_property(core, iokit, entry, "model")
                    io_class = _search_property(core, iokit, entry, "IOClass") or ""
                    metal_plugin = _search_property(core, iokit, entry, "MetalPluginName")
                    cores_raw = _search_property(core, iokit, entry, "gpu-core-count")
                finally:
                    iokit.IOObjectRelease(entry)
                name = str(model).strip() if isinstance(model, str) and model.strip() else ""
                if not name:
                    continue
                cores = cores_raw if isinstance(cores_raw, int) and cores_raw > 0 else None
                paravirt = any("paravirt" in str(v or "").lower() for v in (name, io_class, metal_plugin))
                supported = None if paravirt else bool(isinstance(metal_plugin, str) and metal_plugin.strip())
                devices.append(
                    apple_display_device(infer_gpu_vendor(name, io_class), name, cores, supported, unified_memory)
                )
        finally:
            if iterator.value:
                iokit.IOObjectRelease(iterator.value)
    except (AttributeError, OSError, ValueError):
        return None
    result = (
        {"status": "observed", "source": "iokit:IOAccelerator", "devices": devices}
        if devices
        else {"status": "unavailable", "reason": "no_accelerator_devices", "devices": []}
    )
    _GPU_CACHE[key] = result
    return deepcopy(result)
