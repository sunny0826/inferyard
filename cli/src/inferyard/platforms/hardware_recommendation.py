"""Hardware-aware starter engine and model recommendation."""

from __future__ import annotations

from collections.abc import Callable
from copy import deepcopy

from inferyard._io import parse_version as _parse_version
from inferyard.platforms.polystrata_sizing import (
    DEFAULT_RUNTIME_DISK_BYTES, GIB, load_starter_catalog, polystrata_total_disk_bytes,
)
from inferyard.platforms.starter_ranking import (
    fallback_fit_level, polystrata_fit_level, select_benchmark_starter_cards,
)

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
_NINFER_NAME_TAGS = ("rtx 20", "rtx 30", "rtx 40", "rtx 50", "gtx 16")
_SUPPORTED_AMD_ARCH = frozenset({"gfx1030", "gfx1100", "gfx1101", "gfx1151", "gfx1200", "gfx1201"})
_BLOCKED_NULL_FIELDS = (
    "engine", "backend", "model_id", "model_title", "family", "size", "engine_core", "model_format",
    "fit_level", "recommended_context", "estimated_download_bytes", "estimated_ram_bytes", "gpu",
)
_load_catalog = load_starter_catalog


def _valid_bytes(value) -> int | None:
    return value if type(value) is int and value >= 0 else None


def _nvidia_gpu_summary(dev: dict, vram: int | None) -> dict:
    return {
        "vendor": "nvidia", "name": dev.get("name"), "vram_bytes": vram,
        **{k: v.strip() for k in ("driver_version", "compute_capability") if isinstance(v := dev.get(k), str) and v.strip()},
    }


def _apple_metal_gpu_summary(hardware: dict) -> dict | None:
    if hardware.get("platform") != "Darwin" or hardware.get("apple_silicon") is not True:
        return None
    devices = (hardware.get("gpu") or {}).get("devices") or []
    if (metal_dev := next((d for d in devices if d.get("metal_supported") is True), None)) is None:
        return None
    return {
        "vendor": "apple", "name": metal_dev.get("name"), "vram_bytes": None,
        "unified_memory_bytes": _valid_bytes(hardware.get("memory_total_bytes")),
    }


def _optional_evidence(model: dict, *, backend: str | None = None) -> dict:
    if backend == "cpu":
        bench, args = model.get("cpu_benchmark"), model.get("cpu_recommended_args")
    else:
        bb, ab = model.get("benchmark_backends"), model.get("recommended_args_backends")
        bench = None if isinstance(bb, list) and backend not in bb else model.get("benchmark")
        args = None if isinstance(ab, list) and backend not in ab else model.get("recommended_args")
    return {
        **({"benchmark": deepcopy(bench)} if isinstance(bench, dict) else {}),
        **({"recommended_args": [str(a) for a in args]} if isinstance(args, list) and args else {}),
    }


def _evaluate_catalog_models(
    models: list[dict], *, system: str | None, backend: str, ram_capacity: int, disk_free: int,
    ram_available: int | None, vram: int | None = None, engine_override: str | None = None,
    family_override: str | None = None, check_platforms: bool = False, check_vram: bool = False,
) -> tuple[list[dict], list[str]]:
    fitting, reasons = [], []
    for model in models:
        if check_platforms and isinstance(platforms := model.get("platforms"), dict) and backend not in (platforms.get(system) or ()):
            continue
        min_vram = model.get("min_vram_bytes") if check_vram else None
        has_min_vram = type(min_vram) is int and min_vram > 0
        if has_min_vram and (vram is None or vram < max(0, min_vram - _VRAM_TIER_TOLERANCE)):
            reasons.append("insufficient_vram")
            continue
        max_vram = model.get("max_vram_bytes") if check_vram else None
        if type(max_vram) is int and max_vram > 0 and vram is not None and vram > max_vram:
            continue
        if ram_capacity < model["min_ram_bytes"]:
            reasons.append("insufficient_ram")
            continue
        if disk_free < model["min_disk_bytes"]:
            reasons.append("insufficient_disk")
            continue
        fit_level = fallback_fit_level(
            ram_capacity=ram_capacity, ram_available=ram_available, min_ram_bytes=model["min_ram_bytes"],
            disk_free=disk_free, min_disk_bytes=model["min_disk_bytes"],
        )
        if has_min_vram and vram is not None and vram < min_vram + _VRAM_TIER_TOLERANCE:
            fit_level = "tight"
        engine = engine_override or model["engine"]
        fitting.append({
            "engine": engine, "backend": backend, "model_id": model["id"], "model_title": model["title"],
            "family": family_override or engine, "size": None, "engine_core": None,
            "model_format": model["model_format"], "fit_level": fit_level,
            "recommended_context": model["recommended_context"],
            "estimated_download_bytes": model["download_bytes"],
            "estimated_ram_bytes": model["min_ram_bytes"], "quality_rank": model["quality_rank"],
            **_optional_evidence(model, backend=backend),
        })
    fitting.sort(key=lambda item: item["quality_rank"], reverse=True)
    return fitting, list(dict.fromkeys(reasons))


def _evaluate_mlx_models(hardware: dict, catalog: dict, ram_capacity: int, disk_free: int, *, ram_available: int | None = None):
    mlx_gpu = _apple_metal_gpu_summary(hardware)
    os_ver = _parse_version(hardware.get("os_version"))
    if mlx_gpu is None or os_ver is None or os_ver < _MIN_MACOS_METAL:
        return [], [], None
    fitting, reasons = _evaluate_catalog_models(
        catalog.get("mlx_models") or [], system=hardware.get("platform"), backend="metal",
        ram_capacity=ram_capacity, disk_free=disk_free, ram_available=ram_available,
    )
    return fitting, reasons, mlx_gpu


def _evaluate_ninfer_models(hardware: dict, catalog: dict, ram_capacity: int, disk_free: int, *, ram_available: int | None = None):
    if hardware.get("platform") != "Windows":
        return [], [], None
    best_dev, best_vram = None, 0
    for dev in (hardware.get("gpu") or {}).get("devices") or []:
        if dev.get("vendor") not in (None, "nvidia") or not (vram := _valid_bytes(dev.get("memory_total_bytes"))):
            continue
        cap = _parse_version(dev.get("compute_capability"))
        if cap is not None and (len(cap) < 2 or (cap[0], cap[1]) < _MIN_NVIDIA_COMPUTE):
            continue
        if cap is None and not any(t in str(dev.get("name") or "").lower() for t in _NINFER_NAME_TAGS):
            continue
        if vram > best_vram:
            best_vram, best_dev = vram, dev
    if best_dev is None:
        return [], [], None
    fitting, reasons = _evaluate_catalog_models(
        catalog.get("ninfer_models") or [], system="Windows", backend="cuda",
        ram_capacity=ram_capacity, disk_free=disk_free, ram_available=ram_available,
        vram=best_vram, engine_override="ninfer", family_override="ninfer", check_vram=True,
    )
    return fitting, reasons, _nvidia_gpu_summary(best_dev, best_vram)


def _effective_disk(hardware: dict) -> tuple[int | None, list[str]]:
    if "models_disk_free_bytes" in hardware:
        if (models_disk := _valid_bytes(hardware.get("models_disk_free_bytes"))) is not None:
            return models_disk, []
        reason = (hardware.get("missing") or {}).get("models_disk_free_bytes")
        return None, ([reason] if reason else [])
    return _valid_bytes(hardware.get("disk_free_bytes")), []


def _mac_metal_budget_bytes(ram_total_bytes: int) -> int:
    ws = int(ram_total_bytes * _MAC_GPU_SHARE)
    return min(ws, int(ram_total_bytes * (1.0 - _MAC_RESIDENT_LEAVE_SHARE))) if ram_total_bytes >= _MAC_BIG_RAM_BYTES else ws


def _collect_polystrata_accelerators(hardware: dict) -> tuple[list[tuple[str, dict]], list[str]]:
    system, devices = hardware.get("platform"), (hardware.get("gpu") or {}).get("devices") or []
    if system == "Darwin":
        if hardware.get("apple_silicon") is not True:
            return [], ["apple_silicon_required"]
        if (gpu := _apple_metal_gpu_summary(hardware)) is None:
            return [], ["metal_not_supported"]
        if (os_ver := _parse_version(hardware.get("os_version"))) is None:
            return [], ["macos_version_unverified"]
        return ([], ["macos_version_below_15"]) if os_ver < _MIN_MACOS_METAL else ([("metal", gpu)], [])
    if system not in ("Linux", "Windows"):
        return [], ["unsupported_platform"]

    best_by_backend: dict[str, tuple[int, dict]] = {}
    notes: list[str] = []
    for dev in devices:
        vendor, vram = dev.get("vendor"), _valid_bytes(dev.get("memory_total_bytes"))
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
            backend, summary = "cuda", _nvidia_gpu_summary(dev, vram)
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
    if (metal_gpu := _apple_metal_gpu_summary(hardware)) is not None:
        return "metal", metal_gpu
    nv_devs = [
        d for d in ((hardware.get("gpu") or {}).get("devices") or [])
        if d.get("vendor") in (None, "nvidia") and _valid_bytes(d.get("memory_total_bytes"))
    ]
    if nv_devs:
        best = max(nv_devs, key=lambda d: _valid_bytes(d.get("memory_total_bytes")) or 0)
        return "cuda", _nvidia_gpu_summary(best, _valid_bytes(best.get("memory_total_bytes")))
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
                vram is None or vram < max(0, min_vram - _VRAM_TIER_TOLERANCE)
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

    fitting = sorted(best_by_model.values(), key=lambda i: (i["quality_rank"], i["_vram_sort"], i["_backend_prio"]), reverse=True)
    return fitting, list(dict.fromkeys(rejection_reasons))


def _public_item(item: dict, *, tier: str | None = None) -> dict:
    return {
        **{k: v for k, v in item.items() if k != "quality_rank" and not k.startswith("_")},
        **({"tier": tier} if tier is not None else {}),
    }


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
        if accelerators and ram_total is not None else ([], [])
    )
    if accelerators and ram_total is None:
        notes.append("total_memory_unverified")

    mlx_fits, mlx_rejects, mlx_gpu = _evaluate_mlx_models(hardware, cat, ram_capacity, disk_free, ram_available=ram_available)
    ninfer_fits, ninfer_rejects, ninfer_gpu = _evaluate_ninfer_models(hardware, cat, ram_capacity, disk_free, ram_available=ram_available)
    fb_backend, fb_gpu = _fallback_accelerator(hardware)
    fb_vram = (fb_gpu or {}).get("vram_bytes") if isinstance(fb_gpu, dict) else None
    fallback_fits, fallback_rejects = _evaluate_catalog_models(
        cat["fallback_models"], system=hardware.get("platform"), backend=fb_backend,
        ram_capacity=ram_capacity, disk_free=disk_free, ram_available=ram_available,
        vram=fb_vram, family_override="llama-cpp", check_platforms=True, check_vram=True,
    )
    if not (poly_fits or mlx_fits or ninfer_fits or fallback_fits):
        all_rejects = (*poly_rejects, *mlx_rejects, *ninfer_rejects, *fallback_rejects)
        return _blocked_result(
            "insufficient_disk_space" if "insufficient_disk" in all_rejects else "insufficient_host_memory",
            disk_free, notes,
        )

    chosen, alt_pairs, poly_tiers = select_benchmark_starter_cards(
        system=hardware.get("platform"), poly_fits=poly_fits, mlx_fits=mlx_fits,
        ninfer_fits=ninfer_fits, fallback_fits=fallback_fits, vram_bytes=fb_vram,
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
            if (page_file := _valid_bytes(hardware.get("page_file_total_bytes"))) is not None and page_file < 16 * GIB:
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
