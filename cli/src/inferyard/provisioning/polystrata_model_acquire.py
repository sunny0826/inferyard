"""Independent PolyStrata Strata Pack model acquisition via `setup.py --output jsonl`."""

from __future__ import annotations

from collections.abc import Callable
import json
import math
import os
from pathlib import Path
import platform
import re
import shutil
import tempfile

from inferyard.contracts.validation import strict_json_loads
from inferyard.errors import PreflightError
from inferyard.platforms.local_engines.detect import build_installation
from inferyard.platforms.local_engines.detect_polystrata import (
    find_polystrata_engine_binaries,
    pick_venv_python,
    resolve_polystrata_setup_script,
)
from inferyard.platforms.local_engines.installation import (
    description as installation_description,
)
from inferyard.platforms.platform_io import sync_directory
from inferyard.provisioning.acquire_errors import failure_details
from inferyard.provisioning.http_client import validate_proxy_origin
from inferyard.provisioning.polystrata_jsonl_runner import run_jsonl_setup
from inferyard.provisioning.polystrata_preflight import (
    _VALID_BACKENDS,
    _VALID_MODEL_SOURCES,
    _default_xcode_clt_check,
)
from inferyard.provisioning.polystrata_preflight_checks import (
    GIB,
    _check_credentialed_env_urls,
    _detect_sibling_migration_risk,
    _disk_free_bytes,
    _estimate_model_disk_bytes,
    _matching_catalog_models,
)
from inferyard.provisioning.polystrata_prepare import (
    _valid_model_configs,
    _write_installation_file,
)
from inferyard.provisioning.preparation_io import PreparationError, linked
from inferyard.provisioning.transfer_progress import ProgressEmitter

__all__ = ["acquire_polystrata_model"]

_SLUG_RE = re.compile(r"[^a-z0-9._-]+")


def _safe_slug(family: str, model: str) -> str:
    raw = _SLUG_RE.sub("-", f"{family}-{model}".lower()).strip("-.")
    return raw[:48] or "model"


def _load_polystrata_installation(
    installation_path: Path, system: str
) -> tuple[Path, Path, Path, dict]:
    if (
        not os.path.lexists(installation_path)
        or linked(installation_path)
        or not installation_path.is_file()
    ):
        raise PreparationError(
            "local_engine_installation_unreadable",
            code=2,
            details=failure_details("preflight", "local_engine_installation_unreadable"),
        )
    try:
        doc = strict_json_loads(installation_path.read_text(encoding="utf-8"))
    except (OSError, ValueError, UnicodeError):
        raise PreparationError(
            "local_engine_installation_unreadable",
            code=2,
            details=failure_details("preflight", "local_engine_installation_unreadable"),
        ) from None
    if not isinstance(doc, dict) or doc.get("family") != "polystrata":
        raise PreparationError(
            "local_engine_installation_rejected",
            code=2,
            details=failure_details("preflight", "local_engine_installation_rejected"),
        )
    wd_raw = doc.get("working_directory")
    if not isinstance(wd_raw, str) or not wd_raw.strip():
        raise PreparationError("local_engine_cwd_invalid", code=2)
    inst_root = Path(wd_raw).expanduser().absolute()
    if not inst_root.is_dir() or linked(inst_root):
        raise PreparationError("local_engine_cwd_invalid", code=2)
    inst_root = inst_root.resolve(strict=True)
    setup_script = resolve_polystrata_setup_script(inst_root)
    if setup_script is None:
        raise PreparationError("local_engine_polystrata_layout_invalid", code=2)
    exe_raw = doc.get("executable")
    preferred = Path(exe_raw) if isinstance(exe_raw, str) and exe_raw.strip() else None
    venv_py = pick_venv_python(inst_root / ".venv", preferred=preferred, platform_system=system)
    if venv_py is None and preferred is not None and preferred.is_file() and not linked(preferred):
        venv_py = preferred.resolve(strict=True)
    if venv_py is None:
        raise PreparationError("polystrata_venv_missing", code=2)
    return inst_root, venv_py, setup_script, doc


def _is_strata_pack_target(family: str, model: str, system: str, backend: str | None) -> bool:
    matches = _matching_catalog_models(family, model, system=system, backend=backend)
    if matches:
        return any(entry.get("model_format") == "strata_pack" for entry in matches)
    return family.strip().lower() in ("qwen", "coder")


def _stat_fingerprint(path: Path) -> tuple[int, int, int] | None:
    try:
        st = path.stat()
    except OSError:
        return None
    return (st.st_ino, st.st_mtime_ns, st.st_size)


def _merge_preserved_config(src: Path, dst: Path) -> bytes:
    """Carry over user-owned keys (e.g. sampling, extra env) when replacing an existing config."""
    raw_new = src.read_bytes()
    if not os.path.lexists(dst) or linked(dst) or not dst.is_file():
        return raw_new
    try:
        old_obj = strict_json_loads(dst.read_text(encoding="utf-8-sig"))
        new_obj = strict_json_loads(raw_new.decode("utf-8-sig"))
    except (OSError, ValueError, UnicodeError):
        return raw_new
    if not isinstance(old_obj, dict) or not isinstance(new_obj, dict):
        return raw_new
    merged = dict(new_obj)
    changed = False
    for key, val in old_obj.items():
        if key not in merged:
            merged[key] = val
            changed = True
    old_env = old_obj.get("env")
    if isinstance(old_env, dict):
        new_env = dict(merged.get("env")) if isinstance(merged.get("env"), dict) else {}
        for k, v in old_env.items():
            if k not in new_env:
                new_env[k] = v
                changed = True
        if new_env:
            merged["env"] = new_env
    if not changed:
        return raw_new
    return (json.dumps(merged, ensure_ascii=False, indent=2) + "\n").encode("utf-8")


def _atomic_copy_config(src: Path, dst: Path) -> Path:
    data = _merge_preserved_config(src, dst)
    fd, tmp_name = tempfile.mkstemp(dir=dst.parent, prefix=".strata-cfg-", suffix=".tmp")
    tmp_path = Path(tmp_name)
    try:
        with os.fdopen(fd, "wb") as stream:
            stream.write(data)
            stream.flush()
            os.fsync(stream.fileno())
        os.chmod(tmp_path, 0o600)
        os.replace(tmp_path, dst)
        sync_directory(dst.parent)
    finally:
        try:
            tmp_path.unlink(missing_ok=True)
        except OSError:
            pass
    return dst.resolve(strict=True)


def _canonicalize_model_configs(
    inst_root: Path,
    data_path: Path,
    before_stats: dict[str, tuple[int, int, int]],
    *,
    system: str,
    reported_run_config: str | None = None,
) -> tuple[list[str], str | None]:
    """Move newly generated engine-local strata-*.json into shared data_dir."""
    configs = _valid_model_configs(inst_root, data_path, system=system)
    if not configs:
        return [], None
    inst_resolved = inst_root.resolve(strict=True)
    data_resolved = data_path.resolve(strict=True)

    reported_resolved: str | None = None
    if reported_run_config:
        try:
            cand = Path(reported_run_config).expanduser()
            if not cand.is_absolute():
                cand = inst_resolved / cand
            if os.path.lexists(cand) and not linked(cand) and cand.is_file():
                reported_resolved = str(cand.resolve(strict=True))
        except OSError:
            reported_resolved = None

    moved_pairs: list[tuple[Path, Path]] = []
    moved_by_src: dict[str, str] = {}
    updated_data_cfgs: list[str] = []
    for raw in configs:
        cfg = Path(raw)
        fp = _stat_fingerprint(cfg)
        if fp is None:
            continue
        prev = before_stats.get(raw)
        is_reported = reported_resolved is not None and raw == reported_resolved
        if prev == fp and not is_reported:
            continue
        if cfg.parent == data_resolved or not cfg.is_relative_to(inst_resolved):
            updated_data_cfgs.append(raw)
            continue
        dest = data_resolved / cfg.name
        if os.path.lexists(dest) and linked(dest):
            continue
        moved_path = _atomic_copy_config(cfg, dest)
        moved_pairs.append((cfg, moved_path))
        moved_by_src[raw] = str(moved_path)
    if moved_pairs:
        verified = _valid_model_configs(inst_root, data_path, system=system)
        verified_set = set(verified)
        for src_cfg, dst_cfg in moved_pairs:
            if str(dst_cfg) in verified_set:
                try:
                    src_cfg.unlink(missing_ok=True)
                except OSError:
                    pass
        configs = _valid_model_configs(inst_root, data_path, system=system)
    config_set = set(configs)
    if reported_resolved is not None:
        mapped = moved_by_src.get(reported_resolved, reported_resolved)
        if mapped in config_set:
            return configs, mapped
    for cand in (*(str(dst) for _, dst in moved_pairs), *updated_data_cfgs):
        if cand in config_set:
            return configs, cand
    return configs, None


def acquire_polystrata_model(
    installation: str | Path,
    *,
    family: str,
    model: str,
    data_dir: str | Path | None = None,
    context: int | None = None,
    backend: str | None = None,
    model_source: str | None = None,
    gguf_path: str | Path | None = None,
    proxy_origin: str | None = None,
    progress_stream: bool = False,
    timeout_seconds: float = 3600,
    emitter: ProgressEmitter | None = None,
    platform_info: tuple[str, str] | None = None,
    xcode_clt_check: Callable[[], bool] | None = None,
    disk_usage_fn=shutil.disk_usage,
    env: dict[str, str] | None = None,
) -> dict:
    """Acquire a PolyStrata model (e.g. Strata Pack) using an already-installed engine."""
    validate_proxy_origin(proxy_origin)
    if (
        isinstance(timeout_seconds, bool)
        or not isinstance(timeout_seconds, (int, float))
        or not math.isfinite(timeout_seconds)
        or timeout_seconds <= 0
    ):
        raise PreparationError("invalid_input")
    fam = family.strip() if isinstance(family, str) else ""
    mod = model.strip() if isinstance(model, str) else ""
    if not fam or not mod or any(ch in fam + mod for ch in "\x00\r\n"):
        raise PreparationError("invalid_input")
    if context is not None and (type(context) is not int or not 1 <= context <= 524288):
        raise PreparationError("invalid_input")
    if backend is not None and backend not in _VALID_BACKENDS:
        raise PreparationError("invalid_input")
    if model_source is not None and model_source not in _VALID_MODEL_SOURCES:
        raise PreparationError("invalid_input")

    system = platform_info[0] if platform_info is not None else platform.system()
    inst_path = Path(installation).expanduser().absolute()
    inst_root, venv_py, _, doc = _load_polystrata_installation(inst_path, system)

    raw_data = data_dir if data_dir is not None else doc.get("data_dir")
    data_path = (
        Path(raw_data).expanduser().absolute()
        if raw_data is not None and str(raw_data).strip()
        else inst_root.parent / "PolyStrata-data"
    )
    if os.path.lexists(data_path) and (linked(data_path) or not data_path.is_dir()):
        raise PreparationError("invalid_input")

    progress = emitter if emitter is not None else ProgressEmitter(enabled=progress_stream)
    progress.update(
        "preflight", 0, None, step=1, step_total=3, detail="checking prerequisites", force=True
    )

    blockers: list[dict] = []
    blockers.extend(_check_credentialed_env_urls(dict(os.environ) if env is None else env))
    blockers.extend(_detect_sibling_migration_risk(inst_root, data_path))
    if system == "Darwin" and _is_strata_pack_target(fam, mod, system, backend):
        bins = find_polystrata_engine_binaries(inst_root, platform_system=system)
        if "strata" not in bins:
            clt_fn = xcode_clt_check if xcode_clt_check is not None else _default_xcode_clt_check
            if not clt_fn():
                blockers.append(
                    {
                        "code": "polystrata_xcode_clt_missing",
                        "message": (
                            "Xcode Command Line Tools are required to build PolyStrata "
                            "PolyStrata Pack engine on macOS."
                        ),
                        "fix_command": "xcode-select --install",
                    }
                )
    gguf_resolved = Path(gguf_path).expanduser().absolute() if gguf_path is not None else None
    model_needed, _ = _estimate_model_disk_bytes(
        system=system,
        backend=backend,
        family=fam,
        model=mod,
        gguf_path=gguf_resolved,
        resume=True,
        data_dir=data_path,
    )
    data_free, _ = _disk_free_bytes(data_path, disk_usage_fn=disk_usage_fn)
    if data_free is not None and data_free < model_needed:
        blockers.append(
            {
                "code": "polystrata_disk_insufficient",
                "message": (
                    f"Insufficient disk space at --data-dir: {data_free / GIB:.1f} GiB free, "
                    f"{model_needed / GIB:.1f} GiB required."
                ),
                "required_bytes": model_needed,
                "free_bytes": data_free,
                "fix_command": None,
            }
        )
    if blockers:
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

    data_path.mkdir(parents=True, exist_ok=True)
    before_stats: dict[str, tuple[int, int, int]] = {}
    for raw_cfg in _valid_model_configs(inst_root, data_path, system=system):
        if fp := _stat_fingerprint(Path(raw_cfg)):
            before_stats[raw_cfg] = fp

    log_path = data_path / f".inferyard-model-{_safe_slug(fam, mod)}.log"
    reported_run_config = run_jsonl_setup(
        inst_root,
        venv_py,
        data_path,
        log_path,
        system=system,
        family=fam,
        model=mod,
        context=context,
        backend=backend,
        model_source=model_source,
        gguf_path=gguf_resolved,
        proxy_origin=proxy_origin,
        timeout_seconds=timeout_seconds,
        emitter=progress,
    )

    progress.update(
        "verifying", 0, None, step=3, step_total=3, detail="verifying PolyStrata model", force=True
    )
    configs, primary_config = _canonicalize_model_configs(
        inst_root,
        data_path,
        before_stats,
        system=system,
        reported_run_config=reported_run_config,
    )
    if not configs or primary_config is None:
        raise PreparationError(
            "polystrata_config_missing",
            code=2,
            details={
                **failure_details("verifying", "polystrata_config_missing"),
                "log_path": str(log_path),
            },
        )
    try:
        refreshed = build_installation(
            "polystrata", venv_py, working_directory=inst_root, data_dir=data_path
        )
        merged = dict(doc)
        merged["executable"] = refreshed["executable"]
        merged["working_directory"] = refreshed["working_directory"]
        merged["data_dir"] = refreshed["data_dir"]
        merged_roots = list(refreshed.get("runtime_roots") or [])
        for existing_root in doc.get("runtime_roots") or []:
            if isinstance(existing_root, str) and Path(existing_root).is_dir():
                if existing_root not in merged_roots:
                    merged_roots.append(existing_root)
        merged["runtime_roots"] = merged_roots
        refreshed = installation_description(merged)
    except PreflightError as exc:
        reason = str(exc)
        raise PreparationError(
            reason,
            code=2,
            details={**failure_details("verifying", reason), "log_path": str(log_path)},
        ) from None
    refreshed_path = _write_installation_file(inst_path, refreshed, resume=True)
    progress.update(
        "verifying",
        0,
        None,
        step=3,
        step_total=3,
        percent=100.0,
        detail="PolyStrata model verified",
        force=True,
    )
    return {
        "installation_path": refreshed_path,
        "data_dir": str(data_path),
        "model_config_path": primary_config,
        "model_configs": configs,
        "log_path": str(log_path),
        "family": fam,
        "model": mod,
        "ready_to_run": True,
        "model_requests_sent": 0,
    }
