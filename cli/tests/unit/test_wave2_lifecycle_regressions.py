"""Wave 2 lifecycle, signal, daemon, matrix, and closed-concurrency regression tests."""

from __future__ import annotations

import asyncio
import json
import os
import signal
from pathlib import Path

import pytest

from inferyard.cli._daemon_client import should_use_daemon
from inferyard.cli.arguments import parser as build_parser
from inferyard.cli.request import build_request
from inferyard.extensions.closed_concurrency import run_closed
from inferyard.matrix import preflight as matrix_preflight
from inferyard.runtime.signals import install_termination_handler


def test_resume_cli_accepts_workload_flag(tmp_path: Path):
    argv = [
        "resume",
        "--from-run",
        str(tmp_path / "run-1"),
        "--workload",
        "side-a",
        "--endpoint-url",
        "http://127.0.0.1:8080",
        "--server-pid",
        "1234",
        "--handoff-note",
        "restarted",
    ]
    ns = build_parser(argv).parse_args(argv)
    req = build_request(ns)
    assert req.command == "resume"
    assert req.workload_id == "side-a"
    assert req.server_pid == 1234


@pytest.mark.skipif(os.name == "nt", reason="POSIX loop.add_signal_handler SIGTERM nesting test")
def test_nested_install_termination_handler_preserves_outer_sigterm_handler():
    async def scenario():
        outer_restore = install_termination_handler()
        try:
            inner_restore = install_termination_handler()
            inner_restore()
            loop = asyncio.get_running_loop()
            handlers = getattr(loop, "_signal_handlers", {})
            assert signal.SIGTERM in handlers
        finally:
            outer_restore()

    asyncio.run(scenario())


def test_matrix_preflight_allows_recoverable_stale_dirty_host(monkeypatch, tmp_path: Path):
    state_file = tmp_path / "host.state.json"
    state_file.write_text(json.dumps({"dirty": True, "dirty_token": "tok-1"}), encoding="utf-8")
    state_file.chmod(0o600)
    monkeypatch.setattr("inferyard.runtime.lock.STATE_PATH", state_file)

    monkeypatch.setattr(
        "inferyard.node.dirty_recovery.recovery_fields",
        lambda _endpoint: {"recovery_confirm": "tok-1", "recovery_note": "dead"},
    )
    assert matrix_preflight._host_dirty() is False

    monkeypatch.setattr("inferyard.node.dirty_recovery.recovery_fields", lambda _endpoint: {})
    assert matrix_preflight._host_dirty() is True


def test_matrix_command_bypasses_warm_daemon(monkeypatch):
    monkeypatch.delenv("INFERYARD_NO_DAEMON", raising=False)
    monkeypatch.setenv("INFERYARD_USE_DAEMON", "1")
    assert should_use_daemon(["matrix", "run", "--plan", "p.json", "--out", "o"]) is False


def test_closed_concurrency_wall_budget_preserves_drain_and_finished_rows():
    wait_idle_completed = 0
    events: list[tuple[str, str]] = []

    class FakeAdapter:
        async def slots(self):
            return [{"id": 0, "is_processing": False}]

        async def infer(self, case_id, slot):
            await asyncio.sleep(0.01)
            return {
                "state": "completed",
                "protocol_complete": True,
                "quality_pass": True,
                "error": None,
            }

        async def wait_idle(self, slot, timeout):
            nonlocal wait_idle_completed
            await asyncio.sleep(0.06)
            wait_idle_completed += 1
            return True

    spec = {
        "schema_version": 3,
        "definition": "closed_concurrency.v1",
        "concurrency": 1,
        "server_slots": 1,
        "case_ids": ["c1", "c2"],
        "timeout_seconds": 1.0,
        "drain_timeout_seconds": 1.0,
        "max_wall_seconds": 0.03,
        "latency_limit_ms": 1000.0,
        "require_quality": False,
        "max_dispatch_delay_ns": 1_000_000_000,
        "max_client_cpu_fraction": 0.5,
    }
    rows = asyncio.run(
        run_closed(
            spec,
            FakeAdapter(),
            lambda kind, row: events.append((kind, row["state"])),
        )
    )
    assert wait_idle_completed == 1
    assert rows[0]["state"] == "completed"
    assert rows[0]["idle_confirmed"] is True
    assert rows[1]["state"] == "not_executed"
    assert ("request_finished", "completed") in events


def test_node_agent_handshake_flushes_hello_and_pending_events_before_publishing_writer(
    monkeypatch, tmp_path: Path
):
    from inferyard.contracts import node_protocol as protocol
    from inferyard.node import agent as agent_mod

    state_dir = tmp_path / "state"
    state_dir.mkdir()
    monkeypatch.setattr(
        agent_mod,
        "load_config",
        lambda _dir: {"node_id": "node-1", "hub_addrs": ["127.0.0.1:48860"]},
    )
    monkeypatch.setattr(agent_mod, "load_workspaces", lambda _dir: [tmp_path / "ws"])
    monkeypatch.setattr(agent_mod, "control_context", lambda _dir: None)
    monkeypatch.setattr(agent_mod, "node_hello", lambda _cfg, _dir: {"node_id": "node-1"})

    written: list[bytes] = []
    node_agent = agent_mod.NodeAgent(state_dir)

    class FakeWriter:
        def __init__(self):
            self.drains = 0

        def write(self, data: bytes):
            written.append(data)

        async def drain(self):
            self.drains += 1
            if self.drains == 1:
                # Concurrent background event arriving mid-handshake must queue behind hello.
                await node_agent.queue_event("job.progress", {"seq": 2})

        def close(self):
            pass

        async def wait_closed(self):
            pass

    class FakeReader:
        async def readline(self):
            return b""

    async def fake_open(*_args, **_kwargs):
        return FakeReader(), FakeWriter()

    monkeypatch.setattr(asyncio, "open_connection", fake_open)

    async def scenario():
        await node_agent.queue_event("job.progress", {"seq": 1})
        await node_agent.run_once("127.0.0.1:48860")

    asyncio.run(scenario())
    assert written[0] == protocol.HANDSHAKE_CONTROL_LINE.encode("ascii")
    frames = [json.loads(chunk.decode("utf-8")) for chunk in written[1:]]
    assert [f["event"] for f in frames] == [protocol.EVENT_HELLO, "job.progress", "job.progress"]
    assert [f["data"]["seq"] for f in frames[1:]] == [1, 2]
