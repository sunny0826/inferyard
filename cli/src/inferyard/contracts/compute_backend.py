"""Canonical CPU/GPU compute backend display labels shared across CLI and application layers."""

from __future__ import annotations

_LABELS = (
    ("cuda", "GPU · CUDA"),
    ("rocm", "GPU · HIP"),
    ("hip", "GPU · HIP"),
    ("vulkan", "GPU · Vulkan"),
    ("sycl", "GPU · SYCL"),
    ("metal", "GPU · Metal"),
    ("gpu", "GPU"),
    ("cpu", "CPU"),
)
_EXACT = dict(_LABELS)


def compute_backend_label(raw: object) -> str:
    value = str(raw or "").strip().lower()
    if not value:
        return ""
    if value in _EXACT:
        return _EXACT[value]
    return next((label for token, label in _LABELS if token in value), str(raw).strip())


def backend_from_loaded_config(loaded: object) -> str:
    cfg = getattr(loaded, "config", None)
    cfg = cfg.to_dict() if hasattr(cfg, "to_dict") else cfg
    engine = cfg.get("engine") if isinstance(cfg, dict) else None
    return str(engine.get("backend") or "").strip() if isinstance(engine, dict) else ""
