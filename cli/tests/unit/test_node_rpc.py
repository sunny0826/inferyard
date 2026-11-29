import asyncio
import json
import os
import stat
import time
from types import SimpleNamespace

import pytest

from inferyard import __version__
from inferyard.application.types import CommandResult
from inferyard.node.rpc import NodeRPC, RPCError


def test_go_engine_install_aliases_and_default_output(tmp_path, monkeypatch):
    requests = []

    def execute(request):
        requests.append(request)
        return 0, CommandResult("engine prepare", "prepared", "complete", details={"ok": True})

    monkeypatch.setattr("inferyard.application.engine_prepare.execute", execute)
    rpc = NodeRPC(tmp_path / "state", None, None)
    result = asyncio.run(
        rpc.call(
            "node.engine_install",
            {
                "family": "llama-cpp",
                "release_id": "release-1",
                "build_id": "build-1",
                "install_mode": "direct_download",
                "target_platform": "darwin/arm64",
                "source_url": "https://example.test/engine.zip",
            },
        )
    )
    assert result["details"] == {"ok": True}
    assert len(requests) == 1
    request = requests[0]
    assert request.engine_source_url == "https://example.test/engine.zip"
    assert request.out == tmp_path / "state" / "workspace" / "engines" / "llama-cpp-release-1"


def test_go_engine_install_managed_venv_uses_uv_and_init(tmp_path, monkeypatch):
    calls = []
    init_requests = []

    monkeypatch.setattr("shutil.which", lambda name: "/usr/bin/uv" if name == "uv" else None)
    monkeypatch.setattr(
        "subprocess.run", lambda argv, **kwargs: calls.append(argv) or SimpleNamespace(returncode=0)
    )
    monkeypatch.setattr(
        "inferyard.application.engine_detect.execute",
        lambda req: init_requests.append(req)
        or (0, CommandResult("engine init-installation", "prepared", "complete")),
    )
    rpc = NodeRPC(tmp_path / "state", None, None)
    result = asyncio.run(
        rpc.call(
            "node.engine_install",
            {
                "family": "mlx-lm",
                "release_id": "release-1",
                "build_id": "build-1",
                "install_mode": "managed_venv",
                "target_platform": "darwin/arm64",
                "wheel_urls": ["https://example.test/mlx.whl"],
                "packages": ["mlx-lm==1.0"],
                "python": "3.12",
            },
        )
    )
    assert result["install_mode"] == "managed_venv"
    assert len(calls) == 2 and calls[0][1] == "venv" and calls[1][1:3] == ["pip", "install"]
    assert "https://example.test/mlx.whl" in calls[1]
    assert len(init_requests) == 1 and init_requests[0].family == "mlx-lm"


def test_report_export_by_job_id_resolves_raw_run(tmp_path):
    from tests.helpers import fixture_run

    state = tmp_path / "state"
    run = fixture_run(tmp_path / "raw-run")
    jobs = SimpleNamespace(jobs={"job-42": {"job_id": "job-42", "evidence_dir": str(run)}})
    rpc = NodeRPC(state, None, jobs)
    result = asyncio.run(rpc.call("report.export", {"remote_report_id": "job-42"}))
    assert result["verified_from_raw"] is True
    assert result["report"]["schema_version"] == 3


def test_report_export_by_batch_job_id_resolves_nested_runs(tmp_path):
    from tests.helpers import fixture_run

    state = tmp_path / "state"
    batch_root = tmp_path / "batch-1"
    run_a = fixture_run(batch_root / "runs" / "run-a")
    run_b = fixture_run(batch_root / "runs" / "run-b")
    jobs = SimpleNamespace(
        jobs={
            "batch-job": {
                "job_id": "batch-job",
                "evidence_dir": str(batch_root),
                "result": {"details": {"runs": [str(run_a), str(run_b)]}},
            }
        }
    )
    rpc = NodeRPC(state, None, jobs)
    result = asyncio.run(rpc.call("report.export", {"remote_report_id": "batch-job"}))
    assert result["verified_from_raw"] is True
    assert len(result["report"]["runs"]) == 2


def test_find_uv_discovers_private_inferyard_install_dir(tmp_path, monkeypatch):
    import os

    uv_dir = tmp_path / "private-uv"
    uv_dir.mkdir()
    uv_bin = uv_dir / ("uv.exe" if os.name == "nt" else "uv")
    uv_bin.write_text("#!/bin/sh\n")
    uv_bin.chmod(0o755)
    monkeypatch.setenv("INFERYARD_UV_DIR", str(uv_dir))
    monkeypatch.setattr("shutil.which", lambda name: None)
    rpc = NodeRPC(tmp_path / "state", None, None)
    assert rpc._find_uv() == str(uv_bin)


def test_empty_workspace_clean_preserves_assets_and_active_jobs(tmp_path):
    state = tmp_path / "state"
    jobs = SimpleNamespace(
        list=lambda: [
            {"job_id": "done", "state": "done"},
            {"job_id": "active", "state": "running"},
        ]
    )
    rpc = NodeRPC(state, None, jobs)

    def put(path):
        path.parent.mkdir(parents=True, exist_ok=True)
        path.write_text("artifact")

    put(state / "jobs" / "done" / "results" / "run" / "manifest.json")
    put(state / "jobs" / "done" / "job.json")
    put(state / "jobs" / "active" / "results" / "run" / "manifest.json")
    put(state / "reports" / "export-one" / "studio.json")
    put(state / "reports" / "curated" / "studio.json")
    for name in ("candidates", "bound", "results", "reports"):
        put(rpc.workspace / name / "artifact.txt")
    put(rpc.workspace / "models" / "model.gguf")
    put(rpc.workspace / "engines" / "engine" / "installation.json")

    result = asyncio.run(rpc.call("workspace.clean", {}))
    assert result["removed"]
    assert not (state / "jobs" / "done" / "results").exists()
    assert (state / "jobs" / "done" / "job.json").is_file()
    assert (state / "jobs" / "active" / "results" / "run" / "manifest.json").is_file()
    assert not (state / "reports" / "export-one").exists()
    assert (state / "reports" / "curated" / "studio.json").is_file()
    for name in ("candidates", "bound", "results", "reports"):
        assert (rpc.workspace / name).is_dir()
        assert list((rpc.workspace / name).iterdir()) == []
    assert (rpc.workspace / "models" / "model.gguf").is_file()
    assert (rpc.workspace / "engines" / "engine" / "installation.json").is_file()


def test_service_stop_is_blocked_while_benchmark_job_is_active(tmp_path):
    stopped = []
    supervisor = SimpleNamespace(stop=lambda sid, timeout=5: stopped.append(sid))
    jobs = SimpleNamespace(has_active_jobs=lambda: True)
    rpc = NodeRPC(tmp_path / "state", supervisor, jobs)
    with pytest.raises(RPCError) as caught:
        asyncio.run(rpc.call("service.stop", {"service_id": "svc-1"}))
    assert caught.value.code == "run_active"
    assert stopped == []


def test_node_ping_reflects_autostart_receipt(tmp_path):
    rpc = NodeRPC(tmp_path, None, None)
    before = time.time()
    ping = asyncio.run(rpc.call("node.ping", {}))
    assert before <= ping.pop("ts") <= time.time()
    assert ping == {"ok": True, "cli_version": __version__, "autostart_installed": False}
    (tmp_path / "autostart.json").touch()
    assert asyncio.run(rpc.call("node.ping", {}))["autostart_installed"] is True


def test_model_roots_are_normalized_persisted_and_removable(tmp_path):
    state = tmp_path / "state"
    rpc = NodeRPC(state, None, None)
    primary = rpc.workspace / "models"
    primary.mkdir()
    extra = tmp_path / "extra"
    extra.mkdir()
    other = tmp_path / "other"
    other.mkdir()

    assert asyncio.run(rpc.call("node.model_roots_get", {})) == {
        "primary_root": str(primary), "extra_roots": [],
    }
    updated = asyncio.run(rpc.call("node.model_roots_set", {
        "action": "set",
        "extra_roots": [str(primary), str(extra), str(other / ".." / extra.name)],
    }))
    assert updated == {"primary_root": str(primary), "extra_roots": [str(extra.resolve())]}
    config = state / "model_roots.json"
    assert json.loads(config.read_text()) == [str(extra.resolve())]
    if os.name != "nt":
        assert stat.S_IMODE(config.stat().st_mode) == 0o600

    reopened = NodeRPC(state, None, None)
    assert asyncio.run(reopened.call("node.model_roots_get", {})) == updated
    added = asyncio.run(reopened.call("node.model_roots_set", {
        "action": "add", "path": str(other),
    }))
    assert added["extra_roots"] == [str(extra.resolve()), str(other.resolve())]
    extra.rmdir()
    removed = asyncio.run(reopened.call("node.model_roots_set", {
        "action": "remove", "path": str(other / ".." / extra.name),
    }))
    assert removed["extra_roots"] == [str(other.resolve())]


def test_model_roots_reject_invalid_edits_without_replacing_config(tmp_path):
    rpc = NodeRPC(tmp_path / "state", None, None)
    existing = tmp_path / "existing"
    existing.mkdir()
    file = tmp_path / "file"
    file.touch()
    asyncio.run(rpc.call("node.model_roots_set", {"action": "add", "path": str(existing)}))
    for path in ("", "relative", str(tmp_path / "missing"), str(file), str(existing) + "\x00"):
        for params in (
            {"action": "add", "path": path},
            {"action": "set", "extra_roots": [str(existing), path]},
        ):
            with pytest.raises(RPCError) as caught:
                asyncio.run(rpc.call("node.model_roots_set", params))
            assert caught.value.code == "invalid_params"
    assert asyncio.run(rpc.call("node.model_roots_get", {}))["extra_roots"] == [
        str(existing.resolve())
    ]


def test_node_scans_use_model_config_and_honor_explicit_empty_roots(tmp_path, monkeypatch):
    rpc = NodeRPC(tmp_path / "state", None, None)
    extra = tmp_path / "extra"
    extra.mkdir()
    (extra / "test.gguf").write_bytes(b"GGUF")
    asyncio.run(rpc.call("node.model_roots_set", {"action": "add", "path": str(extra)}))

    assets = asyncio.run(rpc.call("node.assets_scan", {}))
    assert assets["definition"] == "asset-scan.v1"
    assert {root["path"]: root["kind"] for root in assets["roots"]} == {
        str((rpc.workspace / "models").resolve()): "models",
        str(extra.resolve()): "models",
        str((rpc.workspace / "engines").resolve()): "engines",
    }
    assert [item["path"] for item in assets["models"]] == [str((extra / "test.gguf").resolve())]
    empty = asyncio.run(rpc.call("node.assets_scan", {"models_roots": [], "engine_roots": []}))
    assert empty["roots"] == []
    assert assets.keys() == empty.keys()

    def inspect(roots, *, model_path, disk_path):
        return {"roots": roots, "model_path": model_path, "disk_path": disk_path}

    monkeypatch.setattr("inferyard.platforms.device_preflight.inspect_device", inspect)
    device = asyncio.run(rpc.call("node.device_check", {}))
    assert device["roots"] == [rpc.workspace / "models", extra.resolve()]
    assert asyncio.run(rpc.call("node.device_check", {"models_roots": []}))["roots"] == []


def test_delete_assets_rejects_links_outside_paths_and_evidence(tmp_path):
    rpc = NodeRPC(tmp_path / "state", None, None)
    models = rpc.workspace / "models"
    models.mkdir()
    outside = tmp_path / "outside.gguf"
    outside.touch()
    evidence = rpc.workspace / "results" / "run"
    evidence.mkdir(parents=True)
    (evidence / "manifest.json").touch()
    model = models / "model.gguf"
    model.touch()
    alias = rpc.workspace / "alias"
    targets = [outside, evidence, rpc.workspace, models / ".." / "models" / model.name]
    if os.name != "nt":
        alias.symlink_to(models, target_is_directory=True)
        link = models / "link.gguf"
        link.symlink_to(outside)
        targets += [alias / model.name, link]

    for target in targets:
        with pytest.raises(RPCError) as caught:
            asyncio.run(rpc.call("node.asset_delete", {"target": str(target)}))
        assert caught.value.code == "invalid_params"
    assert outside.is_file()
    assert (evidence / "manifest.json").is_file()
    result = asyncio.run(rpc.call("node.asset_delete", {"target": str(model), "kind": "model"}))
    assert result == {"deleted": True, "removed": str(model.resolve())}
    assert not model.exists()
