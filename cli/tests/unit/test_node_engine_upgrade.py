"""Unit tests for remote engine upgrade (managed_venv & binary) and deletion guards."""

from __future__ import annotations

import asyncio
import json
import os
import subprocess
import sys
from pathlib import Path

import pytest

from inferyard.application import preparation
from inferyard.application.types import CommandResult
from inferyard.config.serve_plan import read_installation
from inferyard.node import download_manager
from inferyard.node.engine_ops import can_reuse_prepared_upgrade_dest, is_engine_dir_in_use
from inferyard.node.engine_venv import install_managed_venv
from inferyard.node.rpc import NodeRPC, RPCError
from inferyard.node.service_supervisor import ServiceSupervisor
from tests.factories import (
    FakeJobs,
    FakeSupervisor,
    venv_python,
    write_dist_metadata,
    write_executable,
    write_installation,
    write_json,
)

BINARY_UPGRADE_WORKER = """
import json, os, sys
from pathlib import Path
from inferyard.node.download_manager import _WORKER_FRAME_PREFIX
req = json.load(sys.stdin)
dest = Path(req["destination"])
dest.mkdir(parents=True, exist_ok=True)
exe = dest / "llama-server"
exe.write_text("#!/bin/sh\\nexit 0\\n", encoding="utf-8")
if os.name != "nt":
    exe.chmod(0o755)
(dest / "engine-prepare.json").write_text(
    json.dumps({"engine": str(exe), "source_url": req["params"]["source_url"], "engine_release": req["params"]["release_id"]}),
    encoding="utf-8",
)
print(_WORKER_FRAME_PREFIX + json.dumps({"result": {"bytes": 12}}), flush=True)
"""


def _upgrade_req(release: str, replace_path: Path, **extra) -> dict:
    return {
        "kind": "engine",
        "title": f"llama.cpp {release}",
        "source": "github",
        "source_url": f"https://github.com/ggml-org/llama.cpp/releases/download/{release}/llama.tar.gz",
        "family": "llama-cpp",
        "release_id": release,
        "upgrade": True,
        "replace_path": str(replace_path),
        **extra,
    }


def _seed_old_llama(ws: Path, release: str = "b8500") -> tuple[Path, Path]:
    old_dir = ws / "engines" / f"llama-cpp-{release}"
    old_bin = write_executable(old_dir / "llama-server")
    write_json(old_dir / "engine-prepare.json", {"family": "llama-cpp", "engine_release": release})
    return old_dir, old_bin


def test_binary_engine_upgrade_cleans_old_managed_dir_when_idle(tmp_path: Path, monkeypatch):
    monkeypatch.setattr(download_manager, "_WORKER", BINARY_UPGRADE_WORKER)
    ws = tmp_path / "workspace"
    old_dir, old_bin = _seed_old_llama(ws)

    async def run():
        done, events = asyncio.Event(), []

        async def sink(event, data):
            events.append((event, data["download"]))
            if data["download"]["finished_at"] is not None:
                done.set()

        mgr = download_manager.NodeDownloadManager(tmp_path, ws, sink, supervisor=FakeSupervisor(), jobs=FakeJobs(False))
        rpc = NodeRPC(tmp_path, FakeSupervisor(), FakeJobs(False), downloads=mgr)
        try:
            task = await rpc.call("node.download_start", _upgrade_req("b8508", old_bin))
            assert task["state"] == "queued"
            await asyncio.wait_for(done.wait(), timeout=10)
            assert events[-1][1]["state"] == "done"
            assert (ws / "engines" / "llama-cpp-b8508" / "llama-server").is_file()
            assert not old_dir.exists()
        finally:
            await mgr.close()

    asyncio.run(run())


def test_binary_upgrade_rejects_active_service_from_real_supervisor_and_reports_cleanup_error(
    tmp_path: Path, monkeypatch
):
    monkeypatch.setattr(download_manager, "_WORKER", BINARY_UPGRADE_WORKER)
    ws = tmp_path / "workspace"
    old_dir, old_bin = _seed_old_llama(ws)

    async def run():
        supervisor = ServiceSupervisor(tmp_path)
        plan = {
            "argv": [sys.executable, "-c", "import time; time.sleep(30)"],
            "family": "llama-cpp",
            "model_path": str(ws / "models" / "demo.gguf"),
        }
        svc = await supervisor.start({"plan": plan, "engine_path": str(old_bin)})
        try:
            assert is_engine_dir_in_use(old_dir, supervisor) is True
            mgr = download_manager.NodeDownloadManager(tmp_path, ws, supervisor=supervisor, jobs=FakeJobs(False))
            with pytest.raises(RPCError) as active_err:
                mgr.start(_upgrade_req("b8508", old_bin))
            assert active_err.value.code == "service_active"
            await mgr.close()
        finally:
            await supervisor.stop(svc["service_id"])
            await supervisor.close()

        jobs, done, final_record = FakeJobs(False), asyncio.Event(), {}

        async def sink(_event, data):
            if data["download"]["stage"] == "starting":
                jobs.active = True
            if data["download"]["finished_at"] is not None:
                final_record.update(data["download"])
                done.set()

        mgr2 = download_manager.NodeDownloadManager(tmp_path, ws, sink, jobs=jobs)
        try:
            mgr2.start(_upgrade_req("b8509", old_bin))
            await asyncio.wait_for(done.wait(), timeout=10)
            assert final_record["state"] == "failed" and final_record["error"]["code"] == "run_active"
            assert old_dir.exists() and (ws / "engines" / "llama-cpp-b8509" / "llama-server").is_file()

            jobs.active = False
            done.clear()
            final_record.clear()
            mgr2.start(_upgrade_req("b8509", old_bin))
            await asyncio.wait_for(done.wait(), timeout=10)
            assert final_record["state"] == "done" and not old_dir.exists()
            assert (ws / "engines" / "llama-cpp-b8509" / "llama-server").is_file()
        finally:
            await mgr2.close()

    asyncio.run(run())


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
        dest, {"family": "mlx-lm", "packages": ["mlx-lm"], "install_mode": "managed_venv"},
        progress_stream=False, upgrade=True,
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
            tmp_path / "vllm-x", {"family": "vllm", "packages": ["vllm"], "install_mode": "managed_venv"},
            progress_stream=True,
        )
    assert (failure.value.code, failure.value.message) == ("engine_install_failed", "No solution for vllm")


def test_engine_prepare_failure_forwards_specific_cause(tmp_path: Path, monkeypatch):
    failed = CommandResult(
        "engine prepare", "error", limitations=("engine_acquire_incomplete",),
        details={"failure_stage": "download", "failure_cause": "rate_limited"},
    )
    monkeypatch.setattr(preparation, "execute_engine_prepare", lambda _request: (1, failed))
    params = {"source_url": "https://github.com/o/r/releases/download/v1/llama.tar.gz"}
    with pytest.raises(RPCError) as failure:
        NodeRPC._install_engine(tmp_path / "engines" / "x", params, progress_stream=True)
    assert (failure.value.code, failure.value.message) == ("rate_limited", "engine_acquire_incomplete")


def test_upgrade_guards_reject_family_mismatch_and_non_upgrade_replace(tmp_path: Path):
    eng_dir = tmp_path / "workspace" / "engines" / "mlx-lm-latest"
    venv_py = write_executable(venv_python(eng_dir))
    inst = write_json(eng_dir / "installation.json", {"family": "mlx-lm", "version": "0.20.0", "executable": str(venv_py)})

    async def run():
        rpc = NodeRPC(tmp_path, FakeSupervisor(), FakeJobs(False))
        bad_payloads = [
            {**_upgrade_req("b8508", inst), "upgrade": False},
            {"kind": "engine", "title": "vllm upgrade", "source": "", "family": "vllm", "release_id": "latest", "install_mode": "managed_venv", "packages": ["vllm"], "upgrade": True, "replace_path": str(inst)},
            {"kind": "engine", "title": "mlx upgrade", "source": "", "family": "", "release_id": "latest", "install_mode": "managed_venv", "packages": ["mlx-lm"], "upgrade": True, "replace_path": str(inst)},
        ]
        for payload in bad_payloads:
            with pytest.raises(RPCError) as err:
                await rpc.call("node.download_start", payload)
            assert err.value.code == "invalid_params"

        rpc_busy = NodeRPC(tmp_path, FakeSupervisor(), FakeJobs(True))
        with pytest.raises(RPCError) as busy_err:
            await rpc_busy.call("node.asset_delete", {"target": str(inst), "kind": "engine"})
        assert busy_err.value.code == "run_active"

    asyncio.run(run())


def test_legacy_receipt_occupancy_and_bin_layout_family_detection(tmp_path: Path):
    ws = tmp_path / "workspace"
    eng_dir = ws / "engines" / "llama-cpp-b8500"
    bin_exe = write_executable(eng_dir / "bin" / "llama-server")
    write_json(eng_dir / "engine-prepare.json", {"engine": str(bin_exe)})
    svc_dir = tmp_path / "services" / "legacy-1"
    write_json(svc_dir / "serve-plan.json", {"argv": [str(bin_exe), "--port", "48857"]})

    assert is_engine_dir_in_use(eng_dir, FakeSupervisor([{"status": "running", "engine": "llama-cpp", "log_path": str(svc_dir / "engine.log")}])) is True
    assert is_engine_dir_in_use(eng_dir, FakeSupervisor([{"status": "running", "engine": "llama-cpp", "family": "llama-cpp", "model": str(ws / "models" / "demo.gguf")}])) is True


def test_reuse_prepared_dest_checks_runtime_profile_and_exec_bit(tmp_path: Path):
    win_dir = tmp_path / "llama-cpp-b8509"
    write_executable(win_dir / "engine" / "llama-server.exe")
    write_json(
        win_dir / "runtime-receipt.json",
        {
            "profile": "windows-x64-cpu",
            "engine_binary": "engine/llama-server.exe",
            "archives": [{"role": "engine", "source_url": "https://example.invalid/cpu.zip", "sha256": "aaa"}],
        },
    )
    assert can_reuse_prepared_upgrade_dest(win_dir, "llama-cpp", {"runtime_profile": "windows-x64-cuda", "source_url": "https://example.invalid/cuda.zip"}) is False
    assert can_reuse_prepared_upgrade_dest(win_dir, "llama-cpp", {"runtime_profile": "windows-x64-cpu", "source_url": "https://example.invalid/cpu.zip"}) is True

    cuda_prep = tmp_path / "llama-cpp-cuda-only"
    cuda_exe = write_executable(cuda_prep / "llama-server.exe")
    write_json(cuda_prep / "engine-prepare.json", {"engine": str(cuda_exe), "source_url": "https://example.invalid/cuda.zip", "runtime_receipt": None})
    assert can_reuse_prepared_upgrade_dest(cuda_prep, "llama-cpp", {"runtime_profile": "windows-x64-cuda", "source_url": "https://example.invalid/cuda.zip"}) is False

    if os.name != "nt":
        prep_dir = tmp_path / "llama-cpp-b8510"
        non_exec = prep_dir / "llama-server"
        non_exec.parent.mkdir(parents=True)
        non_exec.write_text("#!/bin/sh\n", encoding="utf-8")
        non_exec.chmod(0o644)
        write_json(prep_dir / "engine-prepare.json", {"engine": str(non_exec), "source_url": "https://example.invalid/bin.tar.gz"})
        assert can_reuse_prepared_upgrade_dest(prep_dir, "llama-cpp", {"source_url": "https://example.invalid/bin.tar.gz"}) is False
