"""Autostart snapshot, command switch, rollback restore, and post-commit handoff helpers."""

from __future__ import annotations

import base64
import os
import plistlib
import re
import shlex
import stat
import subprocess
from pathlib import Path
from typing import TYPE_CHECKING, Protocol

from inferyard._io import atomic_write_bytes
from inferyard.node._common import read_json_dict

if TYPE_CHECKING:
    from inferyard.contracts.json_digest import JSONRecord
    from inferyard.node.autostart import AutostartManager

WINDOWS_RUN_VALUE = "InferYardAgent"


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


def snapshot_file(path: Path) -> JSONRecord:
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


def restore_file(entry: JSONRecord) -> None:
    path = Path(str(entry["path"]))
    if not entry.get("exists"):
        path.unlink(missing_ok=True)
        return
    path.parent.mkdir(parents=True, exist_ok=True)
    raw = base64.b64decode(str(entry["content_b64"]).encode("ascii"))
    mode = entry.get("mode")
    atomic_write_bytes(path, raw, mode=mode if isinstance(mode, int) else None)


def marker_windows_value(marker: JSONRecord | None) -> str | None:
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


def parse_reg_query_value(stdout: str) -> str | None:
    pattern = rf"^\s*{re.escape(WINDOWS_RUN_VALUE)}\s+REG_\w+\s+(.*)$"
    match = re.search(pattern, stdout, re.MULTILINE)
    return match.group(1).strip() if match else None


def query_windows_run_value(
    manager: AutostartManager, key: str, marker: JSONRecord | None
) -> tuple[bool, str | None]:
    if os.name == "nt" or manager.runner is not subprocess.run:
        try:
            res = manager.runner(
                ["reg", "query", key, "/v", WINDOWS_RUN_VALUE],
                check=False,
                capture_output=True,
                text=True,
                timeout=30,
            )
        except (OSError, subprocess.SubprocessError):
            res = None
        if res is not None and res.returncode == 0:
            value = parse_reg_query_value(str(res.stdout or ""))
            if value is not None:
                return True, value
        if res is not None:
            return False, None
    recorded = marker_windows_value(marker)
    return (recorded is not None), recorded


def snapshot_linux(
    manager: AutostartManager, marker_snap: JSONRecord, marker_doc: JSONRecord | None
) -> JSONRecord:
    service, script = manager._linux_paths()
    service_snap, script_snap = snapshot_file(service), snapshot_file(script)
    mode: str | None = None
    if marker_doc is not None and isinstance(marker_doc.get("mode"), str):
        mode = str(marker_doc["mode"])
    elif service_snap["exists"]:
        mode = "systemd_user"
    elif script_snap["exists"]:
        mode = "background_script"
    installed = any((marker_snap["exists"], service_snap["exists"], script_snap["exists"]))
    return {
        "system": "Linux",
        "mode": mode,
        "installed": installed,
        "marker": marker_snap,
        "files": {"systemd": service_snap, "fallback": script_snap},
    }


def snapshot_autostart(manager: AutostartManager) -> JSONRecord:
    from inferyard.node.autostart import windows_run_key

    marker_path = manager.state_dir / "autostart.json"
    marker_snap, marker_doc = snapshot_file(marker_path), read_json_dict(marker_path)
    if manager.system == "Darwin":
        plist_snap = snapshot_file(manager._darwin_path())
        installed = bool(marker_snap["exists"] or plist_snap["exists"])
        return {
            "system": "Darwin",
            "mode": "launch_agent" if installed else None,
            "installed": installed,
            "marker": marker_snap,
            "files": {"launch_agent": plist_snap},
        }
    if manager.system == "Windows":
        key = windows_run_key(manager.registry_key)
        reg_exists, reg_val = query_windows_run_value(manager, key, marker_doc)
        installed = bool(marker_snap["exists"] or reg_exists)
        return {
            "system": "Windows",
            "mode": "registry_run" if installed else None,
            "installed": installed,
            "marker": marker_snap,
            "registry_key": key,
            "registry_exists": reg_exists,
            "registry_value": reg_val,
        }
    if manager.system == "Linux":
        return snapshot_linux(manager, marker_snap, marker_doc)
    raise ValueError("unsupported autostart platform")


def switch_linux(manager: AutostartManager, argv: list[str], *, activate: bool) -> JSONRecord:
    from inferyard.node.autostart import fallback_script, systemd_unit

    service, script = manager._linux_paths()
    marker_doc = read_json_dict(manager.state_dir / "autostart.json")
    marker_mode = marker_doc.get("mode") if marker_doc is not None else None
    use_systemd = (
        service.exists()
        or marker_mode == "systemd_user"
        or (not script.exists() and manager._has_systemd())
    )
    if use_systemd:
        service.parent.mkdir(parents=True, exist_ok=True)
        content = systemd_unit(manager.state_dir, command=argv).encode("utf-8")
        atomic_write_bytes(service, content, mode=0o644)
        if activate:
            manager.runner(["systemctl", "--user", "daemon-reload"], check=True)
            manager.runner(["systemctl", "--user", "enable", service.name], check=True)
        return {"mode": "systemd_user", "path": str(service), "command": argv}
    script.parent.mkdir(parents=True, exist_ok=True)
    content = fallback_script(manager.state_dir, command=argv).encode("utf-8")
    atomic_write_bytes(script, content, mode=0o700)
    return {"mode": "background_script", "path": str(script), "command": argv}


def switch_autostart_command(
    manager: AutostartManager, command: list[str], *, activate: bool = False
) -> JSONRecord:
    from inferyard.node.autostart import (
        _resolve_command,
        installation_marker,
        launch_agent,
        windows_run_command,
        windows_run_key,
    )

    manager.state_dir.mkdir(parents=True, exist_ok=True)
    argv = _resolve_command(manager.state_dir, command, windows=(manager.system == "Windows"))
    if manager.system == "Darwin":
        path = manager._darwin_path()
        path.parent.mkdir(parents=True, exist_ok=True)
        payload = plistlib.dumps(launch_agent(manager.state_dir, command=argv), sort_keys=False)
        atomic_write_bytes(path, payload, mode=0o644)
        if activate:
            manager.runner(["plutil", "-lint", str(path)], check=True)
        result: JSONRecord = {"mode": "launch_agent", "path": str(path), "command": argv}
    elif manager.system == "Windows":
        key = windows_run_key(manager.registry_key)
        reg_cmd = windows_run_command(manager.state_dir, registry_key=key, command=argv)
        if activate:
            manager.runner(reg_cmd, check=True, capture_output=True, timeout=30)
        result = {"mode": "registry_run", "key": key, "value": WINDOWS_RUN_VALUE, "command": reg_cmd}
    elif manager.system == "Linux":
        result = switch_linux(manager, argv, activate=activate)
    else:
        raise ValueError("unsupported autostart platform")
    installation_marker(manager.state_dir, result)
    return result


def _restore_linux_entries(files: JSONRecord | None) -> None:
    if not isinstance(files, dict):
        return
    for key in ("systemd", "fallback"):
        entry = files.get(key)
        if isinstance(entry, dict):
            restore_file(entry)


def _is_systemd_active_now(manager: AutostartManager, service: Path) -> bool:
    if service.exists():
        return True
    current_marker = read_json_dict(manager.state_dir / "autostart.json")
    return current_marker is not None and current_marker.get("mode") == "systemd_user"


def _snapshot_systemd_existed(files: JSONRecord | None) -> bool:
    if files is None:
        return False
    systemd_entry = files.get("systemd")
    return isinstance(systemd_entry, dict) and bool(systemd_entry.get("exists"))


def restore_linux(
    manager: AutostartManager, snapshot: JSONRecord, *, activate: bool
) -> JSONRecord:
    service, _script = manager._linux_paths()
    systemd_active_now = _is_systemd_active_now(manager, service)
    raw_files = snapshot.get("files")
    files = raw_files if isinstance(raw_files, dict) else None
    systemd_existed = _snapshot_systemd_existed(files)

    try:
        if activate and not systemd_existed and systemd_active_now:
            manager.runner(["systemctl", "--user", "disable", service.name], check=False)
    finally:
        _restore_linux_entries(files)

    should_reload = systemd_existed or systemd_active_now or snapshot.get("mode") == "systemd_user"
    if activate and should_reload:
        manager.runner(["systemctl", "--user", "daemon-reload"], check=False)
    return {"restored": True, "system": "Linux", "mode": snapshot.get("mode")}


def restore_windows(
    manager: AutostartManager, snapshot: JSONRecord, *, activate: bool
) -> JSONRecord:
    from inferyard.node.autostart import windows_run_key

    key = str(snapshot.get("registry_key") or windows_run_key(manager.registry_key))
    if activate:
        reg_value = snapshot.get("registry_value")
        if snapshot.get("registry_exists") and isinstance(reg_value, str):
            cmd = ["reg", "add", key, "/v", WINDOWS_RUN_VALUE, "/t", "REG_SZ", "/d", reg_value, "/f"]
        else:
            cmd = ["reg", "delete", key, "/v", WINDOWS_RUN_VALUE, "/f"]
        manager.runner(cmd, check=False, capture_output=True, timeout=30)
    return {"restored": True, "system": "Windows", "mode": snapshot.get("mode")}


def restore_autostart(
    manager: AutostartManager, snapshot: JSONRecord, *, activate: bool = False
) -> JSONRecord:
    marker = snapshot.get("marker")
    if isinstance(marker, dict):
        restore_file(marker)
    if manager.system == "Darwin":
        files = snapshot.get("files")
        if isinstance(files, dict) and isinstance(files.get("launch_agent"), dict):
            restore_file(files["launch_agent"])
        return {"restored": True, "system": "Darwin", "mode": snapshot.get("mode")}
    if manager.system == "Linux":
        return restore_linux(manager, snapshot, activate=activate)
    if manager.system == "Windows":
        return restore_windows(manager, snapshot, activate=activate)
    raise ValueError("unsupported autostart platform")


def _darwin_handoff_command(domain: str, plist_path: Path) -> list[str]:
    q_domain, q_path = shlex.quote(domain), shlex.quote(str(plist_path))
    script = (
        "trap '' TERM HUP; "
        f"launchctl bootout {q_domain} {q_path} >/dev/null 2>&1 || true; "
        f"launchctl bootstrap {q_domain} {q_path}"
    )
    return ["/bin/sh", "-c", script]


def finalize_autostart_handoff(
    manager: AutostartManager, *, activate: bool = True
) -> JSONRecord:
    from inferyard.node.autostart import _uid, windows_run_key

    if manager.system == "Darwin":
        path = manager._darwin_path()
        if not path.is_file():
            return {"handed_off": False, "mode": "launch_agent", "path": str(path)}
        cmd = _darwin_handoff_command(f"gui/{_uid()}", path)
        if activate:
            if manager.runner is subprocess.run:
                subprocess.Popen(
                    cmd,
                    start_new_session=True,
                    stdin=subprocess.DEVNULL,
                    stdout=subprocess.DEVNULL,
                    stderr=subprocess.DEVNULL,
                    close_fds=True,
                )
            else:
                manager.runner(cmd, check=True)
        return {"handed_off": activate, "mode": "launch_agent", "path": str(path), "detached": True}

    if manager.system == "Windows":
        key = windows_run_key(manager.registry_key)
        return {"handed_off": activate, "mode": "registry_run", "key": key}

    if manager.system == "Linux":
        return _finalize_linux_handoff(manager, activate=activate)

    raise ValueError("unsupported autostart platform")


def _finalize_linux_handoff(manager: AutostartManager, *, activate: bool) -> JSONRecord:
    service, script = manager._linux_paths()
    marker = read_json_dict(manager.state_dir / "autostart.json")
    marker_mode = marker.get("mode") if marker is not None else None
    if marker_mode == "systemd_user" or (marker_mode is None and service.is_file()):
        if activate:
            manager.runner(["systemctl", "--user", "restart", "--no-block", service.name], check=True)
        return {"handed_off": activate, "mode": "systemd_user", "path": str(service)}
    if marker_mode == "background_script" or (marker_mode is None and script.is_file()):
        if activate:
            (manager.state_dir / "agent.pid").unlink(missing_ok=True)
            manager.runner([str(script)], check=True)
        return {"handed_off": activate, "mode": "background_script", "path": str(script)}
    return {"handed_off": False, "mode": "none"}
