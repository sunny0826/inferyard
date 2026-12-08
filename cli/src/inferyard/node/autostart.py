"""Per-user node agent autostart manifests for Windows, macOS and Linux."""

from __future__ import annotations

import base64
import os
import platform
import plistlib
import re
import shlex
import shutil
import stat
import subprocess
import sys
from contextlib import suppress
from pathlib import Path
from typing import TYPE_CHECKING

from inferyard._io import atomic_write_bytes, atomic_write_json
from inferyard.node._common import read_json_dict

if TYPE_CHECKING:
    from inferyard.contracts.json_digest import JSONRecord

WINDOWS_RUN_KEY = r"HKCU\Software\Microsoft\Windows\CurrentVersion\Run"
WINDOWS_RUN_VALUE = "InferYardAgent"
WINDOWS_BACKGROUND_FLAGS = 0x00000200 | 0x08000000


def agent_command(state_dir: Path, *, windows: bool = False) -> list[str]:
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


def launch_agent(state_dir: Path, command: list[str] | None = None) -> dict[str, str | bool | list[str]]:
    log = str(state_dir / "agent.log")
    return {
        "Label": "io.inferyard.agent", "ProgramArguments": _resolve_command(state_dir, command),
        "RunAtLoad": True, "KeepAlive": True, "ProcessType": "Background", "StandardOutPath": log,
        "StandardErrorPath": log,
    }


def _systemd_quote(value: str, label: str) -> str:
    if "\r" in value or "\n" in value or "\x00" in value:
        raise ValueError(f"invalid systemd {label}")
    escaped = value.replace("\\", "\\\\").replace('"', '\\"').replace("%", "%%")
    return f'"{escaped}"'


def systemd_unit(state_dir: Path, command: list[str] | None = None) -> str:
    argv = _resolve_command(state_dir, command)
    cmd = " ".join(_systemd_quote(arg, "ExecStart argument") for arg in argv)
    work_dir = _systemd_quote(str(state_dir), "WorkingDirectory")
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
    return getuid() if callable(getuid) else 0


def windows_run_key(override: str | None = None) -> str:
    return override or os.environ.get("INFERYARD_WINDOWS_RUN_KEY") or WINDOWS_RUN_KEY


def windows_run_command(
    state_dir: Path, *, registry_key: str | None = None, command: list[str] | None = None
) -> list[str]:
    cmdline = subprocess.list2cmdline(_resolve_command(state_dir, command, windows=True))
    return ["reg", "add", windows_run_key(registry_key), "/v", WINDOWS_RUN_VALUE, "/t", "REG_SZ", "/d", cmdline, "/f"]


def _is_windows() -> bool:
    return os.name == "nt"


def _xdg_systemd_dir() -> Path:
    xdg = Path(os.environ["XDG_CONFIG_HOME"]) if os.environ.get("XDG_CONFIG_HOME") else Path.home() / ".config"
    return xdg / "systemd" / "user"


def _read_pid_pair(pid_path: Path) -> tuple[int, int] | None:
    doc = read_json_dict(pid_path)
    if doc is None:
        return None
    pid, ticks = doc.get("pid"), doc.get("start_ticks")
    return (pid, ticks) if isinstance(pid, int) and isinstance(ticks, int) else None


def _start_windows_background(state_dir: Path) -> int | None:
    if not _is_windows() or os.environ.get("INFERYARD_AUTOSTART_NO_SPAWN") == "1":
        return None
    from inferyard.errors import PreflightError
    from inferyard.platforms.identity import process_start_ticks

    pid_path = state_dir / "agent.pid"
    if (pair := _read_pid_pair(pid_path)) is not None:
        with suppress(OSError, ValueError, PreflightError):
            if process_start_ticks(pair[0]) == pair[1]:
                return pair[0]
    with (state_dir / "agent.log").open("ab") as output:
        process = subprocess.Popen(
            agent_command(state_dir, windows=True), cwd=str(state_dir), stdin=subprocess.DEVNULL,
            stdout=output, stderr=subprocess.STDOUT, close_fds=True,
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


def _snapshot_file(path: Path) -> JSONRecord:
    if not path.is_file():
        return {"path": str(path), "exists": False}
    raw = path.read_bytes()
    mode = stat.S_IMODE(path.stat().st_mode) if os.name != "nt" else None
    return {
        "path": str(path),
        "exists": True,
        "content_b64": base64.b64encode(raw).decode("ascii"),
        "mode": mode,
    }


def _restore_file(entry: JSONRecord) -> None:
    path = Path(str(entry["path"]))
    if not entry.get("exists"):
        path.unlink(missing_ok=True)
        return
    path.parent.mkdir(parents=True, exist_ok=True)
    raw = base64.b64decode(str(entry["content_b64"]).encode("ascii"))
    mode = entry.get("mode")
    atomic_write_bytes(path, raw, mode=mode if isinstance(mode, int) else None)


def _marker_windows_value(marker: JSONRecord | None) -> str | None:
    if marker is None:
        return None
    cmd = marker.get("command")
    if not isinstance(cmd, list):
        return None
    for idx in range(len(cmd) - 1):
        val = cmd[idx + 1]
        if cmd[idx] == "/d" and isinstance(val, str):
            return val
    return None


def _parse_reg_query_value(stdout: str) -> str | None:
    pattern = rf"^\s*{re.escape(WINDOWS_RUN_VALUE)}\s+REG_\w+\s+(.*)$"
    match = re.search(pattern, stdout, re.MULTILINE)
    return match.group(1).strip() if match else None


class AutostartManager:
    def __init__(
        self, state_dir: Path, *, system: str | None = None, runner=subprocess.run,
        directories: dict[str, Path] | None = None, registry_key: str | None = None, spawner=None,
    ):
        self.state_dir = state_dir
        self.system = system or platform.system()
        self.runner = runner
        self._explicit_directories = directories is not None
        self.directories = dict(directories) if directories is not None else {}
        self.registry_key = registry_key
        self.spawner = spawner

    def _directory(self, key: str, default: Path) -> Path:
        return self.directories.get(key, default)

    def _darwin_path(self) -> Path:
        return self._directory("launch_agents", Path.home() / "Library" / "LaunchAgents") / "io.inferyard.agent.plist"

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

    def _query_windows_run_value(self, key: str, marker: JSONRecord | None) -> tuple[bool, str | None]:
        if _is_windows() or self.runner is not subprocess.run:
            try:
                res = self.runner(
                    ["reg", "query", key, "/v", WINDOWS_RUN_VALUE],
                    check=False, capture_output=True, text=True, timeout=30,
                )
            except (OSError, subprocess.SubprocessError):
                res = None
            if res is not None and res.returncode == 0:
                value = _parse_reg_query_value(str(res.stdout or ""))
                if value is not None:
                    return True, value
            if res is not None:
                return False, None
        recorded = _marker_windows_value(marker)
        return (recorded is not None), recorded

    def _snapshot_linux(self, marker_snap: JSONRecord, marker_doc: JSONRecord | None) -> JSONRecord:
        service, script = self._linux_paths()
        service_snap, script_snap = _snapshot_file(service), _snapshot_file(script)
        mode: str | None = None
        if marker_doc is not None and isinstance(marker_doc.get("mode"), str):
            mode = str(marker_doc["mode"])
        elif service_snap["exists"]:
            mode = "systemd_user"
        elif script_snap["exists"]:
            mode = "background_script"
        installed = any((marker_snap["exists"], service_snap["exists"], script_snap["exists"]))
        return {
            "system": "Linux", "mode": mode, "installed": installed, "marker": marker_snap,
            "files": {"systemd": service_snap, "fallback": script_snap},
        }

    def snapshot(self) -> JSONRecord:
        marker_path = self.state_dir / "autostart.json"
        marker_snap, marker_doc = _snapshot_file(marker_path), read_json_dict(marker_path)
        if self.system == "Darwin":
            plist_snap = _snapshot_file(self._darwin_path())
            installed = bool(marker_snap["exists"] or plist_snap["exists"])
            return {
                "system": "Darwin", "mode": "launch_agent" if installed else None,
                "installed": installed, "marker": marker_snap, "files": {"launch_agent": plist_snap},
            }
        if self.system == "Windows":
            key = windows_run_key(self.registry_key)
            reg_exists, reg_val = self._query_windows_run_value(key, marker_doc)
            installed = bool(marker_snap["exists"] or reg_exists)
            return {
                "system": "Windows", "mode": "registry_run" if installed else None,
                "installed": installed, "marker": marker_snap,
                "registry_key": key, "registry_exists": reg_exists, "registry_value": reg_val,
            }
        if self.system == "Linux":
            return self._snapshot_linux(marker_snap, marker_doc)
        raise ValueError("unsupported autostart platform")

    def _switch_linux(self, argv: list[str], *, activate: bool) -> JSONRecord:
        service, script = self._linux_paths()
        marker_doc = read_json_dict(self.state_dir / "autostart.json")
        marker_mode = marker_doc.get("mode") if marker_doc is not None else None
        use_systemd = service.exists() or marker_mode == "systemd_user" or (not script.exists() and self._has_systemd())
        if use_systemd:
            service.parent.mkdir(parents=True, exist_ok=True)
            atomic_write_bytes(service, systemd_unit(self.state_dir, command=argv).encode("utf-8"), mode=0o644)
            if activate:
                self.runner(["systemctl", "--user", "daemon-reload"], check=True)
            return {"mode": "systemd_user", "path": str(service), "command": argv}
        script.parent.mkdir(parents=True, exist_ok=True)
        atomic_write_bytes(script, fallback_script(self.state_dir, command=argv).encode("utf-8"), mode=0o700)
        return {"mode": "background_script", "path": str(script), "command": argv}

    def switch_command(self, command: list[str], *, activate: bool = False) -> JSONRecord:
        self.state_dir.mkdir(parents=True, exist_ok=True)
        argv = _resolve_command(self.state_dir, command, windows=(self.system == "Windows"))
        if self.system == "Darwin":
            path = self._darwin_path()
            path.parent.mkdir(parents=True, exist_ok=True)
            atomic_write_bytes(path, plistlib.dumps(launch_agent(self.state_dir, command=argv), sort_keys=False), mode=0o644)
            result: JSONRecord = {"mode": "launch_agent", "path": str(path), "command": argv}
        elif self.system == "Windows":
            key = windows_run_key(self.registry_key)
            reg_cmd = windows_run_command(self.state_dir, registry_key=key, command=argv)
            if activate:
                self.runner(reg_cmd, check=True, capture_output=True, timeout=30)
            result = {"mode": "registry_run", "key": key, "value": WINDOWS_RUN_VALUE, "command": reg_cmd}
        elif self.system == "Linux":
            result = self._switch_linux(argv, activate=activate)
        else:
            raise ValueError("unsupported autostart platform")
        installation_marker(self.state_dir, result)
        return result

    def _restore_linux(self, snapshot: JSONRecord, *, activate: bool) -> JSONRecord:
        files = snapshot.get("files")
        systemd_existed = False
        if isinstance(files, dict):
            if isinstance(files.get("systemd"), dict):
                systemd_existed = bool(files["systemd"].get("exists"))
                _restore_file(files["systemd"])
            if isinstance(files.get("fallback"), dict):
                _restore_file(files["fallback"])
        if activate and (systemd_existed or snapshot.get("mode") == "systemd_user"):
            self.runner(["systemctl", "--user", "daemon-reload"], check=False)
        return {"restored": True, "system": "Linux", "mode": snapshot.get("mode")}

    def _restore_windows(self, snapshot: JSONRecord, *, activate: bool) -> JSONRecord:
        key = str(snapshot.get("registry_key") or windows_run_key(self.registry_key))
        if activate:
            reg_value = snapshot.get("registry_value")
            if snapshot.get("registry_exists") and isinstance(reg_value, str):
                cmd = ["reg", "add", key, "/v", WINDOWS_RUN_VALUE, "/t", "REG_SZ", "/d", reg_value, "/f"]
            else:
                cmd = ["reg", "delete", key, "/v", WINDOWS_RUN_VALUE, "/f"]
            self.runner(cmd, check=False, capture_output=True, timeout=30)
        return {"restored": True, "system": "Windows", "mode": snapshot.get("mode")}

    def restore(self, snapshot: JSONRecord, *, activate: bool = False) -> JSONRecord:
        marker = snapshot.get("marker")
        if isinstance(marker, dict):
            _restore_file(marker)
        if self.system == "Darwin":
            files = snapshot.get("files")
            if isinstance(files, dict) and isinstance(files.get("launch_agent"), dict):
                _restore_file(files["launch_agent"])
            return {"restored": True, "system": "Darwin", "mode": snapshot.get("mode")}
        if self.system == "Linux":
            return self._restore_linux(snapshot, activate=activate)
        if self.system == "Windows":
            return self._restore_windows(snapshot, activate=activate)
        raise ValueError("unsupported autostart platform")

    def install(self, *, activate: bool = True) -> dict:
        self.state_dir.mkdir(parents=True, exist_ok=True)
        if self.system == "Darwin":
            path = self._darwin_path()
            path.parent.mkdir(parents=True, exist_ok=True)
            path.write_bytes(plistlib.dumps(launch_agent(self.state_dir), sort_keys=False))
            if activate:
                self.runner(["launchctl", "bootstrap", f"gui/{_uid()}", str(path)], check=True)
            return {"mode": "launch_agent", "path": str(path)}
        if self.system == "Windows":
            key = windows_run_key(self.registry_key)
            command, pid = windows_run_command(self.state_dir, registry_key=key), None
            if activate:
                self.runner(command, check=True, capture_output=True, timeout=30)
                if self.spawner is not None:
                    pid = self.spawner(self.state_dir)
                elif self.runner is subprocess.run:
                    pid = _start_windows_background(self.state_dir)
            return {"mode": "registry_run", "key": key, "value": WINDOWS_RUN_VALUE, "command": command, "pid": pid}
        if self.system != "Linux":
            raise ValueError("unsupported autostart platform")

        service, script = self._linux_paths()
        has_systemd = "systemd" in self.directories or (
            not self._explicit_directories
            and "fallback" not in self.directories
            and Path("/run/systemd/system").is_dir()
            and shutil.which("systemctl") is not None
        )
        if has_systemd:
            service.parent.mkdir(parents=True, exist_ok=True)
            service.write_text(systemd_unit(self.state_dir), encoding="utf-8")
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
        script.write_text(fallback_script(self.state_dir), encoding="utf-8")
        script.chmod(0o700)
        if activate:
            self.runner([str(script)], check=True)
        return {"mode": "background_script", "path": str(script)}

    def uninstall(self, *, activate: bool = True) -> dict:
        if self.system == "Darwin":
            path: Path | None = self._darwin_path()
            if activate and path.exists():
                self.runner(["launchctl", "bootout", f"gui/{_uid()}", str(path)], check=False)
            path.unlink(missing_ok=True)
        elif self.system == "Windows":
            key = windows_run_key(self.registry_key)
            if activate:
                self.runner(["reg", "delete", key, "/v", WINDOWS_RUN_VALUE, "/f"], check=False, capture_output=True, timeout=30)
                _stop_windows_background(self.state_dir)
            path = None
        elif self.system == "Linux":
            service, script = self._linux_paths()
            if activate and service.exists():
                self.runner(["systemctl", "--user", "disable", "--now", service.name], check=False)
            if activate:
                _stop_linux_background(self.state_dir)
            service.unlink(missing_ok=True)
            script.unlink(missing_ok=True)
            path = service
        else:
            raise ValueError("unsupported autostart platform")
        (self.state_dir / "autostart.json").unlink(missing_ok=True)
        return {"removed": True, "path": str(path) if path else None}


def installation_marker(state_dir: Path, result: dict) -> None:
    atomic_write_json(state_dir / "autostart.json", result, mode=0o600)
