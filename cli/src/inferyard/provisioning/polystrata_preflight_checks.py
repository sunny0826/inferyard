"""Catalog, disk-budget, GGUF, sibling-migration, and env checks for PolyStrata preflight."""

from __future__ import annotations

import os
from pathlib import Path
import shutil

from inferyard.contracts.validation import strict_json_loads
from inferyard.platforms.polystrata_sizing import (
    DEFAULT_RUNTIME_DISK_BYTES,
    GGUF_WORK_DISK_BYTES,
    GIB as GIB,
    MIB as MIB,
    RESUME_RUNTIME_DISK_BYTES,
    load_starter_catalog,
    polystrata_fallback_model_disk_bytes,
    polystrata_min_model_disk_bytes,
    polystrata_model_disk_bytes,
)
from inferyard.provisioning.preparation_io import PreparationError, linked

_DEFAULT_RUNTIME_DISK_BYTES = DEFAULT_RUNTIME_DISK_BYTES
_RESUME_RUNTIME_DISK_BYTES = RESUME_RUNTIME_DISK_BYTES
_GGUF_WORK_DISK_BYTES = GGUF_WORK_DISK_BYTES
_URL_ENV_VARS = (
    "STRATA_ROCM_INDEX", "STRATA_PREBUILT_URL", "HF_ENDPOINT", "STRATA_MODELSCOPE_ENDPOINT",
)
_DATA_ITEMS = ("models", "packs", "mtp")
_load_starter_catalog = load_starter_catalog
_FAMILY_TAG_PREFIX = {"qwen36-strata": "qwen36s", "kolibri": "kolibri1", "deepseek": "dsv4"}


def make_blocker(
    code: str, message: str, *, fix_command: str | None = None, **extra: object
) -> dict:
    return {"code": code, "message": message, **extra, "fix_command": fix_command}


def disk_blocker(free: int, required: int, message: str) -> dict:
    return make_blocker(
        "polystrata_disk_insufficient", message, required_bytes=required, free_bytes=free
    )


def raise_preflight_blockers(blockers: list[dict]) -> None:
    if not blockers:
        return
    primary = blockers[0]["code"]
    raise PreparationError(
        primary,
        code=2,
        details={
            "stage": "preflight",
            "failure_stage": "preflight",
            "failure_cause": primary,
            "blockers": blockers,
        },
    )


def _matching_catalog_models(
    family: str | None, model: str | None, *, system: str | None = None, backend: str | None = None
) -> list[dict]:
    if not family and not model:
        return []
    models = _load_starter_catalog().get("polystrata_models") or []
    fam_norm = family.strip().lower() if isinstance(family, str) and family.strip() else None
    size_norm = model.strip().lower() if isinstance(model, str) and model.strip() else None
    matches = [
        entry
        for entry in models
        if (not fam_norm or str(entry.get("family", "")).lower() == fam_norm)
        and (not size_norm or str(entry.get("size", "")).lower() == size_norm)
    ]
    if matches and system:
        if sys_matches := [e for e in matches if system in (e.get("platforms") or {})]:
            matches = sys_matches
            if backend in ("cuda", "hip", "metal"):
                if b_matches := [
                    e for e in matches if backend in ((e.get("platforms") or {}).get(system) or [])
                ]:
                    matches = b_matches
    return matches


def _existing_ancestor(path: Path) -> Path | None:
    current = Path(path).absolute()
    while not current.exists():
        if current.parent == current:
            return None
        current = current.parent
    return current


def _disk_free_bytes(path: Path, disk_usage_fn=shutil.disk_usage) -> tuple[int | None, int | None]:
    if (ancestor := _existing_ancestor(path)) is None:
        return None, None
    try:
        free = int(disk_usage_fn(ancestor).free)
    except OSError:
        return None, None
    try:
        dev = ancestor.stat().st_dev
    except OSError:
        dev = None
    return free, dev


def _existing_resume_model_bytes(
    data_dir: Path, family: str | None, model: str | None, entry: dict | None
) -> int:
    """Sum already-downloaded .part/.gguf bytes matching the target model only."""
    models_root = data_dir / "models"
    if not family or not model or not models_root.is_dir() or linked(models_root):
        return 0
    gguf_sources = (entry.get("gguf_sources") or {}) if entry is not None else {}
    expected_files = {
        Path(str(raw)).name.lower()
        for raw in (gguf_sources.get("filename"), gguf_sources.get("draft_filename"))
        if raw
    }
    fam_token, size_token = family.strip().lower(), model.strip().lower()
    expected_tag = (
        size_token if fam_token == "qwen" else f"{_FAMILY_TAG_PREFIX.get(fam_token, fam_token)}-{size_token}"
    )
    total = 0
    stack = [models_root]
    while stack:
        current = stack.pop()
        try:
            with os.scandir(current) as entries:
                for item in entries:
                    if item.is_symlink():
                        continue
                    if item.is_dir(follow_symlinks=False):
                        stack.append(Path(item.path))
                    elif item.is_file(follow_symlinks=False):
                        lower = item.name.lower()
                        if not lower.endswith((".part", ".gguf")):
                            continue
                        base_name = lower[:-5] if lower.endswith(".part") else lower
                        rel_parts = current.relative_to(models_root).parts
                        top_dir = rel_parts[0].lower() if rel_parts else ""
                        matched = (
                            base_name in expected_files
                            if expected_files
                            else top_dir == expected_tag
                            and (fam_token != "qwen" or not base_name.startswith("swift-"))
                        )
                        if matched:
                            try:
                                total += item.stat(follow_symlinks=False).st_size
                            except OSError:
                                pass
        except OSError:
            continue
    return total


def _estimate_model_disk_bytes(
    *, system: str, backend: str | None = None, family: str | None, model: str | None,
    gguf_path: Path | None, resume: bool, data_dir: Path, avx512: bool | None = None,
) -> tuple[int, bool]:
    matches = _matching_catalog_models(family, model, system=system, backend=backend)
    if not matches:
        if gguf_path is not None:
            return GGUF_WORK_DISK_BYTES, True
        if not family and not model:
            return (
                polystrata_fallback_model_disk_bytes(system=system, backend=backend, avx512=avx512),
                False,
            )
        return polystrata_min_model_disk_bytes(system=system, backend=backend), False
    size_of = lambda e: polystrata_model_disk_bytes(e, system=system, gguf_path=gguf_path, avx512=avx512)
    best_entry = min(matches, key=size_of)
    base = size_of(best_entry)
    exact = gguf_path is not None or bool(family and model)
    if gguf_path is None and (resume or (data_dir.is_dir() and not linked(data_dir))):
        gguf_sources = best_entry.get("gguf_sources") or {}
        download_cap = int(best_entry.get("download_bytes") or 0) + int(
            gguf_sources.get("draft_bytes") or 0
        )
        already = min(download_cap, _existing_resume_model_bytes(data_dir, family, model, best_entry))
        if already > 0 or resume:
            return max(GGUF_WORK_DISK_BYTES, base - already), exact
    return base, exact


def _resolve_macos_gguf_choice(
    gguf_path: Path, family: str | None, model: str | None
) -> tuple[str | None, str | None, list[dict]]:
    """Resolve explicit family/model for macOS --gguf-path so setup_mac.py never picks another."""
    gguf_files = (
        [gguf_path]
        if gguf_path.is_file()
        else sorted(p for p in gguf_path.iterdir() if p.is_file() and p.suffix.lower() == ".gguf")
    )
    file_names = {p.name.lower() for p in gguf_files}
    catalog_models = _load_starter_catalog().get("polystrata_models") or []
    err = lambda msg: (family, model, [make_blocker("polystrata_gguf_unmatched_model", msg)])

    if family and model:
        if matches := _matching_catalog_models(family, model):
            entry = matches[0]
            if "Darwin" not in (entry.get("platforms") or {}):
                return err(f"Model {family}/{model} is not supported on macOS Metal.")
            expected_name = (entry.get("gguf_sources") or {}).get("filename")
            if expected_name and expected_name.lower() not in file_names:
                return err(
                    f"Expected GGUF '{expected_name}' for {family}/{model} was not found at --gguf-path."
                )
            if not expected_name and gguf_path.is_file():
                other_known = {
                    str((item.get("gguf_sources") or {}).get("filename") or "").lower()
                    for item in catalog_models
                    if (item.get("gguf_sources") or {}).get("filename")
                }
                fname_lower = gguf_path.name.lower()
                if fname_lower in other_known or model.strip().lower() not in fname_lower:
                    return err(f"File '{gguf_path.name}' does not match {family}/{model} expected shards.")
        return family, model, []

    inferred = [
        entry
        for entry in catalog_models
        if "Darwin" in (entry.get("platforms") or {})
        and (expected_name := (entry.get("gguf_sources") or {}).get("filename"))
        and expected_name.lower() in file_names
        and (not family or str(entry.get("family", "")).lower() == family.lower())
        and (not model or str(entry.get("size", "")).lower() == model.lower())
    ]
    if len(inferred) == 1:
        return str(inferred[0]["family"]), str(inferred[0]["size"]), []
    return err(
        "Could not uniquely match --gguf-path to a macOS PolyStrata model; "
        "specify --family and --model matching the GGUF file."
    )


def _validate_gguf_path(gguf_path: Path) -> list[dict]:
    if not gguf_path.exists():
        return [make_blocker("polystrata_gguf_path_missing", "The provided --gguf-path does not exist.")]
    if gguf_path.is_file():
        return (
            []
            if gguf_path.suffix.lower() == ".gguf"
            else [make_blocker("polystrata_gguf_path_invalid", "--gguf-path file must end with .gguf.")]
        )
    if gguf_path.is_dir():
        has_gguf = any(e.is_file() and e.name.lower().endswith(".gguf") for e in gguf_path.iterdir())
        return (
            []
            if has_gguf
            else [
                make_blocker(
                    "polystrata_gguf_path_invalid",
                    "--gguf-path directory does not contain any .gguf files.",
                )
            ]
        )
    return [
        make_blocker(
            "polystrata_gguf_path_invalid",
            "--gguf-path must be a .gguf file or directory of .gguf shards.",
        )
    ]


def _has_polystrata_data(folder: Path) -> bool:
    for item in _DATA_ITEMS:
        sub = folder / item
        try:
            if sub.is_dir() and not linked(sub) and any(sub.iterdir()):
                return True
        except OSError:
            continue
    return False


def _check_resume_saved_data_dir(out: Path, data_dir: Path) -> list[dict]:
    """Block --resume if isolated PolyStrata settings.json points to a different existing data_dir."""
    dest_norm = data_dir.resolve(strict=False)
    for rel in (
        Path(".inferyard-config") / "polystrata" / "settings.json",
        Path(".inferyard-config") / "PolyStrata" / "settings.json",
    ):
        settings_file = out / rel
        if not settings_file.is_file() or linked(settings_file):
            continue
        try:
            saved = strict_json_loads(settings_file.read_text(encoding="utf-8"))
        except (OSError, ValueError, UnicodeError):
            continue
        prev_raw = saved.get("data_dir") if isinstance(saved, dict) else None
        if isinstance(prev_raw, str) and prev_raw.strip():
            if Path(prev_raw).expanduser().resolve(strict=False) != dest_norm:
                return [
                    make_blocker(
                        "polystrata_data_dir_mismatch",
                        "Cannot change --data-dir when resuming an existing PolyStrata "
                        "installation; reuse the original --data-dir.",
                    )
                ]
    return []


def _detect_sibling_migration_risk(out: Path, data_dir: Path) -> list[dict]:
    """Mirror upstream other_installs() scan and block before setup.py can move sibling data."""
    if saved_blockers := _check_resume_saved_data_dir(out, data_dir):
        return saved_blockers
    if (dest_ancestor := _existing_ancestor(data_dir)) is None:
        return []
    try:
        dest_dev = dest_ancestor.stat().st_dev
    except OSError:
        return []
    out_norm, dest_norm = out.resolve(strict=False), data_dir.resolve(strict=False)
    candidates: list[Path] = []
    for base in dict.fromkeys((out.parent, out.parent.parent)):
        if not base.is_dir():
            continue
        try:
            for child in base.iterdir():
                if child.is_dir() and child.name.lower().startswith("polystrata"):
                    candidates.append(child)
                    try:
                        candidates.extend(
                            s for s in child.iterdir()
                            if s.is_dir() and s.name.lower().startswith("polystrata")
                        )
                    except OSError:
                        pass
        except OSError:
            continue
    seen: set[Path] = set()
    for cand in candidates:
        try:
            resolved = cand.resolve(strict=True)
        except OSError:
            continue
        has_setup = (resolved / "setup.py").is_file() or (resolved / "terminal" / "setup.py").is_file()
        if resolved == out_norm or resolved in seen or not has_setup:
            continue
        seen.add(resolved)
        for check_dir in (resolved, resolved / "PolyStrata-data"):
            if check_dir.resolve(strict=False) == dest_norm:
                continue
            try:
                if (
                    check_dir.is_dir()
                    and check_dir.stat().st_dev == dest_dev
                    and _has_polystrata_data(check_dir)
                ):
                    return [
                        make_blocker(
                            "polystrata_sibling_migration_risk",
                            "Another PolyStrata installation with local model data exists in "
                            "an adjacent directory; upstream setup.py would migrate its files. "
                            "Place --out under a dedicated parent directory.",
                        )
                    ]
            except OSError:
                continue
    return []


def _check_credentialed_env_urls(env: dict[str, str]) -> list[dict]:
    for key in _URL_ENV_VARS:
        val = env.get(key)
        if isinstance(val, str) and "://" in val and "@" in val.split("/", 3)[2]:
            return [
                make_blocker(
                    "polystrata_credentialed_env_url",
                    f"Environment variable {key} contains embedded URL credentials, "
                    "which upstream setup.py could log or persist to disk.",
                )
            ]
    return []
