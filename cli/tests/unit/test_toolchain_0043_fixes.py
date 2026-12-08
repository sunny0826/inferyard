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

    # mlx-lm variants with extra_args fail fast instead of falling back to incompatible upstream mlx_lm.server.
    rejected = asyncio.run(
        executor(
            tmp_path / "job-extra",
            {
                "model_path": str(tmp_path / "m"), "engine_path": str(inst_dir),
                "bundles": ["zh-smoke"], "context_size": 8192, "extra_args": ["--max-tokens", "512"],
            },
        )
    )
    assert rejected.state == "failed"
    assert rejected.reason == "mlx_lm_extra_args_unsupported"
    assert started_standalone is False

    # Unsupported MLX extra_args variant before default variant must NOT poison shared smoke cache.
    from inferyard.matrix.preflight import Probes
    from inferyard.matrix.runner import MatrixDeps, run_matrix
    from inferyard.matrix.trial import TrialOutcome

    model_dir = tmp_path / "mlx-model"
    model_dir.mkdir()
    plan_path = tmp_path / "mlx-smoke-order.json"
    plan_path.write_text(
        json.dumps({
            "schema_version": 3, "run_id": "mlx-smoke-order", "node": "mac", "suite": "zh-core",
            "smoke": {"suite": "zh-smoke", "min_pass_rate": 0.5},
            "groups": [{
                "id": "g1",
                "engines": [{"name": "mlx-lm", "path": str(inst_dir), "family": "mlx-lm"}],
                "models": [{"name": "qwen-mlx", "path": str(model_dir)}],
                "context_sizes": [8192],
                "variants": [{"label": "max512", "args": ["--max-tokens", "512"]}, {"label": "default", "args": []}],
            }],
        }),
        encoding="utf-8",
    )
    called_bundles: list[tuple[list[str], list[str]]] = []

    async def fake_runner(_job_dir: Path, params: dict) -> TrialOutcome:
        called_bundles.append((list(params["bundles"]), list(params.get("extra_args") or [])))
        return TrialOutcome("done", None, str(tmp_path / "run-ok"), {"passed": 2, "total": 2, "output_tokens_per_second": 50.0})

    probes = Probes(
        host_dirty=lambda: False, available_ram=lambda: 64 * (1 << 30),
        free_vram=lambda: None, process_names=set, sleep=lambda _s: None,
    )
    deps = MatrixDeps(run_trial=fake_runner, export_report=lambda _runs, out: str(out / "studio.json"), probes=probes, settle_seconds=0.0)
    out_dir = tmp_path / "matrix-out"
    code, summary = asyncio.run(run_matrix(plan_path, out_dir, deps))
    assert code == 3
    by_var = {t["variant"]: t for t in summary["trials"]}
    assert (by_var["max512"]["status"], by_var["max512"]["reason"]) == ("failed", "mlx_lm_extra_args_unsupported")
    assert by_var["default"]["status"] == "done"
    assert called_bundles == [(["zh-smoke"], []), (["zh-core"], [])]

    resumed_code, resumed = asyncio.run(run_matrix(plan_path, out_dir, deps))
    assert resumed_code == 3
    by_var_resumed = {t["variant"]: t for t in resumed["trials"]}
    assert (by_var_resumed["max512"]["status"], by_var_resumed["default"]["status"]) == ("failed", "done")
    assert len(called_bundles) == 2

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


def test_stale_v2_cache_falls_back_to_bundled_and_import_rejects_v2(tmp_path: Path) -> None:
    import json

    from inferyard.catalog.curation import import_evidence
    from inferyard.catalog.loader import _validate_remote_bundle, load_catalog

    clean_cat = json.loads((Path(__file__).resolve().parents[3] / "models" / "catalog.json").read_text(encoding="utf-8"))
    legacy_entry = {
        "engine": "llama-cpp", "backends": ["cuda"], "suite": "zh-core-v2",
        "passed": 95, "total": 120, "pass_rate": 0.792,
        "speed_tps": 28.75, "speed_metric": "decode_tps",
        "peak_mem_bytes": 5808943923, "hardware_label": "MX550 2GB",
    }

    # 1. Stale cache with zh-core-v2 suite, missing bundle/scorer version, incompatible bundle major,
    #    or tool-version field (inferyard_version) must be ignored.
    bundled_lfm = next(
        a for f in load_catalog(use_cache=False)["models"] for a in f["artifacts"] if a["id"] == "model-lfm2-8b-a1b-q4km"
    )
    for case_name, entry in (
        ("v2-suite", legacy_entry),
        ("missing-benchmark-versions", {**legacy_entry, "suite": "zh-core"}),
        ("v2-bundle-major", {**legacy_entry, "suite": "zh-core", "bundle_version": "2.0.0", "scorer_version": "phase2.v2"}),
        ("tool-version-field", {**legacy_entry, "suite": "zh-core", "bundle_version": "3.1.0", "scorer_version": "phase2.v3", "inferyard_version": "0.0.44"}),
    ):
        cache_dir = tmp_path / case_name
        cache_dir.mkdir()
        (cache_dir / "catalog.bundle.json").write_text(
            json.dumps({"catalog": clean_cat, "evidence": {"model-lfm2-8b-a1b-q4km": [entry]}}),
            encoding="utf-8",
        )
        loaded = load_catalog(use_cache=True, cache_dir=cache_dir)
        assert loaded["_source_kind"] == "bundled"
        lfm = next(a for f in loaded["models"] for a in f["artifacts"] if a["id"] == "model-lfm2-8b-a1b-q4km")
        assert lfm["evidence"] == bundled_lfm["evidence"]
        assert all("cuda" not in e["backends"] and e.get("hardware_label") != "MX550 2GB" for e in lfm["evidence"])

    # 2. import_evidence rejects zh-core-v2 and missing bundle_label on both Studio and matrix reports.
    models_dir = tmp_path / "models"
    models_dir.mkdir()
    (models_dir / "catalog.json").write_text(json.dumps(clean_cat), encoding="utf-8")

    def _studio_run(label: str | None) -> dict:
        facets = {"bundle_label": label} if label is not None else {}
        return {
            "source": {"run_id": "legacy-run"}, "model": "model-lfm2-8b-a1b-q4km",
            "facets": facets,
            "profile": {"title": "Host", "engine": {"family": "llama-cpp", "backend": "cuda"}, "machine": {"cpu": "x86"}},
            "dashboard": {
                "quality": {"numerator": 95, "denominator": 120, "complete": True},
                "throughput": {"decode_tokens_per_second": 28.75},
                "sampled_peak_rss_bytes": 5808943923,
            },
        }

    bad_studio = tmp_path / "bad-studio.json"
    bad_studio.write_text(
        json.dumps({"kind": "studio-report.v1", "runs": [_studio_run("zh-core-v2 · 2.0.0"), _studio_run(None)]}),
        encoding="utf-8",
    )
    res_studio = import_evidence(bad_studio, models_dir=models_dir)
    assert res_studio["imported"] == []
    assert [r["reason"] for r in res_studio["rejected"]] == ["unsupported_suite", "unsupported_suite"]

    bad_matrix = tmp_path / "bad-matrix.json"
    bad_matrix.write_text(
        json.dumps({
            "run_id": "legacy-m", "node": "Host", "suite": "zh-core-v2",
            "trials": [{
                "model": "model-lfm2-8b-a1b-q4km", "engine_family": "llama-cpp", "backend": "cuda",
                "status": "done", "passed": 95, "total": 120, "decode_tokens_per_second": 28.75,
            }],
        }),
        encoding="utf-8",
    )
    res_matrix = import_evidence(bad_matrix, models_dir=models_dir)
    assert res_matrix["imported"] == []
    assert [r["reason"] for r in res_matrix["rejected"]] == ["unsupported_suite"]

    # 3. Companion Studio report (or sealed inputs.json) v2 bundle_id overrides generic trial.suite="zh-core".
    v2_run_dir = tmp_path / "v2-run"
    v2_run_dir.mkdir()
    v2_studio = tmp_path / "v2-companion-studio.json"
    v2_studio.write_text(
        json.dumps({"kind": "studio-report.v1", "runs": [{**_studio_run("zh-core-v2 · 2.0.0"), "source": {"run_id": "r2", "path": str(v2_run_dir)}}]}),
        encoding="utf-8",
    )
    masked_matrix = tmp_path / "masked-v2-matrix.json"
    masked_matrix.write_text(
        json.dumps({
            "run_id": "legacy-m2", "node": "Host", "suite": "zh-core", "studio_report": str(v2_studio),
            "trials": [{
                "model": "model-lfm2-8b-a1b-q4km", "engine_family": "llama-cpp", "backend": "cuda",
                "suite": "zh-core", "run_path": str(v2_run_dir),
                "status": "done", "passed": 95, "total": 120, "decode_tokens_per_second": 28.75,
            }],
        }),
        encoding="utf-8",
    )
    res_masked = import_evidence(masked_matrix, models_dir=models_dir)
    assert res_masked["imported"] == []
    assert [r["reason"] for r in res_masked["rejected"]] == ["unsupported_suite"]

    # 4. Remote bundle validation shares the same unversioned legacy evidence rejection as cache loading.
    raw_legacy = json.dumps({"catalog": clean_cat, "evidence": {"model-lfm2-8b-a1b-q4km": [{**legacy_entry, "suite": "zh-core"}]}}).encode("utf-8")
    validated = _validate_remote_bundle(raw_legacy, expected_sha256=None)
    assert isinstance(validated, dict) and validated["status"] == "rejected"
