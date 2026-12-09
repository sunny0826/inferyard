"""Lazy application dispatch for remote node commands."""

from __future__ import annotations

from pathlib import Path

from inferyard.application.types import CommandRequest, CommandResult

NODE_COMMANDS = frozenset({"join", "agent run", "agent install-autostart", "agent uninstall-autostart"})


def _state_dir(request: CommandRequest) -> Path:
    from inferyard.node.credentials import default_state_dir

    return request.state_dir or default_state_dir()


def _execute_join(request: CommandRequest) -> tuple[int, CommandResult]:
    from inferyard.node.join import JoinOptions, PairingError, join

    try:
        details = join(
            hubs=request.hubs or (),
            code=request.code or "",
            ca_sha256=request.ca_sha256 or "",
            state_dir=_state_dir(request),
            options=JoinOptions(
                no_autostart=request.no_autostart,
                source_hint=request.source_hint,
                discover_port=request.discover_port,
            ),
        )
    except PairingError as exc:
        return 2, CommandResult(request.command, "blocked", limitations=(exc.reason,))
    return 0, CommandResult(request.command, "paired", "complete", details=details)


def _execute_agent_run(request: CommandRequest) -> tuple[int, CommandResult]:
    from inferyard.node._common import RPCError
    from inferyard.node.runtime_bootstrap import run_inferyardd_agent

    try:
        exit_code = run_inferyardd_agent(_state_dir(request), hubs=request.hubs or ())
    except RPCError as exc:
        return 2, CommandResult(request.command, "blocked", limitations=(exc.code,))
    if exit_code != 0:
        mapped_code = 130 if exit_code == 130 else 3
        return mapped_code, CommandResult(
            request.command,
            "failed",
            limitations=("agent_exited",),
            details={"exit_code": exit_code},
        )
    return 0, CommandResult(request.command, "stopped", "complete")


def _execute_autostart(request: CommandRequest) -> tuple[int, CommandResult]:
    from inferyard.node.autostart import AutostartManager, installation_marker

    state_dir = _state_dir(request)
    manager = AutostartManager(state_dir)
    if request.command == "agent install-autostart":
        from inferyard.node._common import RPCError
        from inferyard.node.credentials import ensure_python_executable
        from inferyard.node.runtime_bootstrap import connect_command, ensure_inferyardd

        ensure_python_executable(state_dir)
        try:
            bin_path = ensure_inferyardd(state_dir)
        except RPCError as exc:
            return 2, CommandResult(request.command, "blocked", limitations=(exc.code,))
        details = manager.install(command=connect_command(state_dir, bin_path))
        installation_marker(state_dir, details)
        return 0, CommandResult(request.command, "installed", "complete", details=details)
    if request.command == "agent uninstall-autostart":
        details = manager.uninstall()
        return 0, CommandResult(request.command, "uninstalled", "complete", details=details)
    raise ValueError("unsupported node command")


def execute(request: CommandRequest) -> tuple[int, CommandResult]:
    if request.command == "join":
        return _execute_join(request)
    if request.command == "agent run":
        return _execute_agent_run(request)
    return _execute_autostart(request)
