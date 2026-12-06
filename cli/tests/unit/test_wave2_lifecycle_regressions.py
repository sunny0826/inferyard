"""Wave 2 lifecycle, signal, daemon, matrix, and closed-concurrency regression tests."""

from __future__ import annotations

import asyncio
import json
import os
import signal
from pathlib import Path
from types import SimpleNamespace

import pytest

from inferyard.cli._daemon_client import should_use_daemon
from inferyard.cli.arguments import parser as build_parser
from inferyard.cli.request import build_request
from inferyard.contracts import node_protocol as protocol
from inferyard.extensions import complete_control_workflow as ccw
from inferyard.extensions.closed_concurrency import run_closed
from inferyard.matrix import preflight as matrix_preflight
from inferyard.node import agent as agent_mod
from inferyard.runtime.signals import install_termination_handler
from tests.factories import write_json


def _closed_spec(**overrides) -> dict:
    return {
        "schema_version": 3, "definition": "closed_concurrency.v1",
        "concurrency": 1, "server_slots": 1, "case_ids": ["c1", "c2"],
        "timeout_seconds": 1.0, "drain_timeout_seconds": 1.0, "max_wall_seconds": 0.03,
        "latency_limit_ms": 1000.0, "require_quality": False,
        "max_dispatch_delay_ns": 1_000_000_000, "max_client_cpu_fraction": 0.5,
        **overrides,
    }


def test_resume_cli_matrix_daemon_bypass_and_dirty_preflight(monkeypatch, tmp_path: Path):
    argv = ["resume", "--from-run", str(tmp_path / "run-1"), "--workload", "side-a", "--endpoint-url", "http://127.0.0.1:8080", "--server-pid", "1234", "--handoff-note", "restarted"]
    req = build_request(build_parser(argv).parse_args(argv))
    assert (req.command, req.workload_id, req.server_pid) == ("resume", "side-a", 1234)

    monkeypatch.delenv("INFERYARD_NO_DAEMON", raising=False)
    monkeypatch.setenv("INFERYARD_USE_DAEMON", "1")
    assert should_use_daemon(["matrix", "run", "--plan", "p.json", "--out", "o"]) is False

    state_file = write_json(tmp_path / "host.state.json", {"dirty": True, "dirty_token": "tok-1"})
    state_file.chmod(0o600)
    monkeypatch.setattr("inferyard.runtime.lock.STATE_PATH", state_file)
    monkeypatch.setattr("inferyard.node.dirty_recovery.recovery_fields", lambda _ep: {"recovery_confirm": "tok-1", "recovery_note": "dead"})
    assert matrix_preflight._host_dirty() is False
    monkeypatch.setattr("inferyard.node.dirty_recovery.recovery_fields", lambda _ep: {})
    assert matrix_preflight._host_dirty() is True


@pytest.mark.skipif(os.name == "nt", reason="POSIX loop.add_signal_handler SIGTERM nesting test")
def test_nested_install_termination_handler_preserves_outer_sigterm_handler():
    async def scenario():
        outer_restore = install_termination_handler()
        try:
            inner_restore = install_termination_handler()
            inner_restore()
            assert signal.SIGTERM in getattr(asyncio.get_running_loop(), "_signal_handlers", {})
        finally:
            outer_restore()

    asyncio.run(scenario())


def test_closed_concurrency_wall_budget_and_emit_error():
    wait_idle_completed, events = 0, []

    class FakeAdapter:
        def __init__(self, n_slots=1, delay=0.01, idle_delay=0.06):
            self.n_slots, self.delay, self.idle_delay = n_slots, delay, idle_delay
            self.started_cases, self.wait_idle_calls = [], 0

        async def slots(self):
            return [{"id": i, "is_processing": False} for i in range(self.n_slots)]

        async def infer(self, case_id, _slot):
            self.started_cases.append(case_id)
            await asyncio.sleep(self.delay)
            return {"state": "completed", "protocol_complete": True, "quality_pass": True, "error": None}

        async def wait_idle(self, _slot, _timeout):
            nonlocal wait_idle_completed
            if self.idle_delay:
                await asyncio.sleep(self.idle_delay)
            wait_idle_completed += 1
            self.wait_idle_calls += 1
            return True

    rows = asyncio.run(run_closed(_closed_spec(), FakeAdapter(), lambda k, r: events.append((k, r["state"]))))
    assert wait_idle_completed == 1 and rows[0]["state"] == "completed" and rows[0]["idle_confirmed"] is True
    assert rows[1]["state"] == "not_executed" and ("request_finished", "completed") in events

    slow = FakeAdapter(n_slots=2, delay=5.0, idle_delay=0.0)

    def failing_emit(kind, row):
        if kind == "request_started" and row["slot_id"] == 0:
            raise OSError("disk full")

    with pytest.raises(OSError, match="disk full"):
        asyncio.run(run_closed(_closed_spec(concurrency=2, server_slots=2, case_ids=["c1", "c2", "c3", "c4"], timeout_seconds=5.0, max_wall_seconds=5.0), slow, failing_emit))
    assert len(slow.started_cases) <= 1 and slow.wait_idle_calls == len(slow.started_cases)


def test_node_agent_handshake_flushes_hello_and_pending_events_before_publishing_writer(
    monkeypatch, tmp_path: Path
):
    state_dir = tmp_path / "state"
    state_dir.mkdir()
    monkeypatch.setattr(agent_mod, "load_config", lambda _d: {"node_id": "node-1", "hub_addrs": ["127.0.0.1:48860"]})
    monkeypatch.setattr(agent_mod, "load_workspaces", lambda _d: [tmp_path / "ws"])
    monkeypatch.setattr(agent_mod, "control_context", lambda _d: None)
    monkeypatch.setattr(agent_mod, "node_hello", lambda _c, _d: {"node_id": "node-1"})

    written: list[bytes] = []
    node_agent = agent_mod.NodeAgent(state_dir)

    class FakeWriter:
        drains = 0

        def write(self, data: bytes):
            written.append(data)

        async def drain(self):
            self.drains += 1
            if self.drains == 1:
                await node_agent.queue_event("job.progress", {"seq": 2})

        def close(self):
            pass

        async def wait_closed(self):
            pass

    class FakeReader:
        async def readline(self):
            return b""

    async def fake_open(*_a, **_kw):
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


@pytest.mark.parametrize(("family", "want_dirty", "want_drain"), [("vllm", True, False), ("llama-cpp", False, True)])
def test_live_complete_cleanup_reuses_clean_observed_rules(
    monkeypatch, tmp_path: Path, family: str, want_dirty: bool, want_drain: bool
):
    class FakeLock:
        state, local_service = {"dirty": False}, None
        __enter__ = lambda self: self
        __exit__ = lambda self, *a: False
        write = lambda self, s: setattr(self, "state", dict(s))
        clean = lambda self: setattr(self, "state", {"dirty": False})

    class FakeGuard:
        def __init__(self, *_a, **_kw):
            self.process = SimpleNamespace(exitcode=0, is_alive=lambda: False)
            self.unsafe = SimpleNamespace(is_set=lambda: False)

        start = lambda self: self
        stopped = lambda self: False
        close = lambda self: None
        evidence = lambda self: {"ok": True}

    class FakeLocalAdapter:
        observation_mode, local_profile = "native", True

        def __init__(self, _url, *, secret=None):
            self.capability_evidence = self.last_state = None
            self.queue_ready = self.native_uncertain = False

        async def discover(self, _cfg):
            self.capability_evidence = {"family": family}
            return self.capability_evidence

        async def wait_ready(self, _seconds=5):
            self.queue_ready = True
            return True

        async def close(self):
            pass

    fake_lock = FakeLock()

    async def failing_execute(_spec, _trial_plan, _loaded, _store, lock, _guard, **_kw):
        lock.write({"dirty": True, "dirty_token": "tok-1", "run_id": "run-1", "server_pid": 4321, "process_start_ticks": 99})
        raise RuntimeError("child trial aborted mid-prefill")

    for attr, val in (
        ("HostLock", lambda: fake_lock),
        ("IndependentGuard", FakeGuard),
        ("static_preflight", lambda _cfg: ({"host": "test"}, {})),
        ("read_trial_plan", lambda *_a: {"trial": "plan"}),
        ("adapter_factory", lambda _n: FakeLocalAdapter),
        ("execute_complete", failing_execute),
    ):
        monkeypatch.setattr(ccw, attr, val)

    config_dict = {
        "endpoint": {"url": "http://127.0.0.1:8080", "server_pid": 4321, "process_start_ticks": 99},
        "engine": {"adapter": "local-engine", "family": family},
    }
    loaded = SimpleNamespace(config=SimpleNamespace(to_dict=lambda: config_dict), bundle=SimpleNamespace(to_dict=lambda: {"bundle_id": "b1"}))
    out = tmp_path / f"ext-{family}"
    with pytest.raises(RuntimeError, match="child trial aborted mid-prefill"):
        asyncio.run(ccw.live_complete({"spec": {}}, loaded, out, source_identity="src-sha"))

    stop_files = list(out.glob("*/stop.json"))
    assert len(stop_files) == 1
    assert json.loads(stop_files[0].read_text(encoding="utf-8"))["drain_confirmed"] is want_drain
    assert bool(fake_lock.state.get("dirty")) is want_dirty
