"""Managed PolyStrata setup orchestration and verified installation generation."""

from __future__ import annotations

from collections.abc import Callable
import os
from pathlib import Path
import shutil
import subprocess

from inferyard.config.local_engines.polystrata import (
    _check_gguf_arch,
    _is_poly_config,
    inspect_polystrata_payload,
)
from inferyard.contracts.redaction import redact_sensitive_text
from inferyard.contracts.validation import strict_json_loads
from inferyard.errors import PreflightError
from inferyard.platforms.local_engines.detect import build_installation
from inferyard.platforms.local_engines.detect_polystrata import (
    pick_venv_python,
    polystrata_model_configs,
    read_build_backend,
    read_build_version,
    validate_polystrata_layout,
)
from inferyard.platforms.local_engines.strata_layout import resolve_q4_lite_reference
from inferyard.provisioning.acquire_errors import classify_os_error, failure_details
from inferyard.provisioning.engine_source_download import validate_sha256
from inferyard.provisioning.http_client import proxy_env_dict
from inferyard.provisioning.polystrata_archive import (
    DEFAULT_POLYSTRATA_SOURCE_BYTES,
    DEFAULT_POLYSTRATA_SOURCE_SHA256,
    DEFAULT_POLYSTRATA_SOURCE_URL,
    INSTALLATION_FILE_NAME,
    POLYSTRATA_PINNED_COMMIT,
    POLYSTRATA_PINNED_TAG,
    SETUP_LOG_NAME,
    acquire_runtime_tree,
    check_default_polystrata_sha256,
    resolve_polystrata_source,
)
from inferyard.provisioning.polystrata_preflight import run_polystrata_preflight, sanitize_log_line
from inferyard.provisioning.polystrata_python import (
    VenvCreator,
    build_venv_command,
    is_supported_python_version,
    probe_python_version,
    resolve_polystrata_venv_creator,
)
from inferyard.provisioning.polystrata_runner import run_setup_process
from inferyard.provisioning.preparation_io import (
    PreparationError,
    linked,
    resolve_output_path,
    write_installation_file,
)
from inferyard.provisioning.transfer_progress import ProgressEmitter

__all__ = [
    "DEFAULT_POLYSTRATA_SOURCE_BYTES",
    "DEFAULT_POLYSTRATA_SOURCE_SHA256",
    "DEFAULT_POLYSTRATA_SOURCE_URL",
    "INSTALLATION_FILE_NAME",
    "POLYSTRATA_PINNED_COMMIT",
    "POLYSTRATA_PINNED_TAG",
    "SETUP_LOG_NAME",
    "prepare_polystrata",
]

_write_installation_file = write_installation_file


def _run_venv_subprocess(
    cmd: list[str], *, proxy_origin: str | None, env: dict[str, str] | None,
    timeout: float, include_tail: bool = False,
) -> None:
    run_env = {**os.environ, **(env or {}), **proxy_env_dict(proxy_origin)}
    try:
        res = subprocess.run(
            cmd, env=run_env, stdin=subprocess.DEVNULL, capture_output=True, text=True,
            timeout=timeout, check=False,
        )
    except (OSError, subprocess.TimeoutExpired) as exc:
        cause = classify_os_error(exc) if isinstance(exc, OSError) else "timeout"
        raise PreparationError(
            "polystrata_venv_failed", code=2, details=failure_details("setup_engine", cause)
        ) from None
    if res.returncode != 0:
        details = failure_details("setup_engine", "polystrata_venv_failed")
        if include_tail:
            tail = sanitize_log_line(redact_sensitive_text((res.stderr or res.stdout or "").strip()))[-300:]
            if tail:
                details["detail"] = tail
        raise PreparationError("polystrata_venv_failed", code=2, details=details)


def _ensure_polystrata_venv(
    out: Path, *, system: str, timeout_seconds: float,
    venv_creator: Callable[[Path], Path] | None = None, venv_python: str | None = None,
    resolved_creator: VenvCreator | None = None, reuse_existing_venv: bool | None = None,
    proxy_origin: str | None = None, env: dict[str, str] | None = None,
    linux_venv_check: Callable[[str], bool] | None = None,
) -> Path:
    venv_dir = out / ".venv"
    if os.path.lexists(venv_dir) and linked(venv_dir):
        raise PreparationError("polystrata_venv_invalid")
    if venv_creator is not None:
        if (venv_dir / "pyvenv.cfg").is_file():
            if existing := pick_venv_python(venv_dir, platform_system=system):
                return existing
        return venv_creator(out)
    if (venv_dir / "pyvenv.cfg").is_file():
        existing = pick_venv_python(venv_dir, platform_system=system)
        can_reuse = (
            reuse_existing_venv
            if reuse_existing_venv is not None
            else (
                venv_python is None
                and existing is not None
                and is_supported_python_version(probe_python_version(str(existing)))
            )
        )
        if can_reuse and existing is not None:
            return existing
    if venv_dir.exists():
        shutil.rmtree(venv_dir, ignore_errors=True)
    creator = resolved_creator
    if creator is None:
        creator, blockers = resolve_polystrata_venv_creator(
            system=system, venv_python=venv_python, env=env, venv_check=linux_venv_check
        )
        if creator is None:
            primary = blockers[0]["code"] if blockers else "polystrata_python_unsupported"
            raise PreparationError(
                primary, code=2,
                details={**failure_details("setup_engine", primary), "blockers": blockers},
            )
    _run_venv_subprocess(
        build_venv_command(creator, venv_dir), proxy_origin=proxy_origin, env=env,
        timeout=min(float(timeout_seconds), 300.0),
    )
    if (created := pick_venv_python(venv_dir, platform_system=system)) is None:
        raise PreparationError("polystrata_venv_missing")
    return created


def _valid_model_configs(out: Path, data_dir: Path, *, system: str) -> list[str]:
    valid: list[tuple[float, str]] = []
    for raw_path in polystrata_model_configs(out, data_dir):
        path = Path(raw_path)
        try:
            data = strict_json_loads(path.read_text(encoding="utf-8-sig"))
        except (OSError, ValueError, UnicodeError):
            continue
        if not isinstance(data, dict):
            continue
        exe_raw, args_raw = data.get("exe"), data.get("args")
        if (
            not isinstance(exe_raw, str)
            or not exe_raw.strip()
            or not isinstance(args_raw, list)
            or not all(isinstance(item, str) for item in args_raw)
        ):
            continue
        cwd_raw = data.get("cwd")
        base_dir = Path(cwd_raw) if isinstance(cwd_raw, str) and cwd_raw.strip() else out
        if not base_dir.is_absolute():
            base_dir = out / base_dir
        backend = data.get("backend")
        if exe_raw.startswith("component:"):
            exe_path = resolve_q4_lite_reference(
                out, exe_raw, system,
                backend.strip().lower() if isinstance(backend, str) and backend.strip() else None,
            )
            if exe_path is None:
                continue
        else:
            exe_path = Path(exe_raw)
            if not exe_path.is_absolute():
                exe_path = base_dir / exe_path
        if not (exe_path.is_file() and (system == "Windows" or os.access(exe_path, os.X_OK))):
            continue
        model_asset, _, _, _ = inspect_polystrata_payload(data, path, (out, path.parent, data_dir))
        if model_asset is None:
            continue
        if model_asset.is_file() and model_asset.suffix.lower() == ".gguf" and _is_poly_config(data):
            try:
                _check_gguf_arch(model_asset)
            except PreparationError:
                continue
        try:
            mtime = path.stat().st_mtime
        except OSError:
            mtime = 0.0
        valid.append((mtime, raw_path))
    valid.sort(key=lambda item: (-item[0], item[1]))
    return [path for _, path in valid]


def _verify_polystrata_installation(
    out_path: Path, data_path: Path, *, system: str, require_configs: bool,
    log_path: Path | None = None,
) -> tuple[dict[str, Path], list[str], dict]:
    extra = {"log_path": str(log_path)} if log_path is not None else {}
    verified_py = pick_venv_python(out_path / ".venv", platform_system=system)
    if verified_py is None:
        raise PreparationError(
            "polystrata_venv_missing", code=2,
            details={**failure_details("verifying", "polystrata_venv_missing"), **extra},
        )
    try:
        binaries = validate_polystrata_layout(out_path, verified_py, platform_system=system)
        model_configs: list[str] = []
        if require_configs:
            model_configs = _valid_model_configs(out_path, data_path, system=system)
            if not model_configs:
                raise PreparationError(
                    "polystrata_config_missing", code=2,
                    details={**failure_details("verifying", "polystrata_config_missing"), **extra},
                )
        installation = build_installation(
            "polystrata", verified_py, working_directory=out_path,
            data_dir=data_path if data_path.is_dir() else None,
        )
    except PreflightError as exc:
        reason = str(exc)
        raise PreparationError(
            reason, code=2, details={**failure_details("verifying", reason), **extra}
        ) from None
    return binaries, model_configs, installation


def _resolve_prepare_setup(
    out: str | Path, *, data_dir: str | Path | None, source: str | None,
    expected_sha256: str | None, resume: bool, progress_stream: bool,
    emitter: ProgressEmitter | None, inputs=(),
):
    remote_source, local_archive, kind = resolve_polystrata_source(source)
    checked_sha = check_default_polystrata_sha256(remote_source, validate_sha256(expected_sha256))
    out_path = resolve_output_path(out, resume=resume, inputs=inputs, stage="preflight")
    data_path = (
        Path(data_dir).expanduser().absolute()
        if data_dir is not None
        else out_path.parent / "PolyStrata-data"
    )
    progress = emitter if emitter is not None else ProgressEmitter(enabled=progress_stream)
    progress.update(
        "preflight", 0, None, step=1, step_total=4, detail="checking prerequisites", force=True
    )
    return remote_source, local_archive, kind, checked_sha, out_path, data_path, progress


def prepare_polystrata(
    out: str | Path, *, data_dir: str | Path | None = None, family: str | None = None,
    model: str | None = None, context: int | None = None, backend: str | None = None,
    model_source: str | None = None, gguf_path: str | Path | None = None,
    source: str | None = None, expected_sha256: str | None = None,
    proxy_origin: str | None = None, resume: bool = False, progress_stream: bool = False,
    timeout_seconds: float = 3600, client=None, emitter: ProgressEmitter | None = None,
    platform_info: tuple[str, str] | None = None, macos_version: str | None = None,
    xcode_clt_check: Callable[[], bool] | None = None,
    linux_venv_check: Callable[[str], bool] | None = None,
    gpu_probe: Callable[[str], dict] | None = None,
    build_tools_check: Callable[[bool], list[str]] | None = None,
    cpu_features_probe: Callable[[str], tuple[dict, str, dict]] | None = None,
    disk_usage_fn=shutil.disk_usage, venv_creator: Callable[[Path], Path] | None = None,
    venv_python: str | None = None, env: dict[str, str] | None = None,
) -> dict:
    """Run managed 4-stage PolyStrata setup: preflight -> runtime -> setup.py -> verify."""
    gguf_resolved = Path(gguf_path).expanduser().absolute() if gguf_path is not None else None
    inputs = (gguf_resolved,) if gguf_resolved and gguf_resolved.exists() else ()
    remote_source, local_archive, kind, expected_sha256, out_path, data_path, progress = (
        _resolve_prepare_setup(
            out, data_dir=data_dir, source=source, expected_sha256=expected_sha256,
            resume=resume, progress_stream=progress_stream, emitter=emitter, inputs=inputs,
        )
    )
    preflight = run_polystrata_preflight(
        out_path, data_path, family=family, model=model, context=context, backend=backend,
        model_source=model_source, gguf_path=gguf_resolved, proxy_origin=proxy_origin,
        timeout_seconds=timeout_seconds, resume=resume, platform_info=platform_info,
        macos_version=macos_version, xcode_clt_check=xcode_clt_check,
        linux_venv_check=linux_venv_check, gpu_probe=gpu_probe,
        build_tools_check=build_tools_check, cpu_features_probe=cpu_features_probe,
        disk_usage_fn=disk_usage_fn, venv_python=venv_python, env=env,
    )
    system = preflight["platform"]
    reused_runtime = acquire_runtime_tree(
        out_path, remote_source=remote_source, local_archive=local_archive, kind=kind,
        expected_sha256=expected_sha256, resume=resume, timeout_seconds=timeout_seconds,
        proxy_origin=proxy_origin, client=client, emitter=progress,
    )
    data_path.mkdir(parents=True, exist_ok=True)
    resolved_creator = (
        VenvCreator.from_dict(preflight["venv_creator"])
        if isinstance(preflight.get("venv_creator"), dict)
        else None
    )
    reusable = bool(preflight.get("reuse_existing_venv"))
    progress.update(
        "setup_engine", 0, None, step=3, step_total=4,
        detail="reusing Python environment" if reusable else "creating Python environment",
        force=True,
    )
    venv_py = _ensure_polystrata_venv(
        out_path, system=system, timeout_seconds=timeout_seconds, venv_creator=venv_creator,
        venv_python=venv_python, resolved_creator=resolved_creator, reuse_existing_venv=reusable,
        proxy_origin=proxy_origin, env=env, linux_venv_check=linux_venv_check,
    )
    log_path = run_setup_process(
        out_path, venv_py, data_path, system=system,
        family=preflight.get("resolved_family", family),
        model=preflight.get("resolved_model", model),
        context=context, backend=backend, model_source=model_source, gguf_path=gguf_resolved,
        proxy_origin=proxy_origin, timeout_seconds=timeout_seconds, emitter=progress,
    )
    progress.update(
        "verifying", 0, None, step=4, step_total=4,
        detail="verifying PolyStrata installation", force=True,
    )
    _, model_configs, installation = _verify_polystrata_installation(
        out_path, data_path, system=system, require_configs=True, log_path=log_path
    )
    installation_path = write_installation_file(
        out_path / INSTALLATION_FILE_NAME, installation, resume=resume
    )
    progress.update(
        "verifying", 0, None, step=4, step_total=4, percent=100.0,
        detail="PolyStrata installation verified", force=True,
    )
    return {
        "out": str(out_path),
        "data_dir": str(data_path),
        "installation_path": installation_path,
        "installation": installation,
        "model_config_path": model_configs[0],
        "model_configs": model_configs,
        "log_path": str(log_path),
        "version": read_build_version(out_path),
        "backend": read_build_backend(out_path),
        "resumed": bool(resume and reused_runtime),
        "ready_to_run": True,
        "model_requests_sent": 0,
    }
