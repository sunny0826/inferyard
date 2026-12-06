"""Read-only header and directory inspection for NInfer (.ninfer) model containers."""

from __future__ import annotations

import json
import stat
import struct
from pathlib import Path

from inferyard.platforms.model_assets import (
    extract_config_summary,
    model_asset_from_info,
    safe_resolve_text,
)

MAX_NINFER_DIRECTORY_BYTES = 16 * 1024**2
NINFER_MAGIC_PREFIX = b"NINFER\x00"
NINFER_SUPPORTED_VERSIONS = (2, 3)


def _first_text(*values: object) -> str | None:
    return next((v.strip() for v in values if isinstance(v, str) and v.strip()), None)


def inspect_ninfer_file(path: Path | str, *, fallback_name: str | None = None) -> dict:
    """Inspect one .ninfer v2/v3 container header without loading weight payloads."""
    candidate = Path(path)
    resolved = safe_resolve_text(candidate)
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
            if not 0 < length <= MAX_NINFER_DIRECTORY_BYTES or file_stat.st_size < header_size + length:
                raise ValueError("invalid_ninfer_directory_bounds")
            stream.seek(header_size)
            directory = json.loads(stream.read(length).decode("utf-8"))
        if not isinstance(directory, dict):
            raise ValueError("invalid_ninfer_directory")

        components = directory.get("components")
        has_mtp = isinstance(components, dict) and "mtp" in components
        text_comp = components.get("text") if isinstance(components, dict) else None
        text_cfg = text_comp.get("config") if isinstance(text_comp, dict) else None
        architecture, context_length = extract_config_summary(text_cfg)

        identity = directory.get("identity") if isinstance(directory.get("identity"), dict) else {}
        meta = directory.get("metadata") if isinstance(directory.get("metadata"), dict) else {}
        architecture = architecture or _first_text(
            identity.get("architecture"), identity.get("model_type"), meta.get("architecture")
        )
        name = _first_text(
            meta.get("name"), meta.get("model_id"), identity.get("model_id"), fallback_name, candidate.stem
        )
        chat_ok = isinstance(directory.get("chat_template"), str) and bool(directory["chat_template"].strip())
        if isinstance(objects := directory.get("objects"), list):
            for obj in objects:
                if not isinstance(obj, dict):
                    continue
                low_key = str(obj.get("name") or obj.get("id") or "").lower()
                if low_key.startswith(("mtp.", "mtp/", "component/mtp")):
                    has_mtp = True
                if (
                    obj.get("kind") == "resource"
                    and type(obj.get("bytes")) is int
                    and obj["bytes"] > 0
                    and low_key.endswith(("chat_template.jinja", "tokenizer_config.json"))
                ):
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
        return {"path": resolved, "status": "unavailable", "reason": "invalid_or_unreadable_ninfer"}


def ninfer_asset_from_info(info: dict, stem: str) -> dict:
    return model_asset_from_info(info, stem, fmt="ninfer")
