"""Native macOS IOKit IOAccelerator queries without spawning system_profiler."""

from __future__ import annotations

from copy import deepcopy

_GPU_CACHE: dict[bool, dict] = {}


def _load_frameworks():
    import ctypes

    core = ctypes.CDLL("/System/Library/Frameworks/CoreFoundation.framework/CoreFoundation")
    iokit = ctypes.CDLL("/System/Library/Frameworks/IOKit.framework/IOKit")
    iokit.IOServiceMatching.argtypes = [ctypes.c_char_p]
    iokit.IOServiceMatching.restype = ctypes.c_void_p
    iokit.IOServiceGetMatchingServices.argtypes = [
        ctypes.c_uint32,
        ctypes.c_void_p,
        ctypes.POINTER(ctypes.c_uint32),
    ]
    iokit.IOServiceGetMatchingServices.restype = ctypes.c_int
    iokit.IOIteratorNext.argtypes = [ctypes.c_uint32]
    iokit.IOIteratorNext.restype = ctypes.c_uint32
    iokit.IOObjectRelease.argtypes = [ctypes.c_uint32]
    iokit.IOObjectRelease.restype = ctypes.c_int
    iokit.IORegistryEntrySearchCFProperty.argtypes = [
        ctypes.c_uint32,
        ctypes.c_char_p,
        ctypes.c_void_p,
        ctypes.c_void_p,
        ctypes.c_uint32,
    ]
    iokit.IORegistryEntrySearchCFProperty.restype = ctypes.c_void_p
    core.CFStringCreateWithCString.argtypes = [ctypes.c_void_p, ctypes.c_char_p, ctypes.c_uint32]
    core.CFStringCreateWithCString.restype = ctypes.c_void_p
    core.CFStringGetCString.argtypes = [
        ctypes.c_void_p,
        ctypes.c_char_p,
        ctypes.c_long,
        ctypes.c_uint32,
    ]
    core.CFStringGetCString.restype = ctypes.c_bool
    core.CFDataGetLength.argtypes = [ctypes.c_void_p]
    core.CFDataGetLength.restype = ctypes.c_long
    core.CFDataGetBytePtr.argtypes = [ctypes.c_void_p]
    core.CFDataGetBytePtr.restype = ctypes.c_void_p
    core.CFGetTypeID.argtypes = [ctypes.c_void_p]
    core.CFGetTypeID.restype = ctypes.c_ulong
    core.CFStringGetTypeID.restype = ctypes.c_ulong
    core.CFDataGetTypeID.restype = ctypes.c_ulong
    core.CFNumberGetTypeID.restype = ctypes.c_ulong
    core.CFNumberGetValue.argtypes = [ctypes.c_void_p, ctypes.c_int, ctypes.c_void_p]
    core.CFNumberGetValue.restype = ctypes.c_bool
    core.CFRelease.argtypes = [ctypes.c_void_p]
    core.CFRelease.restype = None
    return core, iokit


def _search_property(core, iokit, entry: int, name: str):
    import ctypes

    key = core.CFStringCreateWithCString(None, name.encode("utf-8"), 0x08000100)
    if not key:
        return None
    try:
        ref = iokit.IORegistryEntrySearchCFProperty(entry, b"IOService", key, None, 0)
        if not ref:
            # Search parent PCI/AGX nub when property lives on parent IOService node (3 = recursive+parents).
            ref = iokit.IORegistryEntrySearchCFProperty(entry, b"IOService", key, None, 3)
        if not ref:
            return None
        try:
            tid = core.CFGetTypeID(ref)
            if tid == core.CFStringGetTypeID():
                buf = ctypes.create_string_buffer(256)
                if core.CFStringGetCString(ref, buf, 256, 0x08000100):
                    return buf.value.decode("utf-8", errors="replace").strip() or None
                return None
            if tid == core.CFDataGetTypeID():
                length = core.CFDataGetLength(ref)
                if length <= 0 or length > 4096:
                    return None
                raw = ctypes.string_at(core.CFDataGetBytePtr(ref), length)
                if name == "gpu-core-count" and length in (4, 8):
                    val = int.from_bytes(raw, "little", signed=False)
                    return val if val > 0 else None
                text = raw.rstrip(b"\x00").decode("utf-8", errors="replace").strip()
                return text or None
            if tid == core.CFNumberGetTypeID():
                val = ctypes.c_longlong()
                if core.CFNumberGetValue(ref, 11, ctypes.byref(val)):
                    return int(val.value)
                return None
            return None
        finally:
            core.CFRelease(ref)
    finally:
        core.CFRelease(key)


def _vendor_from_name(name: str, io_class: str) -> str | None:
    combined = f"{name} {io_class}".lower()
    if "apple" in combined or "agx" in combined:
        return "apple"
    if "amd" in combined or "radeon" in combined:
        return "amd"
    if "intel" in combined:
        return "intel"
    if "nvidia" in combined or "geforce" in combined:
        return "nvidia"
    return None


def iokit_displays(*, unified_memory: bool) -> dict | None:
    """Read macOS GPUs from IOKit IOAccelerator; returns None only if IOKit cannot be called."""
    key = bool(unified_memory)
    if key in _GPU_CACHE:
        return deepcopy(_GPU_CACHE[key])
    import ctypes

    try:
        core, iokit = _load_frameworks()
        matching = iokit.IOServiceMatching(b"IOAccelerator")
        if not matching:
            return None
        iterator = ctypes.c_uint32()
        if iokit.IOServiceGetMatchingServices(0, matching, ctypes.byref(iterator)) != 0:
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
                if any(
                    "paravirt" in str(val or "").lower()
                    for val in (name, io_class, metal_plugin)
                ):
                    supported = None
                else:
                    supported = bool(isinstance(metal_plugin, str) and metal_plugin.strip())
                vendor = _vendor_from_name(name, str(io_class))
                devices.append(
                    {
                        "vendor": vendor,
                        "name": name,
                        "cores": cores,
                        "metal_supported": supported,
                        "memory_kind": "shared_host" if unified_memory else "unmeasured",
                        "memory_total_bytes": None,
                        "memory_free_bytes": None,
                        "missing": {
                            **({"vendor": "not_reported"} if vendor is None else {}),
                            **({"cores": "not_reported"} if cores is None else {}),
                            "memory_total_bytes": (
                                "shared_host_memory" if unified_memory else "not_measured"
                            ),
                            "memory_free_bytes": "not_measured",
                            **({"metal_supported": "not_reported"} if supported is None else {}),
                        },
                    }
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
