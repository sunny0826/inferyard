"""Regression tests for 0.0.43 multi-node toolchain fixes."""

from __future__ import annotations

from pathlib import Path
from types import SimpleNamespace

import pytest

from inferyard.config.local_engines import candidate
from inferyard.errors import PreflightError
from inferyard.node import job_orchestrator
from inferyard.node.service_supervisor import ServiceSupervisor
from inferyard.platforms import device_gpu
from inferyard.platforms.local_engines import service as local_service


def test_supervisor_endpoint_and_job_orchestrator_forward_served_model(
    tmp_path: Path, monkeypatch: pytest.MonkeyPatch,
) -> None:
    sup = ServiceSupervisor(tmp_path)
    sup.services["svc-mlx"] = {
        "service_id": "svc-mlx",
        "status": "running",
        "port": 48857,
        "pid": 12345,
        "start_ticks": 999,
        "served_model": "/models/qwen3-0.6b-mlx",
    }
    ep = sup.endpoint("svc-mlx")
    assert ep["served_model"] == "/models/qwen3-0.6b-mlx"

    captured: list[object] = []

    def fake_resolve(_spec: dict, _ops_dir: Path) -> tuple[Path, str]:
        return tmp_path / "installation.json", "mlx-lm"

    def fake_execute(req: object) -> tuple[int, SimpleNamespace]:
        captured.append(req)
        return 0, SimpleNamespace(limitations=())

    monkeypatch.setattr(job_orchestrator, "_resolve_installation_for_candidate", fake_resolve)
    monkeypatch.setattr(job_orchestrator, "execute_community", fake_execute)
    spec = {
        "model_path": str(tmp_path / "qwen3-0.6b-mlx"),
        "bundles": ["zh-core"],
        "context_size": 8192,
        "reasoning_mode": "off",
    }
    job_orchestrator._prepare_candidates_sync(spec, tmp_path / "ops", tmp_path / "results", ep)
    assert len(captured) == 1
    assert getattr(captured[0], "served_model", None) == "/models/qwen3-0.6b-mlx"


def test_find_nvidia_smi_windows_fallback_and_bundled_cuda_inference(
    tmp_path: Path, monkeypatch: pytest.MonkeyPatch,
) -> None:
    sys_root = tmp_path / "Windows"
    smi = sys_root / "System32" / "nvidia-smi.exe"
    smi.parent.mkdir(parents=True)
    smi.write_bytes(b"")

    monkeypatch.setattr(device_gpu.shutil, "which", lambda _name: None)
    monkeypatch.setattr(device_gpu.platform, "system", lambda: "Windows")
    monkeypatch.setenv("SystemRoot", str(sys_root))
    monkeypatch.setenv("ProgramFiles", str(tmp_path / "Program Files"))
    assert device_gpu.find_nvidia_smi() == str(smi)

    exe_dir = tmp_path / "llama-cuda"
    exe_dir.mkdir()
    exe = exe_dir / "llama-server.exe"
    exe.write_bytes(b"")
    (exe_dir / "ggml-cuda.dll").write_bytes(b"")

    monkeypatch.setattr(candidate, "default_llama_cpp_backend", lambda _exe, _sys: "cpu")
    assert candidate._infer_llama_cpp_backend(["-ngl", "99"], "Windows", exe) == "cuda"
    assert candidate._infer_llama_cpp_backend(["-ngl", "0"], "Windows", exe) == "cpu"


def test_windows_listener_accepts_same_user_descendant_and_rejects_foreign_pid(
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    class FakeProc:
        def __init__(self, pid: int, user: str, kids: list[FakeProc] | None = None) -> None:
            self.pid = pid
            self._user = user
            self._kids = kids or []

        def username(self) -> str:
            return self._user

        def children(self, recursive: bool = False) -> list[FakeProc]:
            assert recursive is True
            return list(self._kids)

    child = FakeProc(2002, "DOMAIN\\ai")
    root = FakeProc(1001, "DOMAIN\\ai", [child])

    class FakePsutil:
        Error = RuntimeError

        def Process(self, pid: int | None = None) -> FakeProc:
            if pid is None:
                return FakeProc(9999, "DOMAIN\\ai")
            return root if pid == 1001 else child

        def net_connections(self, kind: str = "tcp") -> list[SimpleNamespace]:
            assert kind == "tcp"
            return [
                SimpleNamespace(
                    status="LISTEN",
                    laddr=SimpleNamespace(ip="127.0.0.1", port=48857),
                    pid=2002,
                )
            ]

    monkeypatch.setattr(local_service.platform, "system", lambda: "Windows")
    assert local_service._psutil_listener_identity(FakePsutil(), root, 1001, "127.0.0.1", 48857) == (
        "tcp://127.0.0.1:48857/pid:2002"
    )

    class ForeignPsutil(FakePsutil):
        def net_connections(self, kind: str = "tcp") -> list[SimpleNamespace]:
            return [
                SimpleNamespace(
                    status="LISTEN",
                    laddr=SimpleNamespace(ip="127.0.0.1", port=48857),
                    pid=7777,
                )
            ]

    with pytest.raises(PreflightError, match="local_engine_listener_mismatch"):
        local_service._psutil_listener_identity(ForeignPsutil(), root, 1001, "127.0.0.1", 48857)

    # Windows fallback with proc=None and minimal psutil stub lacking Process must not raise AttributeError.
    minimal_psutil = SimpleNamespace(
        Error=RuntimeError,
        net_connections=lambda kind="tcp": [
            SimpleNamespace(status="LISTEN", laddr=SimpleNamespace(ip="127.0.0.1", port=8080), pid=42)
        ],
    )
    assert local_service._psutil_listener_identity(minimal_psutil, None, 42, "127.0.0.1", 8080) == (
        "tcp://127.0.0.1:8080/pid:42"
    )


def test_matrix_trial_uses_managed_mlx_server_and_nvidia_smi_fallback_is_shared(
    tmp_path: Path, monkeypatch: pytest.MonkeyPatch,
) -> None:
    import asyncio
    import json

    from inferyard.matrix.trial import NodeTrialExecutor
    from inferyard.node import service_probe
    from inferyard.platforms import gpu_memory_nvidia

    inst_dir = tmp_path / "mlx-inst"
    inst_dir.mkdir()
    (inst_dir / "installation.json").write_text(json.dumps({"family": "mlx-lm"}), encoding="utf-8")
    report_dir = tmp_path / "state" / "reports" / "rep-1"
    report_dir.mkdir(parents=True)
    (report_dir / "studio.json").write_text(
        json.dumps({"runs": [{"dashboard": {"quality": {"numerator": 2, "denominator": 2}, "throughput": {"output_tokens_per_second": 50.0}}}]}),
        encoding="utf-8",
    )

    executor = NodeTrialExecutor(tmp_path / "state")
    started_standalone = False
    stopped_owned = False
    captured_specs: list[dict] = []

    async def fake_start_service(_params: dict):
        nonlocal started_standalone
        started_standalone = True
        return "svc-bad", None

    async def fake_stop_owned() -> None:
        nonlocal stopped_owned
        stopped_owned = True

    async def fake_run_candidate_job(**kwargs) -> None:
        captured_specs.append(kwargs["spec"])
        kwargs["record"].update({"state": "done", "run_path": str(tmp_path / "run"), "remote_report_id": "rep-1"})

    monkeypatch.setattr(executor, "_start_service", fake_start_service)
    monkeypatch.setattr(executor, "_stop_owned", fake_stop_owned)
    monkeypatch.setattr(job_orchestrator, "run_candidate_job", fake_run_candidate_job)

    outcome = asyncio.run(
        executor(
            tmp_path / "job",
            {"model_path": str(tmp_path / "m"), "engine_path": str(inst_dir), "bundles": ["zh-smoke"], "context_size": 8192},
        )
    )
    assert outcome.state == "done"
    assert started_standalone is False
    assert stopped_owned is True
    assert captured_specs and captured_specs[0]["reuse_service_id"] is None

    # Shared find_nvidia_smi() fallback reaches both NvidiaGpuMemory and service_probe.
    fake_smi = str(tmp_path / "nvidia-smi.exe")
    monkeypatch.setattr(gpu_memory_nvidia, "find_nvidia_smi", lambda: fake_smi)
    mem = gpu_memory_nvidia.NvidiaGpuMemory()
    try:
        assert mem.executable == fake_smi
    finally:
        mem.close()

    seen_cmd: list[list[str]] = []
    monkeypatch.setattr(service_probe, "find_nvidia_smi", lambda: fake_smi)
    monkeypatch.setattr(
        service_probe.subprocess,
        "run",
        lambda cmd, **_kw: (seen_cmd.append(cmd), SimpleNamespace(returncode=0, stdout="123, 512\n"))[1],
    )
    assert service_probe._sample_nvidia_vram_bytes({123}) == 512 * 1024 * 1024
    assert seen_cmd == [[fake_smi, "--query-compute-apps=pid,used_memory", "--format=csv,noheader,nounits"]]
