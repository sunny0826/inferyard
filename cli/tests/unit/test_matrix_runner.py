from __future__ import annotations

import asyncio
import json
import os
from pathlib import Path

import pytest

from inferyard import __version__
from inferyard.errors import ContractError
from inferyard.matrix import trial as trial_module
from inferyard.matrix.plan import expand, load_plan
from inferyard.matrix.preflight import GIB, Probes
from inferyard.matrix.runner import MatrixBlocked, MatrixDeps, acquire_output_lock, run_matrix
from inferyard.matrix.trial import TrialOutcome, metrics_from_report
from inferyard.node import job_orchestrator
from tests.factories import FakeSupervisor, make_matrix_probes, write_json


def _plan(**overrides) -> dict:
    return {
        "schema_version": 3,
        "run_id": "mx-test",
        "node": "test-node",
        "suite": "zh-core",
        "reasoning_mode": "off",
        "smoke": {"suite": "zh-smoke", "min_pass_rate": 0.5},
        "preflight": {"min_available_ram_gib": 4, "forbid_processes": ["llama-server"]},
        "groups": [
            {
                "id": "g1",
                "engines": [{"name": "Prism", "path": "/e/llama-server", "family": "llama-cpp"}],
                "models": [{"name": "M", "path": "/m/m.gguf"}],
                "context_sizes": [4096, 8192],
                "variants": [{"label": "q8", "args": ["-ctk", "q8_0"]}],
                "min_speed_tps": 20,
            }
        ],
        **overrides,
    }


class FakeTrials:
    def __init__(self, scores=None, decode=30.0):
        self.calls: list[tuple[Path, dict]] = []
        self.scores = scores or {"zh-smoke": (30, 40), "zh-core": (100, 120)}
        self.decode = decode

    async def __call__(self, job_dir: Path, params: dict) -> TrialOutcome:
        job_dir.mkdir(parents=True)
        self.calls.append((job_dir, params))
        passed, total = self.scores[params["bundles"][0]]
        return TrialOutcome(
            "done",
            run_path=str(job_dir / "run"),
            metrics={
                "passed": passed, "total": total,
                "decode_tokens_per_second": self.decode,
                "output_tokens_per_second": 12.0, "peak_rss_bytes": None,
            },
        )


def _deps(trials, probes=None) -> MatrixDeps:
    def export(runs, out):
        return str(write_json(out / "studio.json", runs))

    return MatrixDeps(trials, export, probes or make_matrix_probes(), settle_seconds=0)


def _run(plan_path: Path, out: Path, deps: MatrixDeps):
    return asyncio.run(run_matrix(plan_path, out, deps))


def test_expand_orders_trials_and_rejects_duplicate_groups_and_bad_json(tmp_path: Path) -> None:
    trials = expand(load_plan(write_json(tmp_path / "plan.json", _plan())))
    assert [t.trial_id for t in trials] == ["g1--e0m0--c4096--q8", "g1--e0m0--c8192--q8"]
    assert trials[0].extra_args == ("-ctk", "q8_0") and trials[0].preflight["min_available_ram_gib"] == 4

    dup = _plan()
    dup["groups"].append(dict(dup["groups"][0]))
    with pytest.raises(ContractError):
        load_plan(write_json(tmp_path / "dup.json", dup))

    bad = tmp_path / "bad.json"
    bad.write_text('{"schema_version": 3,}', encoding="utf-8")
    with pytest.raises(ContractError):
        load_plan(bad)


def test_complete_run_smokes_each_pair_once_and_reports(tmp_path: Path) -> None:
    trials = FakeTrials()
    code, summary = _run(write_json(tmp_path / "plan.json", _plan()), tmp_path / "out", _deps(trials))
    assert code == 0 and summary["status"] == "complete"
    assert [params["bundles"][0] for _, params in trials.calls] == ["zh-smoke", "zh-core", "zh-core"]
    formal = trials.calls[1][1]
    assert formal["extra_args"] == ["-ctk", "q8_0"] and formal["reasoning_mode"] == "off"

    default_plan = _plan()
    default_plan.pop("reasoning_mode")
    default_trials = FakeTrials()
    code_def, _ = _run(write_json(tmp_path / "plan-default.json", default_plan), tmp_path / "out-default", _deps(default_trials))
    assert code_def == 0 and default_trials.calls[1][1]["reasoning_mode"] == "on"
    first = summary["trials"][0]
    assert (first["passed"], first["total"]) == (100, 120)
    assert first["speed_metric"] == "decode_tokens_per_second"
    assert first["below_speed_floor"] is False and first["peak_rss_bytes"] is None
    assert summary["studio_report"].endswith("studio.json")
    assert json.loads((tmp_path / "out" / "matrix-summary.json").read_text(encoding="utf-8"))["trials"] == summary["trials"]


def test_missing_decode_falls_back_to_output_speed(tmp_path: Path) -> None:
    code, summary = _run(write_json(tmp_path / "plan.json", _plan()), tmp_path / "out", _deps(FakeTrials(decode=None)))
    trial = summary["trials"][0]
    assert code == 0 and trial["decode_tokens_per_second"] is None
    assert trial["speed_metric"] == "output_tokens_per_second" and trial["below_speed_floor"] is True


def test_smoke_failure_blocks_formal_trials(tmp_path: Path) -> None:
    trials = FakeTrials(scores={"zh-smoke": (0, 40), "zh-core": (100, 120)})
    code, summary = _run(write_json(tmp_path / "plan.json", _plan()), tmp_path / "out", _deps(trials))
    assert code == 3 and summary["status"] == "partial" and len(trials.calls) == 1
    assert {t["status"] for t in summary["trials"]} == {"smoke_blocked"}
    assert summary["smoke"][0]["reason"] == "smoke_below_threshold" and summary["studio_report"] is None


def test_preflight_block_stops_then_resume_skips_finished(tmp_path: Path) -> None:
    plan_path, out = write_json(tmp_path / "plan.json", _plan()), tmp_path / "out"
    state = {"ram": 16}
    probes = Probes(
        host_dirty=lambda: False, available_ram=lambda: int(state["ram"] * GIB),
        free_vram=lambda: None, process_names=set, sleep=lambda _s: None,
    )
    trials = FakeTrials()

    async def drop_after_first(job_dir, params):
        outcome = await trials(job_dir, params)
        if params["bundles"] == ["zh-core"]:
            state["ram"] = 1
        return outcome

    code, summary = _run(plan_path, out, _deps(drop_after_first, probes))
    assert code == 2 and summary["blocked_reason"] == "available_ram_below_threshold"
    assert [t["status"] for t in summary["trials"]] == ["done", "pending"]

    state["ram"] = 16
    code, summary = _run(plan_path, out, _deps(drop_after_first, probes))
    assert code == 0 and [p["bundles"][0] for _, p in trials.calls] == ["zh-smoke", "zh-core", "zh-core"]


@pytest.mark.parametrize(
    ("probe_kwargs", "want_reason"),
    [({"names": {"llama-server"}}, "residual_process"), ({"dirty": True}, "host_lock_dirty")],
)
def test_residual_process_and_dirty_host_block(tmp_path: Path, probe_kwargs, want_reason) -> None:
    code, summary = _run(
        write_json(tmp_path / "plan.json", _plan()), tmp_path / "out", _deps(FakeTrials(), make_matrix_probes(**probe_kwargs))
    )
    assert code == 2 and summary["blocked_reason"] == want_reason


def test_resume_plan_mismatch_version_and_nonempty_output_block(tmp_path: Path) -> None:
    out = tmp_path / "out"
    _run(write_json(tmp_path / "p1.json", _plan()), out, _deps(FakeTrials()))
    with pytest.raises(MatrixBlocked, match="matrix_plan_mismatch"):
        _run(write_json(tmp_path / "p2.json", _plan(node="other")), out, _deps(FakeTrials()))

    with pytest.raises(MatrixBlocked, match="version_mismatch"):
        _run(write_json(tmp_path / "pv.json", _plan(expected_version="0.0.0")), tmp_path / "o", _deps(FakeTrials()))
    assert _run(write_json(tmp_path / "pok.json", _plan(expected_version=__version__)), tmp_path / "o", _deps(FakeTrials()))[0] == 0

    stray = tmp_path / "stray"
    stray.mkdir()
    (stray / "x").write_text("x", encoding="utf-8")
    with pytest.raises(MatrixBlocked, match="output_not_empty"):
        _run(write_json(tmp_path / "ps.json", _plan()), stray, _deps(FakeTrials()))


def test_failed_trial_is_partial_and_not_retried(tmp_path: Path) -> None:
    calls = []

    async def failing(_job_dir, params):
        calls.append(params["bundles"][0])
        if params["bundles"] == ["zh-smoke"]:
            return TrialOutcome("done", metrics={"passed": 40, "total": 40})
        return TrialOutcome("failed", "engine_start_failed")

    plan_path, out = write_json(tmp_path / "plan.json", _plan()), tmp_path / "out"
    code, summary = _run(plan_path, out, _deps(failing))
    assert code == 3 and summary["trials"][0]["reason"] == "engine_start_failed"
    assert _run(plan_path, out, _deps(failing))[0] == 3 and calls == ["zh-smoke", "zh-core", "zh-core"]


def test_metrics_from_report_keeps_missing_values_null() -> None:
    document = {
        "runs": [{
            "dashboard": {
                "quality": {"numerator": 0, "denominator": 0},
                "throughput": {"decode_tokens_per_second": None},
                "sampled_peak_rss_bytes": None,
            }
        }]
    }
    assert metrics_from_report(document) == {
        "passed": None, "total": None, "decode_tokens_per_second": None,
        "output_tokens_per_second": None, "peak_rss_bytes": None,
    }


def test_executor_starts_variant_service_then_reuses_it(tmp_path: Path, monkeypatch) -> None:
    seen = {}

    async def fake_job(*, spec, record, **_kwargs):
        seen["reuse"] = spec["reuse_service_id"]
        record.update(state="failed", error={"code": "run_failed"})

    monkeypatch.setattr(job_orchestrator, "run_candidate_job", fake_job)
    executor = trial_module.NodeTrialExecutor(tmp_path / "state")
    sup = FakeSupervisor(default_sid="svc")
    executor.supervisor = sup
    params = {"model_path": "/m.gguf", "engine_path": "/e", "bundles": ["zh-core"], "context_size": 4096, "extra_args": ["-fa", "on"]}
    outcome = asyncio.run(executor(tmp_path / "t" / "attempt-1", params))
    assert sup.started_calls[0]["extra_args"] == ["-fa", "on"] and "bundles" not in sup.started_calls[0]
    assert seen["reuse"] == "svc" and sup.stopped_ids == ["svc"]
    assert (outcome.state, outcome.reason) == ("failed", "run_failed")


def test_credential_args_are_rejected_before_anything_is_written(tmp_path: Path) -> None:
    plan = _plan()
    plan["groups"][0]["variants"] = [{"label": "bad", "args": ["--api-key", "sk-secret"]}]
    out = tmp_path / "out"
    with pytest.raises(ContractError) as caught:
        _run(write_json(tmp_path / "plan.json", plan), out, _deps(FakeTrials()))
    assert "sk-secret" not in str(caught.value) and not out.exists()


@pytest.mark.parametrize("stage", ["zh-smoke", "zh-core"])
def test_host_lock_contention_blocks_and_keeps_trial_pending(tmp_path: Path, stage) -> None:
    busy = {"on": True}
    trials = FakeTrials()

    async def contended(job_dir, params):
        if busy["on"] and params["bundles"] == [stage]:
            job_dir.mkdir(parents=True)
            return TrialOutcome("failed", "host_lock_unavailable")
        return await trials(job_dir, params)

    plan_path, out = write_json(tmp_path / "plan.json", _plan()), tmp_path / "out"
    code, summary = _run(plan_path, out, _deps(contended))
    assert code == 2 and summary["blocked_reason"] == "host_lock_unavailable"
    assert summary["trials"][0]["status"] == "pending"
    if stage == "zh-smoke":
        assert summary["smoke"] == []
    busy["on"] = False
    code, summary = _run(plan_path, out, _deps(contended))
    assert code == 0 and {t["status"] for t in summary["trials"]} == {"done"}


def test_output_lock_rejects_a_concurrent_run(tmp_path: Path) -> None:
    out = tmp_path / "out"
    first = acquire_output_lock(out)
    try:
        with pytest.raises(MatrixBlocked, match="matrix_already_running"):
            acquire_output_lock(out)
    finally:
        os.close(first)
    os.close(acquire_output_lock(out))
    assert _run(write_json(tmp_path / "plan.json", _plan()), out, _deps(FakeTrials()))[0] == 0


def test_matrix_plan_freezes_default_reasoning_mode_and_blocks_legacy_resume(tmp_path: Path) -> None:
    plan_no_mode = _plan()
    plan_no_mode.pop("reasoning_mode")
    plan_path = write_json(tmp_path / "plan.json", plan_no_mode)

    out = tmp_path / "out"
    code, summary = _run(plan_path, out, _deps(FakeTrials()))
    assert code == 0 and summary["reasoning_mode"] == "on"
    frozen = json.loads((out / "matrix-plan.json").read_text(encoding="utf-8"))
    assert frozen["reasoning_mode"] == "on"
    assert _run(plan_path, out, _deps(FakeTrials()))[0] == 0

    legacy_out = tmp_path / "legacy-out"
    write_json(legacy_out / "matrix-plan.json", plan_no_mode)
    write_json(legacy_out / "state.json", {"started_at": "2026-01-01T00:00:00+00:00", "trials": {}, "smoke": {}})
    with pytest.raises(MatrixBlocked, match="matrix_plan_mismatch"):
        _run(plan_path, legacy_out, _deps(FakeTrials()))
