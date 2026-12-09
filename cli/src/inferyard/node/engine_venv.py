"""Node-agent adapter for managed Python venv engine installation and in-place upgrade."""

from __future__ import annotations

import subprocess
from collections.abc import Callable
from pathlib import Path
from typing import TYPE_CHECKING

from inferyard.node._common import RPCError
from inferyard.provisioning.managed_venv import find_uv, prepare_managed_venv
from inferyard.provisioning.preparation_io import PreparationError

if TYPE_CHECKING:
    from inferyard.contracts.json_digest import JSONRecord


def _opt_str(params: JSONRecord, key: str) -> str | None:
    value = params.get(key)
    return value if isinstance(value, str) else None


def _str_list(params: JSONRecord, key: str) -> list[str]:
    raw = params.get(key)
    if not isinstance(raw, (list, tuple)):
        return []
    return [str(item) for item in raw if item]


def install_managed_venv(
    destination: Path,
    params: JSONRecord,
    *,
    progress_stream: bool,
    upgrade: bool = False,
    uv_finder: Callable[[], str | None] | None = None,
) -> JSONRecord:
    family = str(params.get("family") or "").strip()
    wheels = _str_list(params, "wheel_urls")
    pkgs = _str_list(params, "packages")
    if not wheels and not pkgs:
        raise ValueError("managed_venv requires wheel_urls or packages")
    try:
        return prepare_managed_venv(
            destination,
            family=family,
            packages=pkgs,
            wheel_urls=wheels,
            python=str(params.get("python") or "3.12"),
            version=_opt_str(params, "version"),
            release_id=_opt_str(params, "release_id"),
            build_id=_opt_str(params, "build_id"),
            source_url=_opt_str(params, "source_url"),
            proxy_origin=_opt_str(params, "proxy_origin"),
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
