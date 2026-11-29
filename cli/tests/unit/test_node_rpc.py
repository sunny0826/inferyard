import asyncio
from types import SimpleNamespace

import pytest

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
