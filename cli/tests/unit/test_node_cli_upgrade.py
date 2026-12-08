import asyncio
import subprocess
import sys
import threading
from pathlib import Path

import pytest

from inferyard.application import dispatcher
from inferyard.application.types import CommandRequest
from inferyard.node import agent as agent_module
from inferyard.node import cli_upgrade
from inferyard.node.agent import NodeAgent
from inferyard.node.rpc import NodeRPC, RPCError
from tests.factories import FakeJobs, FakeSupervisor, write_executable

_UPG_REQ = {"id": "1", "method": "node.cli_upgrade", "params": {"version": "0.0.28"}}


def _runner(tool_dir: Path, calls: list, *, fail: str | None = None):
    def run(cmd, **kwargs):
        calls.append((cmd, kwargs["env"]))
        if cmd[1:3] == ["tool", "dir"]:
            return subprocess.CompletedProcess(cmd, 0, f"{tool_dir}\n", "")
        if fail is not None:
            raise subprocess.CalledProcessError(1, cmd, stderr=f"resolving\n{fail}\n")
        return subprocess.CompletedProcess(cmd, 0, "", "")

    return run


def _blocking_upgrade(monkeypatch, release: threading.Event, started: tuple[asyncio.AbstractEventLoop, asyncio.Event] | None = None):
    def upgrade(params, **_kwargs):
        if started is not None:
            loop, ev = started
            loop.call_soon_threadsafe(ev.set)
        release.wait(5)
        return {"state": "restarting", "version": params["version"]}

    monkeypatch.setattr(cli_upgrade, "upgrade_cli", upgrade)


def _patch_agent_hub(monkeypatch):
    monkeypatch.setattr("inferyard.node.agent.load_config", lambda _: {"hub_addrs": ["localhost:1"]})


def test_upgrade_installs_target_version_with_hub_proxy(tmp_path, monkeypatch):
    monkeypatch.setattr(sys, "prefix", str(tmp_path / "inferyard"))
    monkeypatch.setenv("CLICOLOR_FORCE", "1")
    monkeypatch.setenv("FORCE_COLOR", "1")
    calls = []
    result = cli_upgrade.upgrade_cli(
        {"version": "0.0.28", "proxy_origin": "http://127.0.0.1:7890"},
        runner=_runner(tmp_path, calls), uv_finder=lambda: "/usr/bin/uv",
    )
    assert result == {"state": "restarting", "version": "0.0.28"}
    install, env = calls[-1]
    assert install == ["/usr/bin/uv", "tool", "install", "--color", "never", "--python", "3.15", "--upgrade", "inferyard==0.0.28"]
    assert env["HTTPS_PROXY"] == env["HTTP_PROXY"] == "http://127.0.0.1:7890"
    assert env["NO_COLOR"] == "1" and "CLICOLOR_FORCE" not in env and "FORCE_COLOR" not in env


def test_upgrade_refuses_outside_uv_tool_env_and_prefers_joined_uv(tmp_path, monkeypatch):
    monkeypatch.setattr(sys, "prefix", str(tmp_path / "venv"))
    calls = []
    with pytest.raises(RPCError) as failure:
        cli_upgrade.upgrade_cli({"version": "0.0.28"}, runner=_runner(tmp_path, calls), uv_finder=lambda: "uv")
    assert failure.value.code == "cli_upgrade_unsupported"
    assert [cmd for cmd, _ in calls] == [["uv", "tool", "dir", "--color", "never"]]

    monkeypatch.setattr(sys, "prefix", str(tmp_path / "inferyard"))
    joined = write_executable(tmp_path / "bin" / "uv", "#!/bin/sh\n")
    calls2 = []
    cli_upgrade.upgrade_cli(
        {"version": "0.0.28"}, uv_path=str(joined), runner=_runner(tmp_path, calls2),
        uv_finder=lambda: pytest.fail("must use the joined uv"),
    )
    assert {cmd[0] for cmd, _ in calls2} == {str(joined)}


def test_upgrade_unsupported_reports_non_default_state_dir_and_omits_default(tmp_path, monkeypatch):
    monkeypatch.setattr(sys, "prefix", str(tmp_path / "venv"))
    calls = []
    custom_dir = tmp_path / "custom-node"
    with pytest.raises(RPCError) as custom_err:
        cli_upgrade.upgrade_cli(
            {"version": "0.0.28"},
            state_dir=custom_dir,
            runner=_runner(tmp_path, calls),
            uv_finder=lambda: "uv",
        )
    assert custom_err.value.code == "cli_upgrade_unsupported"
    assert custom_err.value.details == {
        "state_dir": str(custom_dir.resolve()),
        "default_state_dir": False,
    }

    # NodeRPC forwards its resolved state_dir to upgrade_cli.
    monkeypatch.setattr(cli_upgrade, "find_uv", lambda: "uv")
    monkeypatch.setattr(cli_upgrade.subprocess, "run", _runner(tmp_path, calls))
    rpc = NodeRPC(custom_dir, FakeSupervisor(), FakeJobs())
    with pytest.raises(RPCError) as rpc_err:
        asyncio.run(rpc.call("node.cli_upgrade", {"version": "0.0.28"}))
    assert rpc_err.value.code == "cli_upgrade_unsupported"
    assert rpc_err.value.details == {
        "state_dir": str(custom_dir.resolve()),
        "default_state_dir": False,
    }

    # Default ~/.inferyard/node explicitly flags default_state_dir=True so Hub distinguishes it from legacy CLIs.
    default_dir = (Path.home() / ".inferyard" / "node").resolve()
    with pytest.raises(RPCError) as default_err:
        cli_upgrade.upgrade_cli(
            {"version": "0.0.28"},
            state_dir=default_dir,
            runner=_runner(tmp_path, calls),
            uv_finder=lambda: "uv",
        )
    assert default_err.value.code == "cli_upgrade_unsupported"
    assert default_err.value.details == {
        "state_dir": str(default_dir),
        "default_state_dir": True,
    }


def test_upgrade_failure_reports_uv_error_and_rejects_bad_input(tmp_path, monkeypatch):
    monkeypatch.setattr(sys, "prefix", str(tmp_path / "inferyard"))
    with pytest.raises(RPCError) as failure:
        cli_upgrade.upgrade_cli(
            {"version": "9.9.9"}, runner=_runner(tmp_path, [], fail="No solution found for inferyard==9.9.9"),
            uv_finder=lambda: "uv",
        )
    assert (failure.value.code, failure.value.message) == ("cli_upgrade_failed", "No solution found for inferyard==9.9.9")
    with pytest.raises(RPCError) as missing:
        cli_upgrade.upgrade_cli({"version": "0.0.28"}, uv_finder=lambda: None)
    assert (missing.value.code, missing.value.message) == ("cli_upgrade_failed", "uv_not_found")
    for bad in ({"version": "--index-url=x"}, {"version": "1.0", "proxy_origin": "file:///tmp"}):
        with pytest.raises(ValueError):
            cli_upgrade.upgrade_cli(bad, uv_finder=lambda: "uv")


@pytest.mark.parametrize(
    ("status", "active"),
    [("running", False), ("stopping", False), (None, True)],
)
def test_upgrade_rpc_rejects_busy_nodes(tmp_path, monkeypatch, status, active):
    monkeypatch.setattr(cli_upgrade, "upgrade_cli", lambda *_a, **_k: pytest.fail("must not upgrade"))
    rpc = NodeRPC(tmp_path, FakeSupervisor(status=status), FakeJobs(active))
    with pytest.raises(RPCError) as busy:
        asyncio.run(rpc.call("node.cli_upgrade", {"version": "0.0.28"}))
    assert busy.value.code == "run_active" and rpc.restart_requested is False


def test_agent_stops_after_answering_a_successful_upgrade(tmp_path, monkeypatch):
    _patch_agent_hub(monkeypatch)
    monkeypatch.setattr(cli_upgrade, "upgrade_cli", lambda params, **_k: {"state": "restarting", "version": params["version"]})

    class Writer:
        def __init__(self):
            self.frames, self.closed = [], False

        def write(self, data):
            self.frames.append(data)

        async def drain(self):
            return None

        def close(self):
            self.closed = True

    async def run():
        agent = NodeAgent(tmp_path)
        writer = Writer()
        agent.writer = writer
        try:
            await agent._answer(_UPG_REQ)
            assert b'"ok": true' in writer.frames[-1] or b'"ok":true' in writer.frames[-1]
            assert agent.stopping and writer.closed and agent.rpc.restart_requested
        finally:
            await agent.close()

    asyncio.run(run())


@pytest.mark.parametrize("restart", [False, True])
def test_agent_run_reexecs_itself_only_after_upgrade(tmp_path, monkeypatch, restart):
    async def fake_run_agent(_state_dir, hubs=None):
        return restart

    execs = []
    monkeypatch.setattr("inferyard.node.agent.run_agent", fake_run_agent)
    monkeypatch.setattr(dispatcher.os, "execv", lambda path, argv: execs.append((path, argv)))
    monkeypatch.setattr(sys, "orig_argv", [sys.executable, "-m", "inferyard", "agent", "run"])
    dispatcher.execute(CommandRequest("agent run", state_dir=tmp_path))
    assert execs == ([(sys.executable, [sys.executable, "-m", "inferyard", "agent", "run"])] if restart else [])


@pytest.mark.parametrize("method", ["node.download_start", "job.start", "service.start", "node.cli_upgrade"])
def test_upgrade_in_progress_blocks_new_work(tmp_path, monkeypatch, method):
    release = threading.Event()

    async def run():
        started = asyncio.Event()
        _blocking_upgrade(monkeypatch, release, (asyncio.get_running_loop(), started))
        rpc = NodeRPC(tmp_path, FakeSupervisor(), FakeJobs())
        upgrade = asyncio.ensure_future(rpc.call("node.cli_upgrade", {"version": "0.0.28"}))
        await asyncio.wait_for(started.wait(), 5)
        try:
            with pytest.raises(RPCError) as blocked:
                await rpc.call(method, {"version": "0.0.28"})
            assert blocked.value.code == "upgrade_in_progress"
        finally:
            release.set()
            assert (await upgrade)["state"] == "restarting"
        assert rpc.restart_requested

    asyncio.run(run())


def test_agent_restarts_when_upgrade_finishes_after_disconnect(tmp_path, monkeypatch):
    _patch_agent_hub(monkeypatch)
    release = threading.Event()

    async def run():
        started = asyncio.Event()
        _blocking_upgrade(monkeypatch, release, (asyncio.get_running_loop(), started))
        agent = NodeAgent(tmp_path)
        try:
            answer = asyncio.ensure_future(agent._answer(_UPG_REQ))
            await asyncio.wait_for(started.wait(), 5)
            answer.cancel()
            await asyncio.gather(answer, return_exceptions=True)
            assert not agent.stopping
            release.set()
            await asyncio.wait_for(agent.wake.wait(), 5)
            assert agent.stopping and agent.rpc.restart_requested
        finally:
            await agent.close()

    asyncio.run(run())


def test_successful_upgrade_keeps_node_exclusive_until_restart_and_failure_releases_it(tmp_path, monkeypatch):
    outcomes = iter([RPCError("cli_upgrade_failed", "boom"), None])

    def upgrade(params, **_k):
        outcome = next(outcomes)
        if outcome is not None:
            raise outcome
        return {"state": "restarting", "version": params["version"]}

    monkeypatch.setattr(cli_upgrade, "upgrade_cli", upgrade)

    async def run():
        rpc = NodeRPC(tmp_path, FakeSupervisor(), FakeJobs())
        with pytest.raises(RPCError):
            await rpc.call("node.cli_upgrade", {"version": "0.0.28"})
        assert not rpc.restart_requested
        await rpc.call("node.cli_upgrade", {"version": "0.0.28"})
        with pytest.raises(RPCError) as blocked:
            await rpc.call("job.start", {})
        assert blocked.value.code == "upgrade_in_progress"

    asyncio.run(run())


@pytest.mark.parametrize("mode", ["broken_send", "stalled_send"])
def test_agent_restarts_when_upgrade_reply_fails_or_stalls(tmp_path, monkeypatch, mode):
    _patch_agent_hub(monkeypatch)
    monkeypatch.setattr(agent_module, "UPGRADE_REPLY_TIMEOUT", 0.05)
    monkeypatch.setattr(cli_upgrade, "upgrade_cli", lambda _p, **_k: {"state": "restarting"})

    async def run():
        agent = NodeAgent(tmp_path)

        async def send(_frame):
            if mode == "broken_send":
                raise ConnectionError("gone")
            await asyncio.Event().wait()

        agent._send = send
        try:
            await asyncio.wait_for(agent._answer(_UPG_REQ), 5)
            assert agent.stopping and agent.wake.is_set()
        finally:
            await agent.close()

    asyncio.run(run())


def test_agent_waits_for_a_pending_upgrade_before_reconnecting(tmp_path, monkeypatch):
    _patch_agent_hub(monkeypatch)

    async def run():
        agent = NodeAgent(tmp_path)
        connects = []

        async def run_once(hub):
            connects.append(hub)

        agent.run_once = run_once
        upgrade = asyncio.get_running_loop().create_future()
        agent.rpc.upgrade_task = upgrade
        upgrade.add_done_callback(agent.rpc._upgrade_finished)
        upgrade.add_done_callback(agent._restart_if_upgraded)
        waiting = asyncio.Event()
        real_wait = asyncio.wait

        async def spy_wait(fs, *a, **kw):
            if upgrade in fs:
                waiting.set()
            return await real_wait(fs, *a, **kw)

        monkeypatch.setattr(asyncio, "wait", spy_wait)
        runner = asyncio.ensure_future(agent.run())
        await asyncio.wait_for(waiting.wait(), 5)
        assert connects == []
        upgrade.set_result({"state": "restarting"})
        await asyncio.wait_for(runner, 5)
        assert connects == [] and agent.stopping
        await agent.close()

    asyncio.run(run())


def test_only_the_request_that_started_the_upgrade_restarts_the_agent(tmp_path, monkeypatch):
    _patch_agent_hub(monkeypatch)
    release = threading.Event()

    async def run():
        started = asyncio.Event()
        _blocking_upgrade(monkeypatch, release, (asyncio.get_running_loop(), started))
        agent = NodeAgent(tmp_path)
        sent = []

        async def send(frame):
            assert not agent.stopping, "restart must wait for the owner's reply"
            sent.append(frame)

        agent._send = send
        try:
            first = asyncio.ensure_future(agent._answer(_UPG_REQ))
            await asyncio.wait_for(started.wait(), 5)
            await agent._answer({**_UPG_REQ, "id": "2"})
            assert sent[-1]["error"]["code"] == "upgrade_in_progress" and not agent.stopping
            release.set()
            await first
            assert sent[-1]["id"] == "1" and sent[-1]["ok"] and agent.stopping
        finally:
            await agent.close()

    asyncio.run(run())


def test_failed_request_does_not_restart_for_a_later_successful_retry(tmp_path, monkeypatch):
    _patch_agent_hub(monkeypatch)
    outcomes = iter(["fail", "ok"])
    release_retry = threading.Event()

    async def run():
        loop = asyncio.get_running_loop()
        retry_started = asyncio.Event()

        def upgrade(params, **_k):
            if next(outcomes) == "fail":
                raise RPCError("cli_upgrade_failed", "boom")
            loop.call_soon_threadsafe(retry_started.set)
            release_retry.wait(5)
            return {"state": "restarting", "version": params["version"]}

        monkeypatch.setattr(cli_upgrade, "upgrade_cli", upgrade)
        agent = NodeAgent(tmp_path)
        sent, first_reply_blocked, unblock_first = [], asyncio.Event(), asyncio.Event()

        async def send(frame):
            if frame["id"] == "1":
                first_reply_blocked.set()
                await unblock_first.wait()
            assert not agent.stopping, f"restarted before reply {frame['id']}"
            sent.append(frame)

        agent._send = send
        try:
            first = asyncio.ensure_future(agent._answer(_UPG_REQ))
            await first_reply_blocked.wait()
            retry = asyncio.ensure_future(agent._answer({**_UPG_REQ, "id": "2"}))
            await asyncio.wait_for(retry_started.wait(), 5)
            unblock_first.set()
            await first
            assert not agent.stopping
            release_retry.set()
            await retry
            assert [f["id"] for f in sent] == ["1", "2"] and sent[1]["ok"] and agent.stopping
        finally:
            await agent.close()

    asyncio.run(run())
