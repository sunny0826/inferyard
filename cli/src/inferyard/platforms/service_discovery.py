"""Enumerate TCP listeners without assuming executable names or unique owners."""

from __future__ import annotations

import ipaddress
import os
import platform
from pathlib import Path
from typing import NotRequired, TypedDict

from inferyard.platforms import identity

type ListenerEndpoint = tuple[str, int]


class ListenerProcess(TypedDict):
    pid: int
    process_name: str
    process_start_ticks: int
    listeners: list[ListenerEndpoint]
    executable: NotRequired[str]


class DiscoveryError(RuntimeError):
    """Fixed collection error, without OS details or process arguments."""


def loopback_host(address: str) -> str | None:
    host = ipaddress.ip_address(address)
    if host.is_unspecified:
        return "::1" if host.version == 6 else "127.0.0.1"
    if host.is_loopback or (host.version == 6 and host.ipv4_mapped and host.ipv4_mapped.is_loopback):
        return str(host)
    return None


def _process(
    pid: int,
    name: str,
    ticks: int,
    listeners: list[ListenerEndpoint],
    executable: str | None = None,
) -> ListenerProcess:
    entry: ListenerProcess = {
        "pid": pid,
        "process_name": name,
        "process_start_ticks": ticks,
        "listeners": sorted(set(listeners)),
    }
    if executable:
        entry["executable"] = executable
    return entry


def _parse_linux_tcp_line(line: str, ipv6: bool) -> tuple[str, ListenerEndpoint] | None:
    fields = line.split()
    if fields[3] != "0A":
        return None
    encoded, port_hex = fields[1].split(":")
    host = loopback_host(identity._socket_address(encoded, ipv6))
    port = int(port_hex, 16)
    if not 1 <= port <= 65535:
        raise ValueError
    return (fields[9], (host, port)) if host is not None else None


def _read_linux_tcp_table(
    proc_root: Path,
    table: str,
    ipv6: bool,
    sockets: dict[str, ListenerEndpoint],
    limitations: set[str],
) -> bool:
    try:
        lines = (proc_root / "net" / table).read_text().splitlines()[1:]
    except FileNotFoundError:
        if not ipv6:
            limitations.add("listener_table_incomplete")
        return False
    except OSError, UnicodeError:
        limitations.add("listener_table_incomplete")
        return False
    for line in lines:
        try:
            parsed = _parse_linux_tcp_line(line, ipv6)
        except ValueError, IndexError:
            limitations.add("listener_table_incomplete")
            continue
        if parsed is not None:
            sockets[parsed[0]] = parsed[1]
    return True


def _linux_tcp_sockets(proc_root: Path) -> tuple[dict[str, ListenerEndpoint], set[str]]:
    sockets: dict[str, ListenerEndpoint] = {}
    limitations: set[str] = set()
    readable = sum(
        _read_linux_tcp_table(proc_root, table, ipv6, sockets, limitations)
        for table, ipv6 in (("tcp", False), ("tcp6", True))
    )
    if not readable:
        raise DiscoveryError("listener_enumeration_failed")
    return sockets, limitations


def _linux_socket_inodes(fd_dir: Path, limitations: set[str]) -> set[str]:
    inodes: set[str] = set()
    for fd in fd_dir.iterdir():
        try:
            target = os.readlink(fd)
        except FileNotFoundError:
            limitations.add("listener_ownership_incomplete")
            continue
        if target.startswith("socket:["):
            inodes.add(target[8:-1])
    return inodes


def linux_listeners(proc_root: Path = Path("/proc")) -> tuple[list[ListenerProcess], set[str]]:
    sockets, limitations = _linux_tcp_sockets(proc_root)
    if not sockets:
        return [], limitations
    try:
        directories = sorted(p for p in proc_root.iterdir() if p.name.isdecimal())
    except OSError as exc:
        raise DiscoveryError("listener_enumeration_failed") from exc
    processes: list[ListenerProcess] = []
    owned: set[str] = set()
    for directory in directories:
        pid = int(directory.name)
        try:
            ticks = identity.process_start_ticks(pid, proc_root)
            inodes = _linux_socket_inodes(directory / "fd", limitations)
            if not (matched := inodes & sockets.keys()):
                continue
            exe = os.readlink(directory / "exe")
            name = Path(exe).name
            if not name or identity.process_start_ticks(pid, proc_root) != ticks:
                limitations.add("process_identity_unavailable")
                continue
            processes.append(_process(pid, name, ticks, [sockets[i] for i in matched], executable=exe))
            owned.update(matched)
        except OSError, UnicodeError, identity.PreflightError:
            limitations.add("listener_ownership_incomplete")
    if sockets.keys() - owned:
        limitations.add("listener_ownership_incomplete")
    return processes, limitations


def psutil_listeners() -> tuple[list[ListenerProcess], set[str]]:
    import psutil

    processes: list[ListenerProcess] = []
    limitations: set[str] = set()
    try:
        pids = psutil.pids()
    except (OSError, psutil.Error) as exc:
        raise DiscoveryError("listener_enumeration_failed") from exc
    for pid in pids:
        if pid <= 0:
            continue
        try:
            process, ticks = psutil.Process(pid), identity.process_start_ticks(pid)
            listeners = [
                (host, conn.laddr.port)
                for conn in process.net_connections(kind="tcp")
                if conn.status == psutil.CONN_LISTEN and (host := loopback_host(conn.laddr.ip)) is not None
            ]
            if not listeners:
                continue
            exe = process.exe()
            name = Path(exe).name
            if not name or identity.process_start_ticks(pid) != ticks:
                limitations.add("process_identity_unavailable")
                continue
            processes.append(_process(pid, name, ticks, listeners, executable=exe))
        except OSError, psutil.Error, identity.PreflightError:
            limitations.add("listener_ownership_incomplete")
    return processes, limitations


def collect_listeners() -> tuple[list[ListenerProcess], set[str]]:
    system = platform.system()
    if system == "Linux":
        return linux_listeners()
    if system in ("Darwin", "Windows"):
        return psutil_listeners()
    raise DiscoveryError("service_discovery_unsupported_platform")
