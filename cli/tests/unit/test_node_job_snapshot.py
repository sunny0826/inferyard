"""Regression tests for frozen_plan + config submission snapshots in rpc_job_worker."""

from __future__ import annotations

import asyncio
import hashlib
import shutil
from pathlib import Path
from typing import TYPE_CHECKING

import pytest

from inferyard.application.types import CommandRequest, CommandResult
from inferyard.config.loader import load_config
from inferyard.config.plan_inputs import read_frozen_plan
from inferyard.config.planning import write_plan
from inferyard.contracts.json_digest import SCORER_VERSION
from inferyard.contracts.validation import json_bytes
from inferyard.node._job_snapshot import load_prepared_command_request
from inferyard.node.rpc_job_worker import handle_job_prepare, run_job_async
from inferyard.runtime.batch_state import open_batch
from tests.unit.phase2_contract_helpers import experiment

if TYPE_CHECKING:
    from inferyard.contracts.json_digest import JSONRecord


def test_prepared_frozen_plan_snapshot_preserves_artifacts_and_runs(
    tmp_path: Path,
    config_path: Path,
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    loaded = load_config(config_path)
    config = loaded.config.to_dict()
    corpus = loaded.bundle.to_dict()
    config["bundle"]["path"] = "bundle.json"

    inputs = tmp_path / "inputs"
    inputs.mkdir()
    definition = experiment()
    definition["definition_versions"] = {
        "measurement": "phase2.v1",
        "scoring": SCORER_VERSION,
        "comparison": "phase2.v1",
    }
    definition["budget"]["max_wall_seconds"] = 100_000
    workload = definition["workloads"][0]
    assert isinstance(workload, dict)
    workload["timeout_seconds"] = config["execution"]["timeout_seconds"]
    workload["protocol"]["case_ids"] = [c["case_id"] for c in corpus["cases"]]
    for kind, data in (("config", config), ("bundle", corpus)):
        raw = json_bytes(data)
        (inputs / f"{kind}.json").write_bytes(raw)
        workload[kind] = {"path": f"{kind}.json", "sha256": hashlib.sha256(raw).hexdigest()}
    exp_src = inputs / "experiment.json"
    exp_src.write_bytes(json_bytes(definition))

    plan_dir = tmp_path / "src-plan"
    write_plan(exp_src, plan_dir)
    plan_file = plan_dir / "plan.json"

    state_dir = tmp_path / "state"
    prepared = handle_job_prepare(
        {
            "state_dir": str(state_dir),
            "queued": True,
            "params": {
                "job_id": "job-frozen-1",
                "config_path": str(config_path),
                "frozen_plan": str(plan_file),
            },
        }
    )
    assert prepared["batch"] is False
    # Delete the entire original plan directory to verify the snapshot is self-contained.
    shutil.rmtree(plan_dir)

    job_dir = state_dir / "jobs" / "job-frozen-1"
    reloaded = load_prepared_command_request(job_dir)
    assert reloaded is not None and reloaded.frozen_plan is not None
    plan, workloads = read_frozen_plan(reloaded.frozen_plan)
    wid = str(workload["workload_id"])
    assert wid in workloads and plan["plan_sha256"]

    opened_batch_dir = tmp_path / "verify-batch"
    opened_plan, opened_workloads = open_batch(opened_batch_dir, reloaded.frozen_plan, diagnostic=False)
    assert opened_plan["plan_sha256"] == plan["plan_sha256"] and wid in opened_workloads

    observed: list[CommandRequest] = []

    async def fake_execute(request: CommandRequest) -> tuple[int, CommandResult]:
        observed.append(request)
        assert request.frozen_plan is not None
        read_frozen_plan(request.frozen_plan)
        return 0, CommandResult("run", "completed", evidence_dir=str(job_dir / "results"))

    monkeypatch.setattr("inferyard.application.execution.execute_async", fake_execute)
    events: list[JSONRecord] = []
    asyncio.run(
        run_job_async(
            state_dir,
            "job-frozen-1",
            {"config_path": str(config_path), "frozen_plan": str(plan_file)},
            emit_fn=events.append,
        )
    )
    assert len(observed) == 1
    assert any(
        ev.get("event") == "job.updated"
        and isinstance(ev.get("data"), dict)
        and ev["data"].get("state") == "done"
        for ev in events
    )
