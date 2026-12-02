"""Versioned directory asset selection; locators are not content identities."""

import json
import stat
from pathlib import Path, PurePosixPath

from inferyard.errors import PreflightError


DEFINITION = "model-assets.v3"
IGNORED_DIRECTORIES = {".git", ".cache", "__pycache__", "cache", "logs"}
DIRECTORY_CONFIG_FILES = frozenset(
    {
        "config.json",
        "generation_config.json",
        "special_tokens_map.json",
        "added_tokens.json",
        "preprocessor_config.json",
        "processor_config.json",
        "video_preprocessor_config.json",
        "audio_tokenizer_config.json",
        "quantize_config.json",
        "quantization_config.json",
    }
)


def is_asset(path):
    name = path.name.lower()
    return (
        path.suffix.lower() in {".safetensors", ".gguf", ".ninfer", ".pt", ".pth", ".npz", ".py"}
        or name.endswith(".index.json")
        or name in DIRECTORY_CONFIG_FILES
        or name.startswith(("tokenizer", "vocab", "merges", "spiece", "chat_template"))
        or (name.endswith(".bin") and name.startswith(("model", "pytorch_model", "weights")))
        or path.suffix.lower() in {".jinja", ".jinja2", ".tiktoken"}
    )


def read_directory_config_summary(config_path: Path | None) -> tuple[str | None, int | None]:
    if config_path is None:
        return None, None
    try:
        data = json.loads(config_path.read_text(encoding="utf-8"))
    except OSError, UnicodeError, ValueError:
        return None, None
    if not isinstance(data, dict):
        return None, None
    architecture = None
    model_type = data.get("model_type")
    if isinstance(model_type, str) and model_type.strip():
        architecture = model_type.strip()
    else:
        arches = data.get("architectures")
        if isinstance(arches, list) and arches and isinstance(arches[0], str) and arches[0].strip():
            architecture = arches[0].strip()
    candidates = [data.get("max_position_embeddings")]
    text_config = data.get("text_config")
    if isinstance(text_config, dict):
        candidates.append(text_config.get("max_position_embeddings"))
    context_length = next((v for v in candidates if type(v) is int and v > 0), None)
    return architecture, context_length


def has_directory_chat_template(
    tokenizer_config_path: Path | None, chat_template_path: Path | None = None
) -> bool:
    if tokenizer_config_path is not None:
        try:
            data = json.loads(tokenizer_config_path.read_text(encoding="utf-8"))
        except OSError, UnicodeError, ValueError:
            data = None
        if isinstance(data, dict):
            value = data.get("chat_template")
            if isinstance(value, str) and value.strip():
                return True
    if chat_template_path is not None:
        try:
            raw = chat_template_path.read_text(encoding="utf-8")
        except OSError, UnicodeError:
            return False
        if raw.strip():
            return True
    return False


def inventory(root, *, frozen_paths=None):
    from inferyard.platforms.engine_fit import file_stamp

    result, pending = {}, [root]
    visited_dirs: set[tuple[int, int]] = set()
    while pending:
        directory = pending.pop()
        dir_stat = directory.stat()
        dir_key = (dir_stat.st_dev, dir_stat.st_ino)
        if dir_key in visited_dirs:
            continue
        visited_dirs.add(dir_key)
        for entry in sorted(directory.iterdir()):
            if entry.name in IGNORED_DIRECTORIES:
                continue
            if entry.is_dir():
                pending.append(entry)
            elif is_asset(entry):
                link, target = entry.lstat(), entry.stat()
                if not stat.S_ISREG(target.st_mode):
                    raise PreflightError("engine_fit_not_regular_file")
                result[entry.relative_to(root).as_posix()] = (file_stamp(link), file_stamp(target))
    references = frozen_paths if frozen_paths is not None else _index_paths(root, result)
    for name in references:
        path = root / name
        link, target = path.lstat(), path.stat()
        if not stat.S_ISREG(target.st_mode):
            raise PreflightError("engine_fit_not_regular_file")
        result.setdefault(name, (file_stamp(link), file_stamp(target)))
    return result


def _index_paths(root, selected):
    from inferyard.contracts.validation import strict_json_loads

    references = set()
    for name in selected:
        if not name.lower().endswith(".index.json"):
            continue
        index = strict_json_loads((root / name).read_text(encoding="utf-8"))
        mapping = index.get("weight_map") if isinstance(index, dict) else None
        if not isinstance(mapping, dict) or not mapping:
            raise PreflightError("engine_fit_model_index_invalid")
        for value in mapping.values():
            if (
                not isinstance(value, str)
                or not value
                or PurePosixPath(value).is_absolute()
                or "\\" in value
                or ":" in value
                or any(p in ("", ".", "..") or p in IGNORED_DIRECTORIES for p in value.split("/"))
            ):
                raise PreflightError("engine_fit_model_index_invalid")
            references.add((PurePosixPath(name).parent / value).as_posix())
    return references
