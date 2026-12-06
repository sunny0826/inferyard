import asyncio
import json
import os
import stat
import time
from types import SimpleNamespace

import pytest

from inferyard import __version__
from inferyard.contracts.validation import validate_document
from inferyard.node.report_export import export_report, list_reports
from inferyard.node.rpc import NodeRPC, RPCError
from inferyard.provisioning.preparation_io import PreparationError, new_path
from tests.factories import FakeJobs, write_executable, write_json
from tests.helpers import fixture_run


def _call(rpc: NodeRPC, method: str, params: dict):
    return asyncio.run(rpc.call(method, params))


def test_report_export_by_batch_job_id_resolves_nested_runs(tmp_path):
    batch_root = tmp_path / "batch-1"
    run_a = fixture_run(batch_root / "runs" / "run-a")
    run_b = fixture_run(batch_root / "runs" / "run-b")
    jobs = SimpleNamespace(
        jobs={"batch-job": {"job_id": "batch-job", "evidence_dir": str(batch_root), "result": {"details": {"runs": [str(run_a), str(run_b)]}}}}
    )
    result = _call(NodeRPC(tmp_path / "state", None, jobs), "report.export", {"remote_report_id": "batch-job"})
    assert result["verified_from_raw"] is True and len(result["report"]["runs"]) == 2


def test_empty_workspace_clean_preserves_assets_and_active_jobs(tmp_path):
    state = tmp_path / "state"
    jobs = FakeJobs(items=[{"job_id": "done", "state": "done"}, {"job_id": "active", "state": "running"}])
    rpc = NodeRPC(state, None, jobs)

    def put(path):
        path.parent.mkdir(parents=True, exist_ok=True)
        path.write_text("artifact")

    for p in (
        state / "jobs" / "done" / "results" / "run" / "manifest.json",
        state / "jobs" / "done" / "job.json",
        state / "jobs" / "active" / "results" / "run" / "manifest.json",
        state / "reports" / "export-one" / "studio.json",
        state / "reports" / "curated" / "studio.json",
        *(rpc.workspace / name / "artifact.txt" for name in ("candidates", "bound", "results", "reports")),
        rpc.workspace / "models" / "model.gguf",
        rpc.workspace / "engines" / "engine" / "installation.json",
    ):
        put(p)

    assert _call(rpc, "workspace.clean", {})["removed"]
    assert not (state / "jobs" / "done" / "results").exists()
    assert (state / "jobs" / "done" / "job.json").is_file()
    assert (state / "jobs" / "active" / "results" / "run" / "manifest.json").is_file()
    assert not (state / "reports" / "export-one").exists() and (state / "reports" / "curated" / "studio.json").is_file()
    for name in ("candidates", "bound", "results", "reports"):
        assert (rpc.workspace / name).is_dir() and list((rpc.workspace / name).iterdir()) == []
    assert (rpc.workspace / "models" / "model.gguf").is_file()
    assert (rpc.workspace / "engines" / "engine" / "installation.json").is_file()


def test_service_stop_blocked_when_busy_and_ping_reflects_autostart(tmp_path):
    stopped = []
    rpc_busy = NodeRPC(tmp_path / "busy", SimpleNamespace(stop=lambda sid, timeout=5: stopped.append(sid)), FakeJobs(True))
    with pytest.raises(RPCError) as caught:
        _call(rpc_busy, "service.stop", {"service_id": "svc-1"})
    assert caught.value.code == "run_active" and stopped == []

    rpc = NodeRPC(tmp_path / "ping", None, None)
    before = time.time()
    ping = _call(rpc, "node.ping", {})
    assert before <= ping.pop("ts") <= time.time()
    assert ping == {"ok": True, "cli_version": __version__, "autostart_installed": False}
    (tmp_path / "ping" / "autostart.json").touch()
    assert _call(rpc, "node.ping", {})["autostart_installed"] is True


def test_model_roots_are_normalized_persisted_and_removable(tmp_path):
    state = tmp_path / "state"
    rpc = NodeRPC(state, None, None)
    primary, extra, other = rpc.workspace / "models", tmp_path / "extra", tmp_path / "other"
    for d in (primary, extra, other):
        d.mkdir()
    workspace = str(rpc.workspace)
    assert _call(rpc, "node.model_roots_get", {}) == {"primary_root": str(primary), "extra_roots": [], "workspace_root": workspace}

    updated = _call(rpc, "node.model_roots_set", {"action": "set", "extra_roots": [str(primary), str(extra), str(other / ".." / extra.name)]})
    assert updated == {"primary_root": str(primary), "extra_roots": [str(extra.resolve())], "workspace_root": workspace}
    config = state / "model_roots.json"
    assert json.loads(config.read_text()) == [str(extra.resolve())]
    if os.name != "nt":
        assert stat.S_IMODE(config.stat().st_mode) == 0o600

    reopened = NodeRPC(state, None, None)
    assert _call(reopened, "node.model_roots_get", {}) == updated
    assert _call(reopened, "node.model_roots_set", {"action": "add", "path": str(other)})["extra_roots"] == [str(extra.resolve()), str(other.resolve())]
    extra.rmdir()
    assert _call(reopened, "node.model_roots_set", {"action": "remove", "path": str(other / ".." / extra.name)})["extra_roots"] == [str(other.resolve())]


def test_model_roots_reject_invalid_edits_without_replacing_config(tmp_path):
    rpc = NodeRPC(tmp_path / "state", None, None)
    existing, file = tmp_path / "existing", tmp_path / "file"
    existing.mkdir()
    file.touch()
    _call(rpc, "node.model_roots_set", {"action": "add", "path": str(existing)})
    for path in ("", "relative", str(tmp_path / "missing"), str(file), str(existing) + "\x00"):
        for params in ({"action": "add", "path": path}, {"action": "set", "extra_roots": [str(existing), path]}):
            with pytest.raises(RPCError) as caught:
                _call(rpc, "node.model_roots_set", params)
            assert caught.value.code == "invalid_params"
    assert _call(rpc, "node.model_roots_get", {})["extra_roots"] == [str(existing.resolve())]


def test_node_scans_use_model_config_and_honor_explicit_empty_roots(tmp_path, monkeypatch):
    rpc = NodeRPC(tmp_path / "state", None, None)
    extra = tmp_path / "extra"
    extra.mkdir()
    (extra / "test.gguf").write_bytes(b"GGUF")
    _call(rpc, "node.model_roots_set", {"action": "add", "path": str(extra)})

    assets = _call(rpc, "node.assets_scan", {})
    assert assets["definition"] == "asset-scan.v1"
    assert {root["path"]: root["kind"] for root in assets["roots"]} == {
        str((rpc.workspace / "models").resolve()): "models",
        str(extra.resolve()): "models",
        str((rpc.workspace / "engines").resolve()): "engines",
    }
    assert [item["path"] for item in assets["models"]] == [str((extra / "test.gguf").resolve())]
    empty = _call(rpc, "node.assets_scan", {"models_roots": [], "engine_roots": []})
    assert empty["roots"] == [] and assets.keys() == empty.keys()

    monkeypatch.setattr(
        "inferyard.platforms.device_preflight.inspect_device",
        lambda roots, *, model_path, disk_path: {"roots": roots, "model_path": model_path, "disk_path": disk_path},
    )
    assert _call(rpc, "node.device_check", {})["roots"] == [rpc.workspace / "models", extra.resolve()]
    assert _call(rpc, "node.device_check", {"models_roots": []})["roots"] == []


def test_delete_assets_rejects_links_outside_paths_and_evidence(tmp_path):
    rpc = NodeRPC(tmp_path / "state", None, None)
    models = rpc.workspace / "models"
    models.mkdir()
    outside, evidence = tmp_path / "outside.gguf", rpc.workspace / "results" / "run"
    outside.touch()
    evidence.mkdir(parents=True)
    (evidence / "manifest.json").touch()
    model = models / "model.gguf"
    model.touch()
    targets = [outside, evidence, rpc.workspace, models / ".." / "models" / model.name]
    if os.name != "nt":
        alias, link = rpc.workspace / "alias", models / "link.gguf"
        alias.symlink_to(models, target_is_directory=True)
        link.symlink_to(outside)
        targets += [alias / model.name, link]

    for target in targets:
        with pytest.raises(RPCError) as caught:
            _call(rpc, "node.asset_delete", {"target": str(target)})
        assert caught.value.code == "invalid_params"
    assert outside.is_file() and (evidence / "manifest.json").is_file()
    assert _call(rpc, "node.asset_delete", {"target": str(model), "kind": "model"}) == {"deleted": True, "removed": str(model.resolve())}
    assert not model.exists()


def test_delete_managed_model_and_engine_removes_receipted_directory_for_reinstall(tmp_path):
    rpc = NodeRPC(tmp_path / "state", None, None)
    managed_dir = rpc.workspace / "models" / "qwen-4b"
    managed_dir.mkdir(parents=True)
    gguf_file = managed_dir / "qwen-4b.gguf"
    gguf_file.write_bytes(b"GGUF")
    (managed_dir / "source.json").write_text('{"definition":"model-source.v3"}')

    manual_gguf = rpc.workspace / "models" / "manual" / "manual.gguf"
    manual_gguf.parent.mkdir(parents=True)
    manual_gguf.write_bytes(b"GGUF")

    by_path = {item["path"]: item for item in _call(rpc, "node.assets_scan", {"include_engine_meta": True})["models"]}
    assert by_path[str(gguf_file.resolve())].get("delete_path") == str(managed_dir.resolve())
    assert "delete_path" not in by_path[str(manual_gguf.resolve())]
    assert _call(rpc, "node.asset_delete", {"target": str(gguf_file), "kind": "model"}) == {"deleted": True, "removed": str(managed_dir.resolve())}
    assert not managed_dir.exists()

    eng_dir = rpc.workspace / "engines" / "llama-cpp-b1"
    bin_dir = eng_dir / "bin"
    server = write_executable(bin_dir / "llama-server", "#!/bin/sh\n")
    write_json(eng_dir / "engine-prepare.json", {})
    if os.name != "nt":
        (bin_dir / "libllama.so.0").write_bytes(b"ELF")
        (bin_dir / "libllama.so").symlink_to("libllama.so.0")
        outside = tmp_path / "outside.so"
        outside.write_bytes(b"OUT")
        escape_link = bin_dir / "escape.so"
        escape_link.symlink_to(outside)
        with pytest.raises(RPCError) as caught:
            _call(rpc, "node.asset_delete", {"target": str(server), "kind": "engine"})
        assert caught.value.code == "invalid_params" and outside.is_file()
        escape_link.unlink()

    assert _call(rpc, "node.asset_delete", {"target": str(server), "kind": "engine"}) == {"deleted": True, "removed": str(eng_dir.resolve())}
    assert not eng_dir.exists()


def test_assets_scan_includes_managed_venv_installation_json_and_delete_removes_dir(tmp_path):
    rpc = NodeRPC(tmp_path / "state", None, None)
    mlx_dir = rpc.workspace / "engines" / "mlx-lm-0.25.0"
    venv_bin = mlx_dir / "venv" / ("Scripts" if os.name == "nt" else "bin")
    venv_bin.mkdir(parents=True)
    exe = venv_bin / ("python.exe" if os.name == "nt" else "python3")
    base_python = write_executable(tmp_path / "base-python", "#!/bin/sh\n")
    if os.name != "nt":
        exe.symlink_to(base_python)
    else:
        exe.write_text("#!/bin/sh\n")
    inst = write_json(mlx_dir / "installation.json", {"family": "mlx-lm", "executable": str(exe)})

    assets = _call(rpc, "node.assets_scan", {})
    assert assets["definition"] == "asset-scan.v1"
    assert [item["path"] for item in assets["engines"]] == [str(inst.resolve())]
    assert assets["engines"][0]["receipt"] == str(inst.resolve())
    assert _call(rpc, "node.asset_delete", {"target": str(inst), "kind": "engine"}) == {"deleted": True, "removed": str(mlx_dir.resolve())}
    assert not mlx_dir.exists() and base_python.is_file()


def test_managed_venv_delete_allows_venv_manifest_but_protects_top_level_evidence(tmp_path):
    rpc = NodeRPC(tmp_path / "state", None, None)
    vllm_dir = rpc.workspace / "engines" / "vllm-0.31.0"
    pkg_dir = vllm_dir / "venv" / "lib" / "python3.12" / "site-packages" / "flashinfer"
    write_json(pkg_dir / "manifest.json", {})
    inst = write_json(vllm_dir / "installation.json", {"family": "vllm", "executable": str(vllm_dir / "venv" / "bin" / "python3")})

    for blocked_file in (
        vllm_dir / "manifest.json", vllm_dir / "venv" / "manifest.json",
        pkg_dir / "events.jsonl", pkg_dir / "studio.json", pkg_dir / "run-result.json",
    ):
        blocked_file.write_text("{}", encoding="utf-8")
        with pytest.raises(RPCError) as blocked:
            _call(rpc, "node.asset_delete", {"target": str(inst), "kind": "engine"})
        assert blocked.value.code == "invalid_params" and "asset_delete_protected_evidence" in blocked.value.message
        assert vllm_dir.exists()
        blocked_file.unlink()

    assert _call(rpc, "node.asset_delete", {"target": str(inst), "kind": "engine"}) == {"deleted": True, "removed": str(vllm_dir.resolve())}
    assert not vllm_dir.exists()


def test_node_rpc_init_creates_engines_dir_for_first_cli_setup(tmp_path):
    rpc = NodeRPC(tmp_path / "fresh-state", None, None)
    engines_dir = rpc.workspace / "engines"
    assert engines_dir.is_dir() and new_path(engines_dir / "polystrata") == (engines_dir.resolve() / "polystrata")


@pytest.mark.parametrize(
    ("exc", "want_code", "want_msg", "want_details"),
    [
        (PreparationError("model_context_unsupported", details={"requested_context_size": 65536, "max_context_size": 32768}), "model_context_unsupported", "model_context_unsupported", {"requested_context_size": 65536, "max_context_size": 32768}),
        (ValueError("bad proxy https://bob:secretpw@10.0.0.2:8080\x1b[31m\x07"), "invalid_params", "bad proxy https://***@10.0.0.2:8080", None),
        (RuntimeError("upstream failed with Bearer sk-topsecret12345678\nline2"), "operation_failed", "upstream failed with Bearer *** line2", None),
    ],
)
def test_node_rpc_preserves_preparation_error_code_and_redacts_exception_messages(
    tmp_path, exc, want_code, want_msg, want_details
):
    supervisor = SimpleNamespace(start=lambda _p: (_ for _ in ()).throw(exc), list=lambda: [])
    rpc = NodeRPC(tmp_path / "state", supervisor, None)
    with pytest.raises(RPCError) as err:
        _call(rpc, "service.start", {})
    assert (err.value.code, err.value.message) == (want_code, want_msg)
    if want_details is not None:
        assert err.value.details == want_details


def test_node_rpc_rejects_untrusted_service_plans_and_out_of_root_report_export(tmp_path):
    called = []

    async def fake_start(params):
        called.append(params)
        return {"service_id": "svc-1"}

    rpc = NodeRPC(tmp_path / "state", SimpleNamespace(start=fake_start, list=lambda: []), None)
    for payload in (
        {"plan": {"argv": ["/bin/sh", "-c", "echo pwned"], "endpoint": "http://127.0.0.1:48857"}},
        {"serve_plan": str(tmp_path / "outside.json")},
    ):
        with pytest.raises(RPCError) as exc:
            _call(rpc, "service.start", payload)
        assert exc.value.code == "invalid_params"
    assert called == []

    for bad_id in ("D:escaped", "C:foo", ".hidden", "../escape", "a:b", "job-1\n"):
        with pytest.raises(RPCError) as exc:
            _call(rpc, "report.export", {"remote_report_id": bad_id})
        assert (exc.value.code, exc.value.message) == ("invalid_params", "invalid report_id")

    outside = tmp_path / "outside"
    outside.mkdir()
    for params in (
        {"report_path": str(outside)},
        {"run_path": str(outside)},
        {"run_paths": [str(outside)]},
        {"report_path": str(rpc.state_dir / "reports" / "rep-1"), "out": str(outside / "pwn")},
    ):
        with pytest.raises(RPCError) as exc:
            _call(rpc, "report.export", params)
        assert exc.value.code == "invalid_params" and "outside_allowed_roots" in exc.value.message


def test_raw_and_existing_report_exports_have_distinct_provenance(tmp_path):
    run = fixture_run(tmp_path / "run")
    raw = export_report(state_dir=tmp_path / "state", run_path=str(run), out=str(tmp_path / "raw"))
    assert raw["verified_from_raw"] is True and raw["verification"] == "raw_evidence" and raw["report"]["schema_version"] == 3
    assert raw["rerunnable_run_paths"] == [str(run.resolve())] and raw["resumable_run_paths"] == []
    validate_document("studio_report", raw["report"])

    existing = export_report(state_dir=tmp_path / "state", report_path=raw["path"], out=str(tmp_path / "existing"))
    assert existing["verified_from_raw"] is False and existing["verification"] == "schema_only" and existing["report"] == raw["report"]
    assert existing["rerunnable_run_paths"] == [str(run.resolve())] and existing["resumable_run_paths"] == []
    assert list_reports(tmp_path / "state" / "reports") == []

    synced = export_report(state_dir=tmp_path / "state", report_path=raw["path"])
    assert (synced["path"], synced["report"], synced["rerunnable_run_paths"], synced["resumable_run_paths"]) == (
        raw["path"], raw["report"], [str(run.resolve())], [],
    )
    assert not (tmp_path / "state" / "reports").exists()
