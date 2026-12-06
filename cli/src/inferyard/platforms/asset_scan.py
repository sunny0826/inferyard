"""Read-only discovery of local GGUF models, directory models, and engine binaries."""

from __future__ import annotations

import errno
import os
import re
import shutil
import stat
from collections.abc import Iterator
from pathlib import Path

from inferyard.platforms.engine_scan_meta import ENGINE_BINARY_NAMES, ENGINE_SCAN_DEPTH, scan_engine_root
from inferyard.platforms.gguf_metadata import read_metadata
from inferyard.platforms.model_assets import (
    has_directory_chat_template,
    model_asset_from_info,
    read_directory_config_summary,
    safe_resolve_text as _safe_resolve_text,
)
from inferyard.platforms.ninfer_metadata import inspect_ninfer_file, ninfer_asset_from_info

__all__ = [
    "ENGINE_BINARY_NAMES", "ENGINE_SCAN_DEPTH", "GGUF_SHARD_PATTERN", "MODEL_SCAN_DEPTH",
    "SKIP_DIRECTORIES", "inspect_gguf_entries", "inspect_gguf_file",
    "is_polystrata_auxiliary_gguf", "parse_gguf_shard_filename", "scan_assets",
]

MODEL_SCAN_DEPTH = 4
SKIP_DIRECTORIES = frozenset({"venv", "env", "node_modules", "site-packages", "__pycache__"})
GGUF_SHARD_PATTERN = re.compile(r"^(?P<prefix>.+)-(?P<index>\d{5})-of-(?P<total>\d{5})\.gguf$", re.IGNORECASE)


def parse_gguf_shard_filename(name: str) -> tuple[str, int, int] | None:
    """Return (prefix, 1-based shard index, shard total) for *-NNNNN-of-MMMMM.gguf."""
    if (match := GGUF_SHARD_PATTERN.fullmatch(name)) is None:
        return None
    index, total = int(match.group("index")), int(match.group("total"))
    return (match.group("prefix"), index, total) if total >= 2 and 1 <= index <= total else None


def inspect_gguf_file(
    path: Path | str, *, metadata_reader=read_metadata, fallback_name: str | None = None
) -> dict:
    """Inspect one GGUF file without loading tensors or running templates."""
    candidate, resolved = Path(path), _safe_resolve_text(Path(path))
    try:
        file_stat = candidate.stat()
        if not stat.S_ISREG(file_stat.st_mode):
            raise ValueError("non_regular_gguf")
        metadata = metadata_reader(candidate)
        arch = metadata.get("general.architecture")
        if any(
            metadata.get(k) is not None and not isinstance(metadata[k], str)
            for k in ("general.name", "general.architecture", "tokenizer.chat_template", "tokenizer.chat_template.default")
        ):
            raise ValueError("invalid_gguf_metadata_type")
        context = metadata.get(f"{arch}.context_length")
        if context is not None and (type(context) is not int or context <= 0):
            raise ValueError("invalid_gguf_context_length")
        file_type = metadata.get("general.file_type")
        if file_type is not None and (type(file_type) is not int or file_type < 0):
            raise ValueError("invalid_gguf_file_type")
        return {
            "path": resolved,
            "name": metadata.get("general.name") or fallback_name or candidate.stem,
            "size_bytes": file_stat.st_size,
            "architecture": arch,
            "context_length": context,
            "file_type": file_type,
            "status": "available",
            "chat_template_available": bool(
                metadata.get("tokenizer.chat_template") or metadata.get("tokenizer.chat_template.default")
            ),
        }
    except OSError, ValueError, UnicodeError:
        return {"path": resolved, "status": "unavailable", "reason": "invalid_or_unreadable_gguf"}


def _hf_hub_cache_roots() -> tuple[Path, ...]:
    candidates = [
        *(Path(p) for p in (os.environ.get("HF_HUB_CACHE"),) if p),
        *(Path(p) / "hub" for p in (os.environ.get("HF_HOME"),) if p),
        Path.home() / ".cache" / "huggingface" / "hub",
    ]
    roots: list[Path] = []
    for cand in candidates:
        try:
            if (resolved := cand.resolve(strict=True)).is_dir():
                roots.append(resolved)
        except OSError:
            continue
    return tuple(dict.fromkeys(roots))


def _allowed_roots_for_dir(current_dir: Path, root_real: Path, hub_roots: tuple[Path, ...]) -> tuple[Path, ...]:
    allowed = [root_real, current_dir, *hub_roots]
    for ancestor in (current_dir, *current_dir.parents):
        if not ancestor.name.startswith("models--"):
            continue
        snapshots = ancestor / "snapshots"
        if current_dir == snapshots or current_dir.is_relative_to(snapshots):
            try:
                if (blobs := (ancestor / "blobs").resolve(strict=True)).is_dir():
                    allowed.append(blobs)
            except OSError:
                pass
            allowed.append(ancestor)
            break
    return tuple(dict.fromkeys(allowed))


def _resolve_controlled_file(entry_path: Path, allowed_roots: tuple[Path, ...]) -> Path | None:
    try:
        lstat = entry_path.lstat()
    except OSError:
        return None
    if stat.S_ISREG(lstat.st_mode):
        return entry_path
    if not stat.S_ISLNK(lstat.st_mode):
        return None
    try:
        target = entry_path.resolve(strict=True)
        if stat.S_ISREG(target.stat().st_mode) and any(target.is_relative_to(a) for a in allowed_roots):
            return target
    except OSError, RuntimeError:
        return None
    return None


def is_polystrata_auxiliary_gguf(path: Path) -> bool:
    """Return True for PolyStrata MTP draft or pack GGUFs that are not standalone models."""
    if path.parent.name.lower() == "mtp" and path.name.lower().startswith("mtp-"):
        return True
    parts = tuple(p.lower() for p in path.parts)
    return any(
        part == "polystrata-data" and idx + 1 < len(parts) - 1 and parts[idx + 1] in ("mtp", "packs")
        for idx, part in enumerate(parts[:-1])
    )


def _walk_bounded(root: Path, max_depth: int) -> Iterator[tuple[Path, Path, list[os.DirEntry]]]:
    try:
        root.lstat()
    except FileNotFoundError:
        return
    root_real = root.resolve(strict=True)
    if not root_real.is_dir():
        raise NotADirectoryError(errno.ENOTDIR, "not a directory")
    pending: list[tuple[Path, int]] = [(root_real, 0)]
    while pending:
        current_dir, depth = pending.pop(0)
        try:
            with os.scandir(current_dir) as it:
                entries = sorted(it, key=lambda e: e.name)
        except OSError:
            if depth == 0:
                raise
            continue
        files: list[os.DirEntry] = []
        for entry in entries:
            try:
                is_dir = False if entry.is_symlink() else entry.is_dir(follow_symlinks=False)
            except OSError:
                continue
            if is_dir:
                if depth < max_depth and not entry.name.startswith(".") and entry.name not in SKIP_DIRECTORIES:
                    pending.append((current_dir / entry.name, depth + 1))
            else:
                files.append(entry)
        yield root_real, current_dir, files


def _gguf_asset_from_info(info: dict, stem: str) -> dict:
    return model_asset_from_info(info, stem, fmt="gguf")


def inspect_gguf_entries(paths: list[Path], *, metadata_reader=read_metadata) -> list[dict]:
    """Inspect GGUF files, collapsing multi-shard sets per directory into single model entries."""
    standalone: list[Path] = []
    groups: dict[tuple[str, str, int], dict[int, Path]] = {}
    for cand in paths:
        if (parsed := parse_gguf_shard_filename(cand.name)) is None:
            standalone.append(cand)
        else:
            groups.setdefault((_safe_resolve_text(cand.parent), parsed[0], parsed[2]), {})[parsed[1]] = cand

    results = [inspect_gguf_file(p, metadata_reader=metadata_reader) for p in standalone]
    for (_dir_key, prefix, total), shards in sorted(groups.items()):
        primary = shards[1 if 1 in shards else min(shards)]
        total_size, all_readable = 0, True
        for idx in range(1, total + 1):
            if (shard_path := shards.get(idx)) is None:
                all_readable = False
                continue
            try:
                st = shard_path.stat()
                if stat.S_ISREG(st.st_mode):
                    total_size += int(st.st_size)
                else:
                    all_readable = False
            except OSError:
                all_readable = False
        if not all_readable or 1 not in shards or len(shards) != total:
            results.append(
                {
                    "path": _safe_resolve_text(primary), "name": prefix,
                    "size_bytes": total_size or None, "status": "unavailable", "reason": "split_gguf_incomplete",
                }
            )
            continue
        info = inspect_gguf_file(primary, metadata_reader=metadata_reader, fallback_name=prefix)
        results.append({**info, "size_bytes": total_size} if info["status"] == "available" else {**info, "name": prefix})
    return results


def _disk_free_bytes(root: Path) -> int | None:
    try:
        resolved = root.resolve(strict=True)
        return int(shutil.disk_usage(resolved).free) if resolved.is_dir() else None
    except OSError:
        return None


def _unique_roots(raw_roots) -> list[tuple[Path, str]]:
    items, seen = [], set()
    for raw in raw_roots or ():
        if not (text := str(raw or "")).strip():
            continue
        path = Path(text)
        if (key := _safe_resolve_text(path)) not in seen:
            seen.add(key)
            items.append((path, key))
    return items


def _scan_models_root(
    root: Path, hub_roots: tuple[Path, ...], seen_paths: set[str], models: list[dict], model_sizes: dict[str, int]
) -> int:
    usage, counted = 0, set()

    def _record(asset: dict) -> None:
        nonlocal usage
        key = asset["path"]
        if key not in seen_paths:
            seen_paths.add(key)
            models.append(asset)
            model_sizes[key] = asset["size_bytes"] or 0
        if key not in counted:
            counted.add(key)
            usage += model_sizes.get(key, 0)

    for root_real, current_dir, entries in _walk_bounded(root, MODEL_SCAN_DEPTH):
        allowed_roots = _allowed_roots_for_dir(current_dir, root_real, hub_roots)
        has_config = has_tokenizer = has_weights = False
        config_path = tokenizer_config_path = chat_template_path = None
        dir_size, gguf_files, ninfer_files = 0, [], []
        for entry in entries:
            if (resolved := _resolve_controlled_file(current_dir / entry.name, allowed_roots)) is None:
                continue
            lower = entry.name.lower()
            if lower.endswith(".gguf"):
                if is_polystrata_auxiliary_gguf(resolved):
                    if (rkey := _safe_resolve_text(resolved)) not in counted:
                        try:
                            usage += int(resolved.stat().st_size)
                            counted.add(rkey)
                        except OSError:
                            pass
                else:
                    gguf_files.append(resolved)
                continue
            if lower.endswith(".ninfer"):
                ninfer_files.append(resolved)
                continue
            if entry.name.startswith("."):
                continue
            try:
                dir_size += resolved.stat().st_size
            except OSError:
                continue
            if lower == "config.json":
                has_config, config_path = True, resolved
            elif lower in ("tokenizer.json", "tokenizer.model", "tokenizer_config.json"):
                has_tokenizer = True
                if lower == "tokenizer_config.json":
                    tokenizer_config_path = resolved
            elif lower == "chat_template.jinja":
                chat_template_path = resolved
            elif lower.endswith(".safetensors") or (lower.startswith("pytorch_model") and lower.endswith(".bin")):
                has_weights = True
        for info in inspect_gguf_entries(gguf_files):
            _record(_gguf_asset_from_info(info, Path(info["path"]).stem))
        for nf_path in ninfer_files:
            _record(ninfer_asset_from_info(inspect_ninfer_file(nf_path, fallback_name=nf_path.stem), nf_path.stem))
        if has_config and has_tokenizer and has_weights:
            dir_key = str(current_dir)
            if dir_key not in seen_paths:
                arch, ctx = read_directory_config_summary(config_path)
                chat_ok = has_directory_chat_template(tokenizer_config_path, chat_template_path)
                asset = {
                    "path": dir_key, "name": current_dir.name, "format": "directory", "size_bytes": dir_size,
                    "architecture": arch, "context_length": ctx, "available": chat_ok,
                    "reason": None if chat_ok else "chat_template_unavailable",
                }
            else:
                asset = {"path": dir_key, "size_bytes": model_sizes.get(dir_key, 0)}
            _record(asset)
    return usage


def scan_assets(models_roots, engine_roots=(), *, include_engine_meta: bool = False, deletable_roots=None):
    """Scan model and engine roots read-only and return an asset-scan.v1 document."""
    hub_roots = _hf_hub_cache_roots()
    models, seen_models, model_sizes, roots = [], set(), {}, []
    for root_path, root_text in _unique_roots(models_roots):
        usage = _scan_models_root(root_path, hub_roots, seen_models, models, model_sizes)
        roots.append({"path": root_text, "kind": "models", "disk_usage_bytes": usage, "disk_free_bytes": _disk_free_bytes(root_path)})
    engines, seen_engines, engine_sizes = [], set(), {}
    for root_path, root_text in _unique_roots(engine_roots):
        usage = scan_engine_root(
            root_path, seen_engines, engines, engine_sizes, walk_bounded=_walk_bounded,
            resolve_controlled_file=_resolve_controlled_file, safe_resolve_text=_safe_resolve_text,
            include_engine_meta=include_engine_meta, deletable_roots=deletable_roots,
        )
        roots.append({"path": root_text, "kind": "engines", "disk_usage_bytes": usage, "disk_free_bytes": _disk_free_bytes(root_path)})
    models.sort(key=lambda item: item["path"])
    engines.sort(key=lambda item: (-item["modified_ns"], item["path"]))
    return {
        "definition": "asset-scan.v1", "models": models, "engines": engines, "roots": roots,
        "total_model_bytes": sum((item["size_bytes"] or 0) for item in models), "model_requests_sent": 0,
    }
