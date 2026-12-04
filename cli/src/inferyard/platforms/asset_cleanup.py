"""Safe local model and engine asset deletion with containment and evidence guards."""

from __future__ import annotations

import os
import shutil
import stat
from collections.abc import Iterable
from pathlib import Path

from inferyard.platforms.platform_io import is_reparse

SEALED_EVIDENCE_MARKERS = frozenset(
    {"manifest.json", "events.jsonl", "studio.json", "run-result.json"}
)


def _is_link_or_reparse(path: Path, info: os.stat_result | None = None) -> bool:
    if info is None:
        info = path.lstat()
    if stat.S_ISLNK(info.st_mode) or is_reparse(info):
        return True
    is_junction = getattr(os.path, "isjunction", None)
    return bool(callable(is_junction) and is_junction(path))


def _allowed_root_pairs(allowed_roots: Iterable[str | Path]) -> list[tuple[Path, Path]]:
    pairs: list[tuple[Path, Path]] = []
    seen: set[Path] = set()
    for raw in allowed_roots:
        if not raw or "\x00" in str(raw):
            continue
        text = str(raw)
        if not text.strip():
            continue
        candidate = Path(text)
        if not candidate.is_absolute():
            continue
        try:
            resolved = candidate.resolve(strict=True)
        except OSError:
            continue
        if resolved.is_dir() and resolved not in seen:
            seen.add(resolved)
            pairs.append((Path(os.path.normpath(text)), resolved))
    return pairs


def _check_no_link_ancestors(target: Path, matching_roots: list[tuple[Path, Path]]) -> None:
    norm_target = Path(os.path.normpath(str(target)))
    for raw_root, resolved_root in matching_roots:
        base = (
            resolved_root
            if norm_target.is_relative_to(resolved_root)
            else raw_root
            if norm_target.is_relative_to(raw_root)
            else None
        )
        if base is None:
            continue
        current = base
        for part in norm_target.relative_to(base).parts:
            current = current / part
            try:
                if _is_link_or_reparse(current):
                    raise ValueError("asset_delete_symlink_refused")
            except OSError as exc:
                raise ValueError("asset_delete_not_found") from exc
        return
    raise ValueError("asset_delete_symlink_refused")


def _canonical_protected_roots(protected_roots: Iterable[str | Path]) -> list[Path]:
    roots: list[Path] = []
    for raw in protected_roots:
        if not raw or "\x00" in str(raw):
            continue
        text = str(raw)
        if not text.strip():
            continue
        candidate = Path(text)
        if not candidate.is_absolute():
            continue
        try:
            resolved = candidate.resolve(strict=False)
        except OSError:
            continue
        roots.append(resolved)
    return list(dict.fromkeys(roots))


def _raise_walk_error(err: OSError) -> None:
    raise err


def _scan_delete_bytes(resolved_target: Path, target_lstat: os.stat_result) -> int:
    if not stat.S_ISDIR(target_lstat.st_mode):
        if resolved_target.name in SEALED_EVIDENCE_MARKERS:
            raise ValueError("asset_delete_protected_evidence")
        return target_lstat.st_size if stat.S_ISREG(target_lstat.st_mode) else 0

    reclaimed = 0
    for dirpath, dirnames, filenames in os.walk(
        resolved_target,
        topdown=True,
        followlinks=False,
        onerror=_raise_walk_error,
    ):
        current = Path(dirpath)
        for dirname in dirnames:
            if _is_link_or_reparse(current / dirname):
                raise ValueError("asset_delete_symlink_refused")
        for filename in filenames:
            entry = current / filename
            entry_lstat = entry.lstat()
            if _is_link_or_reparse(entry, entry_lstat):
                raise ValueError("asset_delete_symlink_refused")
            if filename in SEALED_EVIDENCE_MARKERS:
                raise ValueError("asset_delete_protected_evidence")
            if stat.S_ISREG(entry_lstat.st_mode):
                reclaimed += entry_lstat.st_size
    return reclaimed


def delete_asset_safely(
    target_path: str | Path,
    *,
    allowed_roots: Iterable[str | Path],
    protected_roots: Iterable[str | Path] = (),
) -> dict[str, str | int]:
    """Delete a local asset inside allowed_roots after verifying symlink and evidence safety."""
    if not isinstance(target_path, (str, Path)):
        raise ValueError("asset_delete_not_found")
    raw_text = str(target_path)
    if not raw_text.strip() or "\x00" in raw_text:
        raise ValueError("asset_delete_not_found")
    target = Path(raw_text)
    if not target.is_absolute():
        raise ValueError("asset_delete_outside_allowed_roots")

    try:
        target_lstat = target.lstat()
    except OSError as exc:
        raise ValueError("asset_delete_not_found") from exc

    if _is_link_or_reparse(target, target_lstat):
        raise ValueError("asset_delete_symlink_refused")

    try:
        resolved_target = target.resolve(strict=True)
    except OSError as exc:
        raise ValueError("asset_delete_not_found") from exc

    matching_roots = [
        pair
        for pair in _allowed_root_pairs(allowed_roots)
        if resolved_target != pair[1] and resolved_target.is_relative_to(pair[1])
    ]
    if not matching_roots:
        raise ValueError("asset_delete_outside_allowed_roots")
    _check_no_link_ancestors(target, matching_roots)

    for prot in _canonical_protected_roots(protected_roots):
        if (
            resolved_target == prot
            or resolved_target.is_relative_to(prot)
            or prot.is_relative_to(resolved_target)
        ):
            raise ValueError("asset_delete_protected_evidence")

    reclaimed = _scan_delete_bytes(resolved_target, target_lstat)
    if stat.S_ISDIR(target_lstat.st_mode):
        shutil.rmtree(resolved_target)
    else:
        resolved_target.unlink()
    return {"deleted": str(resolved_target), "reclaimed_bytes": reclaimed}
