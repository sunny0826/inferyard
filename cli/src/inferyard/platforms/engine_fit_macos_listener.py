"""Reject shared TCP listeners that could route requests to an unbound service."""

from __future__ import annotations

import socket
import subprocess

from inferyard.errors import PreflightError
from inferyard.platforms.macos_process import matching_listener, parse_lsof_records, socket_record

_DEFAULT_SUBPROCESS_RUN = subprocess.run


def _records(output: str) -> list[dict]:
    return parse_lsof_records(output, strict_pid_fd=True)


def _native_port_listeners(port: int) -> list[dict] | None:
    from inferyard.platforms.macos_native import psutil_module, uid_pids

    psutil = psutil_module()
    psplat = getattr(psutil, "_psplatform", None)
    cext = getattr(psplat, "cext", None)
    statuses = getattr(psplat, "TCP_STATUSES", None)
    if cext is None or statuses is None or not hasattr(cext, "proc_net_connections"):
        return None
    pids = uid_pids()
    if pids is None:
        try:
            pids = cext.pids()
        except OSError:
            return None
    af_filter = [int(socket.AF_INET), int(socket.AF_INET6)]
    st_filter = [int(socket.SOCK_STREAM)]
    out: list[dict] = []
    for candidate_pid in pids:
        if candidate_pid <= 0:
            continue
        try:
            conns = cext.proc_net_connections(candidate_pid, af_filter, st_filter)
        except OSError:
            continue
        for fd, fam, _typ, laddr, _raddr, raw_status in conns:
            if not laddr or laddr[1] != port or statuses.get(raw_status) != "LISTEN":
                continue
            out.append(
                socket_record(
                    candidate_pid, fd if fd >= 0 else len(out), fam, laddr[0], port, "LISTEN"
                )
            )
    return out


def _require_unique_record(records: list[dict], pid: int, address: str, port: int) -> None:
    if (
        len(records) != 1
        or records[0]["p"] != pid
        or not matching_listener(records[0], address, port)
    ):
        raise PreflightError("engine_fit_listener_ambiguous_or_changed")


def _lsof_unique_listener(pid, address, port, *, timeout=2):
    try:
        result = subprocess.run(
            ["/usr/sbin/lsof", "-nP", "-a", f"-iTCP:{port}", "-sTCP:LISTEN", "-F0pftPnT"],
            capture_output=True,
            text=True,
            timeout=timeout,
        )
        if (
            result.returncode not in (0, 1)
            or result.stderr.strip()
            or (result.returncode == 1 and result.stdout.strip())
        ):
            raise ValueError
        records = _records(result.stdout)
    except (OSError, UnicodeError, ValueError, subprocess.TimeoutExpired) as exc:
        raise PreflightError("engine_fit_listener_identity_unavailable") from exc
    _require_unique_record(records, pid, address, port)


def unique_listener(pid, address, port, *, timeout=2):
    """Require one globally observed listening FD; do not restrict the query by PID."""
    if subprocess.run is not _DEFAULT_SUBPROCESS_RUN:
        _lsof_unique_listener(pid, address, port, timeout=timeout)
        return
    records = _native_port_listeners(port)
    if not records:
        _lsof_unique_listener(pid, address, port, timeout=timeout)
        return
    _require_unique_record(records, pid, address, port)
