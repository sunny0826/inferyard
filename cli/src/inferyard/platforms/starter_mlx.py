"""Native directory, NInfer, and GGUF candidate evaluation for starter recommendations."""

from __future__ import annotations

from copy import deepcopy

from inferyard.platforms.starter_ranking import fallback_fit_level

_VRAM_TOLERANCE_BYTES = 512 * 1024**2
_MIN_NINFER_COMPUTE = (7, 5)
_NINFER_NAME_TAGS = ("rtx 20", "rtx 30", "rtx 40", "rtx 50", "gtx 16")


def nvidia_gpu_summary(dev: dict, vram: int | None) -> dict:
    return {
        "vendor": "nvidia", "name": dev.get("name"), "vram_bytes": vram,
        **{k: v.strip() for k in ("driver_version", "compute_capability") if isinstance(v := dev.get(k), str) and v.strip()},
    }


def apple_metal_gpu_summary(hardware: dict, valid_bytes=None) -> dict | None:
    if hardware.get("platform") != "Darwin" or hardware.get("apple_silicon") is not True:
        return None
    devices = (hardware.get("gpu") or {}).get("devices") or []
    if (metal_dev := next((d for d in devices if d.get("metal_supported") is True), None)) is None:
        return None
    return {
        "vendor": "apple", "name": metal_dev.get("name"), "vram_bytes": None,
        "unified_memory_bytes": valid_bytes(hardware.get("memory_total_bytes")) if valid_bytes else None,
    }


def _optional_evidence(model: dict, *, backend: str | None = None) -> dict:
    extra: dict = {}
    if backend == "cpu":
        bench, args = model.get("cpu_benchmark"), model.get("cpu_recommended_args")
    else:
        bb, ab = model.get("benchmark_backends"), model.get("recommended_args_backends")
        bench = None if isinstance(bb, list) and backend not in bb else model.get("benchmark")
        args = None if isinstance(ab, list) and backend not in ab else model.get("recommended_args")
    if isinstance(bench, dict):
        extra["benchmark"] = deepcopy(bench)
    if isinstance(args, list) and args:
        extra["recommended_args"] = [str(arg) for arg in args]
    return extra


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
        if has_min_vram and (vram is None or vram < max(0, min_vram - _VRAM_TOLERANCE_BYTES)):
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
        if has_min_vram and vram is not None and vram < min_vram + _VRAM_TOLERANCE_BYTES:
            fit_level = "tight"
        engine = engine_override or model["engine"]
        fitting.append(
            {
                "engine": engine, "backend": backend, "model_id": model["id"], "model_title": model["title"],
                "family": family_override or engine, "size": None, "engine_core": None,
                "model_format": model["model_format"], "fit_level": fit_level,
                "recommended_context": model["recommended_context"],
                "estimated_download_bytes": model["download_bytes"],
                "estimated_ram_bytes": model["min_ram_bytes"], "quality_rank": model["quality_rank"],
                **_optional_evidence(model, backend=backend),
            }
        )
    fitting.sort(key=lambda item: item["quality_rank"], reverse=True)
    return fitting, list(dict.fromkeys(reasons))


def evaluate_mlx_models(
    hardware: dict, catalog: dict, ram_capacity: int, disk_free: int, *,
    ram_available: int | None = None, min_macos_metal: tuple[int, int] = (15, 0),
    parse_version=None, valid_bytes=None,
) -> tuple[list[dict], list[str], dict | None]:
    """Evaluate Apple Silicon directory-model candidates (mlx-lm and vllm-metal)."""
    mlx_gpu = apple_metal_gpu_summary(hardware, valid_bytes=valid_bytes)
    os_ver = parse_version(hardware.get("os_version")) if parse_version else None
    if mlx_gpu is None or os_ver is None or os_ver < min_macos_metal:
        return [], [], None
    fitting, reasons = _evaluate_catalog_models(
        catalog.get("mlx_models") or [], system=hardware.get("platform"), backend="metal",
        ram_capacity=ram_capacity, disk_free=disk_free, ram_available=ram_available,
    )
    return fitting, reasons, mlx_gpu


def evaluate_ninfer_models(
    hardware: dict, catalog: dict, ram_capacity: int, disk_free: int, *,
    ram_available: int | None = None, parse_version=None, valid_bytes=None,
) -> tuple[list[dict], list[str], dict | None]:
    """Evaluate Windows CUDA NInfer (.ninfer) candidates against GPU VRAM, RAM, and disk."""
    if hardware.get("platform") != "Windows":
        return [], [], None
    best_dev, best_vram = None, 0
    for dev in (hardware.get("gpu") or {}).get("devices") or []:
        if dev.get("vendor") not in (None, "nvidia"):
            continue
        if not (vram := valid_bytes(dev.get("memory_total_bytes")) if valid_bytes else None):
            continue
        cap = parse_version(dev.get("compute_capability")) if parse_version else None
        if cap is not None and (len(cap) < 2 or (cap[0], cap[1]) < _MIN_NINFER_COMPUTE):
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
    return fitting, reasons, nvidia_gpu_summary(best_dev, best_vram)


def evaluate_fallback_models(
    hardware: dict, catalog: dict, ram_capacity: int, disk_free: int, *,
    ram_available: int | None = None, fallback_accelerator=None,
) -> tuple[list[dict], list[str], dict | None]:
    """Evaluate llama.cpp GGUF candidates against observed VRAM, RAM, and disk."""
    backend, fb_gpu = fallback_accelerator(hardware)
    vram = (fb_gpu or {}).get("vram_bytes") if isinstance(fb_gpu, dict) else None
    fitting, reasons = _evaluate_catalog_models(
        catalog["fallback_models"], system=hardware.get("platform"), backend=backend,
        ram_capacity=ram_capacity, disk_free=disk_free, ram_available=ram_available,
        vram=vram, family_override="llama-cpp", check_platforms=True, check_vram=True,
    )
    return fitting, reasons, fb_gpu
