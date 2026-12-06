import asyncio
import json
import os
import sys
from dataclasses import replace
from types import SimpleNamespace

import psutil
import pytest

from inferyard.application.types import CommandResult
from inferyard.config.loader import load_config
from inferyard.contracts.validation import Document
from inferyard.node.job_runner import JobRunner
from inferyard.node.service_probe import _await_exit, terminate_tree
from inferyard.platforms.identity import process_start_ticks
from tests.factories import FakeSupervisor, write_json


def _unused_supervisor():
    return SimpleNamespace(endpoint=lambda _sid: (_ for _ in ()).throw(AssertionError("not used")))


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
        runner = JobRunner(tmp_path, _unused_supervisor(), executor=executor)
        record = await runner.start({"job_id": "job-1", "config": str(config_path)})
        await asyncio.sleep(0)
        assert record["status"] == "running"
        result = await runner.cancel("job-1", drain_timeout=1)
        assert result["status"] == "cancelled" and result["code"] == 130 and sealed.exists()
        marker = json.loads((tmp_path / "jobs" / "job-1" / "cancel.json").read_text())
        assert marker["reason"] == "user_cancelled" and runner.progress("job-1")["cancel_requested"] is True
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
        runner = JobRunner(tmp_path, _unused_supervisor(), executor=executor)
        record = await runner.start({"job_id": "job-2", "config": str(config_path)})
        await asyncio.sleep(0)
        result = await runner.cancel("job-2", drain_timeout=0.001)
        assert result["state"] == result["status"] == "cancelled"
        assert result["forced_termination_reason"] == "cooperative_drain_timeout"
        assert record["task_id"] == record["job_id"] and record["worker_pid"] is None and killed == []
        await runner.close()

    asyncio.run(scenario())


@pytest.mark.parametrize(
    ("url", "service_id", "message"),
    [("http://192.168.1.20:48857", None, "loopback"), ("http://127.0.0.1:49999", "service-1", "binding")],
)
def test_frozen_plan_requires_loopback_and_expected_service(
    tmp_path, config_path, monkeypatch, url, service_id, message
):
    loaded = load_config(str(config_path))
    config = loaded.config.to_dict()
    config["endpoint"].update(url=url, server_pid=999, process_start_ticks=888)
    frozen_loaded = replace(loaded, config=Document.parse("config", config))
    monkeypatch.setattr("inferyard.config.plan_inputs.read_frozen_plan", lambda _p: ({}, {"workload-1": frozen_loaded}))

    sup = FakeSupervisor()
    sup.services["service-1"] = {"service_id": "service-1", "status": "running", "port": 48857, "pid": 321, "start_ticks": 777}

    async def executor(_req):
        return 0, CommandResult("run", "finished")

    async def scenario():
        runner = JobRunner(tmp_path, sup, executor=executor)
        params = {"config": str(config_path), "frozen_plan": "plan.json", **({"service_id": service_id} if service_id else {})}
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
        runner = JobRunner(tmp_path, _unused_supervisor(), executor=executor)
        with pytest.raises((OSError, ValueError)):
            await runner.start_request(
                {"action": "start", "config_paths": [str(config_path), str(tmp_path / "missing.toml")]}
            )
        assert runner.list() == [] and started == [] and list((tmp_path / "jobs").iterdir()) == []
        await runner.close()

    asyncio.run(scenario())


def test_restarted_runner_reconciles_interrupted_running_job(tmp_path):
    write_json(tmp_path / "jobs" / "orphan-run" / "job.json", {"job_id": "orphan-run", "status": "running", "state": "running"})
    loaded = JobRunner(tmp_path, _unused_supervisor()).progress("orphan-run")
    assert loaded["state"] == loaded["status"] == "failed" and loaded["error"]["code"] == "agent_restarted"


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
@pytest.mark.parametrize(
    ("code", "wait_ready", "graceful_timeout", "want_reason", "want_rc"),
    [
        ("import time; time.sleep(60)", False, 5, None, -15),
        (
            "import signal, sys, time; signal.signal(signal.SIGTERM, signal.SIG_IGN); "
            "print('ready', flush=True); time.sleep(60)",
            True, 0.3, "graceful_stop_timeout", -9,
        ),
    ],
    ids=["sigterm-clean", "sigkill-escalation"],
)
def test_terminate_tree_leaves_asyncio_child_exit_status_readable(
    code, wait_ready, graceful_timeout, want_reason, want_rc
):
    """A background terminate_tree must not reap the service process before asyncio does."""

    async def scenario():
        proc = await asyncio.create_subprocess_exec(
            sys.executable, "-c", code,
            stdin=asyncio.subprocess.DEVNULL,
            stdout=asyncio.subprocess.PIPE if wait_ready else asyncio.subprocess.DEVNULL,
            stderr=asyncio.subprocess.DEVNULL,
        )
        if wait_ready:
            await proc.stdout.readline()
        ticks = process_start_ticks(proc.pid)
        reason = await asyncio.to_thread(terminate_tree, proc.pid, ticks, graceful_timeout=graceful_timeout)
        assert reason == want_reason
        assert await asyncio.wait_for(proc.wait(), timeout=10) == want_rc

    asyncio.run(scenario())
