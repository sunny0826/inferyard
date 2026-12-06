import asyncio
import json
import os
import sys
from dataclasses import replace

import psutil
import pytest

from inferyard.application.types import CommandResult
from inferyard.config.loader import load_config
from inferyard.contracts.validation import Document
from inferyard.node.job_runner import JobRunner
from inferyard.node.service_probe import _await_exit, terminate_tree
from inferyard.platforms.identity import process_start_ticks


class Supervisor:
    def endpoint(self, service_id):
        raise AssertionError("not used")


def test_cooperative_cancel_writes_marker_and_seals(tmp_path, config_path):
    sealed = tmp_path / "sealed.json"

    async def executor(request):
        assert request.config.config.to_dict()["output"]["root"].endswith("results")
        try:
            await asyncio.sleep(60)
        except asyncio.CancelledError:
            sealed.write_text('{"status":"sealed"}')
            return 130, CommandResult("run", "interrupted", evidence_dir=str(sealed.parent))
        raise AssertionError("unreachable")

    async def scenario():
        runner = JobRunner(tmp_path, Supervisor(), executor=executor)
        record = await runner.start({"job_id": "job-1", "config": str(config_path)})
        await asyncio.sleep(0)
        assert record["status"] == "running"
        result = await runner.cancel("job-1", drain_timeout=1)
        assert result["status"] == "cancelled"
        assert result["code"] == 130
        assert sealed.exists()
        marker = json.loads((tmp_path / "jobs" / "job-1" / "cancel.json").read_text())
        assert marker["reason"] == "user_cancelled"
        assert runner.progress("job-1")["cancel_requested"] is True
        await runner.close()

    asyncio.run(scenario())


def test_cancel_timeout_never_terminates_model_service(tmp_path, config_path, monkeypatch):
    killed = []

    async def executor(request):
        try:
            await asyncio.sleep(60)
        except asyncio.CancelledError:
            await asyncio.sleep(60)

    monkeypatch.setattr(
        "inferyard.node.job_runner.terminate_tree",
        lambda pid, ticks, graceful_timeout=0: killed.append((pid, ticks)) or "drain_timeout",
        raising=False,
    )

    async def scenario():
        runner = JobRunner(tmp_path, Supervisor(), executor=executor)
        record = await runner.start({"job_id": "job-2", "config": str(config_path)})
        await asyncio.sleep(0)
        result = await runner.cancel("job-2", drain_timeout=0.001)
        assert result["state"] == result["status"] == "cancelled"
        assert result["forced_termination_reason"] == "cooperative_drain_timeout"
        assert record["task_id"] == record["job_id"]
        assert record["worker_pid"] is None
        assert killed == []
        await runner.close()

    asyncio.run(scenario())


class BoundSupervisor:
    def endpoint(self, service_id):
        assert service_id == "service-1"
        return {
            "url": "http://127.0.0.1:48857",
            "server_pid": 321,
            "process_start_ticks": 777,
        }


@pytest.mark.parametrize(
    ("url", "service_id", "message"),
    [
        ("http://192.168.1.20:48857", None, "loopback"),
        ("http://127.0.0.1:49999", "service-1", "binding"),
    ],
)
def test_frozen_plan_requires_loopback_and_expected_service(
    tmp_path, config_path, monkeypatch, url, service_id, message
):
    loaded = load_config(str(config_path))
    config = loaded.config.to_dict()
    config["endpoint"].update(url=url, server_pid=999, process_start_ticks=888)
    frozen_loaded = replace(loaded, config=Document.parse("config", config))
    monkeypatch.setattr(
        "inferyard.config.plan_inputs.read_frozen_plan",
        lambda path: ({}, {"workload-1": frozen_loaded}),
    )

    async def executor(request):
        return 0, CommandResult("run", "finished")

    async def scenario():
        runner = JobRunner(tmp_path, BoundSupervisor(), executor=executor)
        params = {"config": str(config_path), "frozen_plan": "plan.json"}
        if service_id:
            params["service_id"] = service_id
        try:
            with pytest.raises(ValueError, match=message):
                await runner.start(params)
        finally:
            await runner.close()

    asyncio.run(scenario())


def test_multi_config_validation_failure_starts_zero_jobs(tmp_path, config_path):
    started = []

    async def executor(request):
        started.append(request)
        return 0, CommandResult("run", "finished")

    async def scenario():
        runner = JobRunner(tmp_path, Supervisor(), executor=executor)
        with pytest.raises((OSError, ValueError)):
            await runner.start_request(
                {"action": "start", "config_paths": [str(config_path), str(tmp_path / "missing.toml")]}
            )
        assert runner.list() == []
        assert started == []
        assert list((tmp_path / "jobs").iterdir()) == []
        await runner.close()

    asyncio.run(scenario())


def test_restarted_runner_reconciles_interrupted_running_job(tmp_path):
    job_dir = tmp_path / "jobs" / "orphan-run"
    job_dir.mkdir(parents=True)
    (job_dir / "job.json").write_text(
        json.dumps({"job_id": "orphan-run", "status": "running", "state": "running"}) + "\n",
        encoding="utf-8",
    )
    runner = JobRunner(tmp_path, Supervisor())
    loaded = runner.progress("orphan-run")
    assert loaded["state"] == loaded["status"] == "failed"
    assert loaded["error"]["code"] == "agent_restarted"


@pytest.mark.skipif(sys.platform == "win32", reason="POSIX child watcher reap ownership")
def test_await_exit_drops_child_reaped_between_running_and_status():
    class ReapedChild:
        def ppid(self):
            return os.getpid()

        def is_running(self):
            return True

        def status(self):
            raise psutil.NoSuchProcess(os.getpid())

    assert _await_exit([ReapedChild()], 1.0) == []


@pytest.mark.skipif(sys.platform == "win32", reason="POSIX child watcher reap ownership")
def test_terminate_tree_leaves_asyncio_child_exit_status_readable():
    """A background terminate_tree must not reap the service process before asyncio does."""

    async def scenario():
        proc = await asyncio.create_subprocess_exec(
            sys.executable,
            "-c",
            "import time; time.sleep(60)",
            stdin=asyncio.subprocess.DEVNULL,
            stdout=asyncio.subprocess.DEVNULL,
            stderr=asyncio.subprocess.DEVNULL,
        )
        ticks = process_start_ticks(proc.pid)
        reason = await asyncio.to_thread(terminate_tree, proc.pid, ticks, graceful_timeout=5)
        assert reason is None
        # 255 means another thread already reaped the child; asyncio must read the real signal.
        assert await asyncio.wait_for(proc.wait(), timeout=10) == -15

    asyncio.run(scenario())


@pytest.mark.skipif(sys.platform == "win32", reason="POSIX child watcher reap ownership")
def test_terminate_tree_escalates_to_sigkill_without_stealing_exit_status():
    async def scenario():
        proc = await asyncio.create_subprocess_exec(
            sys.executable,
            "-c",
            "import signal, sys, time\n"
            "signal.signal(signal.SIGTERM, signal.SIG_IGN)\n"
            "print('ready', flush=True)\n"
            "time.sleep(60)\n",
            stdin=asyncio.subprocess.DEVNULL,
            stdout=asyncio.subprocess.PIPE,
            stderr=asyncio.subprocess.DEVNULL,
        )
        await proc.stdout.readline()  # SIGTERM handler installed
        ticks = process_start_ticks(proc.pid)
        reason = await asyncio.to_thread(terminate_tree, proc.pid, ticks, graceful_timeout=0.3)
        assert reason == "graceful_stop_timeout"
        assert await asyncio.wait_for(proc.wait(), timeout=10) == -9

    asyncio.run(scenario())
