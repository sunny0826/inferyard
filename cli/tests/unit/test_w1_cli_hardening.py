"""Wave 1 CLI hardening tests: process lifecycle, RPC guards, MCP, framing, and daemon."""

from __future__ import annotations

import asyncio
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
from inferyard.node.job_runner import JobRunner
from inferyard.node.rpc import NodeRPC, RPCError
from tests.factories import FakeJobs, FakeSupervisor, write_json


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


def test_workspace_clean_target_enforces_active_jobs_and_service_in_use(tmp_path: Path) -> None:
    state = tmp_path / "state"
    eng_dir = state / "workspace" / "engines" / "llama-cpp-v1"
    eng_dir.mkdir(parents=True)
    exe = eng_dir / "llama-server"
    exe.write_text("#!/bin/sh\n", encoding="utf-8")
    write_json(eng_dir / "engine-prepare.json", {"engine": str(exe)})

    rpc_busy = NodeRPC(state, FakeSupervisor(), FakeJobs(active=True))
    with pytest.raises(RPCError) as err:
        asyncio.run(rpc_busy.call("workspace.clean", {"target": str(eng_dir)}))
    assert err.value.code == "run_active" and eng_dir.is_dir()

    sup = FakeSupervisor()
    sup.services["svc-1"] = {"service_id": "svc-1", "status": "running", "engine_path": str(exe)}
    rpc_in_use = NodeRPC(state, sup, FakeJobs(active=False))
    for target in (eng_dir, exe):
        with pytest.raises(RPCError) as err2:
            asyncio.run(rpc_in_use.call("workspace.clean", {"target": str(target)}))
        assert err2.value.code == "service_active" and exe.is_file()


def test_job_runner_register_cleanup_force_cancel_and_shielded_temp_stop(
    tmp_path: Path, capsys: pytest.CaptureFixture[str]
) -> None:
    async def scenario() -> None:
        dir_existed_during_cancel: list[bool] = []

        async def failing_sink(_name: str, _payload: dict) -> None:
            raise RuntimeError("sink_down")

        runner = JobRunner(tmp_path / "s1", FakeSupervisor(), event_sink=failing_sink)
        job_dir = runner.root / "job-reg"
        job_dir.mkdir()

        async def body() -> None:
            try:
                await asyncio.sleep(60)
            except asyncio.CancelledError:
                dir_existed_during_cancel.append(job_dir.exists())
                raise

        with pytest.raises(RuntimeError, match="sink_down"):
            await runner._register_task(
                "job-reg", {"job_id": "job-reg", "state": "starting"}, body, cleanup_dir=job_dir
            )
        assert "job-reg" not in runner.tasks and "job-reg" not in runner.jobs and not job_dir.exists()
        assert (not dir_existed_during_cancel) or dir_existed_during_cancel == [True]

        cleanup_done = asyncio.Event()

        async def slow_cleanup_exec(_req):
            try:
                await asyncio.sleep(60)
            except asyncio.CancelledError:
                await asyncio.sleep(0.02)
                cleanup_done.set()
                raise

        runner2 = JobRunner(tmp_path / "s2", FakeSupervisor(), executor=slow_cleanup_exec)
        runner2.jobs["j-force"] = {
            "job_id": "j-force", "task_id": "j-force", "state": "running", "status": "running",
            "forced_termination_reason": None,
        }
        (runner2.root / "j-force").mkdir()
        runner2.tasks["j-force"] = asyncio.create_task(
            runner2._execute(SimpleNamespace(), runner2.jobs["j-force"])  # type: ignore[arg-type]
        )
        await asyncio.sleep(0)
        res = await runner2.cancel("j-force", force=True, drain_timeout=2.0)
        assert cleanup_done.is_set()
        assert res["state"] == "cancelled" and res["forced_termination_reason"] == "forced_cancel"
        await runner2.close()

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


def test_download_manager_framing_ignores_noise_and_handles_large_lines(
    tmp_path: Path, monkeypatch
) -> None:
    worker_code = """
import json, sys
from inferyard.node.download_manager import _WORKER_FRAME_PREFIX
_ = json.load(sys.stdin)
print('{"event":"transfer.progress","stage":"downloading","downloaded_bytes":999}', flush=True)
print(_WORKER_FRAME_PREFIX + '{not-valid-json', flush=True)
print(_WORKER_FRAME_PREFIX + '["not-a-dict"]', flush=True)
print(_WORKER_FRAME_PREFIX + json.dumps({"event":"transfer.progress","stage":"downloading","downloaded_bytes":4,"total_bytes":8,"detail":"d" * (80 * 1024)}), flush=True)
print(_WORKER_FRAME_PREFIX + json.dumps({"result":{"bytes":8}}), flush=True)
"""
    monkeypatch.setattr(download_manager, "_WORKER", worker_code)

    async def scenario() -> None:
        state_dir = tmp_path / "state"
        state_dir.mkdir()
        mgr = download_manager.NodeDownloadManager(state_dir, tmp_path / "ws")
        try:
            started = mgr.start({
                "kind": "model", "title": "T", "source": "huggingface",
                "source_url": f"https://huggingface.co/o/r/resolve/{'a' * 40}/m.gguf",
            })
            dl = mgr.downloads[started["task_id"]]
            assert dl.runner is not None
            await asyncio.wait_for(dl.runner, 10)
            assert dl.record["state"] == "done", dl.record["error"]
            assert dl.record["downloaded_bytes"] == 8
        finally:
            await mgr.close()

    asyncio.run(scenario())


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


def test_job_runner_start_and_batch_rollback_on_initial_save_failure(
    tmp_path: Path, config_path: Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    """Initial _save failure must roll back in-memory state, allow same-ID retry, and free unlaunched batch dirs."""
    from inferyard.application.types import CommandResult

    async def _noop_executor(_req):
        return 0, CommandResult("run", "completed", evidence_dir=str(tmp_path / "ev"), run_id="r-1")

    runner = JobRunner(tmp_path / "state", tmp_path / "ws", executor=_noop_executor)
    real_save = runner._save
    fail_once = {"armed": True}

    def flaky_save(record: dict) -> None:
        if fail_once["armed"] and record["job_id"] == "job-retry-1":
            fail_once["armed"] = False
            raise OSError("ENOSPC")
        real_save(record)

    monkeypatch.setattr(runner, "_save", flaky_save)

    async def _run() -> None:
        with pytest.raises(OSError, match="ENOSPC"):
            await runner.start({"job_id": "job-retry-1", "config": str(config_path)})
        assert "job-retry-1" not in runner.jobs
        assert not runner.has_active_jobs()
        assert not (runner.root / "job-retry-1").exists()

        # Retrying with the same job_id succeeds cleanly and reaches done.
        rec = await runner.start({"job_id": "job-retry-1", "config": str(config_path)})
        assert rec["job_id"] == "job-retry-1"
        await runner.tasks["job-retry-1"]
        assert runner.jobs["job-retry-1"]["state"] == "done"

        # Batch mid-flight failure removes failed dir and unlaunched trailing dirs.
        def fail_second(record: dict) -> None:
            if record["job_id"] == "batch-2":
                raise OSError("disk full")
            real_save(record)

        monkeypatch.setattr(runner, "_save", fail_second)
        with pytest.raises(OSError, match="disk full"):
            await runner._start_many([
                {"job_id": "batch-1", "config": str(config_path)},
                {"job_id": "batch-2", "config": str(config_path)},
                {"job_id": "batch-3", "config": str(config_path)},
            ])
        await runner.tasks["batch-1"]
        assert runner.jobs["batch-1"]["state"] == "done"
        assert "batch-2" not in runner.jobs and "batch-3" not in runner.jobs
        assert not (runner.root / "batch-2").exists()
        assert not (runner.root / "batch-3").exists()
        assert not runner.has_active_jobs()

    asyncio.run(_run())
