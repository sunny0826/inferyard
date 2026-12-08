from __future__ import annotations

import asyncio
import hashlib
import json
import os
import plistlib
import shlex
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

    # Linux systemd switch activates daemon-reload AND enable (never stop/restart).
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
    assert sd_calls == [
        ["systemctl", "--user", "daemon-reload"],
        ["systemctl", "--user", "enable", "inferyard-agent.service"],
    ]
    sd_mgr.restore(sd_snap, activate=True)
    assert sd_calls == [
        ["systemctl", "--user", "daemon-reload"],
        ["systemctl", "--user", "enable", "inferyard-agent.service"],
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


def test_autostart_switch_restore_and_finalize_handoff_all_platforms(tmp_path: Path) -> None:
    custom_cmd = [str(tmp_path / "bin" / "inferyardd"), "node", "connect", "--state-dir", str(tmp_path)]

    # 1. Linux systemd previously uninstalled: enable on switch, disable before daemon-reload on restore,
    #    and restart --no-block on finalize_handoff.
    sd_state, sd_dir = tmp_path / "sd-fresh", tmp_path / "sd-units"
    sd_calls: list[tuple[list[str], bool]] = []

    def sd_runner(cmd: list[str], *, check: bool = False, **_k) -> subprocess.CompletedProcess[str]:
        sd_calls.append((list(cmd), check))
        return subprocess.CompletedProcess(cmd, 0, "", "")

    sd_mgr = autostart.AutostartManager(
        sd_state, system="Linux", directories={"systemd": sd_dir}, runner=sd_runner
    )
    fresh_snap = sd_mgr.snapshot()
    assert fresh_snap["installed"] is False
    sd_mgr.switch_command(custom_cmd, activate=True)
    assert sd_calls == [
        (["systemctl", "--user", "daemon-reload"], True),
        (["systemctl", "--user", "enable", "inferyard-agent.service"], True),
    ]
    sd_calls.clear()
    sd_mgr.restore(fresh_snap, activate=True)
    assert sd_calls == [
        (["systemctl", "--user", "disable", "inferyard-agent.service"], False),
        (["systemctl", "--user", "daemon-reload"], False),
    ]
    assert not (sd_dir / "inferyard-agent.service").exists()

    sd_calls.clear()
    sd_mgr.switch_command(custom_cmd, activate=True)
    sd_calls.clear()
    handoff_sd = sd_mgr.finalize_handoff(activate=True)
    assert handoff_sd["handed_off"] is True and handoff_sd["mode"] == "systemd_user"
    assert sd_calls == [(["systemctl", "--user", "restart", "--no-block", "inferyard-agent.service"], True)]

    # 2. Linux background_script: finalize_handoff removes stale agent.pid before invoking start-agent.sh.
    fb_state = tmp_path / "fb-handoff"
    fb_calls: list[tuple[list[str], bool, bool]] = []

    def fb_runner(cmd: list[str], *, check: bool = False, **_k) -> subprocess.CompletedProcess[str]:
        fb_calls.append((list(cmd), check, (fb_state / "agent.pid").exists()))
        return subprocess.CompletedProcess(cmd, 0, "", "")

    fb_mgr = autostart.AutostartManager(
        fb_state, system="Linux", directories={"fallback": fb_state}, runner=fb_runner
    )
    fb_mgr.switch_command(custom_cmd, activate=True)
    (fb_state / "agent.pid").write_text("99999\n", encoding="utf-8")
    handoff_fb = fb_mgr.finalize_handoff(activate=True)
    assert handoff_fb["handed_off"] is True and handoff_fb["mode"] == "background_script"
    assert fb_calls == [([str(fb_state / "start-agent.sh")], True, False)]

    # 3. Darwin launch_agent: plutil -lint during switch, bootout + bootstrap during finalize_handoff.
    mac_state, launch_dir = tmp_path / "mac-handoff", tmp_path / "LaunchAgents"
    mac_calls: list[tuple[list[str], bool]] = []

    def mac_runner(cmd: list[str], *, check: bool = False, **_k) -> subprocess.CompletedProcess[str]:
        mac_calls.append((list(cmd), check))
        return subprocess.CompletedProcess(cmd, 0, "", "")

    mac_mgr = autostart.AutostartManager(
        mac_state, system="Darwin", directories={"launch_agents": launch_dir}, runner=mac_runner
    )
    plist_path = launch_dir / "io.inferyard.agent.plist"
    mac_mgr.switch_command(custom_cmd, activate=True)
    assert mac_calls == [(["plutil", "-lint", str(plist_path)], True)]
    mac_calls.clear()
    handoff_mac = mac_mgr.finalize_handoff(activate=True)
    domain = f"gui/{autostart._uid()}"
    assert handoff_mac["handed_off"] is True and handoff_mac["mode"] == "launch_agent"
    assert handoff_mac["detached"] is True
    assert len(mac_calls) == 1 and mac_calls[0][1] is True and mac_calls[0][0][:2] == ["/bin/sh", "-c"]
    mac_script = mac_calls[0][0][2]
    assert "trap '' TERM HUP" in mac_script
    assert f"launchctl bootout {domain}" in mac_script
    assert f"launchctl bootstrap {domain}" in mac_script
    assert str(plist_path) in mac_script

    # Real POSIX subprocess proof: fake launchctl bootout sends SIGTERM to old job & handoff,
    # yet the detached trap-protected handoff still completes launchctl bootstrap.
    if os.name != "nt":
        fake_bin, log_file = tmp_path / "fake-bin", tmp_path / "launchctl.log"
        fake_bin.mkdir()
        fake_launchctl = fake_bin / "launchctl"
        fake_launchctl.write_text(
            "#!/bin/sh\n"
            f'echo "$@" >> {shlex.quote(str(log_file))}\n'
            'if [ "$1" = "bootout" ]; then kill -TERM "$PPID" 2>/dev/null || true; fi\n'
            "exit 0\n",
            encoding="utf-8",
        )
        fake_launchctl.chmod(0o700)
        env = os.environ.copy()
        env["PATH"] = f"{fake_bin}{os.pathsep}{env.get('PATH', '')}"
        proc = subprocess.Popen(
            mac_calls[0][0], start_new_session=True, env=env,
            stdin=subprocess.DEVNULL, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL,
        )
        assert proc.wait(timeout=5) == 0
        lines = log_file.read_text(encoding="utf-8").splitlines()
        assert len(lines) == 2 and lines[0].startswith("bootout ") and lines[1].startswith("bootstrap ")

    # 4. Windows registry_run: finalize_handoff returns cleanly.
    win_mgr2 = autostart.AutostartManager(
        tmp_path / "win-handoff", system="Windows", registry_key=r"HKCU\Software\TestRun"
    )
    handoff_win = win_mgr2.finalize_handoff(activate=True)
    assert handoff_win["handed_off"] is True and handoff_win["mode"] == "registry_run"


def test_agent_triggers_autostart_finalize_handoff_once_after_commit(
    tmp_path: Path, monkeypatch
) -> None:
    from inferyard.node.agent import NodeAgent

    monkeypatch.setattr("inferyard.node.agent.load_config", lambda _: {"hub_addrs": ["localhost:1"]})
    state_dir = tmp_path / "agent-handoff"
    state_dir.mkdir()
    launch_dir = tmp_path / "LaunchAgents"
    calls: list[list[str]] = []

    def fake_runner(cmd: list[str], **_k) -> subprocess.CompletedProcess[str]:
        calls.append(list(cmd))
        return subprocess.CompletedProcess(cmd, 0, "", "")

    mgr = autostart.AutostartManager(
        state_dir, system="Darwin", directories={"launch_agents": launch_dir}, runner=fake_runner
    )
    switched = mgr.switch_command(
        [str(state_dir / "runtime" / "1.0.0" / "inferyardd"), "node", "connect", "--state-dir", str(state_dir)],
        activate=False,
    )
    (state_dir / "migration.json").write_text(
        json.dumps({
            "migration_id": "mig-handoff",
            "state": "committed",
            "autostart_activate": True,
            "autostart_switched": switched,
        }),
        encoding="utf-8",
    )

    async def run_once() -> None:
        agent = NodeAgent(state_dir, autostart=mgr)
        try:
            await agent.run()
        finally:
            await agent.close(stop_services=False)

    asyncio.run(run_once())
    assert len(calls) == 1 and calls[0][:2] == ["/bin/sh", "-c"]
    assert "launchctl bootout" in calls[0][2] and "launchctl bootstrap" in calls[0][2]
    doc = json.loads((state_dir / "migration.json").read_text(encoding="utf-8"))
    assert doc["autostart_handed_off"] is True

    # Running again after handoff does NOT re-kick launchctl.
    calls.clear()
    asyncio.run(run_once())
    assert calls == []
