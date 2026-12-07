"""Read-only discovery of local GGUF models, directory models, and engine binaries."""

from __future__ import annotations

import errno
import os
import re
import shutil
import stat
from collections.abc import Callable, Iterator
from dataclasses import dataclass, field
from pathlib import Path

from inferyard.contracts.json_digest import JSONRecord, JSONValue
from inferyard.platforms.engine_scan_meta import ENGINE_BINARY_NAMES, ENGINE_SCAN_DEPTH, scan_engine_root
from inferyard.platforms.gguf_metadata import is_auxiliary_gguf, read_gguf_tensor_count, read_metadata
from inferyard.platforms.model_assets import (
    has_directory_chat_template, model_asset_from_info, read_directory_config_details,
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


type _MetadataReader = Callable[[Path], JSONRecord]
type _PathTuple = tuple[Path, ...]


_GGUF_STR_KEYS = (
    "general.name", "general.architecture", "tokenizer.chat_template", "tokenizer.chat_template.default"
)


def _optional_int_field(raw: JSONValue, *, min_value: int, error: str) -> int | None:
    if raw is None:
        return None
    if type(raw) is not int or raw < min_value:
        raise ValueError(error)
    return raw


def _parse_gguf_metadata_fields(metadata: JSONRecord) -> tuple[str | None, int | None, int | None]:
    for key in _GGUF_STR_KEYS:
        if (val := metadata.get(key)) is not None and not isinstance(val, str):
            raise ValueError("invalid_gguf_metadata_type")
    raw_arch = metadata.get("general.architecture")
    arch_str = raw_arch if isinstance(raw_arch, str) else None
    raw_ctx = metadata.get(f"{arch_str}.context_length") if arch_str else None
    context = _optional_int_field(raw_ctx, min_value=1, error="invalid_gguf_context_length")
    file_type = _optional_int_field(metadata.get("general.file_type"), min_value=0, error="invalid_gguf_file_type")
    return arch_str, context, file_type


def inspect_gguf_file(
    path: Path | str, *, metadata_reader: _MetadataReader = read_metadata, fallback_name: str | None = None
) -> JSONRecord:
    """Inspect one GGUF file without loading tensors or running templates."""
    candidate, resolved = Path(path), _safe_resolve_text(Path(path))
    try:
        file_stat = candidate.stat()
        if not stat.S_ISREG(file_stat.st_mode):
            raise ValueError("non_regular_gguf")
        metadata = metadata_reader(candidate)
        arch, context, file_type = _parse_gguf_metadata_fields(metadata)
        tensor_count = read_gguf_tensor_count(candidate) if metadata_reader is read_metadata else None
        base_info: JSONRecord = {
            "path": resolved,
            "name": metadata.get("general.name") or fallback_name or candidate.stem,
            "size_bytes": file_stat.st_size,
            "architecture": arch,
            "context_length": context,
            "file_type": file_type,
        }
        resolved_path = Path(resolved)
        if is_auxiliary_gguf(candidate, metadata, tensor_count=tensor_count) or (
            resolved_path != candidate and is_auxiliary_gguf(resolved_path, metadata, tensor_count=tensor_count)
        ):
            return {**base_info, "status": "unavailable", "reason": "auxiliary_gguf_not_standalone"}
        chat_ok = bool(metadata.get("tokenizer.chat_template") or metadata.get("tokenizer.chat_template.default"))
        return {**base_info, "status": "available", "chat_template_available": chat_ok}
    except (OSError, ValueError, UnicodeError):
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


@dataclass
class _DirScanAcc:
    has_config: bool = False
    has_tokenizer: bool = False
    has_safetensors: bool = False
    has_pytorch_bin: bool = False
    has_quantize_config: bool = False
    config_path: Path | None = None
    tokenizer_config_path: Path | None = None
    chat_template_path: Path | None = None
    dir_size: int = 0
    aux_bytes: int = 0
    gguf_files: list[Path] = field(default_factory=list)
    ninfer_files: list[Path] = field(default_factory=list)


def _classify_dir_file(acc: _DirScanAcc, lower: str, resolved: Path) -> None:
    if lower == "config.json":
        acc.has_config, acc.config_path = True, resolved
    elif lower in ("quantize_config.json", "quantization_config.json"):
        acc.has_quantize_config = True
    elif lower in ("tokenizer.json", "tokenizer.model", "tokenizer_config.json"):
        acc.has_tokenizer = True
        if lower == "tokenizer_config.json":
            acc.tokenizer_config_path = resolved
    elif lower == "chat_template.jinja":
        acc.chat_template_path = resolved
    elif lower.endswith(".safetensors"):
        acc.has_safetensors = True
    elif lower.startswith("pytorch_model") and lower.endswith(".bin"):
        acc.has_pytorch_bin = True


def _collect_dir_entries(
    current_dir: Path, entries: list[os.DirEntry[str]], allowed_roots: _PathTuple, counted: set[str]
) -> _DirScanAcc:
    acc = _DirScanAcc()
    for entry in entries:
        if (resolved := _resolve_controlled_file(current_dir / entry.name, allowed_roots)) is None:
            continue
        lower = entry.name.lower()
        if lower.endswith(".gguf"):
            _handle_gguf_candidate(acc, current_dir / entry.name, resolved, counted)
        elif lower.endswith(".ninfer"):
            acc.ninfer_files.append(resolved)
        elif not entry.name.startswith("."):
            try:
                acc.dir_size += resolved.stat().st_size
            except OSError:
                continue
            _classify_dir_file(acc, lower, resolved)
    return acc


def _handle_gguf_candidate(
    acc: _DirScanAcc, entry_path: Path, resolved: Path, counted: set[str]
) -> None:
    if not (is_polystrata_auxiliary_gguf(entry_path) or is_polystrata_auxiliary_gguf(resolved)):
        acc.gguf_files.append(entry_path)
        return
    if (rkey := _safe_resolve_text(resolved)) not in counted:
        try:
            acc.aux_bytes += int(resolved.stat().st_size)
            counted.add(rkey)
        except OSError:
            return


def _build_directory_asset(
    current_dir: Path, acc: _DirScanAcc, seen_paths: set[str], model_sizes: dict[str, int]
) -> JSONRecord:
    dir_key = str(current_dir)
    if dir_key in seen_paths:
        return {"path": dir_key, "size_bytes": model_sizes.get(dir_key, 0)}
    arch, ctx, quant_format = read_directory_config_details(
        acc.config_path,
        has_safetensors=acc.has_safetensors,
        has_pytorch_bin=acc.has_pytorch_bin,
        has_quantize_config=acc.has_quantize_config,
    )
    chat_ok = has_directory_chat_template(acc.tokenizer_config_path, acc.chat_template_path)
    asset: JSONRecord = {
        "path": dir_key, "name": current_dir.name, "format": "directory", "size_bytes": acc.dir_size,
        "architecture": arch, "context_length": ctx, "available": chat_ok,
        "reason": None if chat_ok else "chat_template_unavailable",
    }
    if quant_format is not None:
        asset["quant_format"] = quant_format
    return asset


def _scan_models_root(
    root: Path, hub_roots: _PathTuple, seen_paths: set[str], models: list[JSONRecord], model_sizes: dict[str, int]
) -> int:
    usage, counted = 0, set()

    def _record(asset: JSONRecord) -> None:
        nonlocal usage
        key = str(asset["path"])
        raw_size = asset.get("size_bytes")
        size_val = raw_size if type(raw_size) is int else 0
        if key not in seen_paths:
            seen_paths.add(key)
            models.append(asset)
            model_sizes[key] = size_val
        if key not in counted:
            counted.add(key)
            usage += model_sizes.get(key, 0)

    for root_real, current_dir, entries in _walk_bounded(root, MODEL_SCAN_DEPTH):
        allowed_roots = _allowed_roots_for_dir(current_dir, root_real, hub_roots)
        acc = _collect_dir_entries(current_dir, entries, allowed_roots, counted)
        usage += acc.aux_bytes
        for info in inspect_gguf_entries(acc.gguf_files):
            _record(_gguf_asset_from_info(info, Path(str(info["path"])).stem))
        for nf_path in acc.ninfer_files:
            _record(ninfer_asset_from_info(inspect_ninfer_file(nf_path, fallback_name=nf_path.stem), nf_path.stem))
        if acc.has_config and acc.has_tokenizer and (acc.has_safetensors or acc.has_pytorch_bin):
            _record(_build_directory_asset(current_dir, acc, seen_paths, model_sizes))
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
