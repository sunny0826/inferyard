"""GPU summary helpers and PolyStrata accelerator eligibility checks."""

from __future__ import annotations

from typing import TYPE_CHECKING

from inferyard._io import parse_version as _parse_version

if TYPE_CHECKING:
    from inferyard.contracts.json_digest import JSONRecord, JSONValue

MIN_NVIDIA_COMPUTE = (7, 5)
MIN_NVIDIA_DRIVER_MAJOR = 580
MIN_MACOS_METAL = (15, 0)
SUPPORTED_AMD_ARCH = frozenset({"gfx1030", "gfx1100", "gfx1101", "gfx1151", "gfx1200", "gfx1201"})


def valid_bytes(value: JSONValue) -> int | None:
    return value if type(value) is int and value >= 0 else None


def nvidia_gpu_summary(dev: JSONRecord, vram: int | None) -> JSONRecord:
    return {
        "vendor": "nvidia", "name": dev.get("name"), "vram_bytes": vram,
        **{k: v.strip() for k in ("driver_version", "compute_capability") if isinstance(v := dev.get(k), str) and v.strip()},
    }


def apple_metal_gpu_summary(hardware: JSONRecord) -> JSONRecord | None:
    if hardware.get("platform") != "Darwin" or hardware.get("apple_silicon") is not True:
        return None
    devices = (hardware.get("gpu") or {}).get("devices") or []
    if (metal_dev := next((d for d in devices if d.get("metal_supported") is True), None)) is None:
        return None
    return {
        "vendor": "apple", "name": metal_dev.get("name"), "vram_bytes": None,
        "unified_memory_bytes": valid_bytes(hardware.get("memory_total_bytes")),
    }


def _polystrata_nvidia_candidate(
    dev: JSONRecord, vram: int | None
) -> tuple[tuple[str, int, JSONRecord] | None, str | None]:
    cap, drv = _parse_version(dev.get("compute_capability")), _parse_version(dev.get("driver_version"))
    if not vram:
        return None, "nvidia_vram_unverified"
    if cap is None:
        return None, "nvidia_compute_capability_unverified"
    if len(cap) < 2 or (cap[0], cap[1]) < MIN_NVIDIA_COMPUTE:
        return None, "nvidia_compute_capability_unsupported"
    if drv is None:
        return None, "nvidia_driver_version_unverified"
    if drv[0] < MIN_NVIDIA_DRIVER_MAJOR:
        return None, "nvidia_driver_too_old"
    return ("cuda", vram, nvidia_gpu_summary(dev, vram)), None


def _polystrata_device_candidate(dev: JSONRecord) -> tuple[tuple[str, int, JSONRecord] | None, str | None]:
    vendor, vram = dev.get("vendor"), valid_bytes(dev.get("memory_total_bytes"))
    if vendor in (None, "nvidia"):
        return _polystrata_nvidia_candidate(dev, vram)
    if vendor != "amd":
        return None, None
    arch = dev.get("arch_family")
    if not vram:
        return None, "amd_vram_unverified"
    if arch not in SUPPORTED_AMD_ARCH:
        return None, "amd_arch_unsupported"
    return ("hip", vram, {"vendor": "amd", "name": dev.get("name"), "vram_bytes": vram, "arch_family": arch}), None


def _darwin_polystrata_accelerators(hardware: JSONRecord) -> tuple[list[tuple[str, JSONRecord]], list[str]]:
    if hardware.get("apple_silicon") is not True:
        return [], ["apple_silicon_required"]
    if (gpu := apple_metal_gpu_summary(hardware)) is None:
        return [], ["metal_not_supported"]
    if (os_ver := _parse_version(hardware.get("os_version"))) is None:
        return [], ["macos_version_unverified"]
    return ([], ["macos_version_below_15"]) if os_ver < MIN_MACOS_METAL else ([("metal", gpu)], [])


def collect_polystrata_accelerators(hardware: JSONRecord) -> tuple[list[tuple[str, JSONRecord]], list[str]]:
    system = hardware.get("platform")
    if system == "Darwin":
        return _darwin_polystrata_accelerators(hardware)
    if system not in ("Linux", "Windows"):
        return [], ["unsupported_platform"]

    devices = (hardware.get("gpu") or {}).get("devices") or []
    best_by_backend: dict[str, tuple[int, JSONRecord]] = {}
    notes: list[str] = []
    for dev in devices:
        candidate, note = _polystrata_device_candidate(dev)
        if note is not None:
            notes.append(note)
        if candidate is None:
            continue
        backend, vram, summary = candidate
        prev = best_by_backend.get(backend)
        if prev is None or vram > prev[0]:
            best_by_backend[backend] = (vram, summary)

    if not best_by_backend:
        return [], list(dict.fromkeys(notes))
    ordered = sorted(best_by_backend.items(), key=lambda i: (i[1][0], 1 if i[0] == "cuda" else 0), reverse=True)
    return [(b, entry[1]) for b, entry in ordered], []
