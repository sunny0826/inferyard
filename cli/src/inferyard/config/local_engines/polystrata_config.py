"""Shared Strata/PolyStrata config selection, CLI arg helpers, and path base resolution."""

from __future__ import annotations

from pathlib import Path

LEGACY_MODEL_PATH_KEYS = (
    "gguf", "gguf_path", "model_path", "weights_path", "model_dir", "pack_dir", "weights_dir",
)
TOKENIZER_PATH_KEYS = ("tokenizer", "tokenizer_path", "tokenizer_dir")
SAFE_DERIVED_KEYS = (
    "engine", "exe", "args", "cwd", "tokenizer", "model_name", "display_name",
    "port", "parallel", "backend", "gpu", "gpus_asked", "hip_ordinal", "layer_split",
    "split_skip_if_fits", "lib_dirs", "cuda", "tool_call_recovery", "sampling", "vision", "env",
    "reasoning_budget_tokens", "reasoning_close_retry", "reasoning_loop_recovery",
    "effort_position", "anthropic_thinking",
    "arch", "effort", "thinking", "reasoning_effort", "drafting", "shape_title",
    "qwen4_mtp", "qwen4_mtp_mode", "qwen4_mtp_spec", "qwen4_loop", "loop_direct_t1",
)


def is_real_dir(path: Path) -> bool:
    return path.is_dir() and not path.is_symlink()


def select_polystrata_config(model_input: Path) -> Path | None:
    if model_input.is_file():
        return model_input.resolve(strict=True) if model_input.suffix.lower() == ".json" else None
    if not model_input.is_dir():
        return None
    matches = sorted(
        p for p in model_input.iterdir()
        if p.is_file() and p.name.startswith("strata") and p.suffix.lower() == ".json"
    )
    return matches[0].resolve(strict=True) if len(matches) == 1 else None


def resolve_ref(raw: str, bases: tuple[Path, ...]) -> Path | None:
    candidate = Path(raw)
    if candidate.is_absolute():
        return candidate.resolve(strict=True) if candidate.exists() else None
    for base in bases:
        if (joined := base / candidate).exists():
            return joined.resolve(strict=True)
    return None


def polystrata_bases(installation: dict, config_file: Path) -> tuple[Path, ...]:
    bases = [Path(installation["working_directory"]), config_file.parent]
    if installation.get("data_dir"):
        bases.append(Path(installation["data_dir"]))
    return tuple(bases)


def ordered_bases(
    payload: dict, bases: tuple[Path, ...], *, reject_symlink: bool = False
) -> tuple[Path, ...]:
    ordered: list[Path] = []
    if isinstance(cwd_val := payload.get("cwd"), str) and cwd_val.strip():
        cwd_path = Path(cwd_val.strip())
        if cwd_path.is_dir() and (not reject_symlink or not cwd_path.is_symlink()):
            ordered.append(cwd_path)
    for item in bases:
        if item not in ordered:
            ordered.append(item)
    return tuple(ordered)


def fallback_config_dir_asset(config_file: Path) -> Path | None:
    if any((config_file.parent / n).is_file() for n in ("tokenizer_config.json", "chat_template.jinja")):
        return config_file.parent.resolve(strict=True)
    return None


def _iter_arg_matches(args: list, flag: str):
    for idx, item in enumerate(args):
        if not isinstance(item, str):
            continue
        if item == flag and idx + 1 < len(args) and isinstance(args[idx + 1], str):
            yield idx, args[idx + 1]
        elif item.startswith(flag + "="):
            yield idx, item.split("=", 1)[1]


def arg_values(args: list, flag: str) -> list[str]:
    return [val for _, val in _iter_arg_matches(args, flag)]


def extract_arg_value(args: list, flag: str) -> tuple[int | None, str | None]:
    return next(_iter_arg_matches(args, flag), (None, None))


def set_arg_value(args: list[str], flag: str, value: str) -> list[str]:
    updated = list(args)
    for idx, item in enumerate(updated):
        if item == flag and idx + 1 < len(updated):
            updated[idx + 1] = value
            return updated
        if item.startswith(flag + "="):
            updated[idx] = f"{flag}={value}"
            return updated
    updated.extend([flag, value])
    return updated
