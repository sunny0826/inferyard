"""Tokenizer pack discovery and runtime library path resolution for PolyStrata."""

from __future__ import annotations

from collections.abc import Callable
import json
from pathlib import Path
import re

from inferyard.platforms.local_engines.detect_polystrata import (
    POLYSTRATA_BUILD_JSON_NAMES,
    polystrata_model_configs,
)
from inferyard.provisioning.preparation_io import PreparationError, read_json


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
    installation: dict,
    model_input: Path,
    *,
    inspect_payload: Callable[
        [dict, Path, tuple[Path, ...]],
        tuple[Path | None, int | None, str | None, Path | None],
    ],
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
            bases = (root, cfg_file.parent, *((data_dir,) if data_dir is not None else ()))
            asset, _, _, tok = inspect_payload(payload, cfg_file, bases)
        except (OSError, PreparationError):
            continue
        if asset == model_resolved and tok is not None and not tok.is_symlink():
            tok_dir = tok.parent if tok.is_file() and tok.name == "vocab.json" else tok
            if tok_dir.is_dir() and (tok_dir / "vocab.json").is_file():
                return tok_dir.resolve(strict=True)

    sibling = model_input.parent / "tokenizer"
    if (sibling / "vocab.json").is_file() and not sibling.is_symlink():
        return sibling.resolve(strict=True)

    packs_roots: list[Path] = []
    if data_dir is not None:
        packs_roots.append(data_dir / "packs")
    packs_roots.extend((root / "terminal" / "data" / "packs", root / "data" / "packs"))
    candidates: list[tuple[int, int, str, Path]] = []
    for packs_dir in packs_roots:
        if not packs_dir.is_dir():
            continue
        for child in sorted(packs_dir.iterdir()):
            if child.is_symlink() or not child.is_dir():
                continue
            tok = child / "tokenizer"
            rank = _pack_match_rank(child.name, model_input.stem)
            if rank is not None and not tok.is_symlink() and (tok / "vocab.json").is_file():
                resolved_tok = tok.resolve(strict=True)
                candidates.append(
                    (rank, -len(_slug_name(child.name)), str(resolved_tok), resolved_tok)
                )
    return min(candidates)[3] if candidates else None


def _discover_venv_cuda_lib_dirs(installation: dict, inst_root: Path, *, system: str) -> list[str]:
    venv_candidates: list[Path] = []
    exe_raw = installation.get("executable")
    if isinstance(exe_raw, str) and exe_raw.strip():
        exe_p = Path(exe_raw.strip())
        if (exe_p.parent.parent / "pyvenv.cfg").is_file() or exe_p.parent.name.lower() in (
            "scripts",
            "bin",
        ):
            venv_candidates.append(exe_p.parent.parent)
    venv_candidates.extend((inst_root / ".venv", inst_root / "terminal" / ".venv"))

    seen_venvs: set[Path] = set()
    found: list[str] = []
    for venv_dir in venv_candidates:
        if not venv_dir.is_dir() or venv_dir.is_symlink():
            continue
        try:
            venv_real = venv_dir.resolve(strict=True)
        except OSError:
            continue
        if venv_real in seen_venvs:
            continue
        seen_venvs.add(venv_real)
        nvidia_roots: list[Path] = []
        if system == "Windows":
            nvidia_roots.append(venv_real / "Lib" / "site-packages" / "nvidia")
        else:
            lib_dir = venv_real / "lib"
            if lib_dir.is_dir() and not lib_dir.is_symlink():
                for py_dir in sorted(lib_dir.iterdir()):
                    if py_dir.is_dir() and not py_dir.is_symlink() and py_dir.name.startswith("python"):
                        nvidia_roots.append(py_dir / "site-packages" / "nvidia")
        for nvidia_dir in nvidia_roots:
            if not nvidia_dir.is_dir() or nvidia_dir.is_symlink():
                continue
            try:
                pkg_dirs = sorted(nvidia_dir.iterdir())
            except OSError:
                continue
            for pkg_dir in pkg_dirs:
                if not pkg_dir.is_dir() or pkg_dir.is_symlink():
                    continue
                sub_candidates = (
                    (pkg_dir / "bin" / "x86_64", pkg_dir / "bin")
                    if system == "Windows"
                    else (pkg_dir / "lib",)
                )
                for lib_sub in sub_candidates:
                    if not lib_sub.is_dir() or lib_sub.is_symlink():
                        continue
                    try:
                        has_lib = any(
                            f.is_file()
                            and not f.is_symlink()
                            and (
                                f.suffix.lower() == ".dll"
                                if system == "Windows"
                                else (f.suffix == ".so" or ".so." in f.name)
                            )
                            for f in lib_sub.iterdir()
                        )
                        resolved_sub = str(lib_sub.resolve(strict=True)) if has_lib else None
                    except OSError:
                        resolved_sub = None
                    if resolved_sub and resolved_sub not in found:
                        found.append(resolved_sub)
    return found


def discover_polystrata_lib_dirs(
    installation: dict,
    target_exe: Path,
    *,
    system: str,
    backend: str | None = None,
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
                    raw_dirs = meta.get(key)
                    if not isinstance(raw_dirs, list):
                        continue
                    for rel in raw_dirs:
                        if isinstance(rel, str) and rel.strip():
                            cand = target_exe.parent / rel.strip()
                            if cand.is_dir() and not cand.is_symlink():
                                s = str(cand.resolve(strict=True))
                                if s not in result:
                                    result.append(s)
            break
    if system in ("Windows", "Linux") and backend in (None, "cuda"):
        inst_root = Path(installation["working_directory"])
        for lib_dir in _discover_venv_cuda_lib_dirs(installation, inst_root, system=system):
            if lib_dir not in result:
                result.append(lib_dir)
    return result
