from __future__ import annotations

import asyncio
import hashlib
import json
import os
import plistlib
import subprocess
import sys
import time
from pathlib import Path

import pytest

from inferyard.contracts import node_protocol as protocol
from inferyard.node import autostart, runtime_migrate
from inferyard.node.rpc import NodeRPC, RPCError
from inferyard.node.runtime_migrate import (
    RuntimeMigrator,
    is_migration_committed,
    official_asset_name,
    official_release_urls,
)
from inferyard.platforms.identity import process_start_ticks
from tests.factories import FakeJobs, FakeSupervisor


def _make_fetcher(version: str, target_os: str, target_arch: str, binary: bytes):
    asset = official_asset_name(version, target_os, target_arch)
    sums_url, bin_url = official_release_urls(version, asset)
    digest = hashlib.sha256(binary).hexdigest()
    sums_bytes = f"{digest}  {asset}\n".encode("utf-8")

    def fetch(url: str, _proxy: str | None) -> bytes:
        if url == sums_url:
            return sums_bytes
        if url == bin_url:
            return binary
        raise AssertionError(f"unexpected URL: {url}")

    return fetch


def _spawn_sleeper() -> subprocess.Popen[bytes]:
    kwargs: dict[str, object] = {
        "stdin": subprocess.DEVNULL,
        "stdout": subprocess.DEVNULL,
        "stderr": subprocess.DEVNULL,
    }
    if os.name == "nt":
        kwargs["creationflags"] = subprocess.CREATE_NEW_PROCESS_GROUP
    else:
        kwargs["start_new_session"] = True
    return subprocess.Popen([sys.executable, "-c", "import time; time.sleep(60)"], **kwargs)


def _terminate_proc(proc: subprocess.Popen[bytes]) -> None:
    if proc.poll() is None:
        proc.kill()
        proc.wait(timeout=5)


def _wait_exited(proc: subprocess.Popen[bytes], timeout: float = 5.0) -> bool:
    deadline = time.monotonic() + timeout
    while time.monotonic() < deadline:
        if proc.poll() is not None:
            return True
        time.sleep(0.05)
    return proc.poll() is not None


def test_fault_injection_autostart_switch_failure_rolls_back_and_preserves_service(
    tmp_path: Path, monkeypatch
) -> None:
    monkeypatch.setattr(runtime_migrate, "resolve_platform_target", lambda: ("linux", "amd64"))
    state_dir = tmp_path / "node-state"
    systemd_dir = tmp_path / "systemd"
    calls: list[list[str]] = []
    fail_reload = {"active": False}

    def fake_runner(cmd: list[str], **kwargs) -> subprocess.CompletedProcess[str]:
        calls.append(list(cmd))
        if fail_reload["active"] and cmd[:3] == ["systemctl", "--user", "daemon-reload"]:
            raise subprocess.CalledProcessError(1, cmd, stderr="dbus unavailable")
        return subprocess.CompletedProcess(cmd, 0, "", "")

    mgr = autostart.AutostartManager(
        state_dir, system="Linux", runner=fake_runner, directories={"systemd": systemd_dir}
    )
    installed = mgr.install(activate=True)
    autostart.installation_marker(state_dir, installed)
    unit_path = systemd_dir / "inferyard-agent.service"
    original_unit = unit_path.read_bytes()
    original_marker = (state_dir / "autostart.json").read_bytes()
    assert b"KillMode=process" in original_unit

    standalone_svc = _spawn_sleeper()
    candidate_proc = _spawn_sleeper()
    try:
        fetch = _make_fetcher("0.4.0", "linux", "amd64", b"fake-go-bin")
        migrator = RuntimeMigrator(
            state_dir, autostart=mgr, fetcher=fetch, spawner=lambda _cmd, _log: candidate_proc.pid
        )
        sup = FakeSupervisor()
        sup.seed_running("svc-standalone", port=48870)
        rpc = NodeRPC(state_dir, sup, FakeJobs(), migrator=migrator)

        staged = asyncio.run(
            rpc.call(
                protocol.METHOD_NODE_MIGRATE_RUNTIME,
                {"migration_id": "mig-fault", "target_version": "0.4.0"},
            )
        )
        assert staged["state"] == "candidate_started" and staged["candidate_pid"] == candidate_proc.pid

        fail_reload["active"] = True
        with pytest.raises(RPCError) as caught:
            asyncio.run(
                rpc.call(
                    protocol.METHOD_NODE_MIGRATE_RUNTIME,
                    {"action": "switch_autostart", "migration_id": "mig-fault"},
                )
            )
        assert caught.value.code == "autostart_switch_failed"

        assert unit_path.read_bytes() == original_unit
        assert (state_dir / "autostart.json").read_bytes() == original_marker
        assert _wait_exited(candidate_proc)
        assert standalone_svc.poll() is None
        doc = json.loads((state_dir / "migration.json").read_text(encoding="utf-8"))
        assert doc["state"] == "rolled_back" and doc["reason"] == "autostart_switch_failed"
        assert not is_migration_committed(state_dir)
        assert not rpc.restart_requested
    finally:
        _terminate_proc(candidate_proc)
        _terminate_proc(standalone_svc)


def test_explicit_rollback_and_dead_candidate_guard(tmp_path: Path, monkeypatch) -> None:
    monkeypatch.setattr(runtime_migrate, "resolve_platform_target", lambda: ("darwin", "arm64"))
    state_dir = tmp_path / "mac-state"
    launch_dir = tmp_path / "LaunchAgents"
    mgr = autostart.AutostartManager(
        state_dir, system="Darwin", directories={"launch_agents": launch_dir}
    )
    autostart.installation_marker(state_dir, mgr.install(activate=False))
    plist_path = launch_dir / "io.inferyard.agent.plist"
    original_plist = plist_path.read_bytes()

    candidate = _spawn_sleeper()
    service = _spawn_sleeper()
    try:
        fetch = _make_fetcher("0.5.0", "darwin", "arm64", b"go-bin")
        migrator = RuntimeMigrator(
            state_dir, autostart=mgr, fetcher=fetch, spawner=lambda _c, _l: candidate.pid
        )
        migrator.stage_and_probe(
            {"migration_id": "mig-rb", "target_version": "0.5.0"}, running_service_ids=["svc-1"]
        )
        switched = migrator.switch_autostart({"migration_id": "mig-rb", "activate": False})
        assert switched["state"] == "autostart_switched"
        loaded_plist = plistlib.loads(plist_path.read_bytes())
        assert loaded_plist["ProgramArguments"][1:] == ["node", "connect", "--state-dir", str(state_dir)]

        rolled = migrator.rollback({"migration_id": "mig-rb", "reason": "probe_rejected", "activate": False})
        assert rolled == {"migration_id": "mig-rb", "state": "rolled_back"}
        assert plist_path.read_bytes() == original_plist
        assert _wait_exited(candidate)
        assert service.poll() is None
        doc = json.loads((state_dir / "migration.json").read_text(encoding="utf-8"))
        assert doc["state"] == "rolled_back" and doc["reason"] == "probe_rejected"

        # Dead candidate guard before switch_autostart.
        dead = subprocess.Popen([sys.executable, "-c", "pass"])
        dead.wait(timeout=5)
        dead_ticks = process_start_ticks(os.getpid())
        migrator_dead = RuntimeMigrator(
            state_dir,
            autostart=mgr,
            fetcher=fetch,
            spawner=lambda _c, _l: dead.pid,
            ticks_fn=lambda pid: dead_ticks if pid == dead.pid else 0,
        )
        migrator_dead.stage_and_probe(
            {"migration_id": "mig-dead", "target_version": "0.5.0"}, running_service_ids=[]
        )
        migrator_dead._ticks_fn = process_start_ticks
        with pytest.raises(RPCError) as dead_err:
            migrator_dead.switch_autostart({"migration_id": "mig-dead"})
        assert dead_err.value.code == "candidate_not_alive"
    finally:
        _terminate_proc(candidate)
        _terminate_proc(service)


def test_autostart_custom_command_killmode_and_roundtrip_all_platforms(tmp_path: Path) -> None:
    state_dir = tmp_path / "state"
    custom_cmd = [
        str(state_dir / "runtime" / "0.1.0" / "inferyardd"),
        "node",
        "connect",
        "--state-dir",
        str(state_dir),
    ]

    # Manifest rendering with custom command + KillMode=process.
    plist = autostart.launch_agent(state_dir, command=custom_cmd)
    assert plist["ProgramArguments"] == custom_cmd
    unit = autostart.systemd_unit(state_dir, command=custom_cmd)
    assert "KillMode=process\n" in unit and "inferyardd" in unit and "--state-dir" in unit
    script = autostart.fallback_script(state_dir, command=custom_cmd)
    assert "inferyardd" in script and "--state-dir" in script
    reg = autostart.windows_run_command(
        state_dir, registry_key=r"HKCU\Software\TestRun", command=custom_cmd
    )
    assert reg[:3] == ["reg", "add", r"HKCU\Software\TestRun"] and "inferyardd" in reg[reg.index("/d") + 1]

    # Linux fallback snapshot -> switch -> restore round-trip.
    fb_state = tmp_path / "linux-fb"
    fb_mgr = autostart.AutostartManager(fb_state, system="Linux", directories={"fallback": fb_state})
    autostart.installation_marker(fb_state, fb_mgr.install(activate=False))
    orig_script = (fb_state / "start-agent.sh").read_bytes()
    snap = fb_mgr.snapshot()
    fb_mgr.switch_command(custom_cmd, activate=False)
    assert b"inferyardd" in (fb_state / "start-agent.sh").read_bytes()
    fb_mgr.restore(snap, activate=False)
    assert (fb_state / "start-agent.sh").read_bytes() == orig_script

    # Linux systemd switch activates ONLY daemon-reload (never stop/restart).
    sd_state, sd_dir = tmp_path / "linux-sd", tmp_path / "sd-units"
    sd_calls: list[list[str]] = []
    sd_mgr = autostart.AutostartManager(
        sd_state,
        system="Linux",
        directories={"systemd": sd_dir},
        runner=lambda cmd, **_k: (
            sd_calls.append(list(cmd)),
            subprocess.CompletedProcess(cmd, 0, "", ""),
        )[1],
    )
    autostart.installation_marker(sd_state, sd_mgr.install(activate=False))
    sd_snap = sd_mgr.snapshot()
    sd_mgr.switch_command(custom_cmd, activate=True)
    assert sd_calls == [["systemctl", "--user", "daemon-reload"]]
    sd_mgr.restore(sd_snap, activate=True)
    assert sd_calls == [
        ["systemctl", "--user", "daemon-reload"],
        ["systemctl", "--user", "daemon-reload"],
    ]

    # Windows registry snapshot -> switch -> restore round-trip.
    win_state = tmp_path / "win"
    reg_store: dict[str, str] = {
        autostart.WINDOWS_RUN_VALUE: r'"C:\py\pythonw.exe" -m inferyard agent run --state-dir C:\node'
    }

    def fake_reg(cmd: list[str], **_kw) -> subprocess.CompletedProcess[str]:
        if cmd[:2] == ["reg", "query"]:
            val = reg_store.get(autostart.WINDOWS_RUN_VALUE)
            return (
                subprocess.CompletedProcess(cmd, 1, "", "not found")
                if val is None
                else subprocess.CompletedProcess(
                    cmd, 0, f"    {autostart.WINDOWS_RUN_VALUE}    REG_SZ    {val}\n", ""
                )
            )
        if cmd[:2] == ["reg", "add"]:
            reg_store[autostart.WINDOWS_RUN_VALUE] = cmd[cmd.index("/d") + 1]
            return subprocess.CompletedProcess(cmd, 0, "", "")
        if cmd[:2] == ["reg", "delete"]:
            reg_store.pop(autostart.WINDOWS_RUN_VALUE, None)
            return subprocess.CompletedProcess(cmd, 0, "", "")
        raise AssertionError(f"unexpected cmd: {cmd}")

    win_mgr = autostart.AutostartManager(
        win_state, system="Windows", runner=fake_reg, registry_key=r"HKCU\Software\TestRun"
    )
    orig_reg_val = reg_store[autostart.WINDOWS_RUN_VALUE]
    win_snap = win_mgr.snapshot()
    assert win_snap["installed"] is True and win_snap["registry_value"] == orig_reg_val
    win_mgr.switch_command(custom_cmd, activate=True)
    assert "inferyardd" in reg_store[autostart.WINDOWS_RUN_VALUE]
    win_mgr.restore(win_snap, activate=True)
    assert reg_store[autostart.WINDOWS_RUN_VALUE] == orig_reg_val
