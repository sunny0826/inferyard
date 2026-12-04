"""Unit tests for native OS preflight fast paths (IOKit, SMC hint cache, winreg, psutil listener)."""

from __future__ import annotations

import os
import socket
import stat
import subprocess
import sys
from pathlib import Path
from types import SimpleNamespace

import pytest

from inferyard.errors import PreflightError
from inferyard.platforms import device_gpu, identity
from inferyard.platforms.device_gpu_windows import amd_windows_snapshot as win_amd_probe


class _FakeRegKey:
    def __init__(self, subkeys: dict[str, dict[str, object]] | None = None, values: dict[str, object] | None = None):
        self.subkeys = subkeys or {}
        self.values = values or {}

    def __enter__(self):
        return self

    def __exit__(self, *_args):
        return False


def _make_fake_winreg(adapters: dict[str, dict[str, object]]):
    root = _FakeRegKey(subkeys={k: _FakeRegKey(values=v) for k, v in adapters.items()})

    def open_key(base, sub_key):
        if isinstance(base, _FakeRegKey):
            if sub_key not in base.subkeys:
                raise OSError("subkey missing")
            return base.subkeys[sub_key]
        if "4d36e968-e325-11ce-bfc1-08002be10318" in sub_key:
            return root
        raise OSError("key missing")

    def enum_key(key_obj, index):
        names = list(key_obj.subkeys.keys())
        if index >= len(names):
            raise OSError("no more items")
        return names[index]

    def query_value_ex(key_obj, name):
        if name not in key_obj.values:
            raise OSError("value missing")
        return key_obj.values[name], 1

    return SimpleNamespace(
        HKEY_LOCAL_MACHINE=1,
        OpenKey=open_key,
        EnumKey=enum_key,
        QueryValueEx=query_value_ex,
    )


def test_windows_winreg_gpu_probe_avoids_powershell(monkeypatch: pytest.MonkeyPatch) -> None:
    monkeypatch.setattr(
        "inferyard.platforms.device_gpu_windows.subprocess.run",
        lambda *_a, **_kw: (_ for _ in ()).throw(AssertionError("PowerShell must not run")),
    )
    fake_amd = _make_fake_winreg(
        {
            "0000": {
                "DriverDesc": "NVIDIA GeForce RTX 4090",
                "DriverVersion": "32.0.15.6094",
                "MatchingDeviceId": r"PCI\VEN_10DE&DEV_2684",
            },
            "0001": {
                "DriverDesc": "AMD Radeon RX 7900 XTX",
                "DriverVersion": "31.0.24033.1003",
                "MatchingDeviceId": r"pci\ven_1002&dev_744c&rev_c8",
            },
            "Properties": {"DriverDesc": "Ignored Non-Numeric Subkey"},
        }
    )
    observed = win_amd_probe(device_gpu._AMD_PCI_ARCH, winreg_mod=fake_amd)
    assert observed["status"] == "observed"
    assert observed["source"] == "winreg_display_class"
    assert len(observed["devices"]) == 1
    dev = observed["devices"][0]
    assert dev["name"] == "AMD Radeon RX 7900 XTX"
    assert dev["pci_device_id"] == "0x744c"
    assert dev["arch_family"] == "gfx1100"
    assert dev["driver_version"] == "31.0.24033.1003"

    nvidia_only = _make_fake_winreg(
        {
            "0000": {
                "DriverDesc": "NVIDIA GeForce RTX 4070",
                "DriverVersion": "32.0.15.6094",
                "MatchingDeviceId": r"PCI\VEN_10DE&DEV_2786",
            }
        }
    )
    none_amd = win_amd_probe(device_gpu._AMD_PCI_ARCH, winreg_mod=nvidia_only)
    assert none_amd == {"status": "unavailable", "reason": "no_amd_devices", "devices": []}

    # Even if winreg fails, allow_powershell=False (used when nvidia-smi already succeeded) skips PowerShell.
    broken_reg = SimpleNamespace(
        HKEY_LOCAL_MACHINE=1,
        OpenKey=lambda *_a: (_ for _ in ()).throw(OSError("denied")),
    )
    skipped = win_amd_probe(
        device_gpu._AMD_PCI_ARCH, winreg_mod=broken_reg, allow_powershell=False
    )
    assert skipped == {"status": "unavailable", "reason": "no_amd_devices", "devices": []}


def test_nvidia_snapshot_ttl_cache_deduplicates_subprocess_calls(
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    calls = 0

    def fake_which(name: str) -> str | None:
        return "/usr/bin/nvidia-smi" if name == "nvidia-smi" else None

    def fake_run(*_args, **_kwargs):
        nonlocal calls
        calls += 1
        return SimpleNamespace(
            returncode=0,
            stdout="0, NVIDIA GeForce RTX 4080, 560.35, 16376, 15000, 5, 42, 18.5, 8.9\n",
            stderr="",
        )

    monkeypatch.setattr(device_gpu, "_NVIDIA_CACHE", None)
    monkeypatch.setattr(device_gpu.shutil, "which", fake_which)
    monkeypatch.setattr(device_gpu.subprocess, "run", fake_run)

    first = device_gpu.nvidia_snapshot()
    second = device_gpu.nvidia_snapshot()
    assert calls == 1
    assert first["status"] == "observed"
    assert second == first
    # Mutating returned dict must not corrupt cached snapshot.
    first["devices"][0]["name"] = "mutated"
    assert device_gpu.nvidia_snapshot()["devices"][0]["name"] == "NVIDIA GeForce RTX 4080"


def test_cached_hash_file_reuses_and_invalidates_on_change(
    tmp_path: Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    target = tmp_path / "engine.bin"
    target.write_bytes(b"version-1")

    calls = 0
    real_hash = identity.hash_file

    def counting_hash(path: Path, expected: str | None = None):
        nonlocal calls
        calls += 1
        return real_hash(path, expected)

    monkeypatch.setattr(identity, "hash_file", counting_hash)
    h1 = identity.cached_hash_file(target)
    h2 = identity.cached_hash_file(target, h1.sha256)
    assert calls == 1
    assert h1.sha256 == h2.sha256

    with pytest.raises(PreflightError, match="identity_hash_mismatch"):
        identity.cached_hash_file(target, "0" * 64)

    target.write_bytes(b"version-2-modified")
    h3 = identity.cached_hash_file(target)
    assert calls == 2
    assert h3.sha256 != h1.sha256


@pytest.mark.skipif(sys.platform != "darwin", reason="Darwin native IOKit/SMC/psutil fast paths")
def test_darwin_iokit_smc_hint_cache_and_psutil_listener_without_subprocesses(
    tmp_path: Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    from inferyard.platforms import (
        device_macos,
        engine_fit_macos_listener,
        macos_gpu_iokit,
        macos_process,
        sensors_macos,
    )

    # 1. IOKit GPU observation without system_profiler subprocess
    macos_gpu_iokit._GPU_CACHE.clear()
    real_subproc = subprocess.run
    monkeypatch.setattr(
        device_macos.subprocess,
        "run",
        lambda *_a, **_kw: (_ for _ in ()).throw(AssertionError("subprocess must not run")),
    )
    snap = device_macos.snapshot()
    assert snap["cpu_model"]
    assert snap["memory_total_bytes"] > 0
    assert snap["mem_available_bytes"] is not None and snap["mem_available_bytes"] > 0
    assert snap["sources"]["memory_available_bytes"] == "host_statistics64:free+inactive"
    assert snap["apple_gpu"]["status"] == "observed"
    monkeypatch.setattr(device_macos.subprocess, "run", real_subproc)

    # 2. SMC 0600 hint cache creation, reuse, live timestamps, and permission tamper rejection
    hint_file = tmp_path / "smc-hint.json"
    s1 = sensors_macos.MacSensors(cache_path=hint_file)
    if s1.sources:
        assert hint_file.is_file()
        assert stat.S_IMODE(hint_file.lstat().st_mode) == 0o600
        s2 = sensors_macos.MacSensors(cache_path=hint_file)
        assert s2.metadata() == s1.metadata()
        samples = s2.collect("formal", "req-1")
        samples_next = s2.collect("formal", "req-2")
        assert len(samples) == len(s1.sources)
        assert samples_next[0]["read_started_ns"] > samples[0]["read_finished_ns"]
        assert samples_next[0]["request_id"] == "req-2"

        # Loosening permissions to 0644 invalidates hint cache and triggers clean re-scan + 0600 rewrite.
        os.chmod(hint_file, 0o644)
        assert sensors_macos._load_hint_keys(s1.client.entry_id, 128, cache_path=hint_file) is None
        s3 = sensors_macos.MacSensors(cache_path=hint_file)
        assert s3.metadata() == s1.metadata()
        assert stat.S_IMODE(hint_file.lstat().st_mode) == 0o600

    # 3. psutil listener records & unique_listener without lsof
    with socket.socket(socket.AF_INET, socket.SOCK_STREAM) as srv:
        srv.bind(("127.0.0.1", 0))
        srv.listen(1)
        port = srv.getsockname()[1]
        rows = macos_process.tcp_listener_records(os.getpid())
        assert any(macos_process.matching_listener(r, "127.0.0.1", port) for r in rows)
        engine_fit_macos_listener.unique_listener(os.getpid(), "127.0.0.1", port)
        with pytest.raises(PreflightError, match="engine_fit_listener_ambiguous_or_changed"):
            engine_fit_macos_listener.unique_listener(os.getpid() + 99999, "127.0.0.1", port)


def test_load_config_cache_invalidates_when_parent_directory_renamed(tmp_path: Path) -> None:
    from inferyard.config.loader import load_config

    fixtures_dir = Path(__file__).resolve().parents[1] / "fixtures"
    fixture_cfg = fixtures_dir / "config" / "valid.toml"
    ws_a = tmp_path / "ws_a"
    ws_a.mkdir()
    (ws_a / "bundle.json").write_bytes((fixtures_dir / "contracts" / "bundle.valid.json").read_bytes())
    (ws_a / "model.gguf").write_bytes(b"gguf")
    (ws_a / "llama-server").write_bytes(b"bin")
    raw_toml = fixture_cfg.read_text(encoding="utf-8")
    lines = []
    in_bundle = False
    for line in raw_toml.splitlines():
        if line.startswith("["):
            in_bundle = line.strip() == "[bundle]"
        if in_bundle and line.strip().startswith(("id =", "path =")):
            lines.append('path = "bundle.json"')
            continue
        lines.append(line)
    (ws_a / "config.toml").write_text("\n".join(lines) + "\n", encoding="utf-8")

    loaded_a = load_config(ws_a / "config.toml")
    assert loaded_a.config.to_dict()["bundle"]["path"] == str((ws_a / "bundle.json").resolve())

    ws_b = tmp_path / "ws_b"
    ws_a.rename(ws_b)
    loaded_b = load_config(ws_b / "config.toml")
    assert loaded_b.config.to_dict()["bundle"]["path"] == str((ws_b / "bundle.json").resolve())
