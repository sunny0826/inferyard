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


def test_closed_concurrency_emit_error_stops_siblings_and_propagates():
    started_cases: list[str] = []
    wait_idle_calls = 0

    class SlowAdapter:
        async def slots(self):
            return [
                {"id": 0, "is_processing": False},
                {"id": 1, "is_processing": False},
            ]

        async def infer(self, case_id, slot):
            started_cases.append(case_id)
            await asyncio.sleep(5.0)
            return {
                "state": "completed",
                "protocol_complete": True,
                "quality_pass": True,
                "error": None,
            }

        async def wait_idle(self, slot, timeout):
            nonlocal wait_idle_calls
            wait_idle_calls += 1
            return True

    def failing_emit(kind, row):
        if kind == "request_started" and row["slot_id"] == 0:
            raise OSError("disk full")

    spec = {
        "schema_version": 3,
        "definition": "closed_concurrency.v1",
        "concurrency": 2,
        "server_slots": 2,
        "case_ids": ["c1", "c2", "c3", "c4"],
        "timeout_seconds": 5.0,
        "drain_timeout_seconds": 1.0,
        "max_wall_seconds": 5.0,
        "latency_limit_ms": 1000.0,
        "require_quality": False,
        "max_dispatch_delay_ns": 1_000_000_000,
        "max_client_cpu_fraction": 0.5,
    }
    with pytest.raises(OSError, match="disk full"):
        asyncio.run(run_closed(spec, SlowAdapter(), failing_emit))
    # Sibling slot must be signalled to stop promptly without pulling remaining cases.
    assert len(started_cases) <= 1
    assert wait_idle_calls == len(started_cases)


@pytest.mark.parametrize(
    ("family", "want_dirty", "want_drain"),
    [
        ("vllm", True, False),
        ("llama-cpp", False, True),
    ],
)
def test_live_complete_cleanup_reuses_clean_observed_rules(
    monkeypatch, tmp_path: Path, family: str, want_dirty: bool, want_drain: bool
):
    from types import SimpleNamespace

    from inferyard.extensions import complete_control_workflow as ccw

    class FakeLock:
        def __init__(self):
            self.state = {"dirty": False}
            self.local_service = None

        def __enter__(self):
            return self

        def __exit__(self, *args):
            return False

        def write(self, state):
            self.state = dict(state)

        def clean(self):
            self.state = {"dirty": False}

    class FakeGuard:
        def __init__(self, *_args, **_kwargs):
            self.process = SimpleNamespace(exitcode=0, is_alive=lambda: False)
            self.unsafe = SimpleNamespace(is_set=lambda: False)

        def start(self):
            return self

        def stopped(self):
            return False

        def close(self):
            pass

        def evidence(self):
            return {"ok": True}

    class FakeLocalAdapter:
        observation_mode = "native"
        local_profile = True

        def __init__(self, _url, *, secret=None):
            self.capability_evidence = None
            self.queue_ready = False
            self.native_uncertain = False
            self.last_state = None

        async def discover(self, _config):
            self.capability_evidence = {"family": family}
            return self.capability_evidence

        async def wait_ready(self, _seconds=5):
            self.queue_ready = True
            return True

        async def close(self):
            pass

    fake_lock = FakeLock()

    async def failing_execute(_spec, _trial_plan, _loaded, _store, lock, _guard, **_kwargs):
        lock.write(
            {
                "dirty": True,
                "dirty_token": "tok-1",
                "run_id": "run-1",
                "server_pid": 4321,
                "process_start_ticks": 99,
            }
        )
        raise RuntimeError("child trial aborted mid-prefill")

    monkeypatch.setattr(ccw, "HostLock", lambda: fake_lock)
    monkeypatch.setattr(ccw, "IndependentGuard", FakeGuard)
    monkeypatch.setattr(ccw, "static_preflight", lambda _cfg: ({"host": "test"}, {}))
    monkeypatch.setattr(ccw, "read_trial_plan", lambda *_args: {"trial": "plan"})
    monkeypatch.setattr(ccw, "adapter_factory", lambda _name: FakeLocalAdapter)
    monkeypatch.setattr(ccw, "execute_complete", failing_execute)

    config_dict = {
        "endpoint": {
            "url": "http://127.0.0.1:8080",
            "server_pid": 4321,
            "process_start_ticks": 99,
        },
        "engine": {"adapter": "local-engine", "family": family},
    }
    loaded = SimpleNamespace(
        config=SimpleNamespace(to_dict=lambda: config_dict),
        bundle=SimpleNamespace(to_dict=lambda: {"bundle_id": "b1"}),
    )
    out = tmp_path / f"ext-{family}"
    with pytest.raises(RuntimeError, match="child trial aborted mid-prefill"):
        asyncio.run(ccw.live_complete({"spec": {}}, loaded, out, source_identity="src-sha"))

    stop_files = list(out.glob("*/stop.json"))
    assert len(stop_files) == 1
    stop_doc = json.loads(stop_files[0].read_text(encoding="utf-8"))
    assert stop_doc["drain_confirmed"] is want_drain
    assert bool(fake_lock.state.get("dirty")) is want_dirty
