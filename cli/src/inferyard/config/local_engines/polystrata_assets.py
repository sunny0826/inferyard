"""PolyStrata config selection, CLI arg helpers, tokenizer pack discovery, and runtime libs."""

from __future__ import annotations

from collections.abc import Callable
import json
from pathlib import Path
import re

from inferyard.platforms.local_engines.detect_polystrata import (
    POLYSTRATA_BUILD_JSON_NAMES, polystrata_model_configs,
)
from inferyard.provisioning.preparation_io import PreparationError, read_json

LEGACY_MODEL_PATH_KEYS = (
    "gguf", "gguf_path", "model_path", "weights_path", "model_dir", "pack_dir", "weights_dir",
)
TOKENIZER_PATH_KEYS = ("tokenizer", "tokenizer_path", "tokenizer_dir")
SAFE_DERIVED_KEYS = (
    "engine", "exe", "args", "cwd", "tokenizer", "model_name", "display_name", "port", "parallel",
    "backend", "gpu", "gpus_asked", "hip_ordinal", "layer_split", "split_skip_if_fits", "lib_dirs",
    "cuda", "tool_call_recovery", "sampling", "vision", "env", "reasoning_budget_tokens",
    "reasoning_close_retry", "reasoning_loop_recovery", "effort_position", "anthropic_thinking",
    "arch", "effort", "thinking", "reasoning_effort", "drafting", "shape_title", "qwen4_mtp",
    "qwen4_mtp_mode", "qwen4_mtp_spec", "qwen4_loop", "loop_direct_t1",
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


def _slug_name(text: str) -> str:
    return re.sub(r"[^a-z0-9]+", "-", text.lower()).strip("-")


def _pack_match_rank(pack_name: str, model_stem: str) -> int | None:
    name_low, stem_low = pack_name.lower(), model_stem.lower()
    name_slug, stem_slug = _slug_name(name_low), _slug_name(stem_low)
    if name_low == stem_low or (stem_slug and name_slug == stem_slug):
        return 0
    if name_low.endswith("-" + stem_low) or (stem_slug and name_slug.endswith("-" + stem_slug)):
        return 1
    if len(name_slug) >= 3 and (name_low in stem_low or name_slug in stem_slug):
        return 2
    return None


def discover_polystrata_tokenizer_dir(
    installation: dict, model_input: Path, *,
    inspect_payload: Callable[[dict, Path, tuple[Path, ...]], tuple[Path | None, int | None, str | None, Path | None]],
) -> Path | None:
    """Find a model-matched upstream PolyStrata tokenizer directory (containing vocab.json)."""
    root = Path(installation["working_directory"])
    data_dir = Path(installation["data_dir"]) if installation.get("data_dir") else None
    model_resolved = model_input.resolve(strict=True)
    for raw_cfg in polystrata_model_configs(root, data_dir):
        cfg_file = Path(raw_cfg)
        try:
            payload = read_json(cfg_file, "polystrata_config_invalid")
            if not isinstance(payload, dict):
                continue
            asset, _, _, tok = inspect_payload(payload, cfg_file, polystrata_bases(installation, cfg_file))
        except (OSError, PreparationError):
            continue
        if asset == model_resolved and tok is not None and not tok.is_symlink():
            tok_dir = tok.parent if tok.is_file() and tok.name == "vocab.json" else tok
            if tok_dir.is_dir() and (tok_dir / "vocab.json").is_file():
                return tok_dir.resolve(strict=True)

    sibling = model_input.parent / "tokenizer"
    if (sibling / "vocab.json").is_file() and not sibling.is_symlink():
        return sibling.resolve(strict=True)

    packs_roots = [
        *([data_dir / "packs"] if data_dir is not None else []),
        root / "terminal" / "data" / "packs", root / "data" / "packs",
    ]
    candidates: list[tuple[int, int, str, Path]] = []
    for packs_dir in packs_roots:
        if not packs_dir.is_dir():
            continue
        for child in sorted(packs_dir.iterdir()):
            if not is_real_dir(child):
                continue
            tok = child / "tokenizer"
            rank = _pack_match_rank(child.name, model_input.stem)
            if rank is not None and not tok.is_symlink() and (tok / "vocab.json").is_file():
                resolved_tok = tok.resolve(strict=True)
                candidates.append((rank, -len(_slug_name(child.name)), str(resolved_tok), resolved_tok))
    return min(candidates)[3] if candidates else None


def _discover_venv_cuda_lib_dirs(installation: dict, inst_root: Path, *, system: str) -> list[str]:
    venv_candidates: list[Path] = []
    if isinstance(exe_raw := installation.get("executable"), str) and exe_raw.strip():
        exe_p = Path(exe_raw.strip())
        if (exe_p.parent.parent / "pyvenv.cfg").is_file() or exe_p.parent.name.lower() in ("scripts", "bin"):
            venv_candidates.append(exe_p.parent.parent)
    venv_candidates.extend((inst_root / ".venv", inst_root / "terminal" / ".venv"))

    seen_venvs: set[Path] = set()
    found: list[str] = []
    for venv_dir in venv_candidates:
        if not is_real_dir(venv_dir):
            continue
        try:
            venv_real = venv_dir.resolve(strict=True)
        except OSError:
            continue
        if venv_real in seen_venvs:
            continue
        seen_venvs.add(venv_real)
        if system == "Windows":
            nvidia_roots = [venv_real / "Lib" / "site-packages" / "nvidia"]
        else:
            lib_dir = venv_real / "lib"
            nvidia_roots = (
                [p / "site-packages" / "nvidia" for p in sorted(lib_dir.iterdir()) if is_real_dir(p) and p.name.startswith("python")]
                if is_real_dir(lib_dir)
                else []
            )
        for nvidia_dir in nvidia_roots:
            if not is_real_dir(nvidia_dir):
                continue
            try:
                pkg_dirs = sorted(nvidia_dir.iterdir())
            except OSError:
                continue
            for pkg_dir in pkg_dirs:
                if not is_real_dir(pkg_dir):
                    continue
                for lib_sub in ((pkg_dir / "bin" / "x86_64", pkg_dir / "bin") if system == "Windows" else (pkg_dir / "lib",)):
                    if not is_real_dir(lib_sub):
                        continue
                    try:
                        has_lib = any(
                            f.is_file() and not f.is_symlink()
                            and (f.suffix.lower() == ".dll" if system == "Windows" else (f.suffix == ".so" or ".so." in f.name))
                            for f in lib_sub.iterdir()
                        )
                        resolved_sub = str(lib_sub.resolve(strict=True)) if has_lib else None
                    except OSError:
                        resolved_sub = None
                    if resolved_sub and resolved_sub not in found:
                        found.append(resolved_sub)
    return found


def discover_polystrata_lib_dirs(
    installation: dict, target_exe: Path, *, system: str, backend: str | None = None
) -> list[str]:
    result: list[str] = []
    meta_keys = ("lib_dirs", "cuda_dirs") if backend in (None, "cuda") else ("lib_dirs",)
    for fname in POLYSTRATA_BUILD_JSON_NAMES:
        build_json = target_exe.parent / fname
        if build_json.is_file() and not build_json.is_symlink():
            try:
                meta = json.loads(build_json.read_text(encoding="utf-8"))
            except (OSError, ValueError, UnicodeError):
                meta = None
            if isinstance(meta, dict):
                for key in meta_keys:
                    for rel in meta.get(key) if isinstance(meta.get(key), list) else ():
                        if isinstance(rel, str) and rel.strip():
                            cand = target_exe.parent / rel.strip()
                            if is_real_dir(cand) and (s := str(cand.resolve(strict=True))) not in result:
                                result.append(s)
            break
    if system in ("Windows", "Linux") and backend in (None, "cuda"):
        for lib_dir in _discover_venv_cuda_lib_dirs(installation, Path(installation["working_directory"]), system=system):
            if lib_dir not in result:
                result.append(lib_dir)
    return result
