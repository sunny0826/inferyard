"""Watch a benchmarked service for clients other than this node's own benchmark traffic."""

from __future__ import annotations

import asyncio
import ipaddress
import os
from collections import Counter
from collections.abc import Awaitable, Callable, Iterator
from contextlib import contextmanager
from urllib.parse import urlsplit

import psutil

EXCLUSIVE = "exclusive"
EXTERNAL = "external"
UNKNOWN = "unknown"
POLL_INTERVAL = 3.0

# Tunnel streams originate in this process, so socket ownership alone cannot tell them from the
# benchmark client; any stream to a service port during a run counts as an external client.
_tunnel_active: Counter[int] = Counter()
_tunnel_opened: Counter[int] = Counter()


@contextmanager
def tunnel_stream(port: int) -> Iterator[None]:
    _tunnel_active[port] += 1
    _tunnel_opened[port] += 1
    try:
        yield
    finally:
        _tunnel_active[port] -= 1
        if _tunnel_active[port] <= 0:
            del _tunnel_active[port]


def merge(current: str, nxt: str) -> str:
    if EXTERNAL in (current, nxt):
        return EXTERNAL
    if not current:
        return nxt if nxt in (EXCLUSIVE, UNKNOWN) else UNKNOWN
    if current == EXCLUSIVE and nxt == EXCLUSIVE:
        return EXCLUSIVE
    return UNKNOWN


def _tree(pid: int) -> list[psutil.Process]:
    root = psutil.Process(pid)
    if os.uname().sysname == "Darwin" if hasattr(os, "uname") else False:
        from inferyard.platforms.macos_native import child_pids

        out = [root]
        seen = {pid}
        queue = [pid]
        used_native = True
        while queue:
            cur = queue.pop()
            kids = child_pids(cur)
            if kids is None:
                used_native = False
                break
            for k in kids:
                if k not in seen:
                    seen.add(k)
                    queue.append(k)
                    try:
                        out.append(psutil.Process(k))
                    except psutil.NoSuchProcess:
                        continue
        if used_native:
            return out
    return [root, *root.children(recursive=True)]


def _is_loopback(ip: str) -> bool:
    try:
        addr = ipaddress.ip_address(ip.split("%", 1)[0])
    except ValueError:
        return False
    mapped = getattr(addr, "ipv4_mapped", None)
    return (mapped or addr).is_loopback


def _own_client_ports(port: int) -> set[int]:
    ports: set[int] = set()
    for proc in _tree(os.getpid()):
        try:
            conns = proc.net_connections(kind="tcp")
        except psutil.NoSuchProcess:
            continue
        for c in conns:
            if c.raddr and c.raddr.port == port and _is_loopback(c.raddr.ip):
                ports.add(c.laddr.port)
    return ports


def probe(server_pid: int, port: int) -> str:
    """Classify the service's established client connections; any probe failure is unknown."""
    if _tunnel_active.get(port, 0) > 0:
        return EXTERNAL
    try:
        served = []
        for proc in _tree(server_pid):
            try:
                served.extend(proc.net_connections(kind="tcp"))
            except psutil.NoSuchProcess:
                continue
        established = [
            c
            for c in served
            if c.status == psutil.CONN_ESTABLISHED and c.raddr and c.laddr.port == port
        ]
        if not established:
            return EXCLUSIVE
        own = _own_client_ports(port)
        non_own = [
            (c.raddr.ip, c.raddr.port)
            for c in established
            if not _is_loopback(c.raddr.ip) or c.raddr.port not in own
        ]
        if not non_own:
            return EXCLUSIVE
        # Re-check server_pid once so an own benchmark socket that closed between served & own is ignored.
        still_served = []
        for proc in _tree(server_pid):
            try:
                still_served.extend(proc.net_connections(kind="tcp"))
            except psutil.NoSuchProcess:
                continue
        own |= _own_client_ports(port)
    except (psutil.Error, OSError):
        return UNKNOWN
    for c in still_served:
        if c.status != psutil.CONN_ESTABLISHED or not c.raddr or c.laddr.port != port:
            continue
        if not _is_loopback(c.raddr.ip) or c.raddr.port not in own:
            return EXTERNAL
    return EXCLUSIVE


async def watch(
    record: dict,
    *,
    server_pid: int,
    port: int,
    stop: asyncio.Event,
    publish: Callable[[], Awaitable[None]],
) -> None:
    """Merge probes into record["exclusivity"] until stop is set; publish only on change."""
    # Streams already open when the watch starts count as opened during the run.
    opened_before = _tunnel_opened.get(port, 0) - _tunnel_active.get(port, 0)

    async def note(status: str) -> None:
        if _tunnel_opened.get(port, 0) != opened_before:
            status = EXTERNAL
        status = merge(str(record.get("exclusivity") or ""), status)
        if status != record.get("exclusivity"):
            record["exclusivity"] = status
            await publish()

    while record.get("exclusivity") != EXTERNAL:
        await note(await asyncio.to_thread(probe, server_pid, port))
        try:
            await asyncio.wait_for(stop.wait(), timeout=POLL_INTERVAL)
        except TimeoutError:
            continue
        # A tunnel stream that opened and closed since the last probe still counts.
        await note(EXCLUSIVE)
        return


def start_watch(
    record: dict, endpoint: dict, stop: asyncio.Event, publish: Callable[[], Awaitable[None]]
) -> asyncio.Task:
    port = urlsplit(str(endpoint["url"])).port or 0
    return asyncio.create_task(
        watch(record, server_pid=int(endpoint["server_pid"]), port=port, stop=stop, publish=publish)
    )
