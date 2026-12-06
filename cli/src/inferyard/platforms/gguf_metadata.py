"""Read bounded GGUF metadata without loading model tensors or executing templates."""

import os
import struct
from pathlib import Path

FORMATS = {0: "B", 1: "b", 2: "H", 3: "h", 4: "I", 5: "i", 6: "f", 7: "?", 10: "Q", 11: "q", 12: "d"}
LIMIT = 64 * 1024**2
_KEEP_KEYS = frozenset({
    "general.name",
    "general.architecture",
    "general.file_type",
    "tokenizer.chat_template",
    "tokenizer.chat_template.default",
})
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
