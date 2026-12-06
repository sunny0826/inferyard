"""Shared discovery of self-contained `installation.json` engines inside engine roots."""

from __future__ import annotations

import json
import os
import stat
from collections.abc import Sequence
from pathlib import Path

from inferyard.platforms.engine_scan_meta import (
    compose_distribution,
    extract_installation_engine_meta,
    extract_variant_from_text,
    is_path_within_roots,
    read_venv_package_version,
)


def _load_valid_installation(child: Path, root_real: Path) -> tuple[Path, Path, Path, dict, os.stat_result] | None:
    try:
        if child.is_symlink() or not child.is_dir():
            return None
        inst = child / "installation.json"
        lstat = inst.lstat()
        if not stat.S_ISREG(lstat.st_mode):
            return None
        resolved = inst.resolve(strict=True)
        if not resolved.is_relative_to(root_real):
            return None
        meta = json.loads(resolved.read_text(encoding="utf-8"))
        exe = meta.get("executable") if isinstance(meta, dict) else None
        if not isinstance(meta, dict) or not isinstance(meta.get("family"), str) or not isinstance(exe, str) or not exe.strip():
            return None
        exe_path = Path(exe)
        if not exe_path.is_absolute() or ".." in exe_path.parts:
            return None
        child_real = child.resolve(strict=True)
        if not exe_path.parent.resolve(strict=True).is_relative_to(child_real):
            return None
        exe_resolved = exe_path.resolve(strict=True)
        if not exe_resolved.is_file() or (os.name != "nt" and (exe_resolved.stat().st_mode & 0o111) == 0):
            return None
        return resolved, child_real, exe_resolved, meta, lstat
    except (OSError, ValueError, RuntimeError):
        return None


def _enrich_existing(existing: dict, resolved: Path, child_real: Path, exe_resolved: Path, meta: dict, deletable_roots) -> None:
    inst_meta = extract_installation_engine_meta(resolved, meta, deletable_roots)
    if existing.get("receipt") is None:
        existing["receipt"] = str(resolved)
    explicit_family = str(meta.get("family") or "").strip()
    if explicit_family:
        existing["family"] = explicit_family
    elif not existing.get("family") and inst_meta.get("family"):
        existing["family"] = inst_meta["family"]
    strong_ver = read_venv_package_version(
        child_real / "venv", explicit_family or str(existing.get("family") or "")
    ) or str(meta.get("version") or "").strip()
    if strong_ver:
        existing["version"] = strong_ver
        variant = extract_variant_from_text(existing.get("distribution")) or extract_variant_from_text(
            inst_meta.get("distribution")
        )
        if dist := compose_distribution(strong_ver, variant):
            existing["distribution"] = dist
    else:
        for key in ("version", "distribution"):
            if not existing.get(key) and inst_meta.get(key):
                existing[key] = inst_meta[key]
    if inst_meta.get("managed"):
        existing["managed"] = True
    existing["deletable"] = bool(existing.get("managed") and is_path_within_roots(exe_resolved, deletable_roots))


def merge_managed_engine_installations(
    scan: dict,
    engine_roots: Sequence[Path],
    *,
    include_engine_meta: bool = False,
    deletable_roots: Sequence[Path] | None = None,
) -> dict:
    """Include self-contained `installation.json` engines (e.g. mlx-lm, vLLM, PolyStrata) in asset-scan.v1."""
    engines = list(scan.get("engines") or [])
    existing_by_path = {item["path"]: item for item in engines if isinstance(item, dict) and item.get("path")}
    seen_paths = set(existing_by_path)
    for root in engine_roots:
        try:
            root_real = Path(root).resolve(strict=True)
        except OSError:
            continue
        if not root_real.is_dir():
            continue
        for child in sorted(root_real.iterdir(), key=lambda entry: entry.name):
            if (loaded := _load_valid_installation(child, root_real)) is None:
                continue
            resolved, child_real, exe_resolved, meta, lstat = loaded
            inst_text, exe_key = str(resolved), str(exe_resolved)
            if exe_key in existing_by_path:
                if include_engine_meta:
                    _enrich_existing(existing_by_path[exe_key], resolved, child_real, exe_resolved, meta, deletable_roots)
                continue
            if inst_text not in seen_paths:
                seen_paths.add(inst_text)
                entry: dict = {"path": inst_text, "receipt": inst_text, "modified_ns": int(lstat.st_mtime_ns)}
                if include_engine_meta:
                    entry.update(extract_installation_engine_meta(resolved, meta, deletable_roots))
                engines.append(entry)
    engines.sort(key=lambda item: (-item["modified_ns"], item["path"]))
    scan["engines"] = engines
    return scan
