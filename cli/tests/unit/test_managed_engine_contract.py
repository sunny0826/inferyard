"""Contract tests for unified managed-engine receipts, `engine prepare-venv`, and `assets scan`."""

from __future__ import annotations

import json
import os
import subprocess
from pathlib import Path

import pytest

from inferyard.application import asset_scan as asset_scan_app
from inferyard.application.preparation import execute_engine_prepare_venv
from inferyard.application.types import CommandRequest
from inferyard.cli import main as cli_main
from inferyard.node.engine_venv import install_managed_venv
from inferyard.provisioning import engine_prepare
from inferyard.provisioning.managed_engine_receipt import (
    MANAGED_ENGINE_DEFINITION,
    MANAGED_ENGINE_RECEIPT_NAME,
    read_managed_engine_receipt,
)
from inferyard.provisioning.preparation_io import PreparationError
from tests.factories import (
    FakeHTTPClient,
    tar_gz_bytes,
    venv_python,
    write_dist_metadata,
    write_executable,
    write_installation,
    write_json,
    zip_bytes,
)


def test_prepare_venv_fresh_and_upgrade_writes_unified_receipt(tmp_path: Path, monkeypatch):
    dest = tmp_path / "engines" / "vllm-0.31.0"
    calls: list[tuple[list[str], dict]] = []

    def fake_run(cmd, **kwargs):
        calls.append((list(cmd), dict(kwargs)))
        if cmd[1] == "venv":
            write_executable(venv_python(dest))
        elif cmd[1:3] == ["pip", "install"]:
            ver = "0.32.0" if "--upgrade" in cmd else "0.31.0+cpu"
            site = dest / "venv" / "lib" / "python3.12" / "site-packages"
            for old in site.glob("vllm-*.dist-info"):
                for f in old.iterdir():
                    f.unlink()
                old.rmdir()
            write_dist_metadata(dest / "venv", "vllm", "vllm", ver)
        return subprocess.CompletedProcess(cmd, 0, "", "")

    monkeypatch.setattr("inferyard.provisioning.managed_venv.find_uv", lambda: "/usr/bin/uv")
    monkeypatch.setattr("inferyard.provisioning.managed_venv.subprocess.run", fake_run)

    raw_wheel = "https://user:secret@example.invalid/wheels/vllm_metal-0.31.0-cp312-macosx_arm64.whl?token=topsecret#frag"
    code, res = execute_engine_prepare_venv(
        CommandRequest(
            "engine prepare-venv", family="vllm", out=dest, venv_packages=["vllm==0.31.0"],
            venv_wheel_urls=[raw_wheel], venv_python="3.12",
            engine_release_id="vllm-0.31.0", engine_build_id="engine-vllm-macos-arm64",
        )
    )
    assert code == 0 and res.status == "prepared" and res.details["version"] == "0.31.0+cpu"
    assert any(raw_wheel in cmd for cmd, _ in calls)
    assert all(kw.get("stdin") == subprocess.DEVNULL and (kw.get("timeout") or 0) > 0 for _, kw in calls)

    receipt = read_managed_engine_receipt(dest)
    assert receipt is not None
    assert (receipt["definition"], receipt["family"], receipt["install_mode"], receipt["version"]) == (
        MANAGED_ENGINE_DEFINITION, "vllm", "managed_venv", "0.31.0+cpu",
    )
    assert (receipt["release_id"], receipt["build_id"]) == ("vllm-0.31.0", "engine-vllm-macos-arm64")
    assert receipt["source_url"] == "https://example.invalid/wheels/vllm_metal-0.31.0-cp312-macosx_arm64.whl"
    raw_receipt = (dest / MANAGED_ENGINE_RECEIPT_NAME).read_text(encoding="utf-8")
    assert "secret" not in raw_receipt and "topsecret" not in raw_receipt and receipt["installed_at"].endswith("Z")
    assert json.loads((dest / "installation.json").read_text(encoding="utf-8"))["version"] == "0.31.0+cpu"
    original_installed_at = receipt["installed_at"]

    code_up, res_up = execute_engine_prepare_venv(
        CommandRequest("engine prepare-venv", family="vllm", out=dest, venv_packages=["vllm"], upgrade_venv=True)
    )
    assert code_up == 0 and res_up.details["version"] == "0.32.0"
    receipt_up = read_managed_engine_receipt(dest)
    assert receipt_up is not None
    assert (receipt_up["version"], receipt_up["release_id"], receipt_up["build_id"], receipt_up["installed_at"]) == (
        "0.32.0", "vllm-0.31.0", "engine-vllm-macos-arm64", original_installed_at,
    )
    assert json.loads((dest / "installation.json").read_text(encoding="utf-8"))["version"] == "0.32.0"
    assert any(cmd[1] == "venv" for cmd, _ in calls) and any("--upgrade" in cmd for cmd, _ in calls)


def test_prepare_venv_validation_and_partial_cleanup(tmp_path: Path, monkeypatch):
    dest = tmp_path / "engines" / "mlx-fail"
    for req in (
        CommandRequest("engine prepare-venv", family="mlx-lm", out=dest),
        CommandRequest("engine prepare-venv", family="mlx-lm", out=dest, venv_packages=["--extra-index-url=http://evil"]),
    ):
        code, res = execute_engine_prepare_venv(req)
        assert code == 2 and res.limitations == ("invalid_input",) and not dest.exists()

    def failing_run(cmd, **_kwargs):
        if cmd[1] == "venv":
            write_executable(venv_python(dest))
            return subprocess.CompletedProcess(cmd, 0, "", "")
        raise subprocess.CalledProcessError(1, cmd, stderr="No matching distribution")

    monkeypatch.setattr("inferyard.provisioning.managed_venv.find_uv", lambda: "/usr/bin/uv")
    monkeypatch.setattr("inferyard.provisioning.managed_venv.subprocess.run", failing_run)
    code_err, res_err = execute_engine_prepare_venv(
        CommandRequest("engine prepare-venv", family="mlx-lm", out=dest, venv_packages=["mlx-lm==99.0.0"])
    )
    assert code_err == 2 and res_err.limitations == ("engine_install_failed",) and not dest.exists()

    timed_out = tmp_path / "engines" / "mlx-timeout"

    def timeout_run(cmd, **kwargs):
        assert kwargs["stdin"] == subprocess.DEVNULL and kwargs["timeout"] > 0
        raise subprocess.TimeoutExpired(cmd, kwargs["timeout"])

    monkeypatch.setattr("inferyard.provisioning.managed_venv.subprocess.run", timeout_run)
    code_to, res_to = execute_engine_prepare_venv(
        CommandRequest("engine prepare-venv", family="mlx-lm", out=timed_out, venv_packages=["mlx-lm"])
    )
    assert code_to == 2 and res_to.limitations == ("engine_install_failed",)
    assert res_to.details == {"failure_cause": "uv_timeout"} and not timed_out.exists()

    dep_only = tmp_path / "engines" / "mlx-dep-only"

    def dep_only_run(cmd, **_kwargs):
        if cmd[1] == "venv":
            write_executable(venv_python(dep_only))
        elif cmd[1:3] == ["pip", "install"]:
            write_dist_metadata(dep_only / "venv", "mlx", "mlx", "0.25.0")
        return subprocess.CompletedProcess(cmd, 0, "", "")

    monkeypatch.setattr("inferyard.provisioning.managed_venv.subprocess.run", dep_only_run)
    code_dep, res_dep = execute_engine_prepare_venv(
        CommandRequest("engine prepare-venv", family="mlx-lm", out=dep_only, venv_wheel_urls=["https://example.invalid/mlx-0.25.0-cp312-macosx_arm64.whl"])
    )
    assert code_dep == 2 and res_dep.limitations == ("engine_install_failed",)
    assert res_dep.details == {"failure_cause": "engine_package_missing:mlx-lm"} and not dep_only.exists()

    if os.name != "nt":
        real_dir = tmp_path / "engines" / "real-mlx"
        real_py = write_executable(venv_python(real_dir))
        write_json(real_dir / "installation.json", {"family": "mlx-lm", "executable": str(real_py)})
        link_dir = tmp_path / "engines" / "current-mlx"
        link_dir.symlink_to(real_dir)
        called = False

        def unexpected_run(cmd, **_kwargs):
            nonlocal called
            called = True
            return subprocess.CompletedProcess(cmd, 0, "", "")

        monkeypatch.setattr("inferyard.provisioning.managed_venv.subprocess.run", unexpected_run)
        code_sym, res_sym = execute_engine_prepare_venv(
            CommandRequest("engine prepare-venv", family="mlx-lm", out=link_dir, venv_packages=["mlx-lm"], upgrade_venv=True)
        )
        assert code_sym == 2 and res_sym.limitations == ("invalid_input",) and called is False


def test_node_install_managed_venv_self_heals_missing_receipt_on_upgrade(tmp_path: Path, monkeypatch):
    dest = tmp_path / "engines" / "mlx-lm-0.32.2"
    venv_py = write_executable(venv_python(dest))
    write_installation(dest, "mlx-lm", venv_py, runtime_roots=[dest / "venv"], version="0.31.0")

    def fake_run(cmd, **_kwargs):
        write_dist_metadata(dest / "venv", "mlx_lm", "mlx-lm", "0.32.2")
        return subprocess.CompletedProcess(cmd, 0, "", "")

    monkeypatch.setattr("inferyard.node.engine_venv.find_uv", lambda: "/usr/bin/uv")
    monkeypatch.setattr("inferyard.node.engine_venv.subprocess.run", fake_run)
    result = install_managed_venv(
        dest, {"family": "mlx-lm", "packages": ["mlx-lm"], "install_mode": "managed_venv"},
        progress_stream=False, upgrade=True,
    )
    assert result["version"] == "0.32.2"
    receipt = read_managed_engine_receipt(dest)
    assert receipt is not None and (receipt["family"], receipt["install_mode"], receipt["version"]) == ("mlx-lm", "managed_venv", "0.32.2")


def test_engine_prepare_writes_managed_receipt_for_llama_and_ninfer_and_blocks_smuggled_receipt(
    tmp_path: Path,
):
    (tmp_path / "engines").mkdir(parents=True)
    llama_url = "https://github.com/PrismML-Eng/llama.cpp/releases/download/prism-b12232-f702476/llama-prism-b12232-bin-macos-arm64.tar.gz"
    llama_out = tmp_path / "engines" / "llama-prism"
    engine_prepare.prepare(
        llama_url, llama_out,
        client=FakeHTTPClient({llama_url: tar_gz_bytes([("llama-prism/llama-server", b"#!/bin/sh\nexit 0\n", 0o755)])}),
    )
    llama_receipt = read_managed_engine_receipt(llama_out)
    assert llama_receipt is not None
    assert (llama_receipt["family"], llama_receipt["install_mode"], llama_receipt["version"], llama_receipt["source_url"]) == (
        "llama-cpp", "binary", "prism-b12232-f702476", llama_url,
    )

    ninfer_url = "https://github.com/kvmem/kvmem/releases/download/v0.4.2/ninfer-linux-x64.tar.gz"
    ninfer_out = tmp_path / "engines" / "ninfer-0.4.2"
    engine_prepare.prepare(
        ninfer_url, ninfer_out,
        client=FakeHTTPClient({ninfer_url: tar_gz_bytes([("ninfer-serve", b"#!/bin/sh\nexit 0\n", 0o755)])}),
    )
    ninfer_receipt = read_managed_engine_receipt(ninfer_out)
    assert ninfer_receipt is not None and (ninfer_receipt["family"], ninfer_receipt["install_mode"], ninfer_receipt["version"]) == ("ninfer", "binary", "v0.4.2")
    assert (ninfer_out / "installation.json").is_file()

    smuggled = b'{"definition":"inferyard-managed-engine.v1"}'
    for stem, member in (
        ("smuggle", MANAGED_ENGINE_RECEIPT_NAME),
        ("nested-receipt", f"llama-wrap/{MANAGED_ENGINE_RECEIPT_NAME}"),
        ("nested-prepare", "llama-wrap/engine-prepare.json"),
    ):
        for ext, payload in (
            (".tar.gz", tar_gz_bytes([("llama-wrap/llama-server", b"bin", 0o755), (member, smuggled, 0o644)])),
            (".zip", zip_bytes({"llama-wrap/llama-server": b"bin", member: smuggled})),
        ):
            name = f"{stem}{ext}"
            url = f"https://example.test/{name}"
            with pytest.raises(PreparationError, match="unsafe_archive_entry"):
                engine_prepare.prepare(url, tmp_path / f"bad-{name}", client=FakeHTTPClient({url: payload}))


def test_cli_assets_scan_discovers_managed_installations_and_respects_meta_flag(tmp_path: Path, capsys):
    engines = tmp_path / "engines"
    llama_dir = engines / "llama-cpp-b12887"
    llama_bin = write_executable(llama_dir / "llama-server")
    write_json(llama_dir / MANAGED_ENGINE_RECEIPT_NAME, {"definition": MANAGED_ENGINE_DEFINITION, "family": "llama-cpp", "version": "b12887", "install_mode": "binary"})

    vllm_dir = engines / "vllm-0.31.0"
    vllm_py = write_executable(venv_python(vllm_dir))
    write_dist_metadata(vllm_dir / "venv", "vllm", "vllm", "0.31.0+cpu")
    write_json(vllm_dir / "installation.json", {"family": "vllm", "executable": str(vllm_py)})
    write_json(vllm_dir / MANAGED_ENGINE_RECEIPT_NAME, {"definition": MANAGED_ENGINE_DEFINITION, "family": "vllm", "version": "0.31.0+cpu", "install_mode": "managed_venv"})

    ext_bin = write_executable(tmp_path / "homebrew" / "llama-server")
    ext_wrap = engines / "llama-cpp-upstream-1.1.0"
    write_json(ext_wrap / "installation.json", {"family": "llama-cpp", "executable": str(ext_bin)})

    code_basic, res_basic = asset_scan_app.execute(CommandRequest("assets scan", engine_roots=[engines]))
    assert code_basic == 0
    assert {e["path"] for e in res_basic.details["engines"]} == {str(llama_bin.resolve()), str((vllm_dir / "installation.json").resolve())}
    assert all(set(item.keys()) == {"path", "receipt", "modified_ns"} for item in res_basic.details["engines"])

    assert cli_main(["assets", "scan", "--engine-root", str(engines), "--include-engine-meta"]) == 0
    by_path = {item["path"]: item for item in json.loads(capsys.readouterr().out)["details"]["engines"]}
    llama_meta = by_path[str(llama_bin.resolve())]
    assert (llama_meta["family"], llama_meta["version"], llama_meta["managed"], llama_meta["deletable"]) == ("llama-cpp", "b12887", True, True)
    vllm_meta = by_path[str((vllm_dir / "installation.json").resolve())]
    assert (vllm_meta["family"], vllm_meta["version"], vllm_meta["install_mode"], vllm_meta["managed"], vllm_meta["deletable"]) == (
        "vllm", "0.31.0+cpu", "managed_venv", True, True,
    )
    assert str((ext_wrap / "installation.json").resolve()) not in by_path
