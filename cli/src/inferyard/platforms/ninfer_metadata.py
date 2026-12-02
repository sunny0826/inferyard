"""Read-only header and directory inspection for NInfer (.ninfer) model containers."""

from __future__ import annotations

import json
import stat
import struct
from pathlib import Path

MAX_NINFER_DIRECTORY_BYTES = 16 * 1024**2
NINFER_MAGIC_PREFIX = b"NINFER\x00"
NINFER_SUPPORTED_VERSIONS = (2, 3)


def _safe_resolve_text(path: Path) -> str:
    try:
        return str(path.resolve())
    except OSError:
        return str(path.absolute())


def inspect_ninfer_file(path: Path | str, *, fallback_name: str | None = None) -> dict:
    """Inspect one .ninfer v2/v3 container header without loading weight payloads."""
    candidate = Path(path)
    resolved = _safe_resolve_text(candidate)
    try:
        file_stat = candidate.stat()
        if not stat.S_ISREG(file_stat.st_mode):
            raise ValueError("non_regular_ninfer")
        with candidate.open("rb") as stream:
            header = stream.read(32)
            if (
                len(header) < 16
                or header[:7] != NINFER_MAGIC_PREFIX
                or header[7] not in NINFER_SUPPORTED_VERSIONS
            ):
                raise ValueError("invalid_ninfer_magic")
            version = header[7]
            header_size = 16 if version == 2 else 32
            if len(header) < header_size:
                raise ValueError("truncated_ninfer_header")
            length = struct.unpack("<Q", header[8:16])[0]
            if not 0 < length <= MAX_NINFER_DIRECTORY_BYTES:
                raise ValueError("invalid_ninfer_directory_bounds")
            if file_stat.st_size < header_size + length:
                raise ValueError("truncated_ninfer_directory")
            stream.seek(header_size)
            directory = json.loads(stream.read(length).decode("utf-8"))
        if not isinstance(directory, dict):
            raise ValueError("invalid_ninfer_directory")

        architecture: str | None = None
        context_length: int | None = None
        has_mtp = False

        components = directory.get("components")
        if isinstance(components, dict):
            has_mtp = "mtp" in components
            text_comp = components.get("text")
            text_cfg = text_comp.get("config") if isinstance(text_comp, dict) else None
            if isinstance(text_cfg, dict):
                model_type = text_cfg.get("model_type")
                arches = text_cfg.get("architectures")
                if isinstance(model_type, str) and model_type.strip():
                    architecture = model_type.strip()
                elif isinstance(arches, list) and arches and isinstance(arches[0], str):
                    architecture = arches[0].strip() or None
                max_pos = text_cfg.get("max_position_embeddings")
                if type(max_pos) is int and max_pos > 0:
                    context_length = max_pos

        identity = directory.get("identity") if isinstance(directory.get("identity"), dict) else {}
        meta = directory.get("metadata") if isinstance(directory.get("metadata"), dict) else {}
        if architecture is None:
            for raw_arch in (
                identity.get("architecture"),
                identity.get("model_type"),
                meta.get("architecture"),
            ):
                if isinstance(raw_arch, str) and raw_arch.strip():
                    architecture = raw_arch.strip()
                    break

        name = fallback_name or candidate.stem
        for raw_name in (meta.get("name"), meta.get("model_id"), identity.get("model_id")):
            if isinstance(raw_name, str) and raw_name.strip():
                name = raw_name.strip()
                break

        chat_ok = isinstance(directory.get("chat_template"), str) and bool(
            directory["chat_template"].strip()
        )
        objects = directory.get("objects")
        if isinstance(objects, list):
            for obj in objects:
                if not isinstance(obj, dict):
                    continue
                obj_key = str(obj.get("name") or obj.get("id") or "")
                low_key = obj_key.lower()
                if low_key.startswith(("mtp.", "mtp/", "component/mtp")):
                    has_mtp = True
                if obj.get("kind") == "resource" and type(obj.get("bytes")) is int and obj["bytes"] > 0:
                    if low_key.endswith(("chat_template.jinja", "tokenizer_config.json")):
                        chat_ok = True

        return {
            "path": resolved,
            "name": name,
            "version": version,
            "size_bytes": int(file_stat.st_size),
            "architecture": architecture,
            "context_length": context_length,
            "has_mtp": has_mtp,
            "status": "available",
            "chat_template_available": chat_ok,
        }
    except (OSError, ValueError, UnicodeError, struct.error):
        return {
            "path": resolved,
            "status": "unavailable",
            "reason": "invalid_or_unreadable_ninfer",
        }


def ninfer_asset_from_info(info: dict, stem: str) -> dict:
    if info["status"] == "available":
        chat_ok = bool(info.get("chat_template_available"))
        return {
            "path": info["path"],
            "name": info["name"],
            "format": "ninfer",
            "size_bytes": info["size_bytes"],
            "architecture": info["architecture"],
            "context_length": info["context_length"],
            "available": chat_ok,
            "reason": None if chat_ok else "chat_template_unavailable",
        }
    return {
        "path": info["path"],
        "name": info.get("name") or stem,
        "format": "ninfer",
        "size_bytes": info.get("size_bytes"),
        "architecture": None,
        "context_length": None,
        "available": False,
        "reason": info.get("reason") or "invalid_or_unreadable_ninfer",
    }
