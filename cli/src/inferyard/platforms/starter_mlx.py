"""Native directory, NInfer, and GGUF candidate evaluation for starter recommendations."""

from __future__ import annotations

from copy import deepcopy

from inferyard.platforms.starter_ranking import fallback_fit_level

_VRAM_TOLERANCE_BYTES = 512 * 1024**2
_MIN_NINFER_COMPUTE = (7, 5)


def _optional_evidence(model: dict, *, backend: str | None = None) -> dict:
    extra: dict = {}
    if backend == "cpu":
        bench = model.get("cpu_benchmark")
        args = model.get("cpu_recommended_args")
    else:
        bench_backends = model.get("benchmark_backends")
        bench = (
            None
            if isinstance(bench_backends, list) and backend not in bench_backends
            else model.get("benchmark")
        )
        args_backends = model.get("recommended_args_backends")
        args = (
            None
            if isinstance(args_backends, list) and backend not in args_backends
            else model.get("recommended_args")
        )
    if isinstance(bench, dict):
        extra["benchmark"] = deepcopy(bench)
    if isinstance(args, list) and args:
        extra["recommended_args"] = [str(arg) for arg in args]
    return extra


def evaluate_mlx_models(
    hardware: dict,
    catalog: dict,
    ram_capacity: int,
    disk_free: int,
    *,
    ram_available: int | None = None,
    min_macos_metal: tuple[int, int] = (15, 0),
    parse_version=None,
    valid_bytes=None,
) -> tuple[list[dict], list[str], dict | None]:
    """Evaluate Apple Silicon directory-model candidates (mlx-lm and vllm-metal)."""
    if hardware.get("platform") != "Darwin" or hardware.get("apple_silicon") is not True:
        return [], [], None
    devices = (hardware.get("gpu") or {}).get("devices") or []
    metal_dev = next((d for d in devices if d.get("metal_supported") is True), None)
    if metal_dev is None:
        return [], [], None
    os_ver = parse_version(hardware.get("os_version")) if parse_version else None
    if os_ver is None or os_ver < min_macos_metal:
        return [], [], None
    mlx_gpu = {
        "vendor": "apple",
        "name": metal_dev.get("name"),
        "vram_bytes": None,
        "unified_memory_bytes": valid_bytes(hardware.get("memory_total_bytes"))
        if valid_bytes
        else None,
    }
    fitting: list[dict] = []
    reasons: list[str] = []
    for model in catalog.get("mlx_models") or []:
        if ram_capacity < model["min_ram_bytes"]:
            reasons.append("insufficient_ram")
            continue
        if disk_free < model["min_disk_bytes"]:
            reasons.append("insufficient_disk")
            continue
        fit_level = fallback_fit_level(
            ram_capacity=ram_capacity,
            ram_available=ram_available,
            min_ram_bytes=model["min_ram_bytes"],
            disk_free=disk_free,
            min_disk_bytes=model["min_disk_bytes"],
        )
        engine = model["engine"]
        fitting.append(
            {
                "engine": engine,
                "backend": "metal",
                "model_id": model["id"],
                "model_title": model["title"],
                "family": engine,
                "size": None,
                "engine_core": None,
                "model_format": model["model_format"],
                "fit_level": fit_level,
                "recommended_context": model["recommended_context"],
                "estimated_download_bytes": model["download_bytes"],
                "estimated_ram_bytes": model["min_ram_bytes"],
                "quality_rank": model["quality_rank"],
                **_optional_evidence(model, backend="metal"),
            }
        )
    fitting.sort(key=lambda item: item["quality_rank"], reverse=True)
    return fitting, list(dict.fromkeys(reasons)), mlx_gpu


def evaluate_ninfer_models(
    hardware: dict,
    catalog: dict,
    ram_capacity: int,
    disk_free: int,
    *,
    ram_available: int | None = None,
    parse_version=None,
    valid_bytes=None,
) -> tuple[list[dict], list[str], dict | None]:
    """Evaluate Windows CUDA NInfer (.ninfer) candidates against GPU VRAM, RAM, and disk."""
    if hardware.get("platform") != "Windows":
        return [], [], None
    devices = (hardware.get("gpu") or {}).get("devices") or []
    best_dev: dict | None = None
    best_vram = 0
    for dev in devices:
        if dev.get("vendor") not in (None, "nvidia"):
            continue
        vram = valid_bytes(dev.get("memory_total_bytes")) if valid_bytes else None
        if not vram:
            continue
        cap = parse_version(dev.get("compute_capability")) if parse_version else None
        if cap is not None and (len(cap) < 2 or (cap[0], cap[1]) < _MIN_NINFER_COMPUTE):
            continue
        if cap is None:
            name_low = str(dev.get("name") or "").lower()
            if not any(tag in name_low for tag in ("rtx 20", "rtx 30", "rtx 40", "rtx 50", "gtx 16")):
                continue
        if vram > best_vram:
            best_vram = vram
            best_dev = dev
    if best_dev is None:
        return [], [], None

    gpu_summary: dict = {
        "vendor": "nvidia",
        "name": best_dev.get("name"),
        "vram_bytes": best_vram,
    }
    if isinstance(best_dev.get("driver_version"), str) and best_dev["driver_version"].strip():
        gpu_summary["driver_version"] = best_dev["driver_version"].strip()
    if isinstance(best_dev.get("compute_capability"), str) and best_dev["compute_capability"].strip():
        gpu_summary["compute_capability"] = best_dev["compute_capability"].strip()

    fitting: list[dict] = []
    reasons: list[str] = []
    for model in catalog.get("ninfer_models") or []:
        min_vram = int(model.get("min_vram_bytes") or 0)
        if best_vram < max(0, min_vram - _VRAM_TOLERANCE_BYTES):
            reasons.append("insufficient_vram")
            continue
        if ram_capacity < model["min_ram_bytes"]:
            reasons.append("insufficient_ram")
            continue
        if disk_free < model["min_disk_bytes"]:
            reasons.append("insufficient_disk")
            continue
        fit_level = fallback_fit_level(
            ram_capacity=ram_capacity,
            ram_available=ram_available,
            min_ram_bytes=model["min_ram_bytes"],
            disk_free=disk_free,
            min_disk_bytes=model["min_disk_bytes"],
        )
        if min_vram > 0 and best_vram < min_vram + _VRAM_TOLERANCE_BYTES:
            fit_level = "tight"
        fitting.append(
            {
                "engine": "ninfer",
                "backend": "cuda",
                "model_id": model["id"],
                "model_title": model["title"],
                "family": "ninfer",
                "size": None,
                "engine_core": None,
                "model_format": model["model_format"],
                "fit_level": fit_level,
                "recommended_context": model["recommended_context"],
                "estimated_download_bytes": model["download_bytes"],
                "estimated_ram_bytes": model["min_ram_bytes"],
                "quality_rank": model["quality_rank"],
                **_optional_evidence(model, backend="cuda"),
            }
        )
    fitting.sort(key=lambda item: item["quality_rank"], reverse=True)
    return fitting, list(dict.fromkeys(reasons)), gpu_summary


def evaluate_fallback_models(
    hardware: dict,
    catalog: dict,
    ram_capacity: int,
    disk_free: int,
    *,
    ram_available: int | None = None,
    fallback_accelerator=None,
) -> tuple[list[dict], list[str], dict | None]:
    """Evaluate llama.cpp GGUF candidates against observed VRAM, RAM, and disk."""
    backend, fb_gpu = fallback_accelerator(hardware)
    system = hardware.get("platform")
    vram = (fb_gpu or {}).get("vram_bytes") if isinstance(fb_gpu, dict) else None
    fitting: list[dict] = []
    reasons: list[str] = []
    for model in catalog["fallback_models"]:
        platforms = model.get("platforms")
        if isinstance(platforms, dict) and backend not in (platforms.get(system) or ()):
            continue
        min_vram = model.get("min_vram_bytes")
        if type(min_vram) is int and min_vram > 0:
            if vram is None or vram < max(0, min_vram - _VRAM_TOLERANCE_BYTES):
                reasons.append("insufficient_vram")
                continue
        max_vram = model.get("max_vram_bytes")
        if type(max_vram) is int and max_vram > 0:
            if vram is not None and vram > max_vram:
                continue
        if ram_capacity < model["min_ram_bytes"]:
            reasons.append("insufficient_ram")
            continue
        if disk_free < model["min_disk_bytes"]:
            reasons.append("insufficient_disk")
            continue
        fit_level = fallback_fit_level(
            ram_capacity=ram_capacity,
            ram_available=ram_available,
            min_ram_bytes=model["min_ram_bytes"],
            disk_free=disk_free,
            min_disk_bytes=model["min_disk_bytes"],
        )
        if type(min_vram) is int and min_vram > 0 and vram is not None and vram < min_vram + _VRAM_TOLERANCE_BYTES:
            fit_level = "tight"
        fitting.append(
            {
                "engine": model["engine"],
                "backend": backend,
                "model_id": model["id"],
                "model_title": model["title"],
                "family": "llama-cpp",
                "size": None,
                "engine_core": None,
                "model_format": model["model_format"],
                "fit_level": fit_level,
                "recommended_context": model["recommended_context"],
                "estimated_download_bytes": model["download_bytes"],
                "estimated_ram_bytes": model["min_ram_bytes"],
                "quality_rank": model["quality_rank"],
                **_optional_evidence(model, backend=backend),
            }
        )
    fitting.sort(key=lambda item: item["quality_rank"], reverse=True)
    return fitting, list(dict.fromkeys(reasons)), fb_gpu
