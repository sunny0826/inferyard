from __future__ import annotations

import json
import struct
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


def _exe(path: Path) -> Path:
    path.parent.mkdir(parents=True, exist_ok=True)
    path.write_bytes(b"binary")
    path.chmod(0o755)
    return path


def _root(path: Path, platform: str, *, windows: bool = False) -> tuple[Path, Path]:
    terminal = path / "terminal" / "0.1.74"
    (terminal / "serve").mkdir(parents=True)
    (terminal / "serve" / "server.py").write_text("# server\n", encoding="utf-8")
    (terminal / "setup.py").write_text("# setup\n", encoding="utf-8")
    python = _exe(terminal / "python" / ("python.exe" if windows else "bin/python3"))
    suffix = ".exe" if windows else ""
    engine = _exe(
        path
        / "components/shapes/q4_lite/engine"
        / platform
        / f"strata{suffix}"
    )
    _exe(engine.parent / f"strata-q4-lite{suffix}")
    (path / "Strata-data").mkdir()
    return python, engine


def _gguf(path: Path, metadata: dict[str, str]) -> Path:
    parts = [struct.pack("<4sIQQ", b"GGUF", 3, 1, len(metadata))]
    for key, value in metadata.items():
        kb, vb = key.encode(), value.encode()
        parts += [
            struct.pack("<Q", len(kb)) + kb,
            struct.pack("<IQ", 8, len(vb)) + vb,
        ]
    parts.append(b"tensors")
    path.parent.mkdir(parents=True, exist_ok=True)
    path.write_bytes(b"".join(parts))
    return path


def test_linux_and_windows_official_layouts_and_backend_selection(
    tmp_path: Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    linux = tmp_path / "linux"
    _root(linux, "0.1.74-linux-x86_64-cuda")
    hip = _exe(
        linux
        / "components/shapes/q4_lite/engine/0.1.74-linux-x86_64-hip/strata"
    )
    assert find_polystrata_engine_binaries(
        linux, platform_system="Linux", backend="hip"
    )["strata"] == hip

    windows = tmp_path / "windows"
    python, engine = _root(windows, "0.1.74-windows-x86_64-cuda", windows=True)
    monkeypatch.setattr("platform.system", lambda: "Windows")
    monkeypatch.setattr("platform.machine", lambda: "AMD64")
    declaration = build_installation("polystrata", python)
    assert declaration["working_directory"] == str(windows)
    assert find_polystrata_engine_binaries(windows, platform_system="Windows") == {
        "strata": engine,
        "strata_q4": engine.parent / "strata-q4-lite.exe",
    }
    found: list[dict] = []
    assert probe_polystrata_root(windows, set(), found, preferred_python=python)


def test_terminal_current_has_priority_and_escape_is_rejected(tmp_path: Path) -> None:
    root = tmp_path / "strata"
    _, _ = _root(root, "0.1.74-macos-arm64-metal")
    current = root / "terminal" / "0.1.74"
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
    _, _ = _root(root, "0.1.74-macos-arm64-metal")
    data = root / "Strata-data"
    experts = data / "Qwen4-35B-A3B-Compact.strata"
    experts.write_bytes(b"experts")
    gguf = _gguf(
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
    install = root / "install"
    install.mkdir()
    config = install / "strata-qwen4-35b-a3b-compact.json"
    config.write_text(
        json.dumps(
            {
                "exe": "component:strata-q4-lite",
                "args": [
                    "--pack",
                    str(pack),
                    "--native",
                    str(gguf),
                    "--native-dense-gguf",
                    str(gguf),
                    "--ple-gguf",
                    str(ple),
                ],
                "model_name": "qwen4-35b-a3b-compact",
                "arch": "qwen4exp_q4_lite",
            }
        ),
        encoding="utf-8",
    )
    found: list[dict] = []
    assert probe_polystrata_root(root, set(), found)
    assert found[0]["model_configs"] == [str(config)]
    assert _valid_model_configs(root, data, system="Darwin") == [str(config)]


def test_ud_mtp_runtime_requires_dense_payload(tmp_path: Path) -> None:
    gguf = _gguf(tmp_path / "trunk.gguf", {"general.architecture": "qwen4exp"})
    pack = tmp_path / "pack"
    pack.mkdir()
    ple = tmp_path / "ple.gguf"
    ple.write_bytes(b"ple")
    mtp = tmp_path / "mtp-rt"
    mtp.mkdir()
    payload = {
        "model_name": "qwen4-35b-a3b-ud-q4_k_xl",
        "arch": "qwen4exp_q4_lite",
        "args": [
            "--pack",
            str(pack),
            "--native-dense-gguf",
            str(gguf),
            "--ple-gguf",
            str(ple),
        ],
        "qwen4_mtp": str(mtp),
    }

    def resolve(raw: str, _: tuple[Path, ...]) -> Path | None:
        path = Path(raw)
        return path.resolve() if path.exists() else None

    with pytest.raises(PreparationError, match="polystrata_config_model_missing"):
        validate_qwen4_assets(payload, gguf, (tmp_path,), resolve)
    (mtp / "dense.bin").write_bytes(b"runtime")
    validate_qwen4_assets(payload, gguf, (tmp_path,), resolve)


def test_component_parent_symlink_escape_is_not_scanned(tmp_path: Path) -> None:
    root = tmp_path / "strata"
    _root(root, "0.1.74-macos-arm64-metal")
    outside = tmp_path / "outside"
    _root(outside, "0.1.74-macos-arm64-metal")
    parent = root / "components/shapes/q4_lite/engine"
    for child in parent.iterdir():
        child.rename(tmp_path / child.name)
    parent.rmdir()
    parent.symlink_to(outside / "components/shapes/q4_lite/engine")
    assert find_polystrata_engine_binaries(root, platform_system="Darwin") == {}
