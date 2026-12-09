"""Unit tests for managed venv engine installation/upgrade and engine prepare error forwarding."""

from __future__ import annotations

import json
import subprocess
from pathlib import Path

import pytest

from inferyard.application import preparation
from inferyard.application.types import CommandResult
from inferyard.config.serve_plan import read_installation
from inferyard.node import download_manager
from inferyard.node._common import RPCError
from inferyard.node.engine_venv import install_managed_venv
from tests.factories import (
    venv_python,
    write_dist_metadata,
    write_executable,
    write_installation,
)


def test_managed_venv_upgrade_produces_schema_valid_installation_json(tmp_path: Path, monkeypatch):
    dest = tmp_path / "workspace" / "engines" / "mlx-lm-latest"
    venv_py = write_executable(venv_python(dest))
    inst = write_installation(dest, "mlx-lm", venv_py, runtime_roots=[dest / "venv"], version="0.20.0")
    recorded_cmds: list[list[str]] = []

    def fake_run(cmd, **_kwargs):
        recorded_cmds.append(list(cmd))
        write_dist_metadata(dest / "venv", "mlx_lm", "mlx-lm", "0.25.0")

    monkeypatch.setattr("inferyard.node.engine_venv.find_uv", lambda: "/usr/bin/uv")
    monkeypatch.setattr("inferyard.node.engine_venv.subprocess.run", fake_run)

    result = install_managed_venv(
        dest,
        {"family": "mlx-lm", "packages": ["mlx-lm"], "install_mode": "managed_venv"},
        progress_stream=False,
        upgrade=True,
    )
    assert recorded_cmds == [["/usr/bin/uv", "pip", "install", "--upgrade", "--python", str(venv_py), "mlx-lm"]]
    assert result["version"] == "0.25.0"
    assert json.loads(inst.read_text(encoding="utf-8"))["version"] == "0.25.0"
    assert read_installation(inst)["version"] == "0.25.0"


def test_managed_venv_install_failure_reports_uv_stderr(tmp_path: Path, monkeypatch):
    def fake_run(cmd, **kwargs):
        assert kwargs["stderr"] == subprocess.PIPE
        raise subprocess.CalledProcessError(2, cmd, stderr="resolving\nNo solution for vllm\n")

    monkeypatch.setattr("inferyard.node.engine_venv.find_uv", lambda: "/usr/bin/uv")
    monkeypatch.setattr("inferyard.node.engine_venv.subprocess.run", fake_run)
    with pytest.raises(RPCError) as failure:
        install_managed_venv(
            tmp_path / "vllm-x",
            {"family": "vllm", "packages": ["vllm"], "install_mode": "managed_venv"},
            progress_stream=True,
        )
    assert (failure.value.code, failure.value.message) == ("engine_install_failed", "No solution for vllm")


def test_engine_prepare_failure_forwards_specific_cause(tmp_path: Path, monkeypatch):
    failed = CommandResult(
        "engine prepare",
        "error",
        limitations=("engine_acquire_incomplete",),
        details={"failure_stage": "download", "failure_cause": "rate_limited"},
    )
    monkeypatch.setattr(preparation, "execute_engine_prepare", lambda _request: (1, failed))
    params = {"source_url": "https://github.com/o/r/releases/download/v1/llama.tar.gz"}
    with pytest.raises(RPCError) as failure:
        download_manager._install_engine(tmp_path / "engines" / "x", params, progress_stream=True)
    assert (failure.value.code, failure.value.message) == ("rate_limited", "engine_acquire_incomplete")
