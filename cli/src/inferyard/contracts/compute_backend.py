"""Canonical CPU/GPU compute backend display labels shared across CLI and application layers."""

from __future__ import annotations

_EXACT_LABELS = {
    "cpu": "CPU",
    "cuda": "GPU · CUDA",
    "metal": "GPU · Metal",
    "hip": "GPU · HIP",
    "rocm": "GPU · HIP",
    "vulkan": "GPU · Vulkan",
    "sycl": "GPU · SYCL",
    "gpu": "GPU",
}

_TOKEN_LABELS = (
    ("cuda", "GPU · CUDA"),
    ("rocm", "GPU · HIP"),
    ("hip", "GPU · HIP"),
    ("vulkan", "GPU · Vulkan"),
    ("sycl", "GPU · SYCL"),
    ("metal", "GPU · Metal"),
    ("gpu", "GPU"),
    ("cpu", "CPU"),
)


def compute_backend_label(raw: object) -> str:
    value = str(raw or "").strip().lower()
    if not value:
        return ""
    if value in _EXACT_LABELS:
        return _EXACT_LABELS[value]
    for token, label in _TOKEN_LABELS:
        if token in value:
            return label
    return str(raw).strip()


def backend_from_loaded_config(loaded: object) -> str:
    cfg = getattr(loaded, "config", None)
    if hasattr(cfg, "to_dict"):
        cfg = cfg.to_dict()
    engine = cfg.get("engine") if isinstance(cfg, dict) else None
    if not isinstance(engine, dict):
        return ""
    return str(engine.get("backend") or "").strip()
