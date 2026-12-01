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
# benchmark client; every open stream to a service port counts as an external client.
_tunnel_streams: Counter[int] = Counter()


@contextmanager
def tunnel_stream(port: int) -> Iterator[None]:
    _tunnel_streams[port] += 1
    try:
        yield
    finally:
        _tunnel_streams[port] -= 1
        if _tunnel_streams[port] <= 0:
            del _tunnel_streams[port]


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
    if _tunnel_streams.get(port, 0) > 0:
        return EXTERNAL
    try:
        own = _own_client_ports(port)
        served = []
        for proc in _tree(server_pid):
            try:
                served.extend(proc.net_connections(kind="tcp"))
            except psutil.NoSuchProcess:
                continue
        # A benchmark connection opened after the first listing still shows up in the second.
        own |= _own_client_ports(port)
    except (psutil.Error, OSError):
        return UNKNOWN
    for c in served:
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
    while record.get("exclusivity") != EXTERNAL:
        status = merge(
            str(record.get("exclusivity") or ""), await asyncio.to_thread(probe, server_pid, port)
        )
        if status != record.get("exclusivity"):
            record["exclusivity"] = status
            await publish()
        try:
            await asyncio.wait_for(stop.wait(), timeout=POLL_INTERVAL)
            return
        except TimeoutError:
            continue


def start_watch(
    record: dict, endpoint: dict, stop: asyncio.Event, publish: Callable[[], Awaitable[None]]
) -> asyncio.Task:
    port = urlsplit(str(endpoint["url"])).port or 0
    return asyncio.create_task(
        watch(record, server_pid=int(endpoint["server_pid"]), port=port, stop=stop, publish=publish)
    )
