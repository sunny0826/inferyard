"""Upgrade the uv tool installation that runs this node agent."""

from __future__ import annotations

import os
import re
import subprocess
import sys
from collections.abc import Callable
from pathlib import Path
from typing import TYPE_CHECKING, Literal, Protocol

from inferyard.node.credentials import default_state_dir
from inferyard.node.diagnostics import extract_subprocess_error
from inferyard.node.engine_ops import find_uv
from inferyard.provisioning.http_client import resolve_effective_proxy_origin, validate_proxy_origin
from inferyard.provisioning.preparation_io import PreparationError
from inferyard.provisioning.system_proxy import apply_subprocess_proxy_env

if TYPE_CHECKING:
    from inferyard.contracts.json_digest import JSONRecord

_VERSION = re.compile(r"[0-9][0-9A-Za-z.+!-]{0,63}\Z")


class _UpgradeRunner(Protocol):
    def __call__(
        self,
        cmd: list[str],
        /,
        *,
        check: bool = False,
        env: dict[str, str] | None = None,
        capture_output: bool = False,
        text: Literal[True],
        timeout: float | None = None,
    ) -> subprocess.CompletedProcess[str]: ...


def _unsupported_details(state_dir: Path | None) -> JSONRecord:
    resolved_dir = (
        state_dir.expanduser().resolve() if state_dir is not None else default_state_dir()
    )
    default_dir = (Path.home() / ".inferyard" / "node").resolve()
    return {
        "state_dir": str(resolved_dir),
        "default_state_dir": resolved_dir == default_dir,
    }


def upgrade_cli(
    params: JSONRecord,
    *,
    uv_path: str | None = None,
    state_dir: Path | None = None,
    runner: _UpgradeRunner = subprocess.run,
    uv_finder: Callable[[], str | None] = find_uv,
) -> dict[str, str]:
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
        raise RPCError(
            "cli_upgrade_unsupported",
            "agent is not running from a uv tool install",
            details=_unsupported_details(state_dir),
        )
    _run(
        runner,
        [uv, "tool", "install", "--color", "never", "--python", "3.15", "--upgrade", f"inferyard=={version}"],
        env,
    )
    return {"state": "restarting", "version": version}


def _run(runner: _UpgradeRunner, cmd: list[str], env: dict[str, str]) -> str:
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
