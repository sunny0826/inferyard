"""Watch a benchmarked service for clients other than this node's own benchmark traffic."""

from __future__ import annotations

import asyncio
import ipaddress
import os
from collections import Counter
from collections.abc import Awaitable, Callable, Iterator
from contextlib import contextmanager, suppress
from urllib.parse import urlsplit

import psutil

EXCLUSIVE = "exclusive"
EXTERNAL = "external"
UNKNOWN = "unknown"
POLL_INTERVAL = 3.0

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
    return EXCLUSIVE if current == EXCLUSIVE and nxt == EXCLUSIVE else UNKNOWN


def _tree(pid: int) -> list[psutil.Process]:
    root = psutil.Process(pid)
    if hasattr(os, "uname") and os.uname().sysname == "Darwin":
        from inferyard.platforms.macos_native import child_pids

        out, seen, queue, used_native = [root], {pid}, [pid], True
        while queue:
            kids = child_pids(queue.pop())
            if kids is None:
                used_native = False
                break
            for k in kids:
                if k not in seen:
                    seen.add(k)
                    queue.append(k)
                    with suppress(psutil.NoSuchProcess):
                        out.append(psutil.Process(k))
        if used_native:
            return out
    return [root, *root.children(recursive=True)]


def _tcp_connections(pid: int) -> list:
    conns: list = []
    for proc in _tree(pid):
        with suppress(psutil.NoSuchProcess):
            conns.extend(proc.net_connections(kind="tcp"))
    return conns


def _is_loopback(ip: str) -> bool:
    try:
        addr = ipaddress.ip_address(ip.split("%", 1)[0])
    except ValueError:
        return False
    return (getattr(addr, "ipv4_mapped", None) or addr).is_loopback


def _own_client_ports(port: int) -> set[int]:
    return {
        c.laddr.port
        for c in _tcp_connections(os.getpid())
        if c.raddr and c.raddr.port == port and _is_loopback(c.raddr.ip)
    }


def _established_on_port(server_pid: int, port: int) -> list:
    return [
        c
        for c in _tcp_connections(server_pid)
        if c.status == psutil.CONN_ESTABLISHED and c.raddr and c.laddr.port == port
    ]


def _has_external(conns: list, own: set[int]) -> bool:
    return any(not _is_loopback(c.raddr.ip) or c.raddr.port not in own for c in conns)


def probe(server_pid: int, port: int) -> str:
    """Classify the service's established client connections; any probe failure is unknown."""
    if _tunnel_active.get(port, 0) > 0:
        return EXTERNAL
    try:
        established = _established_on_port(server_pid, port)
        if not established:
            return EXCLUSIVE
        own = _own_client_ports(port)
        if not _has_external(established, own):
            return EXCLUSIVE
        still_served = _established_on_port(server_pid, port)
        own |= _own_client_ports(port)
    except (psutil.Error, OSError):
        return UNKNOWN
    return EXTERNAL if _has_external(still_served, own) else EXCLUSIVE


async def watch(
    record: dict,
    *,
    server_pid: int,
    port: int,
    stop: asyncio.Event,
    publish: Callable[[], Awaitable[None]],
) -> None:
    """Merge probes into record["exclusivity"] until stop is set; publish only on change."""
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
        await note(EXCLUSIVE)
        return


def start_watch(
    record: dict, endpoint: dict, stop: asyncio.Event, publish: Callable[[], Awaitable[None]]
) -> asyncio.Task:
    port = urlsplit(str(endpoint["url"])).port or 0
    return asyncio.create_task(
        watch(record, server_pid=int(endpoint["server_pid"]), port=port, stop=stop, publish=publish)
    )
