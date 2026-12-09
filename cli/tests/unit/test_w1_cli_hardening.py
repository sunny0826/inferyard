"""Wave 1 CLI hardening tests: process lifecycle, MCP, download framing, and daemon."""

from __future__ import annotations

import asyncio
import io
import json
import os
import socket
import subprocess
import sys
import threading
import time
import uuid
from pathlib import Path
from types import SimpleNamespace

import pytest

from inferyard.cli import _daemon_client, worker_server
from inferyard.errors import EvidenceError
from inferyard.extensions import workflow
from inferyard.mcp import tools as mcp_tools
from inferyard.node import download_manager
from inferyard.node._common import stop_temp_service


def test_independent_guard_always_spawns_and_escalates_to_kill(tmp_path: Path, monkeypatch) -> None:
    contexts: list[str] = []

    class FakeProc:
        pid = 99999
        killed = False
        terminated = False
        joins: list[float] = []

        def is_alive(self) -> bool:
            return not self.killed

        def terminate(self) -> None:
            self.terminated = True

        def kill(self) -> None:
            self.killed = True

        def join(self, timeout: float | None = None) -> None:
            self.joins.append(timeout or 0.0)

    fake_proc = FakeProc()

    class FakeCtx:
        def Event(self):
            return SimpleNamespace(set=lambda: None, is_set=lambda: False)

        def Process(self, **_kw):
            return fake_proc

    monkeypatch.setattr(workflow.mp, "get_context", lambda m: (contexts.append(m), FakeCtx())[1])
    monkeypatch.setattr(workflow, "read_boot_id", lambda: "boot-1")
    guard = workflow.IndependentGuard(tmp_path / "g.jsonl", {})
    assert contexts == ["spawn"]
    with pytest.raises(EvidenceError, match="independent_guard_did_not_stop_cleanly"):
        guard.close()
    assert fake_proc.terminated and fake_proc.killed and fake_proc.joins == [5, 5, 2]


def test_shielded_temp_service_stop_records_error(
    capsys: pytest.CaptureFixture[str],
) -> None:
    async def scenario() -> None:
        stop_started, allow_stop_finish = asyncio.Event(), asyncio.Event()

        class ShieldSup:
            services = {"s1": {"status": "running"}}

            async def stop(self, _sid: str) -> None:
                stop_started.set()
                await allow_stop_finish.wait()
                raise RuntimeError("service_stop_timeout")

        rec: dict = {}
        stopper = asyncio.create_task(stop_temp_service(ShieldSup(), "s1", record=rec))
        await asyncio.wait_for(stop_started.wait(), 5)
        stopper.cancel()
        await asyncio.sleep(0)
        assert not stopper.done()
        allow_stop_finish.set()
        err = await asyncio.wait_for(stopper, 5)
        assert err == "service_stop_timeout" and rec["temp_service_stop_error"] == "service_stop_timeout"

    asyncio.run(scenario())
    assert "service_stop_timeout" in capsys.readouterr().err


def test_mcp_reaps_children_tails_large_logs_and_guards_trials(tmp_path: Path, monkeypatch) -> None:
    mcp_tools._SPAWNED_CHILDREN.clear()
    child = SimpleNamespace(pid=1234, polls=0, returncode=None)
    child.poll = lambda: (setattr(child, "polls", child.polls + 1), child.returncode)[1]
    mcp_tools._SPAWNED_CHILDREN.append(child)
    out = tmp_path / "mx"
    out.mkdir()
    (out / "state.json").write_text(json.dumps({"trials": ["corrupt"]}), encoding="utf-8")
    monkeypatch.setattr(mcp_tools, "LOG_TAIL_BYTES", 256)
    done = json.dumps({"command": "matrix run", "status": "complete", "details": {}})
    noise = "\n".join(f"[matrix] tick {i:04d} " + "x" * 40 for i in range(30))
    (out / "matrix.log").write_text(f"[matrix] started token=t1 pid=1\n{noise}\n{done}\n", encoding="utf-8")
    status = mcp_tools._status({"out": str(out)})
    assert status["progress"] is None and status["outcome"] == "complete" and child.polls == 1
    assert len(mcp_tools._SPAWNED_CHILDREN) == 1

    child.returncode = 0
    (out / "matrix.log").write_text(f"[matrix] started token=t2 pid=2\n{noise}\n", encoding="utf-8")
    status2 = mcp_tools._status({"out": str(out)})
    assert status2["outcome"] == "stopped_without_result" and mcp_tools._SPAWNED_CHILDREN == []


def test_download_progress_writer_filters_noise_and_frames_large_lines() -> None:
    target = io.StringIO()
    writer = download_manager._FramedProgressWriter(target)
    large_payload = {
        "event": "transfer.progress",
        "stage": "downloading",
        "downloaded_bytes": 4,
        "total_bytes": 8,
        "detail": "d" * (80 * 1024),
    }
    writer.write("plain stderr log line\n")
    writer.write("{not-valid-json\n")
    writer.write('["not-a-dict"]\n')
    writer.write('{"event":"other"}\n')
    writer.write(json.dumps(large_payload) + "\r\n")
    writer.flush()

    lines = [line.rstrip("\r") for line in target.getvalue().split("\n") if line]
    assert len(lines) == 1
    assert lines[0].startswith(download_manager._WORKER_FRAME_PREFIX)
    parsed = json.loads(lines[0].removeprefix(download_manager._WORKER_FRAME_PREFIX))
    assert parsed == large_payload


@pytest.mark.skipif(os.name == "nt", reason="POSIX AF_UNIX daemon tests")
def test_daemon_makedirs_cold_start_single_spawn_and_cancel_thread_join(
    tmp_path: Path, monkeypatch
) -> None:
    nested = tmp_path / "a" / "b" / "daemon"
    monkeypatch.setenv("INFERYARD_DAEMON_DIR", str(nested))
    sock = _daemon_client._resolve_socket_path("0123456789abcdef")
    assert sock is not None and Path(sock).parent.is_dir()

    short_dir = Path(f"/tmp/iy-w1-{os.getuid()}-{uuid.uuid4().hex[:8]}")
    short_dir.mkdir(mode=0o700, exist_ok=True)
    sock_path = short_dir / "w-test.sock"
    spawned: list[subprocess.Popen] = []
    real_popen = subprocess.Popen

    def slow_daemon_popen(cmd, **kw):
        _ = cmd
        helper = (
            "import os, socket, time; fd = int(os.environ['INFERYARD_DAEMON_LOCK_FD']); "
            f"time.sleep(0.2); s = socket.socket(socket.AF_UNIX, socket.SOCK_STREAM); "
            f"s.bind({str(sock_path)!r}); s.listen(2); os.close(fd); time.sleep(0.2); s.close()"
        )
        proc = real_popen(
            [sys.executable, "-c", helper],
            **{k: v for k, v in kw.items() if k != "start_new_session"},
        )
        spawned.append(proc)
        return proc

    try:
        monkeypatch.setattr(subprocess, "Popen", slow_daemon_popen)
        _daemon_client._spawn_daemon_background(str(sock_path))
        _daemon_client._spawn_daemon_background(str(sock_path))
        assert len(spawned) == 1
        spawned[0].wait(timeout=5)
    finally:
        for p in spawned:
            if p.poll() is None:
                p.kill()
                p.wait(timeout=2)
        for p in short_dir.glob("*"):
            p.unlink(missing_ok=True)
        short_dir.rmdir()

    srv_dir = Path(f"/tmp/iy-srv-{os.getuid()}-{uuid.uuid4().hex[:8]}")
    srv_dir.mkdir(mode=0o700, exist_ok=True)
    srv_sock = srv_dir / "w-srv.sock"
    monkeypatch.setattr(worker_server, "_warmup_runtime", lambda: None)
    monkeypatch.setattr(worker_server.signal, "signal", lambda *_a: None)
    monkeypatch.setattr(
        worker_server, "_execute_one_request",
        lambda req, wf, *_a: wf({"id": req["id"], "type": "done", "exit_code": 0, "stdout": "ok", "stderr": ""}),
    )
    server_thread = threading.Thread(
        target=worker_server._serve_daemon_socket, args=(srv_sock, 1.5), daemon=True
    )
    server_thread.start()
    try:
        deadline = time.monotonic() + 5.0
        while not srv_sock.exists() and time.monotonic() < deadline:
            time.sleep(0.01)
        assert srv_sock.exists()
        with socket.socket(socket.AF_UNIX, socket.SOCK_STREAM) as cli:
            cli.settimeout(3.0)
            cli.connect(str(srv_sock))
            buf = bytearray()
            assert _daemon_client._readline_sock(cli, buf) is not None
            cli.sendall(b'{"id":1,"op":"exec","argv":["--version"]}\n')
            done_line = _daemon_client._readline_sock(cli, buf)
            assert done_line is not None and json.loads(done_line)["type"] == "done"
            wait_end = time.monotonic() + 2.0
            while any(t.name == "inferyard-daemon-cancel" for t in threading.enumerate()) and time.monotonic() < wait_end:
                time.sleep(0.01)
            assert not any(t.name == "inferyard-daemon-cancel" for t in threading.enumerate())
    finally:
        srv_sock.unlink(missing_ok=True)
        server_thread.join(timeout=3.0)
        for p in srv_dir.glob("*"):
            p.unlink(missing_ok=True)
        srv_dir.rmdir()
