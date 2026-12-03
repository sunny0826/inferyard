"""Managed Python venv engine installation and in-place upgrade shared by CLI and node agent."""

from __future__ import annotations

import json
import os
import shutil
import subprocess
from collections.abc import Callable
from pathlib import Path
from typing import Any

from inferyard.platforms.engine_scan_meta import has_venv_package, read_venv_package_version
from inferyard.platforms.platform_io import sync_directory
from inferyard.provisioning.managed_engine_receipt import (
    MANAGED_VENV_INSTALL_MODE,
    infer_managed_version,
    read_managed_engine_receipt,
    sanitize_receipt_source_url,
    write_managed_engine_receipt,
)
from inferyard.provisioning.preparation_io import PreparationError, linked, new_path

MANAGED_VENV_FAMILIES = ("mlx-lm", "vllm")


def _venv_python(venv_dir: Path) -> Path:
    return venv_dir / ("Scripts/python.exe" if os.name == "nt" else "bin/python3")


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


def _write_installation_version(destination: Path, version: str | None) -> None:
    if not version:
        return
    inst_path = destination / "installation.json"
    if not inst_path.is_file() or linked(inst_path):
        return
    try:
        doc = json.loads(inst_path.read_text(encoding="utf-8"))
    except (OSError, ValueError):
        return
    if not isinstance(doc, dict):
        return
    doc["version"] = version
    tmp = inst_path.with_suffix(".tmp")
    tmp.write_text(json.dumps(doc, indent=2) + "\n", encoding="utf-8")
    os.replace(tmp, inst_path)


def _refresh_installation_version(
    destination: Path,
    family: str,
    *,
    fallback_version: str = "",
) -> str | None:
    inst_path = destination / "installation.json"
    if not inst_path.is_file() or linked(inst_path):
        return None
    live_version = read_venv_package_version(destination / "venv", family)
    resolved = live_version or (fallback_version.strip() or None)
    _write_installation_version(destination, resolved)
    return resolved


def prepare_managed_venv(
    destination: Path,
    *,
    family: str,
    packages: list[str] | tuple[str, ...] = (),
    wheel_urls: list[str] | tuple[str, ...] = (),
    python: str | None = None,
    version: str | None = None,
    release_id: str | None = None,
    build_id: str | None = None,
    source_url: str | None = None,
    proxy_origin: str | None = None,
    progress_stream: bool = False,
    upgrade: bool = False,
    uv_finder: Callable[[], str | None] | None = None,
    runner: Callable[..., Any] | None = None,
) -> dict[str, Any]:
    """Create or upgrade a managed engine venv, installation.json, and managed receipt."""
    from inferyard.application.engine_detect import execute as init_execute
    from inferyard.application.types import CommandRequest
    from inferyard.node.diagnostics import extract_subprocess_error
    from inferyard.node.engine_ops import find_uv, validate_managed_venv_target
    from inferyard.provisioning.http_client import (
        resolve_effective_proxy_origin,
        validate_proxy_origin,
    )
    from inferyard.provisioning.system_proxy import apply_subprocess_proxy_env
    from inferyard.provisioning.transfer_progress import ProgressEmitter

    family_clean = (family or "").strip()
    if family_clean not in MANAGED_VENV_FAMILIES:
        raise PreparationError("invalid_input", details={"failure_cause": "unsupported_family"})

    wheels = _clean_specs(wheel_urls)
    pkgs = _clean_specs(packages)
    if not wheels and not pkgs:
        raise PreparationError(
            "invalid_input", details={"failure_cause": "managed_venv_packages_required"}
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

    def run_uv(cmd: list[str]) -> None:
        try:
            exec_run(
                cmd,
                check=True,
                env=env,
                stdout=subprocess.DEVNULL if progress_stream else None,
                stderr=subprocess.PIPE,
                text=True,
            )
        except subprocess.CalledProcessError as exc:
            detail = extract_subprocess_error(exc.stderr, exc.returncode)
            raise PreparationError(
                "engine_install_failed",
                details={"failure_cause": detail},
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
        if os.path.lexists(target):
            # Allow reusing an existing empty non-symlink directory only? No — reject non-empty
            # or pre-existing directories consistently via new_path to avoid clobbering.
            target = new_path(target)
        else:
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
            run_uv([uv, "venv", "--python", py_ver, str(venv_dir)])

        emitter.update("installing_packages", 0)
        cmd = [uv, "pip", "install"]
        if upgrade:
            cmd.append("--upgrade")
        cmd.extend(["--python", str(venv_py), *wheels, *pkgs])
        run_uv(cmd)
        if not has_venv_package(venv_dir, family_clean):
            raise PreparationError(
                "engine_install_failed",
                details={"failure_cause": f"engine_package_missing:{family_clean}"},
            )

        emitter.update("registering_engine", 0)
        inst_path = target / "installation.json"
        if not upgrade or not inst_path.is_file():
            code, result = init_execute(
                CommandRequest(
                    "engine init-installation",
                    family=family_clean,
                    executable=venv_py,
                    working_directory=target,
                    runtime_roots=[venv_dir],
                    out=inst_path,
                )
            )
            if code != 0:
                raise PreparationError(
                    "engine_install_failed",
                    details={"failure_cause": ",".join(result.limitations) or "init_failed"},
                )

        fallback_ver = infer_managed_version(
            family=family_clean,
            explicit=version,
            packages=pkgs,
            wheel_urls=wheels,
        )
        resolved_ver = _refresh_installation_version(
            target, family_clean, fallback_version=fallback_ver
        )
        effective_source = sanitize_receipt_source_url(source_url)
        if not effective_source and wheels:
            effective_source = sanitize_receipt_source_url(wheels[0])
        if not effective_source and existing_receipt:
            effective_source = sanitize_receipt_source_url(
                str(existing_receipt.get("source_url") or "")
            )
        effective_release_id = (release_id or "").strip()
        if not effective_release_id and existing_receipt:
            effective_release_id = str(existing_receipt.get("release_id") or "").strip()
        effective_build_id = (build_id or "").strip()
        if not effective_build_id and existing_receipt:
            effective_build_id = str(existing_receipt.get("build_id") or "").strip()
        existing_installed_at = (
            str(existing_receipt.get("installed_at") or "").strip() or None
            if existing_receipt
            else None
        )

        receipt_path = write_managed_engine_receipt(
            target,
            family=family_clean,
            install_mode=MANAGED_VENV_INSTALL_MODE,
            version=resolved_ver or "",
            release_id=effective_release_id,
            build_id=effective_build_id,
            source_url=effective_source,
            installed_at=existing_installed_at if upgrade else None,
        )
        sync_directory(target)
    except BaseException:
        if created_root is not None:
            shutil.rmtree(created_root, ignore_errors=True)
        raise

    return {
        "out": str(target),
        "family": family_clean,
        "installation_path": str(inst_path),
        "managed_receipt": str(receipt_path),
        "install_mode": MANAGED_VENV_INSTALL_MODE,
        "version": resolved_ver,
        "status": "done",
    }
