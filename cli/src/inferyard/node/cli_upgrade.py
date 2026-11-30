"""Upgrade the uv tool installation that runs this node agent."""

from __future__ import annotations

import os
import re
import subprocess
import sys
from pathlib import Path

from inferyard.node.engine_ops import find_uv
from inferyard.provisioning.http_client import validate_proxy_origin
from inferyard.provisioning.preparation_io import PreparationError

_VERSION = re.compile(r"[0-9][0-9A-Za-z.+!-]{0,63}\Z")


def upgrade_cli(
    params: dict, *, uv_path: str | None = None, runner=subprocess.run, uv_finder=find_uv
) -> dict:
    from inferyard.node.rpc import RPCError

    version = params.get("version")
    if not isinstance(version, str) or not _VERSION.fullmatch(version):
        raise ValueError("invalid version")
    index_url = params.get("index_url")
    if index_url is not None and (
        not isinstance(index_url, str) or not index_url.startswith(("https://", "http://"))
    ):
        raise ValueError("invalid index_url")
    try:
        proxy = validate_proxy_origin(params.get("proxy_origin"))
    except PreparationError as exc:
        raise ValueError(exc.reason) from exc
    joined = Path(uv_path) if uv_path else None
    uv = str(joined) if joined and joined.is_file() and os.access(joined, os.X_OK) else uv_finder()
    if not uv:
        raise RPCError("cli_upgrade_failed", "uv_not_found")
    env = os.environ.copy()
    if index_url:
        env["UV_DEFAULT_INDEX"] = index_url
    if proxy:
        env["HTTPS_PROXY"] = env["HTTP_PROXY"] = proxy
    tool_dir = Path(_run(runner, [uv, "tool", "dir"], env).strip())
    if Path(sys.prefix).resolve() != (tool_dir / "inferyard").resolve():
        raise RPCError("cli_upgrade_unsupported", "agent is not running from a uv tool install")
    _run(runner, [uv, "tool", "install", "--python", "3.15", "--upgrade", f"inferyard=={version}"], env)
    return {"state": "restarting", "version": version}


def _run(runner, cmd: list[str], env: dict) -> str:
    from inferyard.node.rpc import RPCError

    try:
        result = runner(cmd, check=True, env=env, capture_output=True, text=True, timeout=900)
    except subprocess.CalledProcessError as exc:
        lines = (exc.stderr or "").strip().splitlines()
        raise RPCError("cli_upgrade_failed", lines[-1] if lines else f"exit {exc.returncode}") from exc
    except subprocess.TimeoutExpired as exc:
        raise RPCError("cli_upgrade_failed", "timeout") from exc
    return result.stdout
