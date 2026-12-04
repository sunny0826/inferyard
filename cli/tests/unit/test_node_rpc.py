import asyncio
import json
import os
import stat
import time
from types import SimpleNamespace

import pytest

from inferyard import __version__
from inferyard.node.rpc import NodeRPC, RPCError
from tests.helpers import fixture_run


def test_report_export_by_batch_job_id_resolves_nested_runs(tmp_path):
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

    workspace = str(rpc.workspace)
    assert asyncio.run(rpc.call("node.model_roots_get", {})) == {
        "primary_root": str(primary), "extra_roots": [], "workspace_root": workspace,
    }
    updated = asyncio.run(rpc.call("node.model_roots_set", {
        "action": "set",
        "extra_roots": [str(primary), str(extra), str(other / ".." / extra.name)],
    }))
    assert updated == {
        "primary_root": str(primary),
        "extra_roots": [str(extra.resolve())],
        "workspace_root": workspace,
    }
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


def test_delete_managed_model_and_engine_removes_receipted_directory_for_reinstall(tmp_path):
    rpc = NodeRPC(tmp_path / "state", None, None)
    managed_model_dir = rpc.workspace / "models" / "qwen-4b"
    managed_model_dir.mkdir(parents=True)
    gguf_file = managed_model_dir / "qwen-4b.gguf"
    gguf_file.write_bytes(b"GGUF")
    (managed_model_dir / "source.json").write_text('{"definition":"model-source.v3"}')

    manual_model_dir = rpc.workspace / "models" / "manual"
    manual_model_dir.mkdir(parents=True)
    manual_gguf = manual_model_dir / "manual.gguf"
    manual_gguf.write_bytes(b"GGUF")

    scan_meta = asyncio.run(rpc.call("node.assets_scan", {"include_engine_meta": True}))
    by_path = {item["path"]: item for item in scan_meta["models"]}
    assert by_path[str(gguf_file.resolve())].get("delete_path") == str(managed_model_dir.resolve())
    assert "delete_path" not in by_path[str(manual_gguf.resolve())]

    removed = asyncio.run(rpc.call("node.asset_delete", {"target": str(gguf_file), "kind": "model"}))
    assert removed == {"deleted": True, "removed": str(managed_model_dir.resolve())}
    assert not managed_model_dir.exists()

    managed_engine_dir = rpc.workspace / "engines" / "llama-cpp-b1"
    bin_dir = managed_engine_dir / "bin"
    bin_dir.mkdir(parents=True)
    server = bin_dir / "llama-server"
    server.write_text("#!/bin/sh\n")
    (managed_engine_dir / "engine-prepare.json").write_text("{}")
    if os.name != "nt":
        real_lib = bin_dir / "libllama.so.0"
        real_lib.write_bytes(b"ELF")
        (bin_dir / "libllama.so").symlink_to("libllama.so.0")
        outside = tmp_path / "outside.so"
        outside.write_bytes(b"OUT")
        escape_link = bin_dir / "escape.so"
        escape_link.symlink_to(outside)
        with pytest.raises(RPCError) as caught:
            asyncio.run(rpc.call("node.asset_delete", {"target": str(server), "kind": "engine"}))
        assert caught.value.code == "invalid_params"
        assert outside.is_file()
        escape_link.unlink()

    removed_eng = asyncio.run(rpc.call("node.asset_delete", {"target": str(server), "kind": "engine"}))
    assert removed_eng == {"deleted": True, "removed": str(managed_engine_dir.resolve())}
    assert not managed_engine_dir.exists()


def test_assets_scan_includes_managed_venv_installation_json_and_delete_removes_dir(tmp_path):
    rpc = NodeRPC(tmp_path / "state", None, None)
    mlx_dir = rpc.workspace / "engines" / "mlx-lm-0.25.0"
    venv_bin = mlx_dir / "venv" / ("Scripts" if os.name == "nt" else "bin")
    venv_bin.mkdir(parents=True)
    exe = venv_bin / ("python.exe" if os.name == "nt" else "python3")
    base_python = tmp_path / "base-python"
    base_python.write_text("#!/bin/sh\n")
    if os.name != "nt":
        base_python.chmod(0o755)
        exe.symlink_to(base_python)
    else:
        exe.write_text("#!/bin/sh\n")
    inst = mlx_dir / "installation.json"
    inst.write_text(json.dumps({"family": "mlx-lm", "executable": str(exe)}))

    assets = asyncio.run(rpc.call("node.assets_scan", {}))
    assert assets["definition"] == "asset-scan.v1"
    assert [item["path"] for item in assets["engines"]] == [str(inst.resolve())]
    assert assets["engines"][0]["receipt"] == str(inst.resolve())

    removed = asyncio.run(rpc.call("node.asset_delete", {"target": str(inst), "kind": "engine"}))
    assert removed == {"deleted": True, "removed": str(mlx_dir.resolve())}
    assert not mlx_dir.exists()
    assert base_python.is_file()


def test_managed_venv_delete_allows_venv_manifest_but_protects_top_level_evidence(tmp_path):
    rpc = NodeRPC(tmp_path / "state", None, None)
    vllm_dir = rpc.workspace / "engines" / "vllm-0.31.0"
    pkg_dir = vllm_dir / "venv" / "lib" / "python3.12" / "site-packages" / "flashinfer"
    pkg_dir.mkdir(parents=True)
    (pkg_dir / "manifest.json").write_text("{}", encoding="utf-8")
    inst = vllm_dir / "installation.json"
    inst.write_text(json.dumps({"family": "vllm", "executable": str(vllm_dir / "venv" / "bin" / "python3")}))

    # Protected evidence must stay blocked at top level, venv root, and for non-manifest markers inside site-packages.
    for blocked_file in (
        vllm_dir / "manifest.json",
        vllm_dir / "venv" / "manifest.json",
        pkg_dir / "events.jsonl",
        pkg_dir / "studio.json",
        pkg_dir / "run-result.json",
    ):
        blocked_file.write_text("{}", encoding="utf-8")
        with pytest.raises(RPCError) as blocked:
            asyncio.run(rpc.call("node.asset_delete", {"target": str(inst), "kind": "engine"}))
        assert blocked.value.code == "invalid_params"
        assert "asset_delete_protected_evidence" in blocked.value.message
        assert vllm_dir.exists()
        blocked_file.unlink()

    removed = asyncio.run(rpc.call("node.asset_delete", {"target": str(inst), "kind": "engine"}))
    assert removed == {"deleted": True, "removed": str(vllm_dir.resolve())}
    assert not vllm_dir.exists()


def test_node_rpc_init_creates_engines_dir_for_first_cli_setup(tmp_path):
    from inferyard.provisioning.preparation_io import new_path

    rpc = NodeRPC(tmp_path / "fresh-state", None, None)
    engines_dir = rpc.workspace / "engines"
    assert engines_dir.is_dir()
    assert new_path(engines_dir / "polystrata") == (engines_dir.resolve() / "polystrata")


def test_node_rpc_preserves_preparation_error_code_and_redacts_exception_messages(tmp_path):
    from inferyard.provisioning.preparation_io import PreparationError

    def raise_prep(_params):
        raise PreparationError(
            "model_context_unsupported",
            details={"requested_context_size": 65536, "max_context_size": 32768},
        )

    def raise_val(_params):
        raise ValueError("bad proxy https://bob:secretpw@10.0.0.2:8080\x1b[31m\x07")

    def raise_rt(_params):
        raise RuntimeError("upstream failed with Bearer sk-topsecret12345678\nline2")

    supervisor = SimpleNamespace(start=raise_prep, list=lambda: [])
    rpc = NodeRPC(tmp_path / "state", supervisor, None)
    with pytest.raises(RPCError) as prep_err:
        asyncio.run(rpc.call("service.start", {}))
    assert prep_err.value.code == "model_context_unsupported"
    assert prep_err.value.message == "model_context_unsupported"
    assert prep_err.value.details == {"requested_context_size": 65536, "max_context_size": 32768}

    supervisor.start = raise_val
    with pytest.raises(RPCError) as val_err:
        asyncio.run(rpc.call("service.start", {}))
    assert val_err.value.code == "invalid_params"
    assert val_err.value.message == "bad proxy https://***@10.0.0.2:8080"

    supervisor.start = raise_rt
    with pytest.raises(RPCError) as rt_err:
        asyncio.run(rpc.call("service.start", {}))
    assert rt_err.value.code == "operation_failed"
    assert rt_err.value.message == "upstream failed with Bearer *** line2"


def test_node_rpc_rejects_untrusted_service_plans_and_out_of_root_report_export(tmp_path):
    called = []

    async def fake_start(params):
        called.append(params)
        return {"service_id": "svc-1"}

    supervisor = SimpleNamespace(start=fake_start, list=lambda: [])
    rpc = NodeRPC(tmp_path / "state", supervisor, None)

    for payload in (
        {"plan": {"argv": ["/bin/sh", "-c", "echo pwned"], "endpoint": "http://127.0.0.1:48857"}},
        {"serve_plan": str(tmp_path / "outside.json")},
    ):
        with pytest.raises(RPCError) as exc:
            asyncio.run(rpc.call("service.start", payload))
        assert exc.value.code == "invalid_params"
    assert called == []

    for bad_id in ("D:escaped", "C:foo", ".hidden", "../escape", "a:b", "job-1\n"):
        with pytest.raises(RPCError) as exc:
            asyncio.run(rpc.call("report.export", {"remote_report_id": bad_id}))
        assert exc.value.code == "invalid_params"
        assert exc.value.message == "invalid report_id"

    outside = tmp_path / "outside"
    outside.mkdir()
    for params in (
        {"report_path": str(outside)},
        {"run_path": str(outside)},
        {"run_paths": [str(outside)]},
        {"report_path": str(rpc.state_dir / "reports" / "rep-1"), "out": str(outside / "pwn")},
    ):
        with pytest.raises(RPCError) as exc:
            asyncio.run(rpc.call("report.export", params))
        assert exc.value.code == "invalid_params"
        assert "outside_allowed_roots" in exc.value.message

