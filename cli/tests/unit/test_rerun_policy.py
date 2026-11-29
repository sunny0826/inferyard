"""Rerun lineage and version comparison boundary checks."""

from copy import deepcopy

import pytest

from inferyard.analysis.comparison import compare_trials
from inferyard.analysis.ledger import read_trial
from inferyard.application.types import CommandRequest
from inferyard.errors import PreflightError
from inferyard.evidence.storage import read_json
from inferyard.runtime import runner
from tests.helpers import fixture_run
from tests.legacy_journal import LegacyJournal


@pytest.mark.parametrize("field", ["tool_version", "measurement", "scoring"])
def test_rerun_accepts_version_difference_and_comparison_tracks_it(tmp_path, monkeypatch, field):
    root = fixture_run(tmp_path / "parent", states=["completed"] * 3, comparison_mode="model")
    parent = read_trial(root)
    changed = deepcopy(parent)
    if field in ("measurement", "scoring"):
        changed["run"]["definition_versions"][field] = "changed.v99"
        condition = "run.definition_versions." + field
    else:
        changed["run"]["tool_version"] = "older"
        condition = "run.tool_version"
    monkeypatch.setattr(runner, "read_trial", lambda *a, **kw: changed)
    old_pid = parent["config"]["endpoint"]["server_pid"]

    def ticks(pid):
        if pid == old_pid:
            raise PreflightError("service_process_unavailable")
        return 98765

    monkeypatch.setattr(runner, "process_start_ticks", ticks)
    request = CommandRequest(
        "run", from_run=root, server_pid=old_pid + 1, endpoint_url="http://127.0.0.1:9090"
    )
    loaded, ancestor = runner.load_rerun(request)
    journal = LegacyJournal(
        tmp_path / "child",
        parent["plan"],
        parent["run"]["trial_id"],
        loaded.config.to_dict(),
        loaded.bundle.to_dict(),
        rerun_parent=ancestor,
        execution_mode="single",
    )
    try:
        run = read_json(journal.path / "run.json")
        assert run["relation"] == "rerun"
        assert run["parent_run_id"] == parent["run"]["run_id"]
    finally:
        journal.close()
    result = compare_trials(parent, changed)
    assert next(c for c in result["conditions"] if c["field"] == condition)["status"] == "different"
    if field == "tool_version":
        assert not any(result["eligibility"].values())
    elif field == "measurement":
        assert not result["eligibility"]["completion"]
    else:
        assert not result["eligibility"]["quality"]
