"""Hardware-aware starter engine and model recommendation."""

from __future__ import annotations

from collections.abc import Callable
import re

from inferyard.platforms.polystrata_sizing import (
    DEFAULT_RUNTIME_DISK_BYTES,
    GIB,
    load_starter_catalog,
    polystrata_total_disk_bytes,
)
from inferyard.platforms.starter_mlx import (
    apple_metal_gpu_summary,
    evaluate_fallback_models,
    evaluate_mlx_models,
    evaluate_ninfer_models,
    nvidia_gpu_summary,
)
from inferyard.platforms.starter_ranking import polystrata_fit_level, select_benchmark_starter_cards

STARTER_DEFINITION = "starter-recommendation.v1"
_MIN_NVIDIA_COMPUTE = (7, 5)
_MIN_NVIDIA_DRIVER_MAJOR = 580
_MIN_MACOS_METAL = (15, 0)
_PC_RAM_TOLERANCE = int(1.5 * GIB)
_VRAM_TIER_TOLERANCE = 512 * 1024**2
_POLY_RAM_BESIDE_GB = 10.0
_POLY_RAM_TOLERANCE_GB = 4.0
_GIB_TO_GB = 1.073741824
_MAC_GPU_SHARE = 0.75
_MAC_RESIDENT_LEAVE_SHARE = 0.30
_MAC_BIG_RAM_BYTES = 64 * GIB
_SUPPORTED_AMD_ARCH = frozenset({"gfx1030", "gfx1100", "gfx1101", "gfx1151", "gfx1200", "gfx1201"})
_VERSION_PART_RE = re.compile(r"\d+")
_BLOCKED_NULL_FIELDS = (
    "engine", "backend", "model_id", "model_title", "family", "size", "engine_core",
    "model_format", "fit_level", "recommended_context", "estimated_download_bytes",
    "estimated_ram_bytes", "gpu",
)
_load_catalog = load_starter_catalog


def _valid_bytes(value) -> int | None:
    return value if type(value) is int and value >= 0 else None


def _parse_version(raw) -> tuple[int, ...] | None:
    if not isinstance(raw, str) or not raw.strip():
        return None
    parts = _VERSION_PART_RE.findall(raw.strip())
    return tuple(int(p) for p in parts[:3]) if parts else None


def _effective_disk(hardware: dict) -> tuple[int | None, list[str]]:
    if "models_disk_free_bytes" in hardware:
        if (models_disk := _valid_bytes(hardware.get("models_disk_free_bytes"))) is not None:
            return models_disk, []
        reason = (hardware.get("missing") or {}).get("models_disk_free_bytes")
        return None, ([reason] if reason else [])
    return _valid_bytes(hardware.get("disk_free_bytes")), []


def _mac_metal_budget_bytes(ram_total_bytes: int) -> int:
    """Upstream metal/setup_mac.py resident working-set budget (in decimal bytes)."""
    ws = int(ram_total_bytes * _MAC_GPU_SHARE)
    return min(ws, int(ram_total_bytes * (1.0 - _MAC_RESIDENT_LEAVE_SHARE))) if ram_total_bytes >= _MAC_BIG_RAM_BYTES else ws


def _collect_polystrata_accelerators(hardware: dict) -> tuple[list[tuple[str, dict]], list[str]]:
    system, devices = hardware.get("platform"), (hardware.get("gpu") or {}).get("devices") or []
    if system == "Darwin":
        if hardware.get("apple_silicon") is not True:
            return [], ["apple_silicon_required"]
        if (gpu := apple_metal_gpu_summary(hardware, valid_bytes=_valid_bytes)) is None:
            return [], ["metal_not_supported"]
        if (os_ver := _parse_version(hardware.get("os_version"))) is None:
            return [], ["macos_version_unverified"]
        return ([], ["macos_version_below_15"]) if os_ver < _MIN_MACOS_METAL else ([("metal", gpu)], [])
    if system not in ("Linux", "Windows"):
        return [], ["unsupported_platform"]

    best_by_backend: dict[str, tuple[int, dict]] = {}
    notes: list[str] = []
    for dev in devices:
        vendor = dev.get("vendor")
        vram = _valid_bytes(dev.get("memory_total_bytes"))
        if vendor in (None, "nvidia"):
            cap, drv = _parse_version(dev.get("compute_capability")), _parse_version(dev.get("driver_version"))
            err = (
                "nvidia_vram_unverified" if not vram
                else "nvidia_compute_capability_unverified" if cap is None
                else "nvidia_compute_capability_unsupported" if len(cap) < 2 or (cap[0], cap[1]) < _MIN_NVIDIA_COMPUTE
                else "nvidia_driver_version_unverified" if drv is None
                else "nvidia_driver_too_old" if drv[0] < _MIN_NVIDIA_DRIVER_MAJOR
                else None
            )
            if err:
                notes.append(err)
                continue
            backend, summary = "cuda", nvidia_gpu_summary(dev, vram)
        elif vendor == "amd":
            arch = dev.get("arch_family")
            if not vram or arch not in _SUPPORTED_AMD_ARCH:
                notes.append("amd_vram_unverified" if not vram else "amd_arch_unsupported")
                continue
            backend, summary = "hip", {"vendor": "amd", "name": dev.get("name"), "vram_bytes": vram, "arch_family": arch}
        else:
            continue
        prev = best_by_backend.get(backend)
        if prev is None or vram > prev[0]:
            best_by_backend[backend] = (vram, summary)

    if not best_by_backend:
        return [], list(dict.fromkeys(notes))
    ordered = sorted(best_by_backend.items(), key=lambda i: (i[1][0], 1 if i[0] == "cuda" else 0), reverse=True)
    return [(b, entry[1]) for b, entry in ordered], []


def _poly_ram_need_gb(model: dict, vram_bytes: int | None) -> float:
    """Upstream setup.py poly_ram_need() in decimal GB using measured VRAM in GiB."""
    vram_gib, beside_gib = (vram_bytes or 0) / GIB, float(model.get("vram_beside_gib", 12.0))
    arena_gb = int(model["arena_bytes"]) / 1e9
    return arena_gb - min(arena_gb, max(0.0, vram_gib - beside_gib) * _GIB_TO_GB) + _POLY_RAM_BESIDE_GB


def _estimated_ram_bytes(model: dict, backend: str, vram_bytes: int | None) -> int:
    if backend == "metal":
        return int(model["mac_resident_bytes"])
    return int(model["ram_needed_bytes"]) if model.get("engine_core") == "strata" else int(_poly_ram_need_gb(model, vram_bytes) * 1e9)


def _recommended_context(backend: str, capacity_bytes: int | None) -> int:
    cap = capacity_bytes or 0
    if backend == "metal":
        return 32768 if cap < 96 * GIB else 65536
    return 32768 if cap < 14 * GIB - _VRAM_TIER_TOLERANCE else 65536 if cap < 20 * GIB - _VRAM_TIER_TOLERANCE else 131072


def _fallback_accelerator(hardware: dict) -> tuple[str, dict | None]:
    if (metal_gpu := apple_metal_gpu_summary(hardware, valid_bytes=_valid_bytes)) is not None:
        return "metal", metal_gpu
    nv_devs = [
        d for d in ((hardware.get("gpu") or {}).get("devices") or [])
        if d.get("vendor") in (None, "nvidia") and _valid_bytes(d.get("memory_total_bytes"))
    ]
    if nv_devs:
        best = max(nv_devs, key=lambda d: _valid_bytes(d.get("memory_total_bytes")) or 0)
        return "cuda", nvidia_gpu_summary(best, _valid_bytes(best.get("memory_total_bytes")))
    return "cpu", None


def _evaluate_polystrata(
    hardware: dict, catalog: dict, accelerators: list[tuple[str, dict]],
    ram_total: int, disk_free: int, ram_available: int | None = None,
) -> tuple[list[dict], list[str]]:
    system, runtime_disk = hardware.get("platform"), _valid_bytes(hardware.get("disk_free_bytes"))
    if "models_disk_free_bytes" in hardware and runtime_disk is not None and runtime_disk < DEFAULT_RUNTIME_DISK_BYTES:
        return [], ["insufficient_disk"]
    avx512 = (hardware.get("cpu_features") or {}).get("avx512")
    best_by_model, rejection_reasons = {}, []

    for backend, gpu in accelerators:
        vram = gpu.get("vram_bytes")
        metal_budget = _mac_metal_budget_bytes(ram_total) if backend == "metal" else None
        for model in catalog["polystrata_models"]:
            if backend not in model.get("platforms", {}).get(system, []):
                continue
            min_vram, beside_gib = int(model.get("min_vram_bytes") or 0), float(model.get("vram_beside_gib", 12.0))
            if backend != "metal" and (
                vram is None
                or vram < max(0, min_vram - _VRAM_TIER_TOLERANCE)
                or (model.get("engine_core") == "strata-poly" and (vram / GIB) < beside_gib + 2.0)
            ):
                rejection_reasons.append("insufficient_vram")
                continue
            est_ram, poly_need_gb = _estimated_ram_bytes(model, backend, vram), None
            if backend == "metal":
                ram_ok = metal_budget is not None and est_ram <= metal_budget
            elif model.get("engine_core") == "strata-poly":
                poly_need_gb = _poly_ram_need_gb(model, vram)
                ram_ok = (ram_total / GIB) >= poly_need_gb - _POLY_RAM_TOLERANCE_GB
            else:
                ram_ok = ram_total >= max(0, est_ram - _PC_RAM_TOLERANCE)
            if not ram_ok:
                rejection_reasons.append("insufficient_ram")
                continue
            need_disk = polystrata_total_disk_bytes(model, system=str(system), avx512=avx512)
            if disk_free < need_disk:
                rejection_reasons.append("insufficient_disk")
                continue
            fit_level = polystrata_fit_level(
                backend=backend, engine_core=str(model.get("engine_core") or ""), ram_total=ram_total,
                ram_available=ram_available, est_ram=est_ram, disk_free=disk_free, need_disk=need_disk,
                metal_budget=metal_budget, vram=vram, min_vram=min_vram, beside_gib=beside_gib,
                poly_ram_need_gb=poly_need_gb,
            )
            candidate = {
                "engine": "polystrata", "backend": backend, "model_id": model["id"],
                "model_title": model["title"], "family": model["family"], "size": model["size"],
                "engine_core": model["engine_core"], "model_format": model["model_format"],
                "fit_level": fit_level,
                "recommended_context": _recommended_context(backend, ram_total if backend == "metal" else vram),
                "estimated_download_bytes": model["download_bytes"],
                "estimated_ram_bytes": est_ram, "quality_rank": model["quality_rank"],
                "_gpu": gpu, "_vram_sort": vram or 0, "_backend_prio": 1 if backend == "cuda" else 0,
            }
            prev = best_by_model.get(model["id"])
            if prev is None or (candidate["_vram_sort"], candidate["_backend_prio"]) > (prev["_vram_sort"], prev["_backend_prio"]):
                best_by_model[model["id"]] = candidate

    fitting = sorted(
        best_by_model.values(),
        key=lambda i: (i["quality_rank"], i["_vram_sort"], i["_backend_prio"]),
        reverse=True,
    )
    return fitting, list(dict.fromkeys(rejection_reasons))


def _public_item(item: dict, *, tier: str | None = None) -> dict:
    out = {k: v for k, v in item.items() if k != "quality_rank" and not k.startswith("_")}
    if tier is not None:
        out["tier"] = tier
    return out


def _blocked_result(reason: str, disk_free: int | None, notes: list[str]) -> dict:
    return {
        "definition": STARTER_DEFINITION, "status": "blocked", **dict.fromkeys(_BLOCKED_NULL_FIELDS),
        "disk_free_bytes": disk_free, "reason": reason, "notes": list(dict.fromkeys(notes)), "alternatives": [],
    }


def _recommendation_reason(chosen: dict, poly_rejects: list[str]) -> str:
    if chosen["engine"] == "polystrata":
        return "polystrata_hardware_fit"
    if chosen["engine"] in ("mlx-lm", "vllm", "ninfer") or int(chosen.get("quality_rank") or 0) >= 75:
        return "benchmark_hardware_fit"
    for reject, code in (
        ("insufficient_disk", "fallback_llama_cpp_insufficient_disk_for_polystrata"),
        ("insufficient_ram", "fallback_llama_cpp_insufficient_ram_for_polystrata"),
        ("insufficient_vram", "fallback_llama_cpp_insufficient_vram_for_polystrata"),
    ):
        if reject in poly_rejects:
            return code
    return "fallback_llama_cpp_no_compatible_polystrata_gpu"


def recommend_starter(
    hardware: dict, *, catalog: dict | None = None, xcode_clt_check: Callable[[], bool] | None = None
) -> dict:
    """Recommend default starter engine and model from observed hardware."""
    cat = catalog if catalog is not None else _load_catalog()
    disk_free, notes = _effective_disk(hardware)
    ram_total, ram_available = _valid_bytes(hardware.get("memory_total_bytes")), _valid_bytes(hardware.get("memory_available_bytes"))
    if disk_free is None:
        return _blocked_result("disk_space_unavailable", None, notes)
    if (ram_capacity := ram_total if ram_total is not None else ram_available) is None:
        return _blocked_result("host_memory_unavailable", disk_free, notes)

    accelerators, accel_notes = _collect_polystrata_accelerators(hardware)
    notes.extend(accel_notes)
    poly_fits, poly_rejects = (
        _evaluate_polystrata(hardware, cat, accelerators, ram_total, disk_free, ram_available=ram_available)
        if accelerators and ram_total is not None
        else ([], [])
    )
    if accelerators and ram_total is None:
        notes.append("total_memory_unverified")

    mlx_fits, mlx_rejects, mlx_gpu = evaluate_mlx_models(
        hardware, cat, ram_capacity, disk_free, ram_available=ram_available,
        min_macos_metal=_MIN_MACOS_METAL, parse_version=_parse_version, valid_bytes=_valid_bytes,
    )
    ninfer_fits, ninfer_rejects, ninfer_gpu = evaluate_ninfer_models(
        hardware, cat, ram_capacity, disk_free, ram_available=ram_available,
        parse_version=_parse_version, valid_bytes=_valid_bytes,
    )
    fallback_fits, fallback_rejects, fb_gpu = evaluate_fallback_models(
        hardware, cat, ram_capacity, disk_free, ram_available=ram_available,
        fallback_accelerator=_fallback_accelerator,
    )

    if not (poly_fits or mlx_fits or ninfer_fits or fallback_fits):
        all_rejects = (*poly_rejects, *mlx_rejects, *ninfer_rejects, *fallback_rejects)
        return _blocked_result(
            "insufficient_disk_space" if "insufficient_disk" in all_rejects else "insufficient_host_memory",
            disk_free, notes,
        )

    observed_vram = (fb_gpu or {}).get("vram_bytes") if isinstance(fb_gpu, dict) else None
    chosen, alt_pairs, poly_tiers = select_benchmark_starter_cards(
        system=hardware.get("platform"), poly_fits=poly_fits, mlx_fits=mlx_fits,
        ninfer_fits=ninfer_fits, fallback_fits=fallback_fits, vram_bytes=observed_vram,
    )
    if chosen["engine"] == "polystrata":
        if hardware.get("platform") == "Darwin" and hardware.get("apple_silicon") is True:
            clt = hardware.get("xcode_clt_installed")
            if clt is None and xcode_clt_check is not None:
                clt = bool(xcode_clt_check())
            if clt is False:
                notes.append("xcode_clt_missing")
        if (hardware.get("cpu_features") or {}).get("avx2") is False:
            notes.append("cpu_missing_avx2_experimental_build")
        if hardware.get("platform") == "Windows":
            page_file = _valid_bytes(hardware.get("page_file_total_bytes"))
            if page_file is not None and page_file < 16 * GIB:
                notes.append("windows_page_file_low")
    if ram_available is not None and ram_available < int(chosen["estimated_ram_bytes"] * 0.6):
        notes.append("host_available_memory_tight")

    gpu = chosen.get("_gpu") or (
        mlx_gpu if chosen["engine"] in ("mlx-lm", "vllm") else ninfer_gpu if chosen["engine"] == "ninfer" else fb_gpu
    )
    result = {
        "definition": STARTER_DEFINITION, "status": "recommended", **_public_item(chosen, tier="best"),
        "disk_free_bytes": disk_free, "reason": _recommendation_reason(chosen, poly_rejects),
        "gpu": gpu, "notes": list(dict.fromkeys(notes)),
        "alternatives": [_public_item(item, tier=tier) for item, tier in alt_pairs],
    }
    if poly_fits:
        result["polystrata_models"] = [_public_item(i, tier=poly_tiers.get(i["model_id"])) for i in poly_fits]
    return result
