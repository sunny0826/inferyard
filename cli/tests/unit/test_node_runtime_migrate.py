from __future__ import annotations

import asyncio
import email.message
import hashlib
import io
import json
import os
import stat
import urllib.request
from pathlib import Path

import pytest

from inferyard.contracts import node_protocol as protocol
from inferyard.node import autostart, cli_upgrade, runtime_migrate
from inferyard.node.agent import NodeAgent, run_agent
from inferyard.node.rpc import NodeRPC, RPCError
from inferyard.node.runtime_migrate import (
    RuntimeMigrator,
    fetch_trusted_bytes,
    official_asset_name,
    official_release_urls,
    resolve_platform_target,
    validate_trusted_download_url,
)
from tests.factories import FakeJobs, FakeSupervisor


def _sha256(data: bytes) -> str:
    return hashlib.sha256(data).hexdigest()


def _make_fetcher(
    version: str, target_os: str, target_arch: str, binary: bytes, *, bad_sha: str | None = None
):
    asset = official_asset_name(version, target_os, target_arch)
    sums_url, bin_url = official_release_urls(version, asset)
    digest = bad_sha if bad_sha is not None else _sha256(binary)
    sums_bytes = f"{digest}  {asset}\n".encode("utf-8")
    seen: list[tuple[str, str | None]] = []

    def fetch(url: str, proxy: str | None) -> bytes:
        seen.append((url, proxy))
        if url == sums_url:
            return sums_bytes
        if url == bin_url:
            return binary
        raise AssertionError(f"unexpected URL: {url}")

    return fetch, seen, sums_url, bin_url


class _FakeHTTPSHandler(urllib.request.HTTPSHandler):
    def __init__(self, responses: dict[str, tuple[int, dict[str, str], bytes]]) -> None:
        super().__init__()
        self._responses = responses

    def https_open(self, req: urllib.request.Request):
        status, hdrs, body = self._responses[req.full_url]
        msg = email.message.Message()
        for key, value in hdrs.items():
            msg[key] = value
        resp = urllib.request.addinfourl(io.BytesIO(body), msg, req.full_url, code=status)
        resp.msg = "Found" if status in (301, 302, 303, 307, 308) else "OK"
        return resp


@pytest.mark.parametrize("bad_key", ["download_url", "url", "sha256", "checksum"])
def test_migrate_rejects_caller_supplied_artifact_fields(tmp_path: Path, bad_key: str) -> None:
    rpc = NodeRPC(tmp_path, FakeSupervisor(), FakeJobs())
    params = {"migration_id": "mig-1", "target_version": "0.1.0", bad_key: "https://evil.invalid/x"}
    with pytest.raises(RPCError) as caught:
        asyncio.run(rpc.call(protocol.METHOD_NODE_MIGRATE_RUNTIME, params))
    assert caught.value.code == "invalid_request"
    assert "caller cannot supply download_url or sha256" in caught.value.message


@pytest.mark.parametrize(
    "params",
    [
        {"migration_id": "../escape", "target_version": "0.1.0"},
        {"migration_id": "mig-1", "target_version": "not-semver"},
        {"migration_id": "mig-1", "target_version": "0.1.0", "proxy": "socks5://127.0.0.1:1080"},
        {"migration_id": "mig-1", "target_version": "0.1.0", "proxy": "http://127.0.0.1:7890\r\nX: 1"},
    ],
)
def test_migrate_validates_id_version_and_proxy(tmp_path: Path, params: dict) -> None:
    migrator = RuntimeMigrator(tmp_path, fetcher=lambda *_a: pytest.fail("must not fetch"))
    with pytest.raises(RPCError) as caught:
        migrator.stage_and_probe(params, running_service_ids=[])
    assert caught.value.code == "invalid_request"


def test_trusted_host_allowlist_and_redirect_enforcement() -> None:
    trusted_start = "https://github.com/sunny0826/inferyard/releases/download/v0.1.0/inferyardd-v0.1.0-linux-amd64"
    trusted_cdn = "https://objects.githubusercontent.com/github-production-release-asset/bin"
    for bad_url in ("http://github.com/a", "https://evil.example.com/inferyardd", "file:///etc/passwd"):
        with pytest.raises(RPCError) as caught:
            validate_trusted_download_url(bad_url)
        assert caught.value.code == "untrusted_download_host"
    for bad_target in ("https://evil.example.com/payload", "http://objects.githubusercontent.com/payload"):
        handler = _FakeHTTPSHandler({trusted_start: (302, {"Location": bad_target}, b"")})
        with pytest.raises(RPCError) as caught:
            fetch_trusted_bytes(trusted_start, https_handler=handler)
        assert caught.value.code == "untrusted_download_host"
    good = _FakeHTTPSHandler(
        {trusted_start: (302, {"Location": trusted_cdn}, b""), trusted_cdn: (200, {}, b"trusted-binary")}
    )
    assert fetch_trusted_bytes(trusted_start, https_handler=good) == b"trusted-binary"


def test_checksum_mismatch_removes_temp_file_and_leaves_no_binary(tmp_path: Path, monkeypatch) -> None:
    monkeypatch.setattr(runtime_migrate, "resolve_platform_target", lambda: ("linux", "amd64"))
    state_dir = tmp_path / "custom-state"
    fetch, _, _, _ = _make_fetcher("0.1.0", "linux", "amd64", b"actual-bytes", bad_sha="0" * 64)
    mgr = autostart.AutostartManager(state_dir, system="Linux", directories={"fallback": state_dir})
    migrator = RuntimeMigrator(state_dir, autostart=mgr, fetcher=fetch)

    with pytest.raises(RPCError) as caught:
        migrator.stage_and_probe({"migration_id": "mig-badsha", "target_version": "v0.1.0"}, running_service_ids=[])
    assert caught.value.code == "runtime_checksum_mismatch"
    runtime_dir = state_dir / "runtime" / "0.1.0"
    assert list(runtime_dir.iterdir()) == []
    assert not (state_dir / "migration.json").exists()


def test_stage_and_probe_inherits_custom_state_dir(tmp_path: Path, monkeypatch) -> None:
    assert resolve_platform_target("Darwin", "arm64") == ("darwin", "arm64")
    assert resolve_platform_target("Linux", "x86_64") == ("linux", "amd64")
    assert resolve_platform_target("Windows", "AMD64") == ("windows", "amd64")
    assert official_asset_name("0.2.0", "windows", "amd64") == "inferyardd-v0.2.0-windows-amd64.exe"
    with pytest.raises(RPCError) as unsup:
        resolve_platform_target("FreeBSD", "amd64")
    assert unsup.value.code == "unsupported_platform"

    monkeypatch.setattr(runtime_migrate, "resolve_platform_target", lambda: ("darwin", "arm64"))
    custom_state = tmp_path / "nested" / "custom-node-state"
    payload = b"#!/bin/sh\nexit 0\n"
    fetch, seen, sums_url, bin_url = _make_fetcher("0.2.0", "darwin", "arm64", payload)
    launch_dir = tmp_path / "LaunchAgents"
    mgr = autostart.AutostartManager(custom_state, system="Darwin", directories={"launch_agents": launch_dir})

    spawned: list[tuple[list[str], Path]] = []

    def fake_spawn(cmd: list[str], log_path: Path) -> int:
        spawned.append((cmd, log_path))
        return 42424

    migrator = RuntimeMigrator(
        custom_state, autostart=mgr, fetcher=fetch, spawner=fake_spawn, ticks_fn=lambda pid: pid * 10
    )
    res = migrator.stage_and_probe(
        {
            "migration_id": "mig-42",
            "target_version": "v0.2.0",
            "proxy": "http://127.0.0.1:7890",
            "probe_timeout": 45,
        },
        running_service_ids=["svc-live"],
    )

    staged = custom_state / "runtime" / "0.2.0" / "inferyardd"
    assert staged.is_file() and staged.read_bytes() == payload
    if os.name != "nt":
        assert stat.S_IMODE(staged.stat().st_mode) == 0o700
        assert stat.S_IMODE((custom_state / "migration.json").stat().st_mode) == 0o600
    assert seen == [(sums_url, "http://127.0.0.1:7890"), (bin_url, "http://127.0.0.1:7890")]
    assert spawned == [(
        [str(staged), "node", "connect", "--state-dir", str(custom_state), "--migration-id", "mig-42", "--probe-timeout", "45s"],
        custom_state / "runtime" / "candidate-mig-42.log",
    )]
    assert res == {
        "migration_id": "mig-42",
        "state": "candidate_started",
        "target_version": "0.2.0",
        "staged_binary": str(staged),
        "candidate_pid": 42424,
        "running_service_ids": ["svc-live"],
    }
    state_doc = json.loads((custom_state / "migration.json").read_text(encoding="utf-8"))
    assert state_doc["state"] == "candidate_started"
    assert state_doc["state_dir"] == str(custom_state)
    assert state_doc["candidate_pid"] == 42424 and state_doc["candidate_start_ticks"] == 424240


def test_rpc_migrate_allows_running_service_but_blocks_jobs_downloads_and_upgrade(
    tmp_path: Path, monkeypatch
) -> None:
    monkeypatch.setattr(runtime_migrate, "resolve_platform_target", lambda: ("linux", "amd64"))
    fetch, _, _, _ = _make_fetcher("0.3.0", "linux", "amd64", b"bin-data")

    sup = FakeSupervisor()
    sup.seed_running("svc-live", port=48870)
    mgr = autostart.AutostartManager(tmp_path / "ok", system="Linux", directories={"fallback": tmp_path / "ok"})
    migrator = RuntimeMigrator(
        tmp_path / "ok", autostart=mgr, fetcher=fetch, spawner=lambda _c, _l: 9001, ticks_fn=lambda _p: 77
    )
    rpc = NodeRPC(tmp_path / "ok", sup, FakeJobs(active=False), migrator=migrator)
    result = asyncio.run(
        rpc.call(protocol.METHOD_NODE_MIGRATE_RUNTIME, {"migration_id": "mig-live", "target_version": "0.3.0"})
    )
    assert result["state"] == "candidate_started" and result["running_service_ids"] == ["svc-live"]

    # Hop 1 cli_upgrade MUST still reject running standalone services with run_active.
    monkeypatch.setattr(cli_upgrade, "upgrade_cli", lambda *_a, **_k: pytest.fail("must not upgrade"))
    with pytest.raises(RPCError) as hop1:
        asyncio.run(rpc.call(protocol.METHOD_NODE_CLI_UPGRADE, {"version": "0.0.46"}))
    assert hop1.value.code == "run_active"

    # Active benchmark job rejects migration.
    rpc_job = NodeRPC(tmp_path / "job", sup, FakeJobs(active=True), migrator=migrator)
    with pytest.raises(RPCError) as job_err:
        asyncio.run(rpc_job.call(protocol.METHOD_NODE_MIGRATE_RUNTIME, {"migration_id": "m2", "target_version": "0.3.0"}))
    assert job_err.value.code == "run_active"

    # Active download rejects migration.
    class _ActiveDownloads:
        def has_active(self) -> bool:
            return True

        def list(self) -> list[dict[str, object]]:
            return [{"task_id": "dl-1", "finished_at": None}]

    rpc_dl = NodeRPC(tmp_path / "dl", sup, FakeJobs(active=False), downloads=_ActiveDownloads(), migrator=migrator)
    with pytest.raises(RPCError) as dl_err:
        asyncio.run(rpc_dl.call(protocol.METHOD_NODE_MIGRATE_RUNTIME, {"migration_id": "m3", "target_version": "0.3.0"}))
    assert dl_err.value.code == "run_active"

    # Active CLI upgrade rejects migration.
    async def check_upgrade_block() -> None:
        rpc_upg = NodeRPC(tmp_path / "upg", FakeSupervisor(), FakeJobs(), migrator=migrator)
        fut = asyncio.get_running_loop().create_future()
        rpc_upg.upgrade_task = fut
        try:
            with pytest.raises(RPCError) as upg_err:
                await rpc_upg.call(protocol.METHOD_NODE_MIGRATE_RUNTIME, {"migration_id": "m4", "target_version": "0.3.0"})
            assert upg_err.value.code == "upgrade_in_progress"
        finally:
            fut.set_result({"state": "restarting"})

    asyncio.run(check_upgrade_block())


@pytest.mark.parametrize("disconnect_mode", ["eof", "error"])
def test_agent_exits_cleanly_on_committed_migration_without_stopping_services(
    tmp_path: Path, monkeypatch, disconnect_mode: str
) -> None:
    monkeypatch.setattr("inferyard.node.agent.load_config", lambda _: {"hub_addrs": ["localhost:1", "localhost:2"]})
    connects: list[str] = []
    stopped_services: list[str] = []

    async def scenario() -> bool:
        agent = NodeAgent(tmp_path)
        agent.supervisor.services["svc-keep"] = {"service_id": "svc-keep", "status": "running", "state": "running"}

        async def spy_stop(service_id: str, **_kw) -> dict[str, str]:
            stopped_services.append(service_id)
            return {"service_id": service_id, "status": "stopped"}

        agent.supervisor.stop = spy_stop  # type: ignore[method-assign]

        async def fake_run_once(hub: str) -> None:
            connects.append(hub)
            (tmp_path / "migration.json").write_text(
                json.dumps({"migration_id": "mig-done", "state": "committed"}), encoding="utf-8"
            )
            if disconnect_mode == "error":
                raise ConnectionError("kicked by hub after migration commit")

        agent.run_once = fake_run_once  # type: ignore[method-assign]
        try:
            await asyncio.wait_for(agent.run(), timeout=5)
            assert agent.stopping is True and agent.rpc.restart_requested is False
        finally:
            await agent.close(stop_services=False)
        return agent.rpc.restart_requested

    assert asyncio.run(scenario()) is False and connects == ["localhost:1"] and stopped_services == []
    monkeypatch.setattr(NodeAgent, "run_once", lambda *_a, **_k: pytest.fail("must not connect after commit"))
    assert asyncio.run(run_agent(tmp_path)) is False
