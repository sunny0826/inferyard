"""Managed Python venv engine installation and in-place upgrade helpers."""

from __future__ import annotations

import json
import os
import subprocess
from pathlib import Path

from inferyard.node.diagnostics import extract_subprocess_error
from inferyard.node.engine_ops import find_uv, validate_managed_venv_target
from inferyard.platforms.engine_scan_meta import read_venv_package_version


def _refresh_installation_version(destination: Path, family: str) -> str | None:
    inst_path = destination / "installation.json"
    if not inst_path.is_file() or inst_path.is_symlink():
        return None
    version = read_venv_package_version(destination / "venv", family)
    if not version:
        return None
    try:
        doc = json.loads(inst_path.read_text(encoding="utf-8"))
    except (OSError, ValueError):
        return version
    if isinstance(doc, dict):
        doc["version"] = version
        tmp = inst_path.with_suffix(".tmp")
        tmp.write_text(json.dumps(doc, indent=2) + "\n", encoding="utf-8")
        os.replace(tmp, inst_path)
    return version


def install_managed_venv(
    destination: Path,
    params: dict,
    *,
    progress_stream: bool,
    upgrade: bool = False,
    uv_finder=None,
) -> dict:
    from inferyard.application.engine_detect import execute as init_execute
    from inferyard.application.types import CommandRequest
    from inferyard.node.rpc import RPCError
    from inferyard.provisioning.http_client import (
        resolve_effective_proxy_origin,
        validate_proxy_origin,
    )
    from inferyard.provisioning.preparation_io import PreparationError
    from inferyard.provisioning.system_proxy import apply_subprocess_proxy_env
    from inferyard.provisioning.transfer_progress import ProgressEmitter

    uv = (uv_finder or find_uv)()
    if not uv:
        raise RPCError("engine_install_failed", "uv_not_found")
    venv_dir = destination / "venv"
    venv_py = venv_dir / ("Scripts/python.exe" if os.name == "nt" else "bin/python3")
    env = os.environ.copy()
    raw_proxy = params.get("proxy_origin")
    try:
        proxy = (
            validate_proxy_origin(raw_proxy)
            if isinstance(raw_proxy, str) and raw_proxy
            else resolve_effective_proxy_origin(None)
        )
    except PreparationError as exc:
        raise ValueError(exc.reason) from exc
    apply_subprocess_proxy_env(env, proxy)
    emitter = ProgressEmitter(enabled=progress_stream)

    def run(cmd: list[str]) -> None:
        try:
            subprocess.run(
                cmd,
                check=True,
                env=env,
                stdout=subprocess.DEVNULL if progress_stream else None,
                stderr=subprocess.PIPE,
                text=True,
            )
        except subprocess.CalledProcessError as exc:
            raise RPCError(
                "engine_install_failed", extract_subprocess_error(exc.stderr, exc.returncode)
            ) from exc

    wheels = [str(w) for w in (params.get("wheel_urls") or []) if w]
    pkgs = [str(p) for p in (params.get("packages") or []) if p]
    if not wheels and not pkgs:
        raise ValueError("managed_venv requires wheel_urls or packages")

    emitter.update("creating_venv", 0)
    family = str(params.get("family") or "").strip()
    if upgrade:
        validate_managed_venv_target(destination, family)
    else:
        destination.mkdir(parents=True, exist_ok=True)
        py_ver = str(params.get("python") or "3.12")
        run([uv, "venv", "--python", py_ver, str(venv_dir)])

    emitter.update("installing_packages", 0)
    cmd = [uv, "pip", "install"]
    if upgrade:
        cmd.append("--upgrade")
    cmd.extend(["--python", str(venv_py), *wheels, *pkgs])
    run(cmd)

    emitter.update("registering_engine", 0)
    inst_path = destination / "installation.json"
    if not upgrade or not inst_path.is_file():
        code, result = init_execute(
            CommandRequest(
                "engine init-installation",
                family=family,
                executable=venv_py,
                working_directory=destination,
                runtime_roots=[venv_dir],
                out=inst_path,
            )
        )
        if code != 0:
            raise RPCError("engine_install_failed", ",".join(result.limitations))
    version = _refresh_installation_version(destination, family)
    return {
        "installation_path": str(inst_path),
        "install_mode": "managed_venv",
        "version": version,
        "status": "done",
    }
