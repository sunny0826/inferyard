"""Node-agent adapter for managed Python venv engine installation and in-place upgrade."""

from __future__ import annotations

import subprocess
from pathlib import Path

from inferyard.node.engine_ops import find_uv
from inferyard.provisioning.managed_venv import prepare_managed_venv
from inferyard.provisioning.preparation_io import PreparationError


def install_managed_venv(
    destination: Path,
    params: dict,
    *,
    progress_stream: bool,
    upgrade: bool = False,
    uv_finder=None,
) -> dict:
    from inferyard.node.rpc import RPCError

    family = str(params.get("family") or "").strip()
    wheels = [str(w) for w in (params.get("wheel_urls") or []) if w]
    pkgs = [str(p) for p in (params.get("packages") or []) if p]
    if not wheels and not pkgs:
        raise ValueError("managed_venv requires wheel_urls or packages")
    try:
        return prepare_managed_venv(
            destination,
            family=family,
            packages=pkgs,
            wheel_urls=wheels,
            python=str(params.get("python") or "3.12"),
            version=params.get("version") if isinstance(params.get("version"), str) else None,
            release_id=(
                params.get("release_id") if isinstance(params.get("release_id"), str) else None
            ),
            build_id=params.get("build_id") if isinstance(params.get("build_id"), str) else None,
            source_url=(
                params.get("source_url") if isinstance(params.get("source_url"), str) else None
            ),
            proxy_origin=(
                params.get("proxy_origin") if isinstance(params.get("proxy_origin"), str) else None
            ),
            progress_stream=progress_stream,
            upgrade=upgrade,
            uv_finder=uv_finder or find_uv,
            runner=subprocess.run,
        )
    except PreparationError as exc:
        cause = exc.details.get("failure_cause") if isinstance(exc.details, dict) else None
        if exc.reason in ("invalid_input", "invalid_proxy_origin"):
            raise ValueError(cause or exc.reason) from exc
        raise RPCError(exc.reason, cause or exc.reason) from exc
