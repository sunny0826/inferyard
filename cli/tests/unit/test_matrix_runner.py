from __future__ import annotations

import asyncio
import json
from pathlib import Path

import pytest

from inferyard import __version__
from inferyard.errors import ContractError
from inferyard.matrix.plan import expand, load_plan
from inferyard.matrix.preflight import GIB, Probes
from inferyard.matrix.runner import MatrixBlocked, MatrixDeps, run_matrix
from inferyard.matrix.trial import TrialOutcome, metrics_from_report


def _plan(**overrides) -> dict:
    plan = {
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
    }
    plan.update(overrides)
    return plan


def _write(tmp_path: Path, plan: dict) -> Path:
    path = tmp_path / "plan.json"
    path.write_text(json.dumps(plan), encoding="utf-8")
    return path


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
                "passed": passed,
                "total": total,
                "decode_tokens_per_second": self.decode,
                "output_tokens_per_second": 12.0,
                "peak_rss_bytes": None,
            },
        )


def _probes(ram_gib=16, names=frozenset(), dirty=False) -> Probes:
    return Probes(
        host_dirty=lambda: dirty,
        available_ram=lambda: int(ram_gib * GIB),
        free_vram=lambda: None,
        process_names=lambda: set(names),
        sleep=lambda _s: None,
    )


def _deps(trials, probes=None) -> MatrixDeps:
    def export(runs, out):
        out.mkdir(parents=True)
        (out / "studio.json").write_text(json.dumps(runs), encoding="utf-8")
        return str(out / "studio.json")

    return MatrixDeps(trials, export, probes or _probes(), settle_seconds=0)


def _run(plan_path: Path, out: Path, deps: MatrixDeps):
    return asyncio.run(run_matrix(plan_path, out, deps))


def test_expand_orders_trials_with_stable_ids(tmp_path: Path) -> None:
    trials = expand(load_plan(_write(tmp_path, _plan())))
    assert [t.trial_id for t in trials] == ["g1--e0m0--c4096--q8", "g1--e0m0--c8192--q8"]
    assert trials[0].extra_args == ("-ctk", "q8_0")
    assert trials[0].preflight["min_available_ram_gib"] == 4


def test_duplicate_group_ids_are_rejected(tmp_path: Path) -> None:
    plan = _plan()
    plan["groups"].append(dict(plan["groups"][0]))
    with pytest.raises(ContractError):
        load_plan(_write(tmp_path, plan))


def test_complete_run_smokes_each_pair_once_and_reports(tmp_path: Path) -> None:
    trials = FakeTrials()
    code, summary = _run(_write(tmp_path, _plan()), tmp_path / "out", _deps(trials))
    assert code == 0 and summary["status"] == "complete"
    suites = [params["bundles"][0] for _, params in trials.calls]
    assert suites == ["zh-smoke", "zh-core", "zh-core"]
    formal = trials.calls[1][1]
    assert formal["extra_args"] == ["-ctk", "q8_0"] and formal["reasoning_mode"] == "off"
    first = summary["trials"][0]
    assert (first["passed"], first["total"]) == (100, 120)
    assert first["speed_metric"] == "decode_tokens_per_second"
    assert first["below_speed_floor"] is False
    assert first["peak_rss_bytes"] is None
    assert summary["studio_report"].endswith("studio.json")
    saved = json.loads((tmp_path / "out" / "matrix-summary.json").read_text(encoding="utf-8"))
    assert saved["trials"] == summary["trials"]


def test_missing_decode_falls_back_to_output_speed(tmp_path: Path) -> None:
    code, summary = _run(
        _write(tmp_path, _plan()), tmp_path / "out", _deps(FakeTrials(decode=None))
    )
    assert code == 0
    trial = summary["trials"][0]
    assert trial["decode_tokens_per_second"] is None
    assert trial["speed_metric"] == "output_tokens_per_second"
    assert trial["below_speed_floor"] is True


def test_smoke_failure_blocks_formal_trials(tmp_path: Path) -> None:
    trials = FakeTrials(scores={"zh-smoke": (0, 40), "zh-core": (100, 120)})
    code, summary = _run(_write(tmp_path, _plan()), tmp_path / "out", _deps(trials))
    assert code == 3 and summary["status"] == "partial"
    assert len(trials.calls) == 1
    assert {t["status"] for t in summary["trials"]} == {"smoke_blocked"}
    assert summary["smoke"][0]["reason"] == "smoke_below_threshold"
    assert summary["studio_report"] is None


def test_preflight_block_stops_then_resume_skips_finished(tmp_path: Path) -> None:
    plan_path, out = _write(tmp_path, _plan()), tmp_path / "out"
    state = {"ram": 16}
    probes = Probes(
        host_dirty=lambda: False,
        available_ram=lambda: int(state["ram"] * GIB),
        free_vram=lambda: None,
        process_names=set,
        sleep=lambda _s: None,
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
    assert code == 0
    assert [p["bundles"][0] for _, p in trials.calls] == ["zh-smoke", "zh-core", "zh-core"]


def test_residual_process_and_dirty_host_block(tmp_path: Path) -> None:
    code, summary = _run(
        _write(tmp_path, _plan()),
        tmp_path / "out",
        _deps(FakeTrials(), _probes(names={"llama-server"})),
    )
    assert code == 2 and summary["blocked_reason"] == "residual_process"
    code, summary = _run(
        _write(tmp_path, _plan()), tmp_path / "out2", _deps(FakeTrials(), _probes(dirty=True))
    )
    assert summary["blocked_reason"] == "host_lock_dirty"


def test_resume_requires_identical_plan(tmp_path: Path) -> None:
    out = tmp_path / "out"
    _run(_write(tmp_path, _plan()), out, _deps(FakeTrials()))
    with pytest.raises(MatrixBlocked, match="matrix_plan_mismatch"):
        _run(_write(tmp_path, _plan(node="other")), out, _deps(FakeTrials()))


def test_version_mismatch_and_nonempty_output_block(tmp_path: Path) -> None:
    with pytest.raises(MatrixBlocked, match="version_mismatch"):
        _run(
            _write(tmp_path, _plan(expected_version="0.0.0")), tmp_path / "o", _deps(FakeTrials())
        )
    code, _ = _run(
        _write(tmp_path, _plan(expected_version=__version__)), tmp_path / "o", _deps(FakeTrials())
    )
    assert code == 0
    stray = tmp_path / "stray"
    stray.mkdir()
    (stray / "x").write_text("x", encoding="utf-8")
    with pytest.raises(MatrixBlocked, match="output_not_empty"):
        _run(_write(tmp_path, _plan()), stray, _deps(FakeTrials()))


def test_failed_trial_is_partial_and_not_retried(tmp_path: Path) -> None:
    calls = []

    async def failing(job_dir, params):
        calls.append(params["bundles"][0])
        if params["bundles"] == ["zh-smoke"]:
            return TrialOutcome("done", metrics={"passed": 40, "total": 40})
        return TrialOutcome("failed", "engine_start_failed")

    plan_path, out = _write(tmp_path, _plan()), tmp_path / "out"
    code, summary = _run(plan_path, out, _deps(failing))
    assert code == 3 and summary["trials"][0]["reason"] == "engine_start_failed"
    code, _ = _run(plan_path, out, _deps(failing))
    assert calls == ["zh-smoke", "zh-core", "zh-core"]


def test_metrics_from_report_keeps_missing_values_null() -> None:
    document = {
        "runs": [
            {
                "dashboard": {
                    "quality": {"numerator": 0, "denominator": 0},
                    "throughput": {"decode_tokens_per_second": None},
                    "sampled_peak_rss_bytes": None,
                }
            }
        ]
    }
    assert metrics_from_report(document) == {
        "passed": None,
        "total": None,
        "decode_tokens_per_second": None,
        "output_tokens_per_second": None,
        "peak_rss_bytes": None,
    }


def test_executor_starts_variant_service_then_reuses_it(tmp_path: Path, monkeypatch) -> None:
    from inferyard.matrix import trial as trial_module
    from inferyard.node import job_orchestrator

    class FakeSupervisor:
        def __init__(self):
            self.services, self.started, self.stopped = {}, [], []

        async def start(self, params):
            self.started.append(params)
            self.services["svc"] = {"service_id": "svc", "status": "running"}
            return {"service_id": "svc"}

        async def stop(self, service_id):
            self.stopped.append(service_id)
            self.services[service_id]["status"] = "stopped"

    seen = {}

    async def fake_job(*, spec, record, **_kwargs):
        seen["reuse"] = spec["reuse_service_id"]
        record.update(state="failed", error={"code": "run_failed"})

    monkeypatch.setattr(job_orchestrator, "run_candidate_job", fake_job)
    executor = trial_module.NodeTrialExecutor(tmp_path / "state")
    executor.supervisor = FakeSupervisor()
    params = {
        "model_path": "/m.gguf",
        "engine_path": "/e",
        "bundles": ["zh-core"],
        "context_size": 4096,
        "extra_args": ["-fa", "on"],
    }
    outcome = asyncio.run(executor(tmp_path / "t" / "attempt-1", params))
    assert executor.supervisor.started[0]["extra_args"] == ["-fa", "on"]
    assert "bundles" not in executor.supervisor.started[0]
    assert seen["reuse"] == "svc"
    assert executor.supervisor.stopped == ["svc"]
    assert (outcome.state, outcome.reason) == ("failed", "run_failed")


def test_credential_args_are_rejected_before_anything_is_written(tmp_path: Path) -> None:
    plan = _plan()
    plan["groups"][0]["variants"] = [{"label": "bad", "args": ["--api-key", "sk-secret"]}]
    out = tmp_path / "out"
    with pytest.raises(ContractError) as caught:
        _run(_write(tmp_path, plan), out, _deps(FakeTrials()))
    assert "sk-secret" not in str(caught.value)
    assert not out.exists()


def test_malformed_plan_json_is_invalid_input(tmp_path: Path) -> None:
    path = tmp_path / "plan.json"
    path.write_text('{"schema_version": 3,}', encoding="utf-8")
    with pytest.raises(ContractError):
        load_plan(path)


@pytest.mark.parametrize("stage", ["zh-smoke", "zh-core"])
def test_host_lock_contention_blocks_and_keeps_trial_pending(tmp_path: Path, stage) -> None:
    busy = {"on": True}
    trials = FakeTrials()

    async def contended(job_dir, params):
        if busy["on"] and params["bundles"] == [stage]:
            job_dir.mkdir(parents=True)
            return TrialOutcome("failed", "host_lock_unavailable")
        return await trials(job_dir, params)

    plan_path, out = _write(tmp_path, _plan()), tmp_path / "out"
    code, summary = _run(plan_path, out, _deps(contended))
    assert code == 2 and summary["blocked_reason"] == "host_lock_unavailable"
    assert summary["trials"][0]["status"] == "pending"
    if stage == "zh-smoke":
        assert summary["smoke"] == []
    busy["on"] = False
    code, summary = _run(plan_path, out, _deps(contended))
    assert code == 0
    assert {t["status"] for t in summary["trials"]} == {"done"}


def test_output_lock_rejects_a_concurrent_run(tmp_path: Path) -> None:
    import os

    from inferyard.matrix.runner import acquire_output_lock

    out = tmp_path / "out"
    first = acquire_output_lock(out)
    try:
        with pytest.raises(MatrixBlocked, match="matrix_already_running"):
            acquire_output_lock(out)
    finally:
        os.close(first)
    os.close(acquire_output_lock(out))
    code, _ = _run(_write(tmp_path, _plan()), out, _deps(FakeTrials()))
    assert code == 0
