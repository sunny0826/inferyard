"""Application handlers for `inferyard auth` and `inferyard submit`."""

from __future__ import annotations

from typing import TYPE_CHECKING

from inferyard.application.types import CommandResult
from inferyard.community.auth import auth_status, login_with_github, logout
from inferyard.community.submission import submit_benchmark
from inferyard.errors import ContractError

if TYPE_CHECKING:
    from inferyard.application.types import CommandRequest


def _execute_submit(request: CommandRequest) -> tuple[int, CommandResult]:
    if request.run is None:
        raise ContractError("run", "submit requires --run")
    details = submit_benchmark(
        request.run,
        visibility=request.submit_visibility or "public",
        note=request.submit_note or "",
        artifact_id=request.catalog_artifact_id,
        dry_run=request.dry_run,
        models_dir=request.catalog_models_dir,
    )
    status = str(details.get("outcome") or details.get("status") or "submitted")
    return 0, CommandResult("submit", status, "complete", details=details)


def _dispatch(request: CommandRequest) -> tuple[int, CommandResult]:
    cmd = request.command
    if cmd == "auth login":
        details = login_with_github(timeout=request.timeout_seconds or 180.0)
        return 0, CommandResult(cmd, "authenticated", "complete", details=details)
    if cmd == "auth status":
        details = auth_status()
        status = "authenticated" if details.get("authenticated") else "unauthenticated"
        return 0, CommandResult(cmd, status, "complete", details=details)
    if cmd == "auth logout":
        return 0, CommandResult(cmd, "logged_out", "complete", details=logout())
    if cmd == "submit":
        return _execute_submit(request)
    raise ContractError("command", f"unsupported community command: {cmd}")


def execute(request: CommandRequest) -> tuple[int, CommandResult]:
    try:
        return _dispatch(request)
    except (ValueError, RuntimeError, TimeoutError) as exc:
        raise ContractError(request.command, str(exc)) from None
