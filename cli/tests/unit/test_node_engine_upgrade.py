"""Unit tests for remote engine upgrade (managed_venv & binary) and deletion guards."""

from __future__ import annotations

import asyncio
import json
import os
import sys
from pathlib import Path

import pytest

from inferyard.config.serve_plan import read_installation
from inferyard.node import download_manager
from inferyard.node.engine_ops import is_engine_dir_in_use
from inferyard.node.engine_venv import install_managed_venv
from inferyard.node.rpc import NodeRPC, RPCError
from inferyard.node.service_supervisor import ServiceSupervisor

BINARY_UPGRADE_WORKER = """
import json, os, sys
from pathlib import Path

req = json.load(sys.stdin)
dest = Path(req["destination"])
dest.mkdir(parents=True, exist_ok=True)
exe = dest / "llama-server"
exe.write_text("#!/bin/sh\\nexit 0\\n", encoding="utf-8")
if os.name != "nt":
    exe.chmod(0o755)
(dest / "engine-prepare.json").write_text(
    json.dumps({
        "engine": str(exe),
        "source_url": req["params"]["source_url"],
        "engine_release": req["params"]["release_id"],
    }),
    encoding="utf-8",
)
print(json.dumps({"result": {"bytes": 12}}), flush=True)
"""

FAILING_WORKER = """
import json, sys
json.load(sys.stdin)
print(json.dumps({"error": {"code": "engine_install_failed", "message": "boom"}}), flush=True)
"""


class _FakeJobs:
    def __init__(self, active: bool = False) -> None:
        self.active = active

    def has_active_jobs(self) -> bool:
        return self.active


class _FakeSupervisor:
    def __init__(self, records: list[dict] | None = None) -> None:
        self.records = records or []

    def list(self) -> list[dict]:
        return list(self.records)


def _make_exec(path: Path) -> None:
    path.parent.mkdir(parents=True, exist_ok=True)
    path.write_text("#!/bin/sh\nexit 0\n", encoding="utf-8")
    if os.name != "nt":
        path.chmod(0o755)


def test_binary_engine_upgrade_cleans_old_managed_dir_when_idle(tmp_path: Path, monkeypatch):
    monkeypatch.setattr(download_manager, "_WORKER", BINARY_UPGRADE_WORKER)
    ws = tmp_path / "workspace"
    old_dir = ws / "engines" / "llama-cpp-b8500"
    _make_exec(old_dir / "llama-server")
    (old_dir / "engine-prepare.json").write_text(
        json.dumps({"family": "llama-cpp", "engine_release": "b8500"}), encoding="utf-8"
    )

    async def run():
        done = asyncio.Event()
        events = []

        async def sink(event, data):
            events.append((event, data["download"]))
            if data["download"]["finished_at"] is not None:
                done.set()

        mgr = download_manager.NodeDownloadManager(
            tmp_path, ws, sink, supervisor=_FakeSupervisor(), jobs=_FakeJobs(False)
        )
        rpc = NodeRPC(tmp_path, _FakeSupervisor(), _FakeJobs(False), downloads=mgr)
        try:
            task = await rpc.call(
                "node.download_start",
                {
                    "kind": "engine",
                    "title": "llama.cpp b8508",
                    "source": "github",
                    "source_url": "https://github.com/ggml-org/llama.cpp/releases/download/b8508/llama.tar.gz",
                    "family": "llama-cpp",
                    "release_id": "b8508",
                    "upgrade": True,
                    "replace_path": str(old_dir / "llama-server"),
                },
            )
            assert task["state"] == "queued"
            await asyncio.wait_for(done.wait(), timeout=10)
            assert events[-1][1]["state"] == "done"
            assert (ws / "engines" / "llama-cpp-b8508" / "llama-server").is_file()
            assert not old_dir.exists()
        finally:
            await mgr.close()

    asyncio.run(run())


def test_binary_upgrade_of_engine_in_previous_workspace_moves_it_to_new_one(
    tmp_path: Path, monkeypatch
):
    monkeypatch.setattr(download_manager, "_WORKER", BINARY_UPGRADE_WORKER)
    state = tmp_path / "state"
    old_dir = state / "workspace" / "engines" / "llama-cpp-b8500"
    _make_exec(old_dir / "llama-server")
    (old_dir / "engine-prepare.json").write_text(
        json.dumps({"family": "llama-cpp", "engine_release": "b8500"}), encoding="utf-8"
    )
    new_ws = tmp_path / "D" / "InferYard"

    async def run():
        done = asyncio.Event()
        events = []

        async def sink(event, data):
            events.append(data["download"])
            if data["download"]["finished_at"] is not None:
                done.set()

        mgr = download_manager.NodeDownloadManager(
            state, state / "workspace", sink, supervisor=_FakeSupervisor(), jobs=_FakeJobs(False)
        )
        rpc = NodeRPC(state, _FakeSupervisor(), _FakeJobs(False), downloads=mgr)
        try:
            await rpc.call("node.workspace_set", {"path": str(new_ws)})
            await rpc.call(
                "node.download_start",
                {
                    "kind": "engine",
                    "title": "llama.cpp b8508",
                    "source": "github",
                    "source_url": "https://github.com/ggml-org/llama.cpp/releases/download/b8508/llama.tar.gz",
                    "family": "llama-cpp",
                    "release_id": "b8508",
                    "upgrade": True,
                    "replace_path": str(old_dir / "llama-server"),
                },
            )
            await asyncio.wait_for(done.wait(), timeout=10)
            assert events[-1]["state"] == "done", events[-1]
            assert (new_ws / "engines" / "llama-cpp-b8508" / "llama-server").is_file()
            assert not old_dir.exists()
        finally:
            await mgr.close()

    asyncio.run(run())


def test_binary_upgrade_rejects_active_service_from_real_supervisor_and_reports_cleanup_error(
    tmp_path: Path, monkeypatch
):
    monkeypatch.setattr(download_manager, "_WORKER", BINARY_UPGRADE_WORKER)
    ws = tmp_path / "workspace"
    old_dir = ws / "engines" / "llama-cpp-b8500"
    old_bin = old_dir / "llama-server"
    _make_exec(old_bin)
    (old_dir / "engine-prepare.json").write_text(
        json.dumps({"family": "llama-cpp", "engine_release": "b8500"}), encoding="utf-8"
    )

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
            mgr = download_manager.NodeDownloadManager(
                tmp_path, ws, supervisor=supervisor, jobs=_FakeJobs(False)
            )
            with pytest.raises(RPCError) as active_err:
                mgr.start(
                    {
                        "kind": "engine",
                        "title": "llama.cpp b8508",
                        "source": "github",
                        "source_url": "https://github.com/ggml-org/llama.cpp/releases/download/b8508/llama.tar.gz",
                        "family": "llama-cpp",
                        "release_id": "b8508",
                        "upgrade": True,
                        "replace_path": str(old_bin),
                    }
                )
            assert active_err.value.code == "service_active"
            await mgr.close()
        finally:
            await supervisor.stop(svc["service_id"])
            await supervisor.close()

        # If a benchmark starts mid-download, cleanup must fail with run_active instead of done.
        jobs = _FakeJobs(False)
        done = asyncio.Event()
        final_record = {}

        async def sink(_event, data):
            if data["download"]["stage"] == "starting":
                jobs.active = True
            if data["download"]["finished_at"] is not None:
                final_record.update(data["download"])
                done.set()

        mgr2 = download_manager.NodeDownloadManager(tmp_path, ws, sink, jobs=jobs)
        try:
            mgr2.start(
                {
                    "kind": "engine",
                    "title": "llama.cpp b8509",
                    "source": "github",
                    "source_url": "https://github.com/ggml-org/llama.cpp/releases/download/b8509/llama.tar.gz",
                    "family": "llama-cpp",
                    "release_id": "b8509",
                    "upgrade": True,
                    "replace_path": str(old_bin),
                }
            )
            await asyncio.wait_for(done.wait(), timeout=10)
            assert final_record["state"] == "failed"
            assert final_record["error"]["code"] == "run_active"
            assert old_dir.exists()
            assert (ws / "engines" / "llama-cpp-b8509" / "llama-server").is_file()

            # After benchmark ends, retrying the exact upgrade cleans old_dir without conflict.
            jobs.active = False
            done.clear()
            final_record.clear()
            mgr2.start(
                {
                    "kind": "engine",
                    "title": "llama.cpp b8509",
                    "source": "github",
                    "source_url": "https://github.com/ggml-org/llama.cpp/releases/download/b8509/llama.tar.gz",
                    "family": "llama-cpp",
                    "release_id": "b8509",
                    "upgrade": True,
                    "replace_path": str(old_bin),
                }
            )
            await asyncio.wait_for(done.wait(), timeout=10)
            assert final_record["state"] == "done"
            assert not old_dir.exists()
            assert (ws / "engines" / "llama-cpp-b8509" / "llama-server").is_file()
        finally:
            await mgr2.close()

    asyncio.run(run())


def test_managed_venv_upgrade_produces_schema_valid_installation_json(tmp_path: Path, monkeypatch):
    dest = tmp_path / "workspace" / "engines" / "mlx-lm-latest"
    venv_py = dest / "venv" / ("Scripts/python.exe" if os.name == "nt" else "bin/python3")
    _make_exec(venv_py)
    inst = dest / "installation.json"
    inst.write_text(
        json.dumps(
            {
                "schema_version": 3,
                "definition": "local-engine-installation.v1",
                "family": "mlx-lm",
                "executable": str(venv_py),
                "working_directory": str(dest),
                "runtime_roots": [str(dest / "venv")],
                "environment": {},
                "version": "0.20.0",
            }
        ),
        encoding="utf-8",
    )

    recorded_cmds: list[list[str]] = []

    def fake_run(cmd, **_kwargs):
        recorded_cmds.append(list(cmd))
        dist = dest / "venv" / "lib" / "python3.12" / "site-packages" / "mlx_lm-0.25.0.dist-info"
        dist.mkdir(parents=True, exist_ok=True)
        (dist / "METADATA").write_text(
            "Metadata-Version: 2.1\nName: mlx-lm\nVersion: 0.25.0\n", encoding="utf-8"
        )

    monkeypatch.setattr("inferyard.node.engine_venv.find_uv", lambda: "/usr/bin/uv")
    monkeypatch.setattr("inferyard.node.engine_venv.subprocess.run", fake_run)

    result = install_managed_venv(
        dest,
        {"family": "mlx-lm", "packages": ["mlx-lm"], "install_mode": "managed_venv"},
        progress_stream=False,
        upgrade=True,
    )
    assert recorded_cmds == [
        ["/usr/bin/uv", "pip", "install", "--upgrade", "--python", str(venv_py), "mlx-lm"]
    ]
    assert result["version"] == "0.25.0"
    parsed = json.loads(inst.read_text(encoding="utf-8"))
    assert parsed["version"] == "0.25.0"
    assert read_installation(inst)["version"] == "0.25.0"


def test_managed_venv_install_failure_reports_uv_stderr(tmp_path: Path, monkeypatch):
    import subprocess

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
    from inferyard.application import engine_prepare
    from inferyard.application.types import CommandResult

    failed = CommandResult(
        "engine prepare",
        "error",
        limitations=("engine_acquire_incomplete",),
        details={"failure_stage": "download", "failure_cause": "rate_limited"},
    )
    monkeypatch.setattr(engine_prepare, "execute", lambda _request: (1, failed))
    params = {"source_url": "https://github.com/o/r/releases/download/v1/llama.tar.gz"}
    with pytest.raises(RPCError) as failure:
        NodeRPC._install_engine(tmp_path / "engines" / "x", params, progress_stream=True)
    assert (failure.value.code, failure.value.message) == ("rate_limited", "engine_acquire_incomplete")


def test_upgrade_guards_reject_family_mismatch_and_non_upgrade_replace(tmp_path: Path):
    ws = tmp_path / "workspace"
    eng_dir = ws / "engines" / "mlx-lm-latest"
    venv_py = eng_dir / "venv" / ("Scripts/python.exe" if os.name == "nt" else "bin/python3")
    _make_exec(venv_py)
    inst = eng_dir / "installation.json"
    inst.write_text(
        json.dumps({"family": "mlx-lm", "version": "0.20.0", "executable": str(venv_py)}),
        encoding="utf-8",
    )

    async def run():
        rpc = NodeRPC(tmp_path, _FakeSupervisor(), _FakeJobs(False))
        # Non-upgrade install must reject replace_path.
        with pytest.raises(RPCError) as non_upg_err:
            await rpc.call(
                "node.download_start",
                {
                    "kind": "engine",
                    "title": "llama.cpp",
                    "source": "github",
                    "source_url": "https://github.com/ggml-org/llama.cpp/releases/download/b8508/llama.tar.gz",
                    "family": "llama-cpp",
                    "release_id": "b8508",
                    "replace_path": str(inst),
                },
            )
        assert non_upg_err.value.code == "invalid_params"

        # Family mismatch on managed_venv upgrade must be rejected.
        with pytest.raises(RPCError) as fam_err:
            await rpc.call(
                "node.download_start",
                {
                    "kind": "engine",
                    "title": "vllm upgrade",
                    "source": "",
                    "family": "vllm",
                    "release_id": "latest",
                    "install_mode": "managed_venv",
                    "packages": ["vllm"],
                    "upgrade": True,
                    "replace_path": str(inst),
                },
            )
        assert fam_err.value.code == "invalid_params"

        # Empty family on managed_venv upgrade with replace_path must be rejected.
        with pytest.raises(RPCError) as empty_fam_err:
            await rpc.call(
                "node.download_start",
                {
                    "kind": "engine",
                    "title": "mlx upgrade",
                    "source": "",
                    "family": "",
                    "release_id": "latest",
                    "install_mode": "managed_venv",
                    "packages": ["mlx-lm"],
                    "upgrade": True,
                    "replace_path": str(inst),
                },
            )
        assert empty_fam_err.value.code == "invalid_params"

        # Active job blocks asset_delete with run_active.
        rpc_busy = NodeRPC(tmp_path, _FakeSupervisor(), _FakeJobs(True))
        with pytest.raises(RPCError) as busy_err:
            await rpc_busy.call("node.asset_delete", {"target": str(inst), "kind": "engine"})
        assert busy_err.value.code == "run_active"

    asyncio.run(run())


def test_legacy_receipt_occupancy_and_bin_layout_family_detection(tmp_path: Path):
    ws = tmp_path / "workspace"
    eng_dir = ws / "engines" / "llama-cpp-b8500"
    bin_exe = eng_dir / "bin" / "llama-server"
    _make_exec(bin_exe)
    (eng_dir / "engine-prepare.json").write_text(
        json.dumps({"engine": str(bin_exe)}), encoding="utf-8"
    )
    svc_dir = tmp_path / "services" / "legacy-1"
    svc_dir.mkdir(parents=True)
    log_path = svc_dir / "engine.log"
    (svc_dir / "serve-plan.json").write_text(
        json.dumps({"argv": [str(bin_exe), "--port", "48857"]}), encoding="utf-8"
    )
    # Legacy receipt has no engine_path, only family + log_path pointing to serve-plan.json.
    sup = _FakeSupervisor([{"status": "running", "engine": "llama-cpp", "log_path": str(log_path)}])
    assert is_engine_dir_in_use(eng_dir, sup) is True
    # Legacy receipt with model path but no engine_path/serve-plan still falls back to family match.
    sup_fam = _FakeSupervisor(
        [
            {
                "status": "running",
                "engine": "llama-cpp",
                "family": "llama-cpp",
                "model": str(ws / "models" / "demo.gguf"),
            }
        ]
    )
    assert is_engine_dir_in_use(eng_dir, sup_fam) is True


def test_reuse_prepared_dest_checks_runtime_profile_and_exec_bit(tmp_path: Path):
    from inferyard.node.engine_ops import can_reuse_prepared_upgrade_dest

    win_dir = tmp_path / "llama-cpp-b8509"
    win_exe = win_dir / "engine" / "llama-server.exe"
    _make_exec(win_exe)
    (win_dir / "runtime-receipt.json").write_text(
        json.dumps(
            {
                "profile": "windows-x64-cpu",
                "engine_binary": "engine/llama-server.exe",
                "archives": [
                    {"role": "engine", "source_url": "https://example.invalid/cpu.zip", "sha256": "aaa"}
                ],
            }
        ),
        encoding="utf-8",
    )
    assert (
        can_reuse_prepared_upgrade_dest(
            win_dir,
            "llama-cpp",
            {"runtime_profile": "windows-x64-cuda", "source_url": "https://example.invalid/cuda.zip"},
        )
        is False
    )
    assert (
        can_reuse_prepared_upgrade_dest(
            win_dir,
            "llama-cpp",
            {"runtime_profile": "windows-x64-cpu", "source_url": "https://example.invalid/cpu.zip"},
        )
        is True
    )
    # engine-prepare.json alone must not satisfy a request requiring runtime_profile.
    cuda_prep = tmp_path / "llama-cpp-cuda-only"
    cuda_exe = cuda_prep / "llama-server.exe"
    _make_exec(cuda_exe)
    (cuda_prep / "engine-prepare.json").write_text(
        json.dumps(
            {
                "engine": str(cuda_exe),
                "source_url": "https://example.invalid/cuda.zip",
                "runtime_receipt": None,
            }
        ),
        encoding="utf-8",
    )
    assert (
        can_reuse_prepared_upgrade_dest(
            cuda_prep,
            "llama-cpp",
            {"runtime_profile": "windows-x64-cuda", "source_url": "https://example.invalid/cuda.zip"},
        )
        is False
    )
    if os.name != "nt":
        prep_dir = tmp_path / "llama-cpp-b8510"
        non_exec = prep_dir / "llama-server"
        non_exec.parent.mkdir(parents=True)
        non_exec.write_text("#!/bin/sh\n", encoding="utf-8")
        non_exec.chmod(0o644)
        (prep_dir / "engine-prepare.json").write_text(
            json.dumps({"engine": str(non_exec), "source_url": "https://example.invalid/bin.tar.gz"}),
            encoding="utf-8",
        )
        assert (
            can_reuse_prepared_upgrade_dest(
                prep_dir, "llama-cpp", {"source_url": "https://example.invalid/bin.tar.gz"}
            )
            is False
        )
