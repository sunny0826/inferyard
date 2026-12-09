"""Real subprocess runner for Stage C cross-language migration E2E tests."""

from __future__ import annotations

import argparse
import asyncio
import hashlib
import json
import os
import platform
import signal
import socketserver
import subprocess
import sys
from pathlib import Path
from typing import TYPE_CHECKING

if TYPE_CHECKING:
    from inferyard.contracts.json_digest import JSONRecord


class _EchoHandler(socketserver.BaseRequestHandler):
    def handle(self) -> None:
        while True:
            data = self.request.recv(65536)
            if not data:
                break
            self.request.sendall(data)


class _ThreadingEchoServer(socketserver.ThreadingTCPServer):
    allow_reuse_address = True
    daemon_threads = True


def _run_echo_server() -> int:
    server = _ThreadingEchoServer(("127.0.0.1", 0), _EchoHandler)

    def _stop(_signum: int, _frame: object) -> None:
        raise SystemExit(0)

    signal.signal(signal.SIGTERM, _stop)
    signal.signal(signal.SIGINT, _stop)
    _, port = server.server_address
    print(json.dumps({"port": int(port), "pid": os.getpid()}), flush=True)
    try:
        server.serve_forever(poll_interval=0.05)
    finally:
        server.server_close()
    return 0


def _record_command(commands_file: Path, command: list[str]) -> None:
    commands_file.parent.mkdir(parents=True, exist_ok=True)
    recorded: list[list[str]] = []
    if commands_file.is_file():
        recorded = json.loads(commands_file.read_text(encoding="utf-8"))
    recorded.append(list(command))
    commands_file.write_text(json.dumps(recorded), encoding="utf-8")


def _make_isolated_runner(autostart_dir: Path, *, execute_fallback: bool = False):
    reg_file = autostart_dir / "windows_run.json"
    commands_file = autostart_dir / "commands.json"
    fallback_script = (autostart_dir / "start-agent.sh").resolve()

    def _runner(
        command: list[str],
        *,
        check: bool = False,
        capture_output: bool = False,
        text: bool = False,
        timeout: float | None = None,
    ) -> subprocess.CompletedProcess[str]:
        _ = (capture_output, text, timeout)
        _record_command(commands_file, command)
        if command[:2] == ["reg", "add"]:
            val = command[command.index("/d") + 1] if "/d" in command else ""
            autostart_dir.mkdir(parents=True, exist_ok=True)
            reg_file.write_text(json.dumps({"value": val}), encoding="utf-8")
            return subprocess.CompletedProcess(command, 0, "", "")
        if command[:2] == ["reg", "query"]:
            if not reg_file.is_file():
                return subprocess.CompletedProcess(command, 1, "", "not found")
            val = str(json.loads(reg_file.read_text(encoding="utf-8")).get("value", ""))
            return subprocess.CompletedProcess(
                command, 0, f"    InferYardAgent    REG_SZ    {val}\n", ""
            )
        if command[:2] == ["reg", "delete"]:
            reg_file.unlink(missing_ok=True)
            return subprocess.CompletedProcess(command, 0, "", "")
        if command[:2] == ["plutil", "-lint"]:
            return subprocess.run(command, check=check, capture_output=True, text=True, timeout=timeout)
        if (
            command[:2] == ["/bin/sh", "-c"]
            and len(command) == 3
            and "launchctl bootout" in command[2]
            and "launchctl bootstrap" in command[2]
        ):
            return subprocess.CompletedProcess(command, 0, "", "")
        if command[:2] in (["launchctl", "bootout"], ["launchctl", "bootstrap"]) or command[:2] == [
            "systemctl",
            "--user",
        ]:
            return subprocess.CompletedProcess(command, 0, "", "")
        if len(command) == 1 and Path(command[0]).resolve() == fallback_script:
            if execute_fallback:
                return subprocess.run(
                    command, check=check, capture_output=True, text=True, timeout=timeout
                )
            return subprocess.CompletedProcess(command, 0, "", "")
        if check:
            raise RuntimeError(f"unexpected system autostart command in E2E: {command!r}")
        return subprocess.CompletedProcess(command, 0, "", "")

    return _runner


def _build_autostart(
    state_dir: Path, autostart_dir: Path, *, fail_switch: bool, autostart_mode: str = "default"
):
    from inferyard.node.autostart import AutostartManager, installation_marker

    system = "Linux" if autostart_mode == "background_script" else platform.system()
    directories: dict[str, Path] = {}
    if autostart_mode == "background_script":
        directories["fallback"] = autostart_dir
    elif system == "Darwin":
        directories["launch_agents"] = autostart_dir
    elif system == "Linux":
        directories["fallback"] = autostart_dir

    runner = _make_isolated_runner(
        autostart_dir, execute_fallback=(autostart_mode == "background_script")
    )
    reg_key = r"HKCU\Software\InferYardStageCE2EIsolated" if system == "Windows" else None
    mgr = AutostartManager(
        state_dir,
        system=system,
        runner=runner,
        directories=directories if directories else None,
        registry_key=reg_key,
    )
    installed = mgr.install(activate=False)
    if system == "Windows" and isinstance(installed.get("command"), list):
        runner(installed["command"], check=True)
    installation_marker(state_dir, installed)

    if fail_switch:
        real_switch = mgr.switch_command

        def _failing_switch(command: list[str], *, activate: bool = False) -> JSONRecord:
            real_switch(command, activate=activate)
            raise RuntimeError("injected autostart switch failure")

        setattr(mgr, "switch_command", _failing_switch)
    return mgr


def _make_binary_fetcher(binary_path: Path, target_version: str):
    from inferyard.node.rpc import RPCError
    from inferyard.node.runtime_artifact import (
        official_asset_name,
        official_release_urls,
        resolve_platform_target,
    )

    target_os, target_arch = resolve_platform_target()
    asset_name = official_asset_name(target_version, target_os, target_arch)
    sums_url, bin_url = official_release_urls(target_version, asset_name)
    binary_bytes = binary_path.read_bytes()
    digest = hashlib.sha256(binary_bytes).hexdigest()
    sums_bytes = f"{digest}  {asset_name}\n".encode("utf-8")

    def _fetch(url: str, _proxy: str | None) -> bytes:
        if url == sums_url:
            return sums_bytes
        if url == bin_url:
            return binary_bytes
        raise RPCError("runtime_download_failed", f"unexpected migration fetch URL: {url}")

    return _fetch


async def _run_agent_async(args: argparse.Namespace) -> int:
    from inferyard.node.agent import NodeAgent
    from inferyard.node.runtime_migrate import RuntimeMigrator

    state_dir = Path(args.state_dir)
    autostart_dir = Path(args.autostart_dir)
    autostart_mgr = _build_autostart(
        state_dir,
        autostart_dir,
        fail_switch=bool(args.fail_switch_autostart),
        autostart_mode=str(args.autostart_mode),
    )
    fetcher = _make_binary_fetcher(Path(args.binary_path), args.target_version)

    agent = NodeAgent(state_dir, hubs=[args.hub])
    agent.rpc.migrator = RuntimeMigrator(state_dir, autostart=autostart_mgr, fetcher=fetcher)

    loop = asyncio.get_running_loop()

    def _request_stop() -> None:
        agent.stopping = True
        agent.wake.set()
        if agent.writer is not None:
            agent.writer.close()

    if os.name != "nt":
        for sig in (signal.SIGTERM, signal.SIGINT):
            loop.add_signal_handler(sig, _request_stop)

    try:
        await agent.run()
    finally:
        await agent.close(stop_services=False)
    return 0


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--mode", choices=("echo", "agent"), required=True)
    parser.add_argument("--state-dir")
    parser.add_argument("--hub")
    parser.add_argument("--autostart-dir")
    parser.add_argument("--binary-path")
    parser.add_argument("--target-version", default="1.2.4")
    parser.add_argument("--autostart-mode", choices=("default", "background_script"), default="default")
    parser.add_argument("--fail-switch-autostart", action="store_true")
    args = parser.parse_args()
    if args.mode == "echo":
        return _run_echo_server()
    return asyncio.run(_run_agent_async(args))


if __name__ == "__main__":
    sys.exit(main())
