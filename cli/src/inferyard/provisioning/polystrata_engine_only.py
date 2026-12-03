"""Pure-engine PolyStrata install and upgrade (runtime source + venv + prebuilt strata-poly)."""

from __future__ import annotations

from collections.abc import Callable
import math
import os
from pathlib import Path
import platform
import shutil
import subprocess

from inferyard.contracts.redaction import redact_sensitive_text
from inferyard.errors import PreflightError
from inferyard.platforms.local_engines.detect import build_installation
from inferyard.platforms.local_engines.detect_polystrata import (
    find_polystrata_engine_binaries,
    pick_venv_python,
    read_build_backend,
    read_build_version,
    validate_polystrata_layout,
)
from inferyard.provisioning.acquire_errors import classify_os_error, failure_details
from inferyard.provisioning.engine_source_download import validate_sha256
from inferyard.provisioning.http_client import validate_proxy_origin
from inferyard.provisioning.polystrata_archive import (
    DEFAULT_POLYSTRATA_SOURCE_SHA256,
    DEFAULT_POLYSTRATA_SOURCE_URL,
    INSTALLATION_FILE_NAME,
    acquire_runtime_tree,
    has_extracted_polystrata_files,
    resolve_polystrata_source,
)
from inferyard.provisioning.polystrata_prebuilt import (
    DirectoryBackup,
    PrebuiltPublish,
    install_prebuilt_binary,
)
from inferyard.provisioning.polystrata_preflight import (
    _MIN_MACOS,
    _SUPPORTED_PLATFORMS,
    _VALID_BACKENDS,
    _check_gpu_and_build_tools,
    _parse_version,
    sanitize_log_line,
)
from inferyard.provisioning.polystrata_preflight_checks import (
    _DEFAULT_RUNTIME_DISK_BYTES,
    _RESUME_RUNTIME_DISK_BYTES,
    GIB,
    _check_credentialed_env_urls,
    _disk_free_bytes,
)
from inferyard.provisioning.polystrata_prepare import (
    _ensure_polystrata_venv,
    _write_installation_file,
)
from inferyard.provisioning.polystrata_python import (
    VenvCreator,
    is_supported_python_version,
    probe_python_version,
    resolve_polystrata_venv_creator,
)
from inferyard.provisioning.preparation_io import PreparationError, linked, new_path
from inferyard.provisioning.transfer_progress import ProgressEmitter

__all__ = ["CUDA_13_WHEELS", "prepare_polystrata_engine_only"]

CUDA_13_WHEELS = ("nvidia-cublas==13.0.2.14", "nvidia-cuda-runtime==13.0.96")


def _install_venv_packages(
    venv_py: Path,
    requirements_file: Path | None,
    extra_packages: tuple[str, ...],
    *,
    uv_executable: str | None,
    proxy_origin: str | None,
    timeout_seconds: float,
    env: dict[str, str] | None,
    pip_installer: Callable[[Path, Path | None, tuple[str, ...]], None] | None,
) -> None:
    if requirements_file is None and not extra_packages:
        return
    if pip_installer is not None:
        pip_installer(venv_py, requirements_file, extra_packages)
        return
    if uv_executable:
        cmd = [uv_executable, "pip", "install", "--python", str(venv_py)]
    else:
        cmd = [str(venv_py), "-m", "pip", "install"]
    if requirements_file is not None:
        cmd.extend(["-r", str(requirements_file)])
    cmd.extend(extra_packages)
    run_env = dict(os.environ)
    if env is not None:
        run_env.update(env)
    if proxy_origin:
        validated = validate_proxy_origin(proxy_origin)
        assert validated is not None
        for key in ("HTTP_PROXY", "HTTPS_PROXY", "http_proxy", "https_proxy"):
            run_env[key] = validated
    try:
        res = subprocess.run(
            cmd,
            env=run_env,
            stdin=subprocess.DEVNULL,
            capture_output=True,
            text=True,
            timeout=min(float(timeout_seconds), 600.0),
            check=False,
        )
    except (OSError, subprocess.TimeoutExpired) as exc:
        cause = classify_os_error(exc) if isinstance(exc, OSError) else "timeout"
        raise PreparationError(
            "polystrata_venv_failed", code=2, details=failure_details("setup_engine", cause)
        ) from None
    if res.returncode != 0:
        tail = sanitize_log_line(redact_sensitive_text((res.stderr or res.stdout or "").strip()))[
            -300:
        ]
        details = failure_details("setup_engine", "polystrata_venv_failed")
        if tail:
            details["detail"] = tail
        raise PreparationError("polystrata_venv_failed", code=2, details=details)


def _run_engine_only_preflight(
    out_path: Path,
    data_path: Path,
    *,
    backend: str | None,
    prebuilt_source: str | None,
    proxy_origin: str | None,
    timeout_seconds: float,
    resume: bool,
    platform_info: tuple[str, str] | None,
    macos_version: str | None,
    linux_venv_check: Callable[[str], bool] | None,
    gpu_probe: Callable[[str], dict] | None,
    disk_usage_fn,
    venv_python: str | None,
    env: dict[str, str] | None,
) -> tuple[str, str, VenvCreator | None, bool]:
    validate_proxy_origin(proxy_origin)
    if (
        isinstance(timeout_seconds, bool)
        or not isinstance(timeout_seconds, (int, float))
        or not math.isfinite(timeout_seconds)
        or timeout_seconds <= 0
    ):
        raise PreparationError("invalid_input")
    if backend is not None and backend not in _VALID_BACKENDS:
        raise PreparationError("invalid_input")
    if os.path.lexists(data_path) and (linked(data_path) or not data_path.is_dir()):
        raise PreparationError("invalid_input")
    if resume and os.path.lexists(out_path) and (linked(out_path) or not out_path.is_dir()):
        raise PreparationError("output_exists")

    system, arch = (
        platform_info if platform_info is not None else (platform.system(), platform.machine())
    )
    if arch in ("x86_64", "AMD64"):
        arch = "x64"
    elif arch == "aarch64":
        arch = "arm64"

    blockers: list[dict] = []
    if (system, arch) not in _SUPPORTED_PLATFORMS:
        blockers.append(
            {
                "code": "polystrata_platform_unsupported",
                "message": f"PolyStrata managed setup does not support {system}/{arch}.",
                "fix_command": None,
            }
        )
    elif backend is not None and backend != "auto":
        if system == "Darwin" and backend != "metal":
            blockers.append(
                {
                    "code": "polystrata_backend_unsupported",
                    "message": f"Backend '{backend}' is not supported on macOS (use metal or auto).",
                    "fix_command": None,
                }
            )
        elif system != "Darwin" and backend == "metal":
            blockers.append(
                {
                    "code": "polystrata_backend_unsupported",
                    "message": "Metal backend is only supported on Apple Silicon macOS.",
                    "fix_command": None,
                }
            )
    blockers.extend(_check_credentialed_env_urls(dict(os.environ) if env is None else env))
    if system == "Darwin" and arch == "arm64":
        raw_ver = macos_version if macos_version is not None else platform.mac_ver()[0]
        parsed_ver = _parse_version(raw_ver)
        if parsed_ver is None or parsed_ver < _MIN_MACOS:
            blockers.append(
                {
                    "code": "polystrata_macos_too_old",
                    "message": "macOS 15.0 or newer is required for PolyStrata Metal.",
                    "fix_command": None,
                }
            )

    existing_bins = (
        find_polystrata_engine_binaries(out_path, platform_system=system)
        if (resume and out_path.is_dir())
        else {}
    )
    if not prebuilt_source and not existing_bins:
        blockers.append(
            {
                "code": "local_engine_polystrata_engine_missing",
                "message": "Engine-only PolyStrata setup requires --prebuilt-source.",
                "fix_command": None,
            }
        )

    reusable_venv = False
    resolved_creator: VenvCreator | None = None
    if (
        resume
        and venv_python is None
        and os.path.lexists(out_path)
        and not linked(out_path)
        and (out_path / ".venv" / "pyvenv.cfg").is_file()
        and not linked(out_path / ".venv")
    ):
        existing_py = pick_venv_python(out_path / ".venv", platform_system=system)
        if existing_py is not None and is_supported_python_version(
            probe_python_version(str(existing_py))
        ):
            reusable_venv = True
    if (system, arch) in _SUPPORTED_PLATFORMS and not reusable_venv:
        resolved_creator, py_blockers = resolve_polystrata_venv_creator(
            system=system, venv_python=venv_python, env=env, venv_check=linux_venv_check
        )
        blockers.extend(py_blockers)

    blockers.extend(_check_gpu_and_build_tools(system, backend, None, gpu_probe, lambda _n: []))

    runtime_extracted = (
        resume
        and (out_path / ".inferyard-runtime.json").is_file()
        and has_extracted_polystrata_files(out_path)
    )
    runtime_needed = _RESUME_RUNTIME_DISK_BYTES if runtime_extracted else _DEFAULT_RUNTIME_DISK_BYTES
    out_free, _ = _disk_free_bytes(out_path, disk_usage_fn=disk_usage_fn)
    if out_free is not None and out_free < runtime_needed:
        blockers.append(
            {
                "code": "polystrata_disk_insufficient",
                "message": (
                    f"Insufficient disk space: {out_free / GIB:.1f} GiB free, "
                    f"{runtime_needed / GIB:.1f} GiB required."
                ),
                "required_bytes": runtime_needed,
                "free_bytes": out_free,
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
    return system, arch, resolved_creator, reusable_venv


def prepare_polystrata_engine_only(
    out: str | Path,
    *,
    data_dir: str | Path | None = None,
    backend: str | None = None,
    source: str | None = None,
    expected_sha256: str | None = None,
    prebuilt_source: str | None = None,
    prebuilt_expected_sha256: str | None = None,
    proxy_origin: str | None = None,
    resume: bool = False,
    progress_stream: bool = False,
    timeout_seconds: float = 1800,
    client=None,
    emitter: ProgressEmitter | None = None,
    platform_info: tuple[str, str] | None = None,
    macos_version: str | None = None,
    linux_venv_check: Callable[[str], bool] | None = None,
    gpu_probe: Callable[[str], dict] | None = None,
    disk_usage_fn=shutil.disk_usage,
    venv_creator: Callable[[Path], Path] | None = None,
    venv_python: str | None = None,
    pip_installer: Callable[[Path, Path | None, tuple[str, ...]], None] | None = None,
    env: dict[str, str] | None = None,
) -> dict:
    """Install or upgrade PolyStrata engine runtime only (no model downloads or setup.py)."""
    expected_sha256 = validate_sha256(expected_sha256)
    prebuilt_expected_sha256 = validate_sha256(prebuilt_expected_sha256)
    remote_source, local_archive, kind = resolve_polystrata_source(source)
    if remote_source is not None and remote_source.url == DEFAULT_POLYSTRATA_SOURCE_URL:
        if expected_sha256 is not None and expected_sha256 != DEFAULT_POLYSTRATA_SOURCE_SHA256:
            raise PreparationError(
                "engine_checksum_mismatch",
                details=failure_details("verify", "engine_checksum_mismatch"),
            )
        expected_sha256 = DEFAULT_POLYSTRATA_SOURCE_SHA256

    try:
        if resume:
            candidate = Path(out).absolute()
            parent = candidate.parent.resolve(strict=True)
            if not parent.is_dir():
                raise NotADirectoryError(parent)
            out_path = parent / candidate.name
        else:
            out_path = new_path(out)
    except OSError as exc:
        raise PreparationError(
            "io_error", 4, details=failure_details("preflight", classify_os_error(exc))
        ) from None

    data_path = (
        Path(data_dir).expanduser().absolute()
        if data_dir is not None
        else out_path.parent / "PolyStrata-data"
    )
    progress = emitter if emitter is not None else ProgressEmitter(enabled=progress_stream)

    progress.update(
        "preflight", 0, None, step=1, step_total=4, detail="checking prerequisites", force=True
    )
    system, arch, resolved_creator, reusable_venv = _run_engine_only_preflight(
        out_path,
        data_path,
        backend=backend,
        prebuilt_source=prebuilt_source,
        proxy_origin=proxy_origin,
        timeout_seconds=timeout_seconds,
        resume=resume,
        platform_info=platform_info,
        macos_version=macos_version,
        linux_venv_check=linux_venv_check,
        gpu_probe=gpu_probe,
        disk_usage_fn=disk_usage_fn,
        venv_python=venv_python,
        env=env,
    )

    reused_runtime = acquire_runtime_tree(
        out_path,
        remote_source=remote_source,
        local_archive=local_archive,
        kind=kind,
        expected_sha256=expected_sha256,
        resume=resume,
        timeout_seconds=timeout_seconds,
        proxy_origin=proxy_origin,
        client=client,
        emitter=progress,
    )
    data_path.mkdir(parents=True, exist_ok=True)

    progress.update(
        "setup_engine", 0, None, step=3, step_total=4,
        detail="reusing Python environment" if reusable_venv else "creating Python environment",
        force=True,
    )
    venv_backup = DirectoryBackup.stage(out_path / ".venv") if (resume and not reusable_venv) else None
    effective_backend = backend
    publish: PrebuiltPublish | None = None
    try:
        venv_py = _ensure_polystrata_venv(
            out_path,
            system=system,
            timeout_seconds=timeout_seconds,
            venv_creator=venv_creator,
            venv_python=venv_python,
            resolved_creator=resolved_creator,
            reuse_existing_venv=reusable_venv,
            proxy_origin=proxy_origin,
            env=env,
            linux_venv_check=linux_venv_check,
        )
        if prebuilt_source:
            publish = install_prebuilt_binary(
                out_path,
                prebuilt_source=prebuilt_source,
                expected_sha256=prebuilt_expected_sha256,
                system=system,
                arch=arch,
                requested_backend=backend,
                timeout_seconds=timeout_seconds,
                proxy_origin=proxy_origin,
                client=client,
                emitter=progress,
            )
            if publish.backend:
                effective_backend = publish.backend

        req_file: Path | None = None
        for cand in (out_path / "terminal" / "requirements.txt", out_path / "requirements.txt"):
            if cand.is_file() and not linked(cand):
                req_file = cand
                break
        extra_wheels = (
            CUDA_13_WHEELS if system in ("Linux", "Windows") and effective_backend == "cuda" else ()
        )
        uv_exe = (
            resolved_creator.executable
            if (resolved_creator and resolved_creator.kind == "uv")
            else shutil.which("uv")
        )
        progress.update(
            "setup_engine", 0, None, step=3, step_total=4, detail="installing runtime packages", force=True
        )
        _install_venv_packages(
            venv_py,
            req_file,
            extra_wheels,
            uv_executable=uv_exe,
            proxy_origin=proxy_origin,
            timeout_seconds=timeout_seconds,
            env=env,
            pip_installer=pip_installer,
        )

        progress.update(
            "verifying", 0, None, step=4, step_total=4, detail="verifying PolyStrata engine", force=True
        )
        verified_py = pick_venv_python(out_path / ".venv", platform_system=system)
        if verified_py is None:
            raise PreparationError(
                "polystrata_venv_missing",
                code=2,
                details=failure_details("verifying", "polystrata_venv_missing"),
            )
        try:
            binaries = validate_polystrata_layout(out_path, verified_py, platform_system=system)
            installation = build_installation(
                "polystrata",
                verified_py,
                working_directory=out_path,
                data_dir=data_path if data_path.is_dir() else None,
            )
        except PreflightError as exc:
            reason = str(exc)
            raise PreparationError(
                reason, code=2, details=failure_details("verifying", reason)
            ) from None

        installation_path = _write_installation_file(
            out_path / INSTALLATION_FILE_NAME, installation, resume=resume
        )
    except BaseException:
        if publish is not None:
            publish.rollback()
        if venv_backup is not None:
            venv_backup.rollback()
        raise
    if publish is not None:
        publish.commit()
    if venv_backup is not None:
        venv_backup.commit()
    progress.update(
        "verifying", 0, None, step=4, step_total=4, percent=100.0, detail="PolyStrata engine verified", force=True
    )
    return {
        "out": str(out_path),
        "data_dir": str(data_path),
        "installation_path": installation_path,
        "installation": installation,
        "version": read_build_version(out_path),
        "backend": read_build_backend(out_path) or effective_backend,
        "engine_only": True,
        "binaries": {role: str(path) for role, path in binaries.items()},
        "resumed": bool(resume and reused_runtime),
        "ready_to_run": True,
        "model_requests_sent": 0,
    }
