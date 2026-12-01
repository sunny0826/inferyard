import asyncio
import os
import socket
from contextlib import closing

import psutil
import pytest

from inferyard.node import run_exclusivity as rx


def _served_connection():
    listener = socket.socket(socket.AF_INET, socket.SOCK_STREAM)
    listener.bind(("127.0.0.1", 0))
    listener.listen()
    port = listener.getsockname()[1]
    client = socket.create_connection(("127.0.0.1", port))
    served, _ = listener.accept()
    return port, [listener, client, served]


def test_merge_keeps_external_and_degrades_mixed_results():
    assert rx.merge("", rx.EXCLUSIVE) == rx.EXCLUSIVE
    assert rx.merge(rx.EXCLUSIVE, rx.EXCLUSIVE) == rx.EXCLUSIVE
    assert rx.merge(rx.EXCLUSIVE, rx.UNKNOWN) == rx.UNKNOWN
    assert rx.merge(rx.UNKNOWN, rx.EXCLUSIVE) == rx.UNKNOWN
    assert rx.merge(rx.UNKNOWN, rx.EXTERNAL) == rx.EXTERNAL
    assert rx.merge(rx.EXTERNAL, rx.EXCLUSIVE) == rx.EXTERNAL


def test_probe_separates_own_clients_from_others(monkeypatch):
    port, sockets = _served_connection()
    try:
        assert rx.probe(os.getpid(), port) == rx.EXCLUSIVE
        monkeypatch.setattr(rx, "_own_client_ports", lambda _port: set())
        assert rx.probe(os.getpid(), port) == rx.EXTERNAL
    finally:
        for s in sockets:
            s.close()


def test_probe_counts_tunnel_streams_and_unreadable_processes(monkeypatch):
    with closing(socket.socket()) as idle:
        idle.bind(("127.0.0.1", 0))
        port = idle.getsockname()[1]
        assert rx.probe(os.getpid(), port) == rx.EXCLUSIVE
        with rx.tunnel_stream(port):
            assert rx.probe(os.getpid(), port) == rx.EXTERNAL
        assert rx.probe(os.getpid(), port) == rx.EXCLUSIVE

    def denied(_pid):
        raise psutil.AccessDenied(_pid)

    monkeypatch.setattr(rx, "_tree", denied)
    assert rx.probe(os.getpid(), port) == rx.UNKNOWN


@pytest.mark.parametrize(
    ("initial", "probes", "final", "publishes"),
    [
        ("", [rx.EXCLUSIVE, rx.EXCLUSIVE], rx.EXCLUSIVE, 1),
        ("", [rx.EXCLUSIVE, rx.EXTERNAL], rx.EXTERNAL, 2),
        (rx.EXTERNAL, [rx.EXCLUSIVE], rx.EXTERNAL, 0),
    ],
)
def test_watch_publishes_only_status_changes(monkeypatch, initial, probes, final, publishes):
    results = iter(probes)
    monkeypatch.setattr(rx, "probe", lambda _pid, _port: next(results, rx.EXCLUSIVE))
    monkeypatch.setattr(rx, "POLL_INTERVAL", 0.01)

    async def scenario():
        record = {"exclusivity": initial}
        published = []

        async def publish():
            published.append(record["exclusivity"])

        stop = asyncio.Event()
        task = rx.start_watch(record, {"url": "http://127.0.0.1:1", "server_pid": 1}, stop, publish)
        await asyncio.sleep(0.05)
        stop.set()
        await task
        assert record["exclusivity"] == final
        assert len(published) == publishes

    asyncio.run(scenario())


def test_watch_flags_a_tunnel_stream_that_closed_between_probes(monkeypatch):
    monkeypatch.setattr(rx, "probe", lambda _pid, _port: rx.EXCLUSIVE)
    monkeypatch.setattr(rx, "POLL_INTERVAL", 60)

    async def scenario():
        record = {"exclusivity": ""}

        async def publish():
            pass

        stop = asyncio.Event()
        task = rx.start_watch(record, {"url": "http://127.0.0.1:1", "server_pid": 1}, stop, publish)
        await asyncio.sleep(0.02)
        assert record["exclusivity"] == rx.EXCLUSIVE
        with rx.tunnel_stream(1):
            pass
        stop.set()
        await task
        assert record["exclusivity"] == rx.EXTERNAL

    asyncio.run(scenario())


def test_watch_flags_a_tunnel_stream_open_when_it_starts(monkeypatch):
    monkeypatch.setattr(rx, "probe", lambda _pid, _port: rx.EXCLUSIVE)

    async def scenario():
        record = {"exclusivity": ""}

        async def publish():
            pass

        stop = asyncio.Event()
        with rx.tunnel_stream(2):
            task = rx.start_watch(record, {"url": "http://127.0.0.1:2", "server_pid": 1}, stop, publish)
            await asyncio.sleep(0)
        stop.set()
        await task
        assert record["exclusivity"] == rx.EXTERNAL

    asyncio.run(scenario())
