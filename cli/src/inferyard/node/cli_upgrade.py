"""Upgrade the uv tool installation that runs this node agent."""

from __future__ import annotations

import os
import re
import subprocess
import sys
from pathlib import Path

from inferyard.node.diagnostics import extract_subprocess_error
from inferyard.node.engine_ops import find_uv
from inferyard.provisioning.http_client import (
    resolve_effective_proxy_origin,
    validate_proxy_origin,
)
from inferyard.provisioning.preparation_io import PreparationError
from inferyard.provisioning.system_proxy import apply_subprocess_proxy_env

_VERSION = re.compile(r"[0-9][0-9A-Za-z.+!-]{0,63}\Z")


def upgrade_cli(
    params: dict, *, uv_path: str | None = None, runner=subprocess.run, uv_finder=find_uv
) -> dict:
    from inferyard.node.rpc import RPCError

    version = params.get("version")
    if not isinstance(version, str) or not _VERSION.fullmatch(version):
        raise ValueError("invalid version")
    raw_proxy = params.get("proxy_origin")
    try:
        proxy = (
            validate_proxy_origin(raw_proxy)
            if raw_proxy is not None
            else resolve_effective_proxy_origin(None)
        )
    except PreparationError as exc:
        raise ValueError(exc.reason) from exc
    joined = Path(uv_path) if uv_path else None
    uv = str(joined) if joined and joined.is_file() and os.access(joined, os.X_OK) else uv_finder()
    if not uv:
        raise RPCError("cli_upgrade_failed", "uv_not_found")
    env = os.environ.copy()
    env["NO_COLOR"] = "1"
    env.pop("CLICOLOR_FORCE", None)
    env.pop("FORCE_COLOR", None)
    apply_subprocess_proxy_env(env, proxy)
    tool_dir = Path(_run(runner, [uv, "tool", "dir", "--color", "never"], env).strip())
    if Path(sys.prefix).resolve() != (tool_dir / "inferyard").resolve():
        raise RPCError("cli_upgrade_unsupported", "agent is not running from a uv tool install")
    _run(
        runner,
        [uv, "tool", "install", "--color", "never", "--python", "3.15", "--upgrade", f"inferyard=={version}"],
        env,
    )
    return {"state": "restarting", "version": version}


def _run(runner, cmd: list[str], env: dict) -> str:
    from inferyard.node.rpc import RPCError

    try:
        result = runner(cmd, check=True, env=env, capture_output=True, text=True, timeout=900)
    except subprocess.CalledProcessError as exc:
        raise RPCError(
            "cli_upgrade_failed", extract_subprocess_error(exc.stderr, exc.returncode)
        ) from exc
    except subprocess.TimeoutExpired as exc:
        raise RPCError("cli_upgrade_failed", "timeout") from exc
    return result.stdout
