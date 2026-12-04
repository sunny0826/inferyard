"""Reject shared TCP listeners that could route requests to an unbound service."""

from __future__ import annotations

import socket
import subprocess

from inferyard.errors import PreflightError
from inferyard.platforms.macos_process import _format_lsof_host, matching_listener

_DEFAULT_SUBPROCESS_RUN = subprocess.run


def _records(output):
    records, current, owner = [], None, None
    for field in output.split("\0"):
        field = field.lstrip("\n")
        if not field:
            continue
        key, value = field[0], field[1:]
        if key in ("p", "f") and current is not None:
            records.append(current)
            current = None
        if key == "p":
            owner = int(value)
            if owner < 1:
                raise ValueError
        elif key == "f":
            if owner is None or not value:
                raise ValueError
            current = {"p": owner, "f": value}
        elif current is not None:
            if key == "T" and not value.startswith("ST="):
                continue
            if key in current:
                raise ValueError
            current[key] = value
        else:
            raise ValueError
    if current is not None:
        records.append(current)
    return records


def _native_port_listeners(port: int) -> list[dict] | None:
    from inferyard.platforms.macos_native import psutil_module, uid_pids

    psutil = psutil_module()
    psplat = getattr(psutil, "_psplatform", None)
    cext = getattr(psplat, "cext", None)
    statuses = getattr(psplat, "TCP_STATUSES", None)
    if cext is None or statuses is None or not hasattr(cext, "proc_net_connections"):
        return None
    af_filter = [int(socket.AF_INET), int(socket.AF_INET6)]
    st_filter = [int(socket.SOCK_STREAM)]
    records: list[dict] = []
    pids = uid_pids()
    if pids is None:
        try:
            pids = cext.pids()
        except OSError:
            return None
    for candidate_pid in pids:
        if candidate_pid <= 0:
            continue
        try:
            conns = cext.proc_net_connections(candidate_pid, af_filter, st_filter)
        except OSError:
            continue
        for fd, fam, _typ, laddr, _raddr, raw_status in conns:
            if not laddr or laddr[1] != port:
                continue
            if statuses.get(raw_status) != "LISTEN":
                continue
            family = "IPv6" if fam == int(socket.AF_INET6) else "IPv4"
            records.append(
                {
                    "p": int(candidate_pid),
                    "f": str(fd if fd >= 0 else len(records)),
                    "t": family,
                    "P": "TCP",
                    "n": f"{_format_lsof_host(laddr[0])}:{port}",
                    "T": "ST=LISTEN",
                }
            )
    return records


def _lsof_unique_listener(pid, address, port, *, timeout=2):
    try:
        result = subprocess.run(
            [
                "/usr/sbin/lsof",
                "-nP",
                "-a",
                f"-iTCP:{port}",
                "-sTCP:LISTEN",
                "-F0pftPnT",
            ],
            capture_output=True,
            text=True,
            timeout=timeout,
        )
        if result.returncode not in (0, 1) or result.stderr.strip():
            raise ValueError
        if result.returncode == 1 and result.stdout.strip():
            raise ValueError
        records = _records(result.stdout)
        if (
            len(records) != 1
            or records[0]["p"] != pid
            or not matching_listener(records[0], address, port)
        ):
            raise PreflightError("engine_fit_listener_ambiguous_or_changed")
    except (OSError, UnicodeError, ValueError, subprocess.TimeoutExpired) as exc:
        raise PreflightError("engine_fit_listener_identity_unavailable") from exc


def unique_listener(pid, address, port, *, timeout=2):
    """Require one globally observed listening FD; do not restrict the query by PID."""
    if subprocess.run is not _DEFAULT_SUBPROCESS_RUN:
        _lsof_unique_listener(pid, address, port, timeout=timeout)
        return
    records = _native_port_listeners(port)
    if records is None or not records:
        _lsof_unique_listener(pid, address, port, timeout=timeout)
        return
    if (
        len(records) != 1
        or records[0]["p"] != pid
        or not matching_listener(records[0], address, port)
    ):
        raise PreflightError("engine_fit_listener_ambiguous_or_changed")
