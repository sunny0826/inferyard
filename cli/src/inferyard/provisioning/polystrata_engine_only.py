"""Pure-engine PolyStrata install and upgrade (runtime source + venv + prebuilt strata-poly)."""

from __future__ import annotations

from collections.abc import Callable
from pathlib import Path
import shutil

from inferyard.platforms.local_engines.detect_polystrata import (
    read_build_backend,
    read_build_version,
)
from inferyard.provisioning.engine_source_download import validate_sha256
from inferyard.provisioning.polystrata_archive import INSTALLATION_FILE_NAME, acquire_runtime_tree
from inferyard.provisioning.polystrata_prebuilt import (
    DirectoryBackup,
    PrebuiltPublish,
    install_prebuilt_binary,
)
from inferyard.provisioning.polystrata_preflight import run_polystrata_preflight
from inferyard.provisioning.polystrata_prepare import (
    _ensure_polystrata_venv,
    _resolve_prepare_setup,
    _run_venv_subprocess,
    _verify_polystrata_installation,
)
from inferyard.provisioning.preparation_io import linked, write_installation_file
from inferyard.provisioning.transfer_progress import ProgressEmitter

__all__ = ["CUDA_13_WHEELS", "prepare_polystrata_engine_only"]

CUDA_13_WHEELS = ("nvidia-cublas==13.0.2.14", "nvidia-cuda-runtime==13.0.96")


def _install_venv_packages(
    venv_py: Path, requirements_file: Path | None, extra_packages: tuple[str, ...], *,
    uv_executable: str | None, proxy_origin: str | None, timeout_seconds: float,
    env: dict[str, str] | None,
    pip_installer: Callable[[Path, Path | None, tuple[str, ...]], None] | None,
) -> None:
    if requirements_file is None and not extra_packages:
        return
    if pip_installer is not None:
        pip_installer(venv_py, requirements_file, extra_packages)
        return
    cmd = (
        [uv_executable, "pip", "install", "--python", str(venv_py)]
        if uv_executable
        else [str(venv_py), "-m", "pip", "install"]
    )
    if requirements_file is not None:
        cmd.extend(["-r", str(requirements_file)])
    cmd.extend(extra_packages)
    _run_venv_subprocess(
        cmd, proxy_origin=proxy_origin, env=env,
        timeout=min(float(timeout_seconds), 600.0), include_tail=True,
    )


def prepare_polystrata_engine_only(
    out: str | Path, *, data_dir: str | Path | None = None, backend: str | None = None,
    source: str | None = None, expected_sha256: str | None = None,
    prebuilt_source: str | None = None, prebuilt_expected_sha256: str | None = None,
    proxy_origin: str | None = None, resume: bool = False, progress_stream: bool = False,
    timeout_seconds: float = 1800, client=None, emitter: ProgressEmitter | None = None,
    platform_info: tuple[str, str] | None = None, macos_version: str | None = None,
    linux_venv_check: Callable[[str], bool] | None = None,
    gpu_probe: Callable[[str], dict] | None = None, disk_usage_fn=shutil.disk_usage,
    venv_creator: Callable[[Path], Path] | None = None, venv_python: str | None = None,
    pip_installer: Callable[[Path, Path | None, tuple[str, ...]], None] | None = None,
    env: dict[str, str] | None = None,
) -> dict:
    """Install or upgrade PolyStrata engine runtime only (no model downloads or setup.py)."""
    prebuilt_expected_sha256 = validate_sha256(prebuilt_expected_sha256)
    remote_source, local_archive, kind, expected_sha256, out_path, data_path, progress = (
        _resolve_prepare_setup(
            out, data_dir=data_dir, source=source, expected_sha256=expected_sha256,
            resume=resume, progress_stream=progress_stream, emitter=emitter,
        )
    )
    pf = run_polystrata_preflight(
        out_path, data_path, engine_only=True, prebuilt_source=prebuilt_source, backend=backend,
        proxy_origin=proxy_origin, timeout_seconds=timeout_seconds, resume=resume,
        platform_info=platform_info, macos_version=macos_version,
        linux_venv_check=linux_venv_check, gpu_probe=gpu_probe, disk_usage_fn=disk_usage_fn,
        venv_python=venv_python, env=env,
    )
    system, arch = pf["platform"], pf["architecture"]
    resolved_creator, reusable_venv = pf["venv_creator_obj"], bool(pf["reuse_existing_venv"])

    reused_runtime = acquire_runtime_tree(
        out_path, remote_source=remote_source, local_archive=local_archive, kind=kind,
        expected_sha256=expected_sha256, resume=resume, timeout_seconds=timeout_seconds,
        proxy_origin=proxy_origin, client=client, emitter=progress,
    )
    data_path.mkdir(parents=True, exist_ok=True)
    progress.update(
        "setup_engine", 0, None, step=3, step_total=4,
        detail="reusing Python environment" if reusable_venv else "creating Python environment",
        force=True,
    )
    venv_backup = (
        DirectoryBackup.stage(out_path / ".venv") if (resume and not reusable_venv) else None
    )
    effective_backend = backend
    publish: PrebuiltPublish | None = None
    try:
        venv_py = _ensure_polystrata_venv(
            out_path, system=system, timeout_seconds=timeout_seconds, venv_creator=venv_creator,
            venv_python=venv_python, resolved_creator=resolved_creator,
            reuse_existing_venv=reusable_venv, proxy_origin=proxy_origin, env=env,
            linux_venv_check=linux_venv_check,
        )
        if prebuilt_source:
            publish = install_prebuilt_binary(
                out_path, prebuilt_source=prebuilt_source,
                expected_sha256=prebuilt_expected_sha256, system=system, arch=arch,
                requested_backend=backend, timeout_seconds=timeout_seconds,
                proxy_origin=proxy_origin, client=client, emitter=progress,
            )
            effective_backend = publish.backend or effective_backend

        req_file = next(
            (
                c for c in (out_path / "terminal" / "requirements.txt", out_path / "requirements.txt")
                if c.is_file() and not linked(c)
            ),
            None,
        )
        extra_wheels = (
            CUDA_13_WHEELS if system in ("Linux", "Windows") and effective_backend == "cuda" else ()
        )
        uv_exe = (
            resolved_creator.executable
            if (resolved_creator and resolved_creator.kind == "uv")
            else shutil.which("uv")
        )
        progress.update(
            "setup_engine", 0, None, step=3, step_total=4,
            detail="installing runtime packages", force=True,
        )
        _install_venv_packages(
            venv_py, req_file, extra_wheels, uv_executable=uv_exe, proxy_origin=proxy_origin,
            timeout_seconds=timeout_seconds, env=env, pip_installer=pip_installer,
        )
        progress.update(
            "verifying", 0, None, step=4, step_total=4,
            detail="verifying PolyStrata engine", force=True,
        )
        binaries, _, installation = _verify_polystrata_installation(
            out_path, data_path, system=system, require_configs=False
        )
        installation_path = write_installation_file(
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
        "verifying", 0, None, step=4, step_total=4, percent=100.0,
        detail="PolyStrata engine verified", force=True,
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
