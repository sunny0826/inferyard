"""Shared PolyStrata disk-requirement calculations for recommendation and preflight."""

from __future__ import annotations

from functools import lru_cache
from importlib.resources import files
from pathlib import Path

from inferyard.contracts.validation import strict_json_loads

GIB = 1024**3
MIB = 1024**2
DEFAULT_RUNTIME_DISK_BYTES = 2 * GIB
RESUME_RUNTIME_DISK_BYTES = 256 * MIB
GGUF_WORK_DISK_BYTES = 512 * MIB
STRATA_MTP_DISK_BYTES = 8_000_000_000
MAC_PACK_HEADROOM_BYTES = 6 * GIB
GGUF_HEADROOM_BYTES = 2 * GIB
_FALLBACK_EMPTY_CATALOG_BYTES = 24 * GIB


@lru_cache(maxsize=1)
def load_starter_catalog() -> dict:
    return strict_json_loads(files("inferyard").joinpath("data", "starter_catalog.json").read_text(encoding="utf-8"))


def catalog_models_for_platform(
    *, system: str, backend: str | None = None, catalog: dict | None = None
) -> list[dict]:
    models = (catalog if catalog is not None else load_starter_catalog()).get("polystrata_models") or []
    filtered = [e for e in models if system in (e.get("platforms") or {})]
    if backend in ("cuda", "hip", "metal"):
        filtered = [e for e in filtered if backend in ((e.get("platforms") or {}).get(system) or [])]
    return filtered


def _strata_pack_bytes(entry: dict, system: str, avx512: bool | None) -> int:
    size = int((entry.get("mac_pack_bytes") if system == "Darwin" else entry.get("arena_bytes")) or 0)
    if system != "Darwin" and avx512 is True:
        size = max(size, int(entry.get("avx512_conversion_bytes") or 0))
    return size


def polystrata_model_disk_bytes(
    entry: dict, *, system: str, gguf_path: Path | None = None, avx512: bool | None = None
) -> int:
    """Return required model-directory bytes aligned across recommendation and preflight."""
    is_pack = entry.get("model_format") == "strata_pack"
    if gguf_path is not None:
        return max(GGUF_WORK_DISK_BYTES, _strata_pack_bytes(entry, system, avx512) + GGUF_HEADROOM_BYTES) if is_pack else GGUF_WORK_DISK_BYTES
    if "min_disk_bytes" in entry:
        return int(entry["min_disk_bytes"])
    download = int(entry.get("download_bytes") or 0)
    if is_pack:
        headroom = MAC_PACK_HEADROOM_BYTES if system == "Darwin" else STRATA_MTP_DISK_BYTES
        return download + _strata_pack_bytes(entry, system, avx512) + headroom
    draft = int((entry.get("gguf_sources") or {}).get("draft_bytes") or 0)
    return download + draft + GGUF_HEADROOM_BYTES


def polystrata_total_disk_bytes(
    entry: dict,
    *,
    system: str,
    gguf_path: Path | None = None,
    avx512: bool | None = None,
    runtime_bytes: int = DEFAULT_RUNTIME_DISK_BYTES,
) -> int:
    """Return total required disk bytes (model data + runtime extraction/venv overhead)."""
    return polystrata_model_disk_bytes(entry, system=system, gguf_path=gguf_path, avx512=avx512) + runtime_bytes


def _aggregate_model_disk_bytes(
    agg, *, system: str, backend: str | None, avx512: bool | None = None, catalog: dict | None = None
) -> int:
    entries = catalog_models_for_platform(system=system, backend=backend, catalog=catalog) or list(
        (catalog if catalog is not None else load_starter_catalog()).get("polystrata_models") or []
    )
    if not entries:
        return _FALLBACK_EMPTY_CATALOG_BYTES
    return agg(polystrata_model_disk_bytes(e, system=system, avx512=avx512) for e in entries)


def polystrata_min_model_disk_bytes(
    *, system: str, backend: str | None = None, catalog: dict | None = None
) -> int:
    """Minimum catalog model disk requirement for the target platform/backend."""
    return _aggregate_model_disk_bytes(min, system=system, backend=backend, catalog=catalog)


def polystrata_fallback_model_disk_bytes(
    *, system: str, backend: str | None = None, avx512: bool | None = None, catalog: dict | None = None
) -> int:
    """Conservative fallback disk budget covering all platform defaults when model is omitted."""
    return _aggregate_model_disk_bytes(max, system=system, backend=backend, avx512=avx512, catalog=catalog)
