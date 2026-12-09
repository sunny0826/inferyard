import asyncio
import os
import sys
from dataclasses import replace

import psutil
import pytest

from inferyard.config.loader import load_config
from inferyard.contracts.validation import Document
from inferyard.node._job_snapshot import _validate_frozen_plan
from inferyard.node.rpc_job_worker import handle_job_prepare
from inferyard.node.service_probe import _await_exit, terminate_tree
from inferyard.platforms.identity import process_start_ticks
from tests.factories import write_json


@pytest.mark.parametrize(
    ("url", "expected", "message"),
    [
        ("http://192.168.1.20:48857", None, "loopback"),
        (
            "http://127.0.0.1:49999",
            {"url": "http://127.0.0.1:48857", "server_pid": 321},
            "binding",
        ),
    ],
)
def test_frozen_plan_requires_loopback_and_expected_service(
    tmp_path, config_path, monkeypatch, url, expected, message
):
    loaded = load_config(str(config_path))
    config = loaded.config.to_dict()
    config["endpoint"].update(url=url, server_pid=999, process_start_ticks=888)
    frozen_loaded = replace(loaded, config=Document.parse("config", config))
    monkeypatch.setattr(
        "inferyard.config.plan_inputs.read_frozen_plan",
        lambda _p: ({}, {"workload-1": frozen_loaded}),
    )

    with pytest.raises(ValueError, match=message):
        _validate_frozen_plan(tmp_path / "plan.json", expected)


def test_multi_config_validation_failure_allocates_zero_jobs(tmp_path, config_path):
    state_dir = tmp_path / "state"
    with pytest.raises((OSError, ValueError)):
        handle_job_prepare(
            {
                "state_dir": str(state_dir),
                "params": {
                    "action": "start",
                    "config_paths": [str(config_path), str(tmp_path / "missing.toml")],
                },
            }
        )
    assert list((state_dir / "jobs").iterdir()) == []


def test_job_prepare_rejects_mismatched_service_binding_and_cleans_dir(tmp_path, config_path, monkeypatch):
    state_dir = tmp_path / "state"
    write_json(
        state_dir / "services" / "service-1" / "receipt.json",
        {
            "service_id": "service-1",
            "status": "running",
            "port": 48857,
            "pid": os.getpid(),
            "start_ticks": process_start_ticks(os.getpid()),
        },
    )
    loaded = load_config(str(config_path))
    config = loaded.config.to_dict()
    config["endpoint"].update(url="http://127.0.0.1:49999", server_pid=999, process_start_ticks=888)
    frozen_loaded = replace(loaded, config=Document.parse("config", config))
    monkeypatch.setattr(
        "inferyard.config.plan_inputs.read_frozen_plan",
        lambda _p: ({}, {"workload-1": frozen_loaded}),
    )
    with pytest.raises(ValueError, match="binding"):
        handle_job_prepare(
            {
                "state_dir": str(state_dir),
                "params": {
                    "config": str(config_path),
                    "frozen_plan": "plan.json",
                    "service_id": "service-1",
                },
            }
        )
    assert list((state_dir / "jobs").iterdir()) == []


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
            True,
            0.3,
            "graceful_stop_timeout",
            -9,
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
            sys.executable,
            "-c",
            code,
            stdin=asyncio.subprocess.DEVNULL,
            stdout=asyncio.subprocess.PIPE if wait_ready else asyncio.subprocess.DEVNULL,
            stderr=asyncio.subprocess.DEVNULL,
        )
        if wait_ready:
            await proc.stdout.readline()
        ticks = process_start_ticks(proc.pid)
        reason = await asyncio.to_thread(
            terminate_tree, proc.pid, ticks, graceful_timeout=graceful_timeout
        )
        assert reason == want_reason
        assert await asyncio.wait_for(proc.wait(), timeout=10) == want_rc

    asyncio.run(scenario())
