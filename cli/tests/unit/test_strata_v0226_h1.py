from __future__ import annotations

from pathlib import Path

import pytest

from inferyard.config.local_engines.strata_qwen4 import validate_qwen4_assets
from inferyard.platforms.local_engines.detect import build_installation
from inferyard.platforms.local_engines.detect_polystrata import (
    find_polystrata_engine_binaries,
    probe_polystrata_root,
    resolve_polystrata_server_script,
)
from inferyard.platforms.local_engines.strata_layout import versioned_terminal
from inferyard.provisioning.polystrata_prepare import _valid_model_configs
from inferyard.provisioning.preparation_io import PreparationError
from tests.factories import create_strata_layout, write_executable, write_gguf, write_json


def test_linux_and_windows_official_layouts_and_backend_selection(
    tmp_path: Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    linux = tmp_path / "linux"
    create_strata_layout(linux, "0.1.74-linux-x86_64-cuda", with_build_json=False)
    hip = write_executable(linux / "components/shapes/q4_lite/engine/0.1.74-linux-x86_64-hip/strata", b"binary")
    assert find_polystrata_engine_binaries(linux, platform_system="Linux", backend="hip")["strata"] == hip

    windows = tmp_path / "windows"
    python, engine, _ = create_strata_layout(
        windows, "0.1.74-windows-x86_64-cuda", windows=True, with_build_json=False
    )
    monkeypatch.setattr("platform.system", lambda: "Windows")
    monkeypatch.setattr("platform.machine", lambda: "AMD64")
    declaration = build_installation("strata", python)
    assert declaration["working_directory"] == str(windows)
    assert find_polystrata_engine_binaries(windows, platform_system="Windows") == {
        "strata": engine,
        "strata_q4": engine.parent / "strata-q4-lite.exe",
    }
    found: list[dict] = []
    assert probe_polystrata_root(windows, set(), found, preferred_python=python)


def test_terminal_current_has_priority_and_escape_is_rejected(tmp_path: Path) -> None:
    root = tmp_path / "strata"
    _, _, current = create_strata_layout(root, "0.1.74-macos-arm64-metal", with_build_json=False)
    newer = root / "terminal" / "0.1.75"
    (newer / "serve").mkdir(parents=True)
    (newer / "serve" / "server.py").write_text("# newer\n", encoding="utf-8")
    (newer / "setup.py").write_text("# newer\n", encoding="utf-8")
    (root / "terminal" / "current").symlink_to(current)
    assert versioned_terminal(root) == current
    assert resolve_polystrata_server_script(root) == current / "serve" / "server.py"

    (root / "terminal" / "current").unlink()
    outside = tmp_path / "outside"
    outside.mkdir()
    (root / "terminal" / "current").symlink_to(outside)
    assert versioned_terminal(root) == newer


def test_install_config_discovery_and_logical_component_reuse(
    tmp_path: Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    monkeypatch.setattr("platform.system", lambda: "Darwin")
    monkeypatch.setattr("platform.machine", lambda: "arm64")
    root = tmp_path / "strata"
    create_strata_layout(root, "0.1.74-macos-arm64-metal", with_build_json=False)
    data = root / "Strata-data"
    experts = data / "Qwen4-35B-A3B-Compact.strata"
    experts.write_bytes(b"experts")
    gguf = write_gguf(
        data / "Compact.gguf",
        {
            "general.architecture": "qwen4exp",
            "qwen4exp.strata_experts": str(experts),
            "qwen4exp.strata_tier": "compact",
        },
    )
    pack = data / "pack"
    pack.mkdir()
    ple = data / "ple.gguf"
    ple.write_bytes(b"ple")
    config = write_json(
        root / "install" / "strata-qwen4-35b-a3b-compact.json",
        {
            "exe": "component:strata-q4-lite",
            "args": ["--pack", str(pack), "--native", str(gguf), "--native-dense-gguf", str(gguf), "--ple-gguf", str(ple)],
            "model_name": "qwen4-35b-a3b-compact",
            "arch": "qwen4exp_q4_lite",
        },
    )
    found: list[dict] = []
    assert probe_polystrata_root(root, set(), found)
    assert found[0]["model_configs"] == [str(config)]
    assert _valid_model_configs(root, data, system="Darwin") == [str(config)]


def test_ud_mtp_runtime_requires_dense_payload(tmp_path: Path) -> None:
    gguf = write_gguf(tmp_path / "trunk.gguf", {"general.architecture": "qwen4exp"})
    pack = tmp_path / "pack"
    pack.mkdir()
    ple = tmp_path / "ple.gguf"
    ple.write_bytes(b"ple")
    mtp = tmp_path / "mtp-rt"
    mtp.mkdir()
    payload = {
        "model_name": "qwen4-35b-a3b-ud-q4_k_xl",
        "arch": "qwen4exp_q4_lite",
        "args": ["--pack", str(pack), "--native-dense-gguf", str(gguf), "--ple-gguf", str(ple)],
        "qwen4_mtp": str(mtp),
    }

    def resolve(raw: str, _: tuple[Path, ...]) -> Path | None:
        path = Path(raw)
        return path.resolve() if path.exists() else None

    with pytest.raises(PreparationError, match="polystrata_config_model_missing"):
        validate_qwen4_assets(payload, gguf, (tmp_path,), resolve)
    (mtp / "dense.bin").write_bytes(b"runtime")
    validate_qwen4_assets(payload, gguf, (tmp_path,), resolve)
