"""Read local hardware and GGUF candidates, then recommend an explicit execution mode."""

import os
import platform
import shutil
from datetime import UTC, datetime
from pathlib import Path

from inferyard.platforms.device_gpu import (
    _NVIDIA_BASE_QUERY as GPU_QUERY,
    cpu_features_snapshot,
    detect_gpus,
    nvidia_snapshot,
)
from inferyard.platforms.device_host import snapshot as host_snapshot
from inferyard.platforms.gguf_metadata import read_metadata
from inferyard.platforms.hardware_recommendation import recommend_starter
from inferyard.platforms.polystrata_sizing import GIB

GPU_RESERVE = GIB
_BENIGN_SECONDARY_GPU = ("no_amd_devices", "nvidia_smi_not_found", "unsupported_platform")
_TRACKED_HW_FIELDS = (
    "cpu_model", "logical_cpus", "physical_cpus", "memory_total_bytes",
    "memory_available_bytes", "ac_online",
)

__all__ = [
    "GIB", "GPU_QUERY", "GPU_RESERVE", "discover_models", "existing_ancestor",
    "hardware_snapshot", "inspect_device", "nvidia_snapshot", "platform_capabilities", "recommend",
]


def _disk_free(path):
    try:
        return shutil.disk_usage(path).free, None
    except OSError:
        return None, "disk_usage_unavailable"


def hardware_snapshot(disk_path, environment=None, *, gpu_observation=None):
    system = platform.system()
    env = environment if environment is not None else host_snapshot(system)
    sources, missing = dict(env.get("sources", {})), dict(env.get("missing", {}))
    disk_path = Path(disk_path).resolve()
    disk_free, disk_err = _disk_free(disk_path)
    if disk_err is not None:
        missing["disk_free_bytes"] = disk_err
    if "cpu_features" in env:
        cpu_features, feat_source, feat_missing = env["cpu_features"], sources.get("cpu_features", "runtime_environment"), {}
    else:
        cpu_features, feat_source, feat_missing = cpu_features_snapshot(system)
    os_version = env.get("os_version")
    if os_version is None and system != "Darwin":
        os_version = platform.release() or None
        sources.setdefault("os_version", "platform.release")
    gpu = (
        env.get("apple_gpu") if system == "Darwin"
        else gpu_observation if gpu_observation is not None
        else detect_gpus(system)
    ) or {"status": "unavailable", "reason": "not_measured", "devices": []}
    result = {
        "observed_at": datetime.now(UTC).isoformat(),
        "platform": system,
        "os_version": os_version,
        "architecture": platform.machine(),
        "cpu_model": env.get("cpu_model"),
        "cpu_features": cpu_features,
        "logical_cpus": env.get("logical_cpus") or os.cpu_count(),
        "physical_cpus": env.get("physical_cpus"),
        "memory_total_bytes": env.get("memory_total_bytes"),
        "memory_available_bytes": env.get("mem_available_bytes"),
        "memory_available_is_estimate": env.get("memory_available_is_estimate", False),
        "page_file_total_bytes": env.get("page_file_total_bytes") if system == "Windows" else None,
        "ac_online": env.get("ac_online"),
        "disk_free_bytes": disk_free,
        "disk_path": str(disk_path),
        "gpu": gpu,
    }
    if system == "Darwin":
        result["apple_silicon"], result["xcode_clt_installed"] = env.get("apple_silicon"), env.get("xcode_clt_installed")
    if env.get("logical_cpus") is None and result["logical_cpus"] is not None:
        sources["logical_cpus"] = "os.cpu_count"
    default_src = "runtime_environment" if environment is not None else "not_measured"
    tracked = (*_TRACKED_HW_FIELDS, "page_file_total_bytes") if system == "Windows" else _TRACKED_HW_FIELDS
    if system != "Windows":
        sources["page_file_total_bytes"], missing["page_file_total_bytes"] = "platform.system", "not_applicable_non_windows"
    for field in tracked:
        sources.setdefault(field, default_src)
    for field in (*tracked, "os_version"):
        if result[field] is None:
            missing.setdefault(field, "not_reported")
        else:
            missing.pop(field, None)
    sources.update(cpu_features=feat_source, disk_free_bytes="shutil.disk_usage", gpu=gpu.get("source"))
    for feat_name, reason in feat_missing.items():
        missing[f"cpu_features.{feat_name}"] = reason
    if gpu["status"] == "unavailable":
        missing["gpu"] = gpu.get("reason", "not_reported")
    for vendor, reason in gpu.get("vendor_reasons", {}).items():
        if not (gpu["status"] == "unavailable" and vendor == "nvidia") and reason not in _BENIGN_SECONDARY_GPU:
            missing[f"gpu.{vendor}"] = reason
    return {**result, "sources": sources, "missing": missing}


def recommend(hardware, models, *, model_loaded=False):
    available = hardware.get("memory_available_bytes")
    devices = hardware.get("gpu", {}).get("devices", [])
    metal = (
        next((d for d in devices if d.get("metal_supported") is True), None)
        if hardware.get("platform") == "Darwin" and hardware.get("apple_silicon") is True
        else None
    )
    gpus = sorted(
        (
            g for g in devices
            if g.get("vendor") in (None, "nvidia")
            and isinstance(g.get("memory_free_bytes"), int)
            and isinstance(g.get("memory_total_bytes"), int)
            and "index" in g
        ),
        key=lambda g: g["memory_free_bytes"], reverse=True,
    )
    candidates = []
    for model in models:
        if model.get("status") != "available" or model.get("chat_template_available") is False:
            continue
        size = model["size_bytes"]
        gpu_estimate, startup = int(size * 1.2) + GPU_RESERVE, size + GIB
        reserve = max(GIB, min(8 * GIB, (available or 0) - startup - GIB // 2))
        host_fits = available is not None and available >= (reserve if model_loaded else startup + reserve)
        gpu = next(
            (
                g for g in gpus
                if g["memory_total_bytes"] >= gpu_estimate
                and g["memory_free_bytes"] >= (GIB // 2 if model_loaded else gpu_estimate)
            ),
            None,
        )
        mode = "metal" if metal and host_fits else "cuda" if gpu and host_fits else "cpu" if host_fits else "blocked"
        mode_reason = {
            "metal": "unified_memory_fit_estimate",
            "cuda": "gpu_and_memory_fit_estimate",
            "cpu": "host_memory_fit_estimate",
            "blocked": "host_memory_unavailable" if available is None else "insufficient_host_memory",
        }[mode]
        candidates.append(
            {
                "model_path": model["path"], "model_name": model["name"], "mode": mode,
                "gpu_index": gpu["index"] if mode == "cuda" else None,
                "gpu_name": gpu["name"] if mode == "cuda" else metal["name"] if mode == "metal" else None,
                "estimated_gpu_memory_bytes": None if mode == "metal" else gpu_estimate,
                "min_available_memory_bytes": reserve, "min_disk_bytes": 5 * GIB,
                "context_size": min(8192, model.get("context_length") or 4096),
                "threads": min(8, max(1, (hardware.get("logical_cpus") or 2) // 2)),
                "reason": mode_reason,
            }
        )
    candidates.sort(key=lambda c: (c["mode"] not in ("cuda", "metal"), c["mode"] == "blocked", c["model_path"]))
    selected = next((c for c in candidates if c["mode"] != "blocked"), None)
    reason = (
        "no_local_model" if not models
        else "invalid_or_unreadable_gguf" if not any(m.get("status") == "available" for m in models)
        else "chat_template_unavailable" if not candidates
        else "host_memory_unavailable" if available is None
        else "insufficient_host_memory" if selected is None
        else None
    )
    if candidates:
        if hardware.get("disk_free_bytes") is None:
            reason, selected = "output_disk_unavailable", None
        elif hardware["disk_free_bytes"] < 5 * GIB:
            reason, selected = "insufficient_output_disk", None
    return {
        "status": "recommended" if selected else "blocked",
        "selected": selected,
        "reason": reason,
        "candidates": candidates,
        "limitations": [
            "memory_estimates_require_live_preflight",
            "runtime_backend_and_model_compatibility_require_verification",
            "accelerator_execution_requires_verified_backend_and_service_binding",
        ],
    }


def discover_models(roots, model_path=None):
    from inferyard.platforms.asset_scan import (
        MODEL_SCAN_DEPTH, _walk_bounded, inspect_gguf_entries,
        is_polystrata_auxiliary_gguf, parse_gguf_shard_filename,
    )

    if model_path:
        target = Path(model_path)
        if (parsed := parse_gguf_shard_filename(target.name)) is not None:
            paths = sorted(target.parent.glob(f"{parsed[0]}-*-of-{parsed[2]:05d}.gguf")) or [target]
            return inspect_gguf_entries(paths, metadata_reader=read_metadata)
        return inspect_gguf_entries([target], metadata_reader=read_metadata)
    found: set[Path] = set()
    for root in roots:
        try:
            for _root_real, current_dir, entries in _walk_bounded(Path(root), MODEL_SCAN_DEPTH):
                for entry in entries:
                    if entry.name.lower().endswith(".gguf") and not is_polystrata_auxiliary_gguf(cand := current_dir / entry.name):
                        found.add(cand)
        except OSError:
            continue
    return inspect_gguf_entries(sorted(found), metadata_reader=read_metadata)


def platform_capabilities(system):
    return {
        "device_inspection": system in ("Darwin", "Linux", "Windows"),
        "live_single_run": system in ("Linux", "Windows", "Darwin"),
        "live_experiments": system in ("Linux", "Darwin"),
        "metal_backend_verified": False,
    }


def _next_steps(report):
    selected, reason = report["recommendation"]["selected"], report["recommendation"]["reason"]
    if selected is None:
        return [{"action": "provide_local_gguf" if reason == "no_local_model" else "resolve_blocker", "reason": reason}]
    return [
        {"action": "configure_and_bind_existing_service", "reason": "live_preflight_required"},
        {"action": "probe", "command": ["inferyard", "probe", "--config", "CONFIG.toml"]},
    ]


def _set_models_disk(hardware, missing, path_text, free, err):
    hardware["models_disk_path"], hardware["models_disk_free_bytes"] = path_text, free
    missing.pop("models_disk_path", None)
    if err is None:
        missing.pop("models_disk_free_bytes", None)
    else:
        missing["models_disk_free_bytes"] = err


def _attach_models_disk(hardware, roots, *, model_path=None, selected_model_path=None):
    if "models_disk_free_bytes" in hardware:
        return
    hardware.setdefault("sources", {})["models_disk_free_bytes"] = "shutil.disk_usage"
    missing = hardware.setdefault("missing", {})
    direct = model_path if model_path is not None else selected_model_path
    if direct is not None:
        target = existing_ancestor(direct)
        _set_models_disk(hardware, missing, str(target), *_disk_free(target))
        return
    if not roots:
        return
    targets = [existing_ancestor(root) for root in roots]
    root_entries, devs = [], set()
    for target in targets:
        free, err = _disk_free(target)
        root_entries.append({"path": str(target), "disk_free_bytes": free, **({"missing": err} if err is not None else {})})
        try:
            devs.add(target.stat().st_dev)
        except OSError:
            devs.add(None)
    if len(targets) == 1 or (len(devs) == 1 and None not in devs):
        first = root_entries[0]
        _set_models_disk(hardware, missing, first["path"], first["disk_free_bytes"], first.get("missing"))
    else:
        hardware["models_disk_path"] = hardware["models_disk_free_bytes"] = None
        hardware["models_disk_roots"] = root_entries
        missing["models_disk_path"] = missing["models_disk_free_bytes"] = "multiple_models_roots_unselected"


def inspect_device(roots, *, model_path=None, disk_path=None):
    hardware = hardware_snapshot(disk_path or Path.cwd())
    models = discover_models(roots, model_path)
    recommendation = recommend(hardware, models)
    _attach_models_disk(
        hardware, roots, model_path=model_path,
        selected_model_path=(recommendation.get("selected") or {}).get("model_path"),
    )
    report = {
        "kind": "device_preflight.v1",
        "hardware": hardware,
        "models": models,
        "recommendation": recommendation,
        "starter_recommendation": recommend_starter(hardware),
        "model_requests_sent": 0,
        "platform_capabilities": platform_capabilities(hardware.get("platform", platform.system())),
        "ready_to_run": False,
    }
    report["next_steps"] = _next_steps(report)
    return report


def existing_ancestor(path):
    candidate = Path(path).resolve()
    while not candidate.exists() and candidate.parent != candidate:
        candidate = candidate.parent
    return candidate
