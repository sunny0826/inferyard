"""Read bounded GGUF metadata without loading model tensors or executing templates."""

import json
import os
import struct
from collections.abc import Mapping
from pathlib import Path

from inferyard.contracts.json_digest import JSONValue

FORMATS = {0: "B", 1: "b", 2: "H", 3: "h", 4: "I", 5: "i", 6: "f", 7: "?", 10: "Q", 11: "q", 12: "d"}
LIMIT = 64 * 1024**2
PRISM_GGUF_FILE_TYPES: frozenset[int] = frozenset({141, 143})
_KEEP_KEYS = frozenset({
    "general.name", "general.architecture", "general.file_type", "split.count",
    "tokenizer.chat_template", "tokenizer.chat_template.default",
})
_MAX_SOURCE_JSON_BYTES = 64 * 1024
_METADATA_CACHE: dict[tuple[int, int, int, int, tuple[str, ...]], dict] = {}


def read_metadata(path, *, extra_keys=()):
    path, extra_tuple, cache_key = Path(path), tuple(extra_keys), None
    try:
        st = path.stat()
        cache_key = (st.st_dev, st.st_ino, st.st_size, st.st_mtime_ns, extra_tuple)
        if (cached := _METADATA_CACHE.get(cache_key)) is not None:
            return dict(cached)
    except OSError:
        cache_key = None
    with path.open("rb") as stream:
        bound = min(os.fstat(stream.fileno()).st_size, LIMIT)

        def read(count):
            if count < 0 or stream.tell() + count > bound:
                raise ValueError("gguf_metadata_bounds")
            value = stream.read(count)
            if len(value) != count:
                raise ValueError("truncated_gguf_metadata")
            return value

        def scalar(fmt):
            return struct.unpack("<" + fmt, read(struct.calcsize(fmt)))[0]

        def skip_bytes(count):
            if stream.tell() + count > bound:
                raise ValueError("gguf_metadata_bounds")
            stream.seek(count, 1)

        def string(keep):
            count = scalar("Q")
            if count > 16 * 1024**2:
                raise ValueError("gguf_string_too_large")
            if keep:
                return read(count).decode("utf-8")
            skip_bytes(count)
            return None

        def value(kind, keep):
            if kind in FORMATS:
                res = scalar(FORMATS[kind])
                return res if keep else None
            if kind == 8:
                return string(keep)
            if kind == 9:
                item_kind, count = scalar("I"), scalar("Q")
                if count > 10_000_000 or item_kind == 9:
                    raise ValueError("unsupported_gguf_array")
                if item_kind in FORMATS:
                    skip_bytes(count * struct.calcsize(FORMATS[item_kind]))
                elif item_kind == 8:
                    for _ in range(count):
                        string(False)
                else:
                    raise ValueError("unsupported_gguf_value_type")
                return None
            raise ValueError("unsupported_gguf_value_type")

        if read(4) != b"GGUF" or scalar("I") not in (2, 3):
            raise ValueError("unsupported_gguf_header")
        tensors, count = scalar("Q"), scalar("Q")
        if not tensors or count > 100_000:
            raise ValueError("invalid_gguf_header")
        metadata, keys, wanted = {}, set(), _KEEP_KEYS | set(extra_tuple)
        for _ in range(count):
            key, kind = string(True), scalar("I")
            if key in keys:
                raise ValueError("duplicate_gguf_metadata_key")
            keys.add(key)
            if key in extra_tuple and kind == 9:
                raise ValueError("unsupported_gguf_metadata_array")
            keep = key in wanted or key.endswith((".context_length", ".block_count"))
            result = value(kind, keep)
            if keep:
                metadata[key] = result
        if cache_key is not None:
            _METADATA_CACHE.pop(cache_key, None)
            _METADATA_CACHE[cache_key] = dict(metadata)
            while len(_METADATA_CACHE) > 16:
                _METADATA_CACHE.pop(next(iter(_METADATA_CACHE)))
        return metadata


def is_prism_gguf_file_type(file_type: JSONValue) -> bool:
    """Return True for PrismML-specific quantized GGUF file types (e.g. PQ2_0=141, PTQ1_0=143)."""
    return type(file_type) is int and (file_type in PRISM_GGUF_FILE_TYPES or file_type >= 140)


def read_gguf_tensor_count(path: Path | str) -> int | None:
    """Read only the 16-byte GGUF header prefix to obtain the declared tensor count."""
    try:
        with Path(path).open("rb") as stream:
            header = stream.read(16)
    except OSError:
        return None
    if len(header) != 16 or header[:4] != b"GGUF":
        return None
    version, tensors = struct.unpack("<IQ", header[4:16])
    return int(tensors) if version in (2, 3) and tensors > 0 else None


def _source_json_has_mtp_path(path: Path) -> bool:
    source_path = path.parent / "source.json"
    try:
        st = source_path.lstat()
        if st.st_size > _MAX_SOURCE_JSON_BYTES:
            return False
        data = json.loads(source_path.read_text(encoding="utf-8"))
    except (OSError, UnicodeError, ValueError):
        return False
    if not isinstance(data, dict) or not isinstance(raw := data.get("path"), str):
        return False
    parts = [part.lower() for part in raw.replace("\\", "/").split("/") if part]
    return "mtp" in parts[:-1] or (bool(parts) and parts[-1].startswith("mtp-"))


def is_auxiliary_gguf(
    path: Path,
    metadata: Mapping[str, JSONValue] | None = None,
    *,
    tensor_count: int | None = None,
) -> bool:
    """Return True when a GGUF file is an MTP draft/sidecar weight rather than a standalone model."""
    if path.name.lower().startswith("mtp-") or _source_json_has_mtp_path(path):
        return True
    if not isinstance(metadata, Mapping):
        return False
    arch = metadata.get("general.architecture")
    if isinstance(arch, str) and arch.strip().lower().endswith("-mtp"):
        return True
    split_count = metadata.get("split.count")
    if type(split_count) is int and split_count > 1:
        return False
    block_count = metadata.get(f"{arch}.block_count") if isinstance(arch, str) else None
    return (
        type(block_count) is int
        and block_count >= 4
        and type(tensor_count) is int
        and 0 < tensor_count < block_count
    )
