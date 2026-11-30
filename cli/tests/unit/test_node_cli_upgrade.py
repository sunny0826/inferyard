import asyncio
import subprocess
import sys
from pathlib import Path

import pytest

from inferyard.node import cli_upgrade
from inferyard.node.agent import NodeAgent
from inferyard.node.rpc import NodeRPC, RPCError


class _Supervisor:
    def __init__(self, status=None):
        self.status = status

    def list(self):
        return [{"service_id": "s", "status": self.status}] if self.status else []


class _Jobs:
    def __init__(self, active=False):
        self.active = active

    def has_active_jobs(self):
        return self.active


def _runner(tool_dir: Path, calls: list, *, fail: str | None = None):
    def run(cmd, **kwargs):
        calls.append((cmd, kwargs["env"]))
        if cmd[1:3] == ["tool", "dir"]:
            return subprocess.CompletedProcess(cmd, 0, f"{tool_dir}\n", "")
        if fail is not None:
            raise subprocess.CalledProcessError(1, cmd, stderr=f"resolving\n{fail}\n")
        return subprocess.CompletedProcess(cmd, 0, "", "")

    return run


def test_upgrade_installs_target_version_with_hub_proxy(tmp_path, monkeypatch):
    monkeypatch.setattr(sys, "prefix", str(tmp_path / "inferyard"))
    monkeypatch.setenv("CLICOLOR_FORCE", "1")
    monkeypatch.setenv("FORCE_COLOR", "1")
    calls = []
    result = cli_upgrade.upgrade_cli(
        {"version": "0.0.28", "proxy_origin": "http://127.0.0.1:7890"},
        runner=_runner(tmp_path, calls),
        uv_finder=lambda: "/usr/bin/uv",
    )
    assert result == {"state": "restarting", "version": "0.0.28"}
    install, env = calls[-1]
    assert install == [
        "/usr/bin/uv",
        "tool",
        "install",
        "--color",
        "never",
        "--python",
        "3.15",
        "--upgrade",
        "inferyard==0.0.28",
    ]
    assert env["HTTPS_PROXY"] == env["HTTP_PROXY"] == "http://127.0.0.1:7890"
    assert env["NO_COLOR"] == "1"
    assert "CLICOLOR_FORCE" not in env and "FORCE_COLOR" not in env


def test_upgrade_refuses_agents_outside_the_uv_tool_env(tmp_path, monkeypatch):
    monkeypatch.setattr(sys, "prefix", str(tmp_path / "venv"))
    calls = []
    with pytest.raises(RPCError) as failure:
        cli_upgrade.upgrade_cli({"version": "0.0.28"}, runner=_runner(tmp_path, calls), uv_finder=lambda: "uv")
    assert failure.value.code == "cli_upgrade_unsupported"
    assert [cmd for cmd, _ in calls] == [["uv", "tool", "dir", "--color", "never"]]


def test_upgrade_prefers_the_uv_selected_at_join(tmp_path, monkeypatch):
    monkeypatch.setattr(sys, "prefix", str(tmp_path / "inferyard"))
    joined = tmp_path / "bin" / "uv"
    joined.parent.mkdir()
    joined.write_text("#!/bin/sh\n", encoding="utf-8")
    joined.chmod(0o755)
    calls = []
    cli_upgrade.upgrade_cli(
        {"version": "0.0.28"},
        uv_path=str(joined),
        runner=_runner(tmp_path, calls),
        uv_finder=lambda: pytest.fail("must use the joined uv"),
    )
    assert {cmd[0] for cmd, _ in calls} == {str(joined)}


def test_upgrade_failure_reports_uv_error_and_rejects_bad_input(tmp_path, monkeypatch):
    monkeypatch.setattr(sys, "prefix", str(tmp_path / "inferyard"))
    with pytest.raises(RPCError) as failure:
        cli_upgrade.upgrade_cli(
            {"version": "9.9.9"},
            runner=_runner(tmp_path, [], fail="No solution found for inferyard==9.9.9"),
            uv_finder=lambda: "uv",
        )
    assert (failure.value.code, failure.value.message) == (
        "cli_upgrade_failed",
        "No solution found for inferyard==9.9.9",
    )
    with pytest.raises(RPCError) as missing:
        cli_upgrade.upgrade_cli({"version": "0.0.28"}, uv_finder=lambda: None)
    assert (missing.value.code, missing.value.message) == ("cli_upgrade_failed", "uv_not_found")
    for bad in ({"version": "--index-url=x"}, {"version": "1.0", "proxy_origin": "file:///tmp"}):
        with pytest.raises(ValueError):
            cli_upgrade.upgrade_cli(bad, uv_finder=lambda: "uv")


@pytest.mark.parametrize(
    ("supervisor", "jobs"),
    [(_Supervisor("running"), _Jobs()), (_Supervisor("stopping"), _Jobs()), (_Supervisor(), _Jobs(True))],
)
def test_upgrade_rpc_rejects_busy_nodes(tmp_path, monkeypatch, supervisor, jobs):
    monkeypatch.setattr(cli_upgrade, "upgrade_cli", lambda *_a, **_k: pytest.fail("must not upgrade"))
    rpc = NodeRPC(tmp_path, supervisor, jobs)
    with pytest.raises(RPCError) as busy:
        asyncio.run(rpc.call("node.cli_upgrade", {"version": "0.0.28"}))
    assert busy.value.code == "run_active"
    assert rpc.restart_requested is False


def test_agent_stops_after_answering_a_successful_upgrade(tmp_path, monkeypatch):
    monkeypatch.setattr("inferyard.node.agent.load_config", lambda _: {"hub_addrs": ["localhost:1"]})
    monkeypatch.setattr(
        cli_upgrade, "upgrade_cli", lambda params, **_k: {"state": "restarting", "version": params["version"]}
    )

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
            await agent._answer({"id": "1", "method": "node.cli_upgrade", "params": {"version": "0.0.28"}})
            assert b'"ok": true' in writer.frames[-1] or b'"ok":true' in writer.frames[-1]
            assert agent.stopping and writer.closed and agent.rpc.restart_requested
        finally:
            await agent.close()

    asyncio.run(run())


@pytest.mark.parametrize("restart", [False, True])
def test_agent_run_reexecs_itself_only_after_upgrade(tmp_path, monkeypatch, restart):
    from inferyard.application import dispatcher
    from inferyard.application.types import CommandRequest

    async def fake_run_agent(_state_dir, hubs=None):
        return restart

    execs = []
    monkeypatch.setattr("inferyard.node.agent.run_agent", fake_run_agent)
    monkeypatch.setattr(dispatcher.os, "execv", lambda path, argv: execs.append((path, argv)))
    monkeypatch.setattr(sys, "orig_argv", [sys.executable, "-m", "inferyard", "agent", "run"])
    request = CommandRequest("agent run", state_dir=tmp_path)
    dispatcher.execute(request)
    assert execs == ([(sys.executable, [sys.executable, "-m", "inferyard", "agent", "run"])] if restart else [])


def _blocking_upgrade(monkeypatch, release):
    def upgrade(params, **_kwargs):
        release.wait(5)
        return {"state": "restarting", "version": params["version"]}

    monkeypatch.setattr(cli_upgrade, "upgrade_cli", upgrade)


@pytest.mark.parametrize("method", ["node.download_start", "job.start", "service.start", "node.cli_upgrade"])
def test_upgrade_in_progress_blocks_new_work(tmp_path, monkeypatch, method):
    import threading

    release = threading.Event()
    _blocking_upgrade(monkeypatch, release)

    async def run():
        rpc = NodeRPC(tmp_path, _Supervisor(), _Jobs())
        upgrade = asyncio.ensure_future(rpc.call("node.cli_upgrade", {"version": "0.0.28"}))
        await asyncio.sleep(0.05)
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
    import threading

    monkeypatch.setattr("inferyard.node.agent.load_config", lambda _: {"hub_addrs": ["localhost:1"]})
    release = threading.Event()
    _blocking_upgrade(monkeypatch, release)

    async def run():
        agent = NodeAgent(tmp_path)
        try:
            answer = asyncio.ensure_future(
                agent._answer({"id": "1", "method": "node.cli_upgrade", "params": {"version": "0.0.28"}})
            )
            await asyncio.sleep(0.05)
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
        rpc = NodeRPC(tmp_path, _Supervisor(), _Jobs())
        with pytest.raises(RPCError):
            await rpc.call("node.cli_upgrade", {"version": "0.0.28"})
        assert not rpc.restart_requested
        await rpc.call("node.cli_upgrade", {"version": "0.0.28"})
        with pytest.raises(RPCError) as blocked:
            await rpc.call("job.start", {})
        assert blocked.value.code == "upgrade_in_progress"

    asyncio.run(run())


def test_agent_restarts_when_the_upgrade_reply_cannot_be_sent(tmp_path, monkeypatch):
    monkeypatch.setattr("inferyard.node.agent.load_config", lambda _: {"hub_addrs": ["localhost:1"]})
    monkeypatch.setattr(cli_upgrade, "upgrade_cli", lambda params, **_k: {"state": "restarting"})

    async def run():
        agent = NodeAgent(tmp_path)

        async def broken_send(_frame):
            raise ConnectionError("gone")

        agent._send = broken_send
        try:
            await agent._answer({"id": "1", "method": "node.cli_upgrade", "params": {"version": "0.0.28"}})
            assert agent.stopping and agent.wake.is_set()
        finally:
            await agent.close()

    asyncio.run(run())


def test_agent_waits_for_a_pending_upgrade_before_reconnecting(tmp_path, monkeypatch):
    monkeypatch.setattr("inferyard.node.agent.load_config", lambda _: {"hub_addrs": ["localhost:1"]})

    async def run():
        agent = NodeAgent(tmp_path)
        connects = []

        async def run_once(hub):
            connects.append(hub)

        agent.run_once = run_once
        loop = asyncio.get_running_loop()
        upgrade = loop.create_future()
        agent.rpc.upgrade_task = upgrade
        upgrade.add_done_callback(agent.rpc._upgrade_finished)
        upgrade.add_done_callback(agent._restart_if_upgraded)
        runner = asyncio.ensure_future(agent.run())
        await asyncio.sleep(0.05)
        assert connects == []
        upgrade.set_result({"state": "restarting"})
        await asyncio.wait_for(runner, 5)
        assert connects == [] and agent.stopping
        await agent.close()

    asyncio.run(run())


def test_only_the_request_that_started_the_upgrade_restarts_the_agent(tmp_path, monkeypatch):
    import threading

    monkeypatch.setattr("inferyard.node.agent.load_config", lambda _: {"hub_addrs": ["localhost:1"]})
    release = threading.Event()
    _blocking_upgrade(monkeypatch, release)

    async def run():
        agent = NodeAgent(tmp_path)
        sent = []

        async def send(frame):
            assert not agent.stopping, "restart must wait for the owner's reply"
            sent.append(frame)

        agent._send = send
        try:
            first = asyncio.ensure_future(
                agent._answer({"id": "1", "method": "node.cli_upgrade", "params": {"version": "0.0.28"}})
            )
            await asyncio.sleep(0.05)
            await agent._answer({"id": "2", "method": "node.cli_upgrade", "params": {"version": "0.0.28"}})
            assert sent[-1]["error"]["code"] == "upgrade_in_progress" and not agent.stopping
            release.set()
            await first
            assert sent[-1]["id"] == "1" and sent[-1]["ok"] and agent.stopping
        finally:
            await agent.close()

    asyncio.run(run())


def test_agent_restarts_when_the_upgrade_reply_stalls(tmp_path, monkeypatch):
    from inferyard.node import agent as agent_module

    monkeypatch.setattr("inferyard.node.agent.load_config", lambda _: {"hub_addrs": ["localhost:1"]})
    monkeypatch.setattr(agent_module, "UPGRADE_REPLY_TIMEOUT", 0.05)
    monkeypatch.setattr(cli_upgrade, "upgrade_cli", lambda params, **_k: {"state": "restarting"})

    async def run():
        agent = NodeAgent(tmp_path)

        async def stalled(_frame):
            await asyncio.sleep(60)

        agent._send = stalled
        try:
            await asyncio.wait_for(
                agent._answer({"id": "1", "method": "node.cli_upgrade", "params": {"version": "0.0.28"}}), 5
            )
            assert agent.stopping and agent.wake.is_set()
        finally:
            await agent.close()

    asyncio.run(run())


def test_failed_request_does_not_restart_for_a_later_successful_retry(tmp_path, monkeypatch):
    import threading

    monkeypatch.setattr("inferyard.node.agent.load_config", lambda _: {"hub_addrs": ["localhost:1"]})
    outcomes = iter(["fail", "ok"])
    release_retry = threading.Event()

    def upgrade(params, **_k):
        if next(outcomes) == "fail":
            raise RPCError("cli_upgrade_failed", "boom")
        release_retry.wait(5)
        return {"state": "restarting", "version": params["version"]}

    monkeypatch.setattr(cli_upgrade, "upgrade_cli", upgrade)

    async def run():
        agent = NodeAgent(tmp_path)
        sent = []
        first_reply_blocked = asyncio.Event()
        unblock_first = asyncio.Event()

        async def send(frame):
            if frame["id"] == "1":
                first_reply_blocked.set()
                await unblock_first.wait()
            assert not agent.stopping, f"restarted before reply {frame['id']}"
            sent.append(frame)

        agent._send = send
        try:
            first = asyncio.ensure_future(
                agent._answer({"id": "1", "method": "node.cli_upgrade", "params": {"version": "0.0.28"}})
            )
            await first_reply_blocked.wait()
            retry = asyncio.ensure_future(
                agent._answer({"id": "2", "method": "node.cli_upgrade", "params": {"version": "0.0.28"}})
            )
            await asyncio.sleep(0.05)
            unblock_first.set()
            await first
            assert not agent.stopping
            release_retry.set()
            await retry
            assert [f["id"] for f in sent] == ["1", "2"] and sent[1]["ok"] and agent.stopping
        finally:
            await agent.close()

    asyncio.run(run())
