"""Versioned directory asset selection; locators are not content identities."""

import json
import stat
from pathlib import Path, PurePosixPath

from inferyard.contracts.json_digest import JSONRecord, JSONValue
from inferyard.errors import PreflightError

DEFINITION = "model-assets.v3"
IGNORED_DIRECTORIES = {".git", ".cache", "__pycache__", "cache", "logs"}
DIRECTORY_CONFIG_FILES = frozenset({
    "config.json", "generation_config.json", "special_tokens_map.json", "added_tokens.json",
    "preprocessor_config.json", "processor_config.json", "video_preprocessor_config.json",
    "audio_tokenizer_config.json", "quantize_config.json", "quantization_config.json",
})
_HF_QUANT_METHODS = frozenset({
    "awq", "awq_marlin", "bitsandbytes", "compressed-tensors", "eetq", "exl2",
    "fbgemm_fp8", "fp8", "gptq", "gptq_marlin", "hqq", "marlin", "modelopt",
    "quark", "smoothquant",
})


def safe_resolve_text(path: Path) -> str:
    try:
        return str(path.resolve())
    except OSError:
        return str(path.absolute())


def model_asset_from_info(info: JSONRecord, stem: str, *, fmt: str) -> JSONRecord:
    file_type = info.get("file_type")
    extra: JSONRecord = (
        {"file_type": file_type} if type(file_type) is int and file_type >= 0 else {}
    )
    if info["status"] == "available":
        chat_ok = bool(info.get("chat_template_available"))
        return {
            "path": info["path"], "name": info["name"], "format": fmt,
            "size_bytes": info["size_bytes"], "architecture": info["architecture"],
            "context_length": info["context_length"], "available": chat_ok,
            "reason": None if chat_ok else "chat_template_unavailable", **extra,
        }
    return {
        "path": info["path"], "name": info.get("name") or stem, "format": fmt,
        "size_bytes": info.get("size_bytes"), "architecture": info.get("architecture"),
        "context_length": info.get("context_length"), "available": False,
        "reason": info.get("reason") or f"invalid_or_unreadable_{fmt}", **extra,
    }


def extract_config_summary(data: object) -> tuple[str | None, int | None]:
    if not isinstance(data, dict):
        return None, None
    architecture = None
    if isinstance(mt := data.get("model_type"), str) and mt.strip():
        architecture = mt.strip()
    elif isinstance(arches := data.get("architectures"), list) and arches and isinstance(arches[0], str) and arches[0].strip():
        architecture = arches[0].strip()
    candidates = [data.get("max_position_embeddings")]
    if isinstance(text_cfg := data.get("text_config"), dict):
        candidates.append(text_cfg.get("max_position_embeddings"))
    return architecture, next((v for v in candidates if type(v) is int and v > 0), None)


def _quant_method_of(section: JSONValue) -> str:
    if isinstance(section, dict) and isinstance(qm := section.get("quant_method"), str):
        return qm.strip().lower()
    return ""


def _is_mlx_quant_section(section: JSONValue) -> bool:
    if not isinstance(section, dict) or _quant_method_of(section):
        return False
    return type(section.get("bits")) is int and type(section.get("group_size")) is int


def classify_directory_quant(
    data: JSONValue,
    *,
    has_safetensors: bool,
    has_pytorch_bin: bool,
    has_quantize_config: bool = False,
) -> str | None:
    """Classify directory model weight quantization as 'mlx', 'hf_quant', 'pytorch_bin', or None."""
    if isinstance(data, dict):
        qc, q = data.get("quantization_config"), data.get("quantization")
        if _quant_method_of(qc) in _HF_QUANT_METHODS or _quant_method_of(q) in _HF_QUANT_METHODS:
            return "hf_quant"
        if has_quantize_config:
            return "hf_quant"
        if has_safetensors and (_is_mlx_quant_section(q) or _is_mlx_quant_section(qc)):
            return "mlx"
    elif has_quantize_config:
        return "hf_quant"
    if has_pytorch_bin and not has_safetensors:
        return "pytorch_bin"
    return None


def is_asset(path):
    name, suffix = path.name.lower(), path.suffix.lower()
    return (
        suffix in {".safetensors", ".gguf", ".ninfer", ".pt", ".pth", ".npz", ".py", ".jinja", ".jinja2", ".tiktoken"}
        or name.endswith(".index.json")
        or name in DIRECTORY_CONFIG_FILES
        or name.startswith(("tokenizer", "vocab", "merges", "spiece", "chat_template"))
        or (name.endswith(".bin") and name.startswith(("model", "pytorch_model", "weights")))
    )


def read_directory_config_summary(config_path: Path | None) -> tuple[str | None, int | None]:
    if config_path is None:
        return None, None
    try:
        return extract_config_summary(json.loads(config_path.read_text(encoding="utf-8")))
    except (OSError, UnicodeError, ValueError):
        return None, None


def read_directory_config_details(
    config_path: Path | None,
    *,
    has_safetensors: bool,
    has_pytorch_bin: bool,
    has_quantize_config: bool = False,
) -> tuple[str | None, int | None, str | None]:
    """Read (architecture, context_length, quant_format) from a directory model config."""
    data: JSONValue = None
    if config_path is not None:
        try:
            data = json.loads(config_path.read_text(encoding="utf-8"))
        except (OSError, UnicodeError, ValueError):
            data = None
    arch, ctx = extract_config_summary(data)
    quant = classify_directory_quant(
        data,
        has_safetensors=has_safetensors,
        has_pytorch_bin=has_pytorch_bin,
        has_quantize_config=has_quantize_config,
    )
    return arch, ctx, quant


def has_directory_chat_template(
    tokenizer_config_path: Path | None, chat_template_path: Path | None = None
) -> bool:
    if tokenizer_config_path is not None:
        try:
            data = json.loads(tokenizer_config_path.read_text(encoding="utf-8"))
        except OSError, UnicodeError, ValueError:
            data = None
        if isinstance(data, dict) and isinstance(data.get("chat_template"), str) and data["chat_template"].strip():
            return True
    if chat_template_path is not None:
        try:
            return bool(chat_template_path.read_text(encoding="utf-8").strip())
        except OSError, UnicodeError:
            return False
    return False


def inventory(root, *, frozen_paths=None):
    from inferyard.platforms.engine_fit import file_stamp

    result, pending, visited = {}, [root], set()
    while pending:
        directory = pending.pop()
        st = directory.stat()
        if (key := (st.st_dev, st.st_ino)) in visited:
            continue
        visited.add(key)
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
    for name in (frozen_paths if frozen_paths is not None else _index_paths(root, result)):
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
                not isinstance(value, str) or not value or PurePosixPath(value).is_absolute()
                or "\\" in value or ":" in value
                or any(p in ("", ".", "..") or p in IGNORED_DIRECTORIES for p in value.split("/"))
            ):
                raise PreflightError("engine_fit_model_index_invalid")
            references.add((PurePosixPath(name).parent / value).as_posix())
    return references
