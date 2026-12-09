"""Managed Python venv engine installation and in-place upgrade shared by CLI and node agent."""

from __future__ import annotations

import os
import shutil
import subprocess
from collections.abc import Callable
from pathlib import Path
from typing import Any

from inferyard._io import atomic_write_json, find_uv_executable, read_json_dict
from inferyard.contracts.error_reasons import safe_reason
from inferyard.contracts.redaction import extract_subprocess_error
from inferyard.errors import ContractError, PreflightError
from inferyard.platforms.engine_scan_meta import has_venv_package, read_venv_package_version
from inferyard.platforms.local_engines.detect import build_installation, write_installation
from inferyard.platforms.platform_io import sync_directory
from inferyard.provisioning.managed_engine_receipt import (
    MANAGED_VENV_INSTALL_MODE, infer_managed_version, read_managed_engine_receipt,
    sanitize_receipt_source_url, write_managed_engine_receipt,
)
from inferyard.provisioning.preparation_io import (
    PreparationError, linked, new_path, validate_positive_timeout,
)

MANAGED_VENV_FAMILIES = ("mlx-lm", "vllm", "omlx")
DEFAULT_UV_VENV_TIMEOUT_SECONDS = 300.0
DEFAULT_UV_INSTALL_TIMEOUT_SECONDS = 1800.0


def find_uv() -> str | None:
    return find_uv_executable(include_user_bins=True, verify=False)


def _venv_python(venv_dir: Path) -> Path:
    return venv_dir / ("Scripts/python.exe" if os.name == "nt" else "bin/python3")


def validate_managed_venv_target(unit: Path, expected_family: str) -> None:
    """Ensure unit is a non-symlink managed venv directory matching expected_family."""
    if not expected_family:
        raise ValueError("family is required for managed_venv upgrade")
    if not os.path.lexists(unit) or linked(unit) or not unit.is_dir():
        raise ValueError("managed_venv directory is missing or symlinked")
    doc = read_json_dict(unit / "installation.json", allow_symlink=False)
    if doc is None:
        raise ValueError("managed_venv installation.json not found or invalid")
    if str(doc.get("family") or "").strip() != expected_family:
        raise ValueError("managed_venv family mismatch")
    venv_dir = unit / "venv"
    if not venv_dir.is_dir() or venv_dir.is_symlink():
        raise ValueError("managed_venv directory is missing or symlinked")
    unit_real = unit.resolve(strict=True)
    venv_py = _venv_python(venv_dir)
    if not venv_py.is_file() or not venv_py.parent.resolve(strict=True).is_relative_to(unit_real):
        raise ValueError("managed_venv python is missing or outside engine directory")


def _clean_specs(raw: list[str] | tuple[str, ...] | None) -> list[str]:
    specs: list[str] = []
    for item in raw or ():
        if not isinstance(item, str):
            continue
        text = item.strip()
        if not text:
            continue
        if text.startswith("-") or "\x00" in text or "\n" in text or "\r" in text:
            raise PreparationError("invalid_input")
        specs.append(text)
    return specs


def _refresh_installation_version(
    destination: Path, family: str, *, fallback_version: str = ""
) -> str | None:
    inst_path = destination / "installation.json"
    if not inst_path.is_file() or linked(inst_path):
        return None
    resolved = read_venv_package_version(destination / "venv", family) or (fallback_version.strip() or None)
    if not resolved:
        return None
    if (doc := read_json_dict(inst_path)) is not None:
        doc["version"] = resolved
        atomic_write_json(inst_path, doc, ensure_ascii=True, mode=None, sync_parent=False)
    return resolved


def _fallback_receipt_field(value: str | None, receipt: dict[str, Any] | None, key: str) -> str:
    return (value or "").strip() or (str(receipt.get(key) or "").strip() if receipt else "")


def prepare_managed_venv(
    destination: Path, *, family: str, packages: list[str] | tuple[str, ...] = (),
    wheel_urls: list[str] | tuple[str, ...] = (), python: str | None = None,
    version: str | None = None, release_id: str | None = None, build_id: str | None = None,
    source_url: str | None = None, proxy_origin: str | None = None, progress_stream: bool = False,
    upgrade: bool = False, uv_finder: Callable[[], str | None] | None = None,
    runner: Callable[..., Any] | None = None, uv_timeout: float | None = None,
) -> dict[str, Any]:
    """Create or upgrade a managed engine venv, installation.json, and managed receipt."""
    from inferyard.provisioning.http_client import (
        resolve_effective_proxy_origin, validate_proxy_origin,
    )
    from inferyard.provisioning.system_proxy import apply_subprocess_proxy_env
    from inferyard.provisioning.transfer_progress import ProgressEmitter

    family_clean = (family or "").strip()
    if family_clean not in MANAGED_VENV_FAMILIES:
        raise PreparationError("invalid_input", details={"failure_cause": "unsupported_family"})

    wheels, pkgs = _clean_specs(wheel_urls), _clean_specs(packages)
    if not wheels and not pkgs:
        raise PreparationError(
            "invalid_input", details={"failure_cause": "managed_venv_packages_required"}
        )

    explicit_timeout = validate_positive_timeout(uv_timeout) if uv_timeout is not None else None
    venv_timeout = explicit_timeout if explicit_timeout is not None else DEFAULT_UV_VENV_TIMEOUT_SECONDS
    install_timeout = (
        explicit_timeout if explicit_timeout is not None else DEFAULT_UV_INSTALL_TIMEOUT_SECONDS
    )

    uv = (uv_finder or find_uv)()
    if not uv:
        raise PreparationError("engine_install_failed", details={"failure_cause": "uv_not_found"})

    proxy = (
        validate_proxy_origin(proxy_origin)
        if isinstance(proxy_origin, str) and proxy_origin.strip()
        else resolve_effective_proxy_origin(None)
    )
    env = os.environ.copy()
    apply_subprocess_proxy_env(env, proxy)
    emitter = ProgressEmitter(enabled=progress_stream)
    exec_run = runner or subprocess.run

    def run_uv(cmd: list[str], *, timeout: float) -> None:
        try:
            exec_run(
                cmd, check=True, env=env, stdin=subprocess.DEVNULL,
                stdout=subprocess.DEVNULL if progress_stream else None,
                stderr=subprocess.PIPE, text=True, timeout=timeout,
            )
        except subprocess.TimeoutExpired as exc:
            raise PreparationError(
                "engine_install_failed", details={"failure_cause": "uv_timeout"},
            ) from exc
        except subprocess.CalledProcessError as exc:
            raise PreparationError(
                "engine_install_failed",
                details={"failure_cause": extract_subprocess_error(exc.stderr, exc.returncode)},
            ) from exc

    target = Path(destination)
    created_root: Path | None = None
    existing_receipt: dict[str, Any] | None = None

    emitter.update("creating_venv", 0)
    if upgrade:
        try:
            validate_managed_venv_target(target, family_clean)
        except ValueError as exc:
            raise PreparationError("invalid_input", details={"failure_cause": str(exc)}) from exc
        target = target.resolve(strict=True)
        existing_receipt = read_managed_engine_receipt(target)
    else:
        if os.path.lexists(target) and linked(target):
            raise PreparationError("unsafe_output_path")
        if not os.path.lexists(target):
            target.parent.mkdir(parents=True, exist_ok=True)
        target = new_path(target)
        target.mkdir(parents=False, exist_ok=False)
        if os.name != "nt":
            os.chmod(target, 0o700)
        created_root = target

    venv_dir = target / "venv"
    venv_py = _venv_python(venv_dir)
    try:
        if not upgrade:
            py_ver = (python or "3.12").strip() or "3.12"
            if py_ver.startswith("-") or "\x00" in py_ver:
                raise PreparationError("invalid_input")
            run_uv([uv, "venv", "--python", py_ver, str(venv_dir)], timeout=venv_timeout)

        emitter.update("installing_packages", 0)
        cmd = [uv, "pip", "install", *(["--upgrade"] if upgrade else []), "--python", str(venv_py), *wheels, *pkgs]
        run_uv(cmd, timeout=install_timeout)
        if not has_venv_package(venv_dir, family_clean):
            raise PreparationError(
                "engine_install_failed",
                details={"failure_cause": f"engine_package_missing:{family_clean}"},
            )

        emitter.update("registering_engine", 0)
        inst_path = target / "installation.json"
        if not upgrade or not inst_path.is_file():
            try:
                declaration = build_installation(
                    family_clean, venv_py, working_directory=target, runtime_roots=[venv_dir],
                )
                write_installation(inst_path, declaration)
            except FileExistsError as exc:
                raise PreparationError(
                    "engine_install_failed", details={"failure_cause": "output_exists"},
                ) from exc
            except PreflightError as exc:
                raise PreparationError(
                    "engine_install_failed",
                    details={"failure_cause": safe_reason(exc, "preflight_blocked")},
                ) from exc
            except ContractError as exc:
                raise PreparationError(
                    "engine_install_failed", details={"failure_cause": "invalid_input"},
                ) from exc
            except OSError as exc:
                raise PreparationError(
                    "engine_install_failed", details={"failure_cause": "io_error"},
                ) from exc

        fallback_ver = infer_managed_version(
            family=family_clean, explicit=version, packages=pkgs, wheel_urls=wheels
        )
        resolved_ver = _refresh_installation_version(
            target, family_clean, fallback_version=fallback_ver
        )
        effective_source = (
            sanitize_receipt_source_url(source_url)
            or (sanitize_receipt_source_url(wheels[0]) if wheels else "")
            or sanitize_receipt_source_url(_fallback_receipt_field(None, existing_receipt, "source_url"))
        )
        receipt_path = write_managed_engine_receipt(
            target,
            family=family_clean,
            install_mode=MANAGED_VENV_INSTALL_MODE,
            version=resolved_ver or "",
            release_id=_fallback_receipt_field(release_id, existing_receipt, "release_id"),
            build_id=_fallback_receipt_field(build_id, existing_receipt, "build_id"),
            source_url=effective_source,
            installed_at=(
                _fallback_receipt_field(None, existing_receipt, "installed_at") or None
                if upgrade
                else None
            ),
        )
        sync_directory(target)
    except BaseException:
        if created_root is not None:
            shutil.rmtree(created_root, ignore_errors=True)
        raise

    return {
        "out": str(target), "family": family_clean, "installation_path": str(inst_path),
        "managed_receipt": str(receipt_path), "install_mode": MANAGED_VENV_INSTALL_MODE,
        "version": resolved_ver, "status": "done",
    }
