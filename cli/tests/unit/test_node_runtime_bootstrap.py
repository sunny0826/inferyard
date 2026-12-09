"""Unit tests for Go inferyardd bootstrap, delegation, dispatcher wiring, and autostart manifests."""

from __future__ import annotations

import hashlib
import json
import os
import plistlib
import stat
import sys
from pathlib import Path

import pytest

from inferyard.application import dispatcher
from inferyard.application.types import CommandRequest
from inferyard.node import autostart, join as join_mod, runtime_artifact, runtime_bootstrap
from inferyard.node._common import RPCError
from tests.factories import write_executable, write_json


def _make_bin(path: Path, body: bytes | None = None, *, supports_hub: bool = True) -> Path:
    path.parent.mkdir(parents=True, exist_ok=True)
    if body is None:
        help_text = "  -hub value\n  -state-dir string" if supports_hub else "  -state-dir string"
        body = f"#!/bin/sh\necho '{help_text}' >&2\nexit 0\n".encode("utf-8")
    path.write_bytes(body)
    if os.name != "nt":
        path.chmod(0o700)
    return path


def test_find_local_inferyardd_priority_and_fail_closed_env(
    tmp_path: Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    monkeypatch.delenv("INFERYARDD_BIN", raising=False)
    monkeypatch.setattr(runtime_bootstrap.shutil, "which", lambda _name: None)

    state_dir = tmp_path / "state"
    state_dir.mkdir()
    bin_name = runtime_bootstrap.binary_name()

    # Empty state and no PATH binary -> None.
    assert runtime_bootstrap.find_local_inferyardd(state_dir) is None

    # 4. PATH fallback.
    path_bin = _make_bin(tmp_path / "path" / bin_name)
    monkeypatch.setattr(runtime_bootstrap.shutil, "which", lambda _name: str(path_bin))
    assert runtime_bootstrap.find_local_inferyardd(state_dir) == path_bin.resolve()

    # 2. migration.json staged_binary is used when runtime/ has no newer binary.
    migrated = _make_bin(tmp_path / "migrated" / bin_name)
    write_json(state_dir / "migration.json", {"staged_binary": str(migrated)})
    assert runtime_bootstrap.find_local_inferyardd(state_dir) == migrated.resolve()

    # 3. Runtime directory scan picks newest valid semver (even over stale migration.json) and ignores invalid dirs.
    old_bin = _make_bin(state_dir / "runtime" / "0.0.44" / bin_name)
    new_bin = _make_bin(state_dir / "runtime" / "0.0.100" / bin_name)
    _make_bin(state_dir / "runtime" / "not-semver" / bin_name)
    assert runtime_bootstrap.find_local_inferyardd(state_dir) == new_bin.resolve()
    assert runtime_bootstrap.find_local_inferyardd(state_dir, version="v0.0.44") == old_bin.resolve()
    assert runtime_bootstrap.find_local_inferyardd(state_dir, min_version="0.0.50") == new_bin.resolve()
    assert runtime_bootstrap.find_local_inferyardd(state_dir, min_version="0.0.101") is None

    # 1. Explicit INFERYARDD_BIN takes top precedence.
    env_bin = _make_bin(tmp_path / "custom" / bin_name)
    monkeypatch.setenv("INFERYARDD_BIN", str(env_bin))
    assert runtime_bootstrap.find_local_inferyardd(state_dir) == env_bin.resolve()

    # Fail-closed on invalid INFERYARDD_BIN (missing, directory, non-executable).
    for bad in (tmp_path / "missing-bin", tmp_path):
        monkeypatch.setenv("INFERYARDD_BIN", str(bad))
        with pytest.raises(RPCError) as err:
            runtime_bootstrap.find_local_inferyardd(state_dir)
        assert err.value.code == "inferyardd_not_found"

    if os.name != "nt":
        non_exec = tmp_path / "non-exec"
        non_exec.write_bytes(b"data")
        non_exec.chmod(0o644)
        monkeypatch.setenv("INFERYARDD_BIN", str(non_exec))
        with pytest.raises(RPCError) as err:
            runtime_bootstrap.find_local_inferyardd(state_dir)
        assert err.value.code == "inferyardd_not_found"


def test_ensure_inferyardd_verifies_sha256_stages_and_rejects_tampering(
    tmp_path: Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    monkeypatch.delenv("INFERYARDD_BIN", raising=False)
    monkeypatch.setattr(runtime_bootstrap.shutil, "which", lambda _name: None)
    monkeypatch.setattr(runtime_bootstrap, "resolve_platform_target", lambda: ("linux", "amd64"))

    state_dir = tmp_path / "state"
    version = "0.0.46"
    asset = runtime_artifact.official_asset_name(version, "linux", "amd64")
    sums_url, bin_url = runtime_artifact.official_release_urls(version, asset)
    payload = b"#!/bin/sh\necho inferyardd\n"
    digest = hashlib.sha256(payload).hexdigest()
    good_sums = f"{digest}  {asset}\n".encode("utf-8")

    # Tampered binary must fail closed without publishing binary.
    bad_routes = {sums_url: good_sums, bin_url: b"tampered-bytes"}
    with pytest.raises(RPCError) as err:
        runtime_bootstrap.ensure_inferyardd(
            state_dir, version=version, fetcher=lambda url, _proxy: bad_routes[url]
        )
    assert err.value.code == "runtime_checksum_mismatch"
    expected_dest = state_dir / "runtime" / version / "inferyardd"
    assert not expected_dest.exists()

    # Valid binary stages atomically with 0o700 mode on POSIX.
    seen_urls: list[str] = []
    good_routes = {sums_url: good_sums, bin_url: payload}

    def fake_fetch(url: str, proxy: str | None) -> bytes:
        assert proxy == "http://proxy.local:8080"
        seen_urls.append(url)
        return good_routes[url]

    staged = runtime_bootstrap.ensure_inferyardd(
        state_dir,
        version=version,
        proxy="http://proxy.local:8080",
        fetcher=fake_fetch,
    )
    assert staged == expected_dest.resolve()
    assert staged.read_bytes() == payload
    assert seen_urls == [sums_url, bin_url]
    if os.name != "nt":
        assert stat.S_IMODE(staged.stat().st_mode) == 0o700

    # Subsequent call reuses staged binary without invoking fetcher.
    reused = runtime_bootstrap.ensure_inferyardd(
        state_dir,
        version=version,
        fetcher=lambda _u, _p: (_ for _ in ()).throw(AssertionError("unexpected download")),
    )
    assert reused == staged


def test_ensure_inferyardd_rejects_untrusted_host_and_symlink_runtime(
    tmp_path: Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    with pytest.raises(RPCError) as err:
        runtime_artifact.validate_trusted_download_url("https://evil.example/inferyardd")
    assert err.value.code == "untrusted_download_host"

    with pytest.raises(RPCError) as err2:
        runtime_artifact.fetch_trusted_bytes("http://github.com/sunny0826/inferyard/releases/download/v0.0.46/SHA256SUMS")
    assert err2.value.code == "untrusted_download_host"

    if os.name != "nt":
        monkeypatch.delenv("INFERYARDD_BIN", raising=False)
        monkeypatch.setattr(runtime_bootstrap.shutil, "which", lambda _name: None)
        monkeypatch.setattr(runtime_bootstrap, "resolve_platform_target", lambda: ("linux", "amd64"))
        state_dir = tmp_path / "state"
        state_dir.mkdir()
        outside = tmp_path / "outside"
        outside.mkdir()
        (state_dir / "runtime").symlink_to(outside, target_is_directory=True)
        asset = runtime_artifact.official_asset_name("0.0.46", "linux", "amd64")
        sums_url, bin_url = runtime_artifact.official_release_urls("0.0.46", asset)
        payload = b"bin"
        routes = {
            sums_url: f"{hashlib.sha256(payload).hexdigest()}  {asset}\n".encode("utf-8"),
            bin_url: payload,
        }
        with pytest.raises(RPCError) as sym_err:
            runtime_bootstrap.ensure_inferyardd(
                state_dir, version="0.0.46", fetcher=lambda url, _p: routes[url]
            )
        assert sym_err.value.code == "runtime_symlink_refused"


def test_run_inferyardd_agent_and_dispatcher_delegation(
    tmp_path: Path, monkeypatch: pytest.MonkeyPatch, capsys: pytest.CaptureFixture[str]
) -> None:
    state_dir = tmp_path / "node-state"
    state_dir.mkdir()
    write_json(state_dir / "agent_config.json", {"schema_version": 1, "node_id": "n1", "hub_addrs": ["127.0.0.1:48860"]})
    bin_path = _make_bin(tmp_path / "bin" / runtime_bootstrap.binary_name(), supports_hub=True)
    monkeypatch.setenv("INFERYARDD_BIN", str(bin_path))
    monkeypatch.delenv("INFERYARD_PYTHON", raising=False)

    captured: list[tuple[list[str], dict[str, str]]] = []

    def fake_runner(argv: list[str], env: dict[str, str]) -> int:
        captured.append((list(argv), dict(env)))
        return 0

    if os.name == "nt":
        monkeypatch.setattr(runtime_bootstrap, "_supports_hub_flag", lambda _p: True)
    rc = runtime_bootstrap.run_inferyardd_agent(
        state_dir,
        hubs=["127.0.0.1:48860,10.0.0.2:48860", "127.0.0.1:48860"],
        runner=fake_runner,
    )
    assert rc == 0
    assert len(captured) == 1
    argv, env = captured[0]
    assert argv == [
        str(bin_path.resolve()),
        "node",
        "connect",
        "--state-dir",
        str(state_dir.resolve()),
        "--hub",
        "127.0.0.1:48860",
        "--hub",
        "10.0.0.2:48860",
    ]
    assert env["INFERYARD_PYTHON"] == sys.executable
    persisted = json.loads((state_dir / "agent_config.json").read_text(encoding="utf-8"))
    assert persisted["python_executable"] == sys.executable

    # Dispatcher "agent run" maps exit code 0, non-zero exit, and RPCError cleanly.
    monkeypatch.setattr(runtime_bootstrap, "run_inferyardd_agent", lambda _s, hubs=(): 0)
    code_ok, res_ok = dispatcher.execute(CommandRequest("agent run", state_dir=state_dir))
    assert (code_ok, res_ok.status) == (0, "stopped")

    monkeypatch.setattr(runtime_bootstrap, "run_inferyardd_agent", lambda _s, hubs=(): 7)
    code_fail, res_fail = dispatcher.execute(CommandRequest("agent run", state_dir=state_dir))
    assert (code_fail, res_fail.status, res_fail.limitations) == (3, "failed", ("agent_exited",))
    assert res_fail.details == {"exit_code": 7}

    monkeypatch.setattr(runtime_bootstrap, "run_inferyardd_agent", lambda _s, hubs=(): 130)
    code_int, res_int = dispatcher.execute(CommandRequest("agent run", state_dir=state_dir))
    assert (code_int, res_int.status, res_int.limitations) == (130, "failed", ("agent_exited",))
    assert res_int.details == {"exit_code": 130}

    # Public CLI entrypoint must not crash with RuntimeError when Windows wrapper returns exit 1.
    from inferyard.cli import main as cli_main

    monkeypatch.setattr(runtime_bootstrap, "run_inferyardd_agent", lambda _s, hubs=(): 1)
    cli_code = cli_main(["agent", "run", "--state-dir", str(state_dir), "--json"])
    out_doc = json.loads(capsys.readouterr().out)
    assert cli_code == 3
    assert out_doc["status"] == "failed"
    assert out_doc["limitations"] == ["agent_exited"]
    assert out_doc["details"] == {"exit_code": 1}

    def boom(_s: Path, hubs=()) -> int:
        raise RPCError("inferyardd_not_found", "missing binary")

    monkeypatch.setattr(runtime_bootstrap, "run_inferyardd_agent", boom)
    code_blk, res_blk = dispatcher.execute(CommandRequest("agent run", state_dir=state_dir))
    assert (code_blk, res_blk.status, res_blk.limitations) == (2, "blocked", ("inferyardd_not_found",))

    # Dispatcher "agent install-autostart" persists python_executable on legacy v0.0.45 configs
    # and passes connect_command into AutostartManager.install.
    legacy_state = tmp_path / "legacy-v045-state"
    legacy_state.mkdir()
    write_json(legacy_state / "agent_config.json", {"schema_version": 1, "node_id": "node-legacy"})
    installed_cmds: list[list[str] | None] = []

    class FakeAutostartManager:
        def __init__(self, _state_dir: Path) -> None:
            pass

        def install(self, *, activate: bool = True, command: list[str] | None = None) -> dict:
            installed_cmds.append(command)
            return {"mode": "fake", "command": command}

    monkeypatch.setattr(autostart, "AutostartManager", FakeAutostartManager)
    code_ins, res_ins = dispatcher.execute(
        CommandRequest("agent install-autostart", state_dir=legacy_state)
    )
    assert code_ins == 0 and res_ins.status == "installed"
    assert installed_cmds == [[str(bin_path.resolve()), "node", "connect", "--state-dir", str(legacy_state)]]
    assert (legacy_state / "autostart.json").is_file()
    legacy_cfg = json.loads((legacy_state / "agent_config.json").read_text(encoding="utf-8"))
    assert legacy_cfg["python_executable"] == sys.executable

    # join._install_join_autostart converts RPCError to PairingError and honors injected manager.
    injected_calls: list[str] = []

    class InjectedMgr:
        def install(self) -> dict:
            injected_calls.append("called")
            return {"mode": "injected"}

    assert join_mod._install_join_autostart(state_dir, InjectedMgr()) == {"mode": "injected"}  # type: ignore[arg-type]
    assert injected_calls == ["called"]

    monkeypatch.setattr(
        runtime_bootstrap,
        "ensure_inferyardd",
        lambda _s: (_ for _ in ()).throw(RPCError("runtime_download_failed", "offline")),
    )
    with pytest.raises(join_mod.PairingError) as pair_err:
        join_mod._install_join_autostart(state_dir, None)
    assert pair_err.value.reason == "runtime_download_failed"


def test_autostart_manifests_render_all_platforms_without_host_side_effects(
    tmp_path: Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    """INV-NODE-04: macOS, Linux, and Windows autostart manifests target inferyardd node connect."""
    state_dir = tmp_path / "isolated-node"
    state_dir.mkdir()
    staged = write_executable(state_dir / "runtime" / "0.0.46" / runtime_bootstrap.binary_name())
    monkeypatch.delenv("INFERYARDD_BIN", raising=False)
    monkeypatch.setattr(runtime_bootstrap.shutil, "which", lambda _name: None)

    expected_argv = [str(staged.resolve()), "node", "connect", "--state-dir", str(state_dir)]

    plist = autostart.launch_agent(state_dir)
    assert plist["Label"] == "io.inferyard.agent"
    assert plist["ProgramArguments"] == expected_argv
    encoded = plistlib.dumps(plist)
    assert plistlib.loads(encoded)["ProgramArguments"] == expected_argv

    unit = autostart.systemd_unit(state_dir)
    systemd_exec_state_dir = (
        str(state_dir)
        .replace("\\", "\\\\")
        .replace('"', '\\"')
        .replace("%", "%%")
        .replace("$", "$$")
    )
    systemd_wd = str(state_dir).replace("%", "%%")
    assert (
        "ExecStart=" in unit
        and "node" in unit
        and "connect" in unit
        and systemd_exec_state_dir in unit
        and f"WorkingDirectory={systemd_wd}\n" in unit
        and 'WorkingDirectory="' not in unit
    )

    script = autostart.fallback_script(state_dir)
    assert script.startswith("#!/bin/sh\n") and "node connect --state-dir" in script and str(state_dir) in script

    reg_cmd = autostart.windows_run_command(state_dir, registry_key=r"HKCU\Software\InferYardTest")
    assert reg_cmd[:3] == ["reg", "add", r"HKCU\Software\InferYardTest"]
    assert any("node connect --state-dir" in part and str(state_dir) in part for part in reg_cmd)

    # AutostartManager.install(activate=False, command=...) renders all 3 OS targets cleanly.
    explicit_cmd = ["/opt/inferyard/inferyardd", "node", "connect", "--state-dir", str(state_dir)]
    mac_dir = tmp_path / "launch-agents"
    mac_res = autostart.AutostartManager(
        state_dir, system="Darwin", directories={"launch_agents": mac_dir}
    ).install(activate=False, command=explicit_cmd)
    assert mac_res["mode"] == "launch_agent"
    assert plistlib.loads(Path(mac_res["path"]).read_bytes())["ProgramArguments"] == explicit_cmd

    sd_dir = tmp_path / "systemd"
    sd_res = autostart.AutostartManager(
        state_dir, system="Linux", directories={"systemd": sd_dir}
    ).install(activate=False, command=explicit_cmd)
    assert sd_res["mode"] == "systemd_user"
    assert '"/opt/inferyard/inferyardd" "node" "connect"' in Path(sd_res["path"]).read_text(encoding="utf-8")

    fb_dir = tmp_path / "fallback"
    fb_res = autostart.AutostartManager(
        state_dir, system="Linux", directories={"fallback": fb_dir}
    ).install(activate=False, command=explicit_cmd)
    assert fb_res["mode"] == "background_script"
    assert "/opt/inferyard/inferyardd node connect --state-dir" in Path(fb_res["path"]).read_text(encoding="utf-8")

    win_res = autostart.AutostartManager(
        state_dir, system="Windows", registry_key=r"HKCU\Software\InferYardTest"
    ).install(activate=False, command=explicit_cmd)
    assert win_res["mode"] == "registry_run"
    assert any("/opt/inferyard/inferyardd node connect --state-dir" in part for part in win_res["command"])

    # Without any local inferyardd, agent_command falls back to Python delegation entrypoint.
    empty_state = tmp_path / "empty-node"
    empty_state.mkdir()
    fallback_argv = autostart.agent_command(empty_state)
    assert fallback_argv[1:] == ["-m", "inferyard", "agent", "run", "--state-dir", str(empty_state)]


def test_hub_override_skips_legacy_v046_binary_and_fails_closed_on_explicit_env(
    tmp_path: Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    monkeypatch.delenv("INFERYARDD_BIN", raising=False)
    monkeypatch.setattr(runtime_bootstrap.shutil, "which", lambda _name: None)

    state_dir = tmp_path / "mixed-state"
    state_dir.mkdir()
    bin_name = runtime_bootstrap.binary_name()
    legacy_v046 = _make_bin(state_dir / "runtime" / "0.0.46" / bin_name, supports_hub=False)
    newer_v047 = _make_bin(state_dir / "runtime" / "0.0.47" / bin_name, supports_hub=True)
    write_json(state_dir / "migration.json", {"staged_binary": str(legacy_v046)})
    if os.name == "nt":
        monkeypatch.setattr(
            runtime_bootstrap,
            "_supports_hub_flag",
            lambda path: path.resolve() == newer_v047.resolve(),
        )

    # Without --hub, newest runtime/ binary (0.0.47) beats stale migration.json (0.0.46).
    assert runtime_bootstrap.find_local_inferyardd(state_dir) == newer_v047.resolve()

    # With --hub, v0.0.46 is skipped in favor of v0.0.47 that supports --hub.
    assert (
        runtime_bootstrap.find_local_inferyardd(state_dir, require_hub_flag=True)
        == newer_v047.resolve()
    )

    # If only v0.0.46 exists locally: without --hub it is found, with --hub it is skipped.
    newer_v047.unlink()
    assert runtime_bootstrap.find_local_inferyardd(state_dir) == legacy_v046.resolve()
    assert runtime_bootstrap.find_local_inferyardd(state_dir, require_hub_flag=True) is None

    # Upgrading CLI to 0.0.47 stages 0.0.47 over cached 0.0.46 and updates migration.json.
    monkeypatch.setattr(runtime_bootstrap, "__version__", "0.0.47")
    monkeypatch.setattr(runtime_bootstrap, "resolve_platform_target", lambda: ("linux", "amd64"))
    asset_47 = runtime_artifact.official_asset_name("0.0.47", "linux", "amd64")
    sums_url_47, bin_url_47 = runtime_artifact.official_release_urls("0.0.47", asset_47)
    bin_47_bytes = b"#!/bin/sh\necho '  -hub value' >&2\nexit 0\n"
    sums_47_bytes = f"{hashlib.sha256(bin_47_bytes).hexdigest()}  {asset_47}\n".encode("utf-8")
    routes_47 = {sums_url_47: sums_47_bytes, bin_url_47: bin_47_bytes}
    staged_47 = runtime_bootstrap.ensure_inferyardd(
        state_dir, fetcher=lambda url, _proxy: routes_47[url]
    )
    assert staged_47 == (state_dir / "runtime" / "0.0.47" / "inferyardd").resolve()
    mig_after = json.loads((state_dir / "migration.json").read_text(encoding="utf-8"))
    assert mig_after["staged_binary"] == str(staged_47)

    # Offline restart falls back gracefully to cached v0.0.46 when download fails and no --hub required.
    staged_47.unlink()
    monkeypatch.setattr(
        runtime_bootstrap,
        "fetch_trusted_bytes",
        lambda _url, proxy=None: (_ for _ in ()).throw(RPCError("runtime_download_failed", "offline")),
    )
    assert runtime_bootstrap.ensure_inferyardd(state_dir) == legacy_v046.resolve()

    # Explicit INFERYARDD_BIN pointing to a v0.0.46 binary fails closed when --hub is requested.
    monkeypatch.setenv("INFERYARDD_BIN", str(legacy_v046))
    with pytest.raises(RPCError) as err:
        runtime_bootstrap.find_local_inferyardd(state_dir, require_hub_flag=True)
    assert err.value.code == "inferyardd_hub_flag_unsupported"
