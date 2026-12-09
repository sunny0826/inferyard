"""Per-user node agent autostart manifests for Windows, macOS and Linux."""

from __future__ import annotations

import os
import platform
import plistlib
import shlex
import shutil
import subprocess
import sys
from collections.abc import Callable
from contextlib import suppress
from pathlib import Path
from typing import TYPE_CHECKING, Protocol

from inferyard._io import atomic_write_json
from inferyard.node._common import read_json_dict

if TYPE_CHECKING:
    from inferyard.contracts.json_digest import JSONRecord

WINDOWS_RUN_KEY = r"HKCU\Software\Microsoft\Windows\CurrentVersion\Run"
WINDOWS_RUN_VALUE = "InferYardAgent"
WINDOWS_BACKGROUND_FLAGS = 0x00000200 | 0x08000000


class AutostartRunner(Protocol):
    def __call__(
        self,
        cmd: list[str],
        /,
        *,
        check: bool = False,
        capture_output: bool = False,
        text: bool = False,
        timeout: float | None = None,
    ) -> subprocess.CompletedProcess[bytes] | subprocess.CompletedProcess[str]: ...


def agent_command(
    state_dir: Path, *, windows: bool = False, inferyardd_bin: Path | str | None = None
) -> list[str]:
    if inferyardd_bin is not None:
        return [str(inferyardd_bin), "node", "connect", "--state-dir", str(state_dir)]
    from inferyard.node.runtime_bootstrap import find_local_inferyardd

    local_bin = find_local_inferyardd(state_dir)
    if local_bin is not None:
        return [str(local_bin), "node", "connect", "--state-dir", str(state_dir)]
    executable = sys.executable
    if windows:
        configured = os.environ.get("INFERYARD_PYTHONW")
        pythonw = Path(configured) if configured else Path(executable).with_name("pythonw.exe")
        if pythonw.is_file():
            executable = str(pythonw)
    return [executable, "-m", "inferyard", "agent", "run", "--state-dir", str(state_dir)]


def _resolve_command(
    state_dir: Path, command: list[str] | None, *, windows: bool = False
) -> list[str]:
    if command is None:
        return agent_command(state_dir, windows=windows)
    argv = list(command)
    if not argv or any(not isinstance(arg, str) or not arg or "\x00" in arg for arg in argv):
        raise ValueError("invalid autostart command")
    return argv


def launch_agent(
    state_dir: Path, command: list[str] | None = None
) -> dict[str, str | bool | list[str]]:
    log = str(state_dir / "agent.log")
    return {
        "Label": "io.inferyard.agent",
        "ProgramArguments": _resolve_command(state_dir, command),
        "RunAtLoad": True,
        "KeepAlive": True,
        "ProcessType": "Background",
        "StandardOutPath": log,
        "StandardErrorPath": log,
    }


def _systemd_quote(value: str, label: str, *, escape_dollar: bool = True) -> str:
    if "\r" in value or "\n" in value or "\x00" in value:
        raise ValueError(f"invalid systemd {label}")
    escaped = value.replace("\\", "\\\\").replace('"', '\\"').replace("%", "%%")
    if escape_dollar:
        escaped = escaped.replace("$", "$$")
    return f'"{escaped}"'


def _systemd_path(value: str, label: str) -> str:
    if not value or "\r" in value or "\n" in value or "\x00" in value:
        raise ValueError(f"invalid systemd {label}")
    if value[0].isspace() or value[-1].isspace():
        raise ValueError(f"invalid systemd {label}")
    return value.replace("%", "%%")


def systemd_unit(state_dir: Path, command: list[str] | None = None) -> str:
    argv = _resolve_command(state_dir, command)
    cmd = " ".join(
        _systemd_quote(arg, "ExecStart argument", escape_dollar=(idx > 0))
        for idx, arg in enumerate(argv)
    )
    work_dir = _systemd_path(str(state_dir), "WorkingDirectory")
    return (
        "[Unit]\nDescription=InferYard Node Agent\nAfter=network-online.target\n\n"
        "[Service]\nType=simple\nKillMode=process\n"
        f"ExecStart={cmd}\nRestart=on-failure\nRestartSec=5\n"
        f"WorkingDirectory={work_dir}\n\n"
        "[Install]\nWantedBy=default.target\n"
    )


def fallback_script(state_dir: Path, command: list[str] | None = None) -> str:
    argv = _resolve_command(state_dir, command)
    log, pid = shlex.quote(str(state_dir / "agent.log")), shlex.quote(str(state_dir / "agent.pid"))
    return (
        "#!/bin/sh\nset -eu\n"
        f'if [ -f {pid} ] && kill -0 "$(cat {pid})" 2>/dev/null; then exit 0; fi\n'
        f"nohup {shlex.join(argv)} >> {log} 2>&1 &\n"
        f"echo $! > {pid}\n"
    )


def _uid() -> int:
    getuid = getattr(os, "getuid", None)
    return int(getuid()) if callable(getuid) else 0


def windows_run_key(override: str | None = None) -> str:
    return override or os.environ.get("INFERYARD_WINDOWS_RUN_KEY") or WINDOWS_RUN_KEY


def windows_run_command(
    state_dir: Path, *, registry_key: str | None = None, command: list[str] | None = None
) -> list[str]:
    cmdline = subprocess.list2cmdline(_resolve_command(state_dir, command, windows=True))
    return [
        "reg",
        "add",
        windows_run_key(registry_key),
        "/v",
        WINDOWS_RUN_VALUE,
        "/t",
        "REG_SZ",
        "/d",
        cmdline,
        "/f",
    ]


def _is_windows() -> bool:
    return os.name == "nt"


def _xdg_systemd_dir() -> Path:
    xdg = (
        Path(os.environ["XDG_CONFIG_HOME"])
        if os.environ.get("XDG_CONFIG_HOME")
        else Path.home() / ".config"
    )
    return xdg / "systemd" / "user"


def _read_pid_pair(pid_path: Path) -> tuple[int, int] | None:
    doc = read_json_dict(pid_path)
    if doc is None:
        return None
    pid, ticks = doc.get("pid"), doc.get("start_ticks")
    return (pid, ticks) if isinstance(pid, int) and isinstance(ticks, int) else None


def _start_windows_background(
    state_dir: Path, *, command: list[str] | None = None
) -> int | None:
    if not _is_windows() or os.environ.get("INFERYARD_AUTOSTART_NO_SPAWN") == "1":
        return None
    from inferyard.errors import PreflightError
    from inferyard.platforms.identity import process_start_ticks

    pid_path = state_dir / "agent.pid"
    if (pair := _read_pid_pair(pid_path)) is not None:
        with suppress(OSError, ValueError, PreflightError):
            if process_start_ticks(pair[0]) == pair[1]:
                return pair[0]
    argv = _resolve_command(state_dir, command, windows=True)
    with (state_dir / "agent.log").open("ab") as output:
        process = subprocess.Popen(
            argv,
            cwd=str(state_dir),
            stdin=subprocess.DEVNULL,
            stdout=output,
            stderr=subprocess.STDOUT,
            close_fds=True,
            creationflags=WINDOWS_BACKGROUND_FLAGS,
        )
    try:
        ticks = process_start_ticks(process.pid)
    except (OSError, PreflightError):
        ticks = None
    atomic_write_json(pid_path, {"pid": process.pid, "start_ticks": ticks}, mode=0o600)
    return process.pid


def _stop_windows_background(state_dir: Path) -> None:
    pid_path = state_dir / "agent.pid"
    if os.name == "nt" and (pair := _read_pid_pair(pid_path)) is not None:
        with suppress(OSError, ValueError):
            from inferyard.node.service_supervisor import terminate_tree

            terminate_tree(pair[0], pair[1], graceful_timeout=2)
    pid_path.unlink(missing_ok=True)


def _stop_linux_background(state_dir: Path) -> None:
    pid_path = state_dir / "agent.pid"
    if not os.path.lexists(pid_path):
        return
    if not pid_path.is_symlink():
        pair = _read_pid_pair(pid_path)
        if pair is None:
            with suppress(OSError, ValueError):
                pid = int(pid_path.read_text(encoding="utf-8").strip())
                if pid > 1 and pid != os.getpid():
                    from inferyard.errors import PreflightError
                    from inferyard.platforms.identity import process_start_ticks

                    with suppress(OSError, PreflightError):
                        pair = (pid, process_start_ticks(pid))
        if pair is not None and pair[0] > 1 and pair[0] != os.getpid():
            with suppress(OSError, ValueError):
                from inferyard.node.service_supervisor import terminate_tree

                terminate_tree(pair[0], pair[1], graceful_timeout=2)
    pid_path.unlink(missing_ok=True)


class AutostartManager:
    def __init__(
        self,
        state_dir: Path,
        *,
        system: str | None = None,
        runner: AutostartRunner = subprocess.run,
        directories: dict[str, Path] | None = None,
        registry_key: str | None = None,
        spawner: Callable[[Path], int | None] | None = None,
    ) -> None:
        self.state_dir = state_dir.expanduser().resolve()
        self.system = system or platform.system()
        self.runner = runner
        self._explicit_directories = directories is not None
        self.directories = dict(directories) if directories is not None else {}
        self.registry_key = registry_key
        self.spawner = spawner

    def _directory(self, key: str, default: Path) -> Path:
        return self.directories.get(key, default)

    def _darwin_path(self) -> Path:
        return (
            self._directory("launch_agents", Path.home() / "Library" / "LaunchAgents")
            / "io.inferyard.agent.plist"
        )

    def _linux_paths(self) -> tuple[Path, Path]:
        return (
            self._directory("systemd", _xdg_systemd_dir()) / "inferyard-agent.service",
            self._directory("fallback", self.state_dir) / "start-agent.sh",
        )

    def _has_systemd(self) -> bool:
        return "systemd" in self.directories or (
            not self._explicit_directories
            and "fallback" not in self.directories
            and Path("/run/systemd/system").is_dir()
            and shutil.which("systemctl") is not None
        )

    def _install_linux(self, *, activate: bool, command: list[str] | None) -> JSONRecord:
        service, script = self._linux_paths()
        if self._has_systemd():
            service.parent.mkdir(parents=True, exist_ok=True)
            service.write_text(systemd_unit(self.state_dir, command=command), encoding="utf-8")
            if not activate:
                return {"mode": "systemd_user", "path": str(service)}
            try:
                self.runner(["systemctl", "--user", "daemon-reload"], check=True)
                self.runner(["systemctl", "--user", "enable", "--now", service.name], check=True)
                return {"mode": "systemd_user", "path": str(service)}
            except (subprocess.CalledProcessError, OSError):
                if self._explicit_directories:
                    raise
                service.unlink(missing_ok=True)
        script.parent.mkdir(parents=True, exist_ok=True)
        script.write_text(fallback_script(self.state_dir, command=command), encoding="utf-8")
        script.chmod(0o700)
        if activate:
            self.runner([str(script)], check=True)
        return {"mode": "background_script", "path": str(script)}

    def install(
        self, *, activate: bool = True, command: list[str] | None = None
    ) -> JSONRecord:
        self.state_dir.mkdir(parents=True, exist_ok=True)
        if self.system == "Darwin":
            path = self._darwin_path()
            path.parent.mkdir(parents=True, exist_ok=True)
            plist = launch_agent(self.state_dir, command=command)
            path.write_bytes(plistlib.dumps(plist, sort_keys=False))
            if activate:
                self.runner(["launchctl", "bootout", f"gui/{_uid()}", str(path)], check=False)
                self.runner(["launchctl", "bootstrap", f"gui/{_uid()}", str(path)], check=True)
            return {"mode": "launch_agent", "path": str(path)}
        if self.system == "Windows":
            key = windows_run_key(self.registry_key)
            reg_cmd = windows_run_command(self.state_dir, registry_key=key, command=command)
            pid: int | None = None
            if activate:
                self.runner(reg_cmd, check=True, capture_output=True, timeout=30)
                if self.spawner is not None:
                    pid = self.spawner(self.state_dir)
                elif self.runner is subprocess.run:
                    pid = _start_windows_background(self.state_dir, command=command)
            return {
                "mode": "registry_run",
                "key": key,
                "value": WINDOWS_RUN_VALUE,
                "command": reg_cmd,
                "pid": pid,
            }
        if self.system != "Linux":
            raise ValueError("unsupported autostart platform")
        return self._install_linux(activate=activate, command=command)

    def uninstall(self, *, activate: bool = True) -> JSONRecord:
        if self.system == "Darwin":
            path: Path | None = self._darwin_path()
            if activate and path.exists():
                self.runner(["launchctl", "bootout", f"gui/{_uid()}", str(path)], check=False)
            path.unlink(missing_ok=True)
        elif self.system == "Windows":
            key = windows_run_key(self.registry_key)
            if activate:
                self.runner(
                    ["reg", "delete", key, "/v", WINDOWS_RUN_VALUE, "/f"],
                    check=False,
                    capture_output=True,
                    timeout=30,
                )
                _stop_windows_background(self.state_dir)
            path = None
        elif self.system == "Linux":
            service, script = self._linux_paths()
            if activate and service.exists():
                self.runner(
                    ["systemctl", "--user", "disable", "--now", service.name], check=False
                )
            if activate:
                _stop_linux_background(self.state_dir)
            service.unlink(missing_ok=True)
            script.unlink(missing_ok=True)
            path = service
        else:
            raise ValueError("unsupported autostart platform")
        (self.state_dir / "autostart.json").unlink(missing_ok=True)
        return {"removed": True, "path": str(path) if path else None}


def installation_marker(state_dir: Path, result: JSONRecord) -> None:
    atomic_write_json(state_dir / "autostart.json", result, mode=0o600)
