from __future__ import annotations

import asyncio
import contextlib
import json
import sys
from pathlib import Path
from types import SimpleNamespace
from unittest.mock import patch

import pytest

from inferyard.application.types import CommandResult
from inferyard.contracts.node_protocol import EVENT_JOB_PROGRESS, EVENT_JOB_UPDATED
from inferyard.node.job_live_tail import LiveRunTailer
from inferyard.node.job_runner import JobRunner
from inferyard.node.rpc import NodeRPC
from inferyard.platforms import device_host
from tests.factories import FakeSupervisor, fake_service_plan, write_json
from tests.helpers import fixture_run


def test_live_run_tailer_parses_events_and_cpu_percent(tmp_path: Path) -> None:
    run_dir = tmp_path / "run-live-1"
    write_json(
        run_dir / "inputs.json",
        {
            "documents": {
                "config": {"payload": {"telemetry": {"interval_ms": 1000}}},
                "bundle": {"payload": {"cases": [{"case_id": "c-1", "category": "reasoning", "prompt": "2+2?", "reference_answer": "4"}]}},
                "selection": {"payload": {"case_ids": ["c-1"]}},
            }
        },
    )
    tailer = LiveRunTailer(run_dir)
    changed, prog, pts = tailer.poll()
    assert not changed and prog["total"] == 1
    assert (prog["cases"][0]["prompt"], prog["cases"][0]["reference_answer"]) == ("2+2?", "4")

    ev_base = {"phase": "formal", "request_id": "req-1"}
    events_lines = [
        {**ev_base, "seq": 1, "utc": "2026-11-29T12:00:00Z", "event_type": "request_started", "data": {"case_id": "c-1", "plan_index": 0}},
        {**ev_base, "seq": 2, "utc": "2026-11-29T12:00:01Z", "event_type": "content", "data": {"text": "4"}},
    ]
    (run_dir / "events.jsonl").write_text("\n".join(json.dumps(r) for r in events_lines) + "\n", encoding="utf-8")
    mem_base = {
        "collector": "psutil", "source": "server_tree", "clock_id": "monotonic_ns",
        "unit": "ticks", "semantics": "cumulative", "capture": "periodic",
        "server_pid": 1234, "process_start_ticks": 999, "boot_id": "boot-1",
        "clock_ticks_per_second": 100, "phase": "formal",
    }
    mem_lines = [
        {
            "seq": 1, "metric_name": "service_rss", "collector": "psutil", "source": "server_tree",
            "clock_id": "monotonic_ns", "unit": "bytes", "semantics": "instant",
            "utc": "2026-11-29T12:00:00Z", "read_started_ns": 1_000_000_000,
            "read_finished_ns": 1_001_000_000, "phase": "formal", "value": 536870912,
        },
        {
            **mem_base, "seq": 2, "metric_name": "service_cpu_ticks", "utc": "2026-11-29T12:00:00Z",
            "read_started_ns": 1_000_000_000, "read_finished_ns": 1_000_000_000,
            "value": 100, "raw_cpu": {"user_ticks": 80, "system_ticks": 20},
        },
        {
            **mem_base, "seq": 3, "metric_name": "service_cpu_ticks", "utc": "2026-11-29T12:00:01Z",
            "read_started_ns": 2_000_000_000, "read_finished_ns": 2_000_000_000,
            "value": 150, "raw_cpu": {"user_ticks": 120, "system_ticks": 30},
        },
    ]
    (run_dir / "memory.jsonl").write_text("\n".join(json.dumps(r) for r in mem_lines) + "\n", encoding="utf-8")

    changed, prog, pts = tailer.poll()
    assert changed and prog["current_case_id"] == "c-1" and prog["cases"][0]["response"] == "4"
    assert len(pts) == 3
    assert pts[0]["source"]["metric"] == "service_rss"
    assert pts[1]["source"]["metric"] == "service_cpu_percent" and pts[1]["missing_reason"] == "baseline_required" and pts[1]["value"] is None
    assert pts[2]["source"]["metric"] == "service_cpu_percent" and pts[2]["value"] == pytest.approx(50.0)

    more = [
        {
            **ev_base, "seq": 3, "utc": "2026-11-29T12:00:02Z", "event_type": "request_finished",
            "data": {"execution_state": "completed", "content": "4", "t_send_ns": 1_000_000, "t_terminal_ns": 26_000_000},
        },
        {
            **ev_base, "seq": 4, "utc": "2026-11-29T12:00:02Z", "event_type": "score",
            "data": {"category": "reasoning", "quality_state": "pass"},
        },
    ]
    with (run_dir / "events.jsonl").open("a", encoding="utf-8") as stream:
        for row in more:
            stream.write(json.dumps(row) + "\n")
    changed, prog, pts = tailer.poll()
    assert changed and prog["done"] == 1 and prog["current_case_id"] is None
    assert prog["cases"][0]["duration_ms"] == pytest.approx(25.0)
    assert prog["cases"][0]["quality_state"] == "pass" and pts == []


def test_candidate_run_temp_and_reused_service_exports_verified_report(tmp_path: Path) -> None:
    async def scenario() -> None:
        state_dir = tmp_path / "state"
        supervisor = FakeSupervisor()
        emitted: list[tuple[str, dict]] = []

        async def sink(name: str, payload: dict) -> None:
            emitted.append((name, payload))

        def fake_prepare(spec, ops_dir: Path, _results_root: Path, reused_ep):
            cands = []
            for bid in spec["bundles"]:
                ctoml = ops_dir / "candidates" / bid / "candidate.toml"
                ctoml.parent.mkdir(parents=True, exist_ok=True)
                ctoml.write_text("# candidate\n", encoding="utf-8")
                cands.append((bid, ctoml))
            return cands, (48870 if reused_ep else 48871), "llama-cpp"

        def fake_bind(req):
            assert req.command == "config bind"
            req.out.mkdir(parents=True, exist_ok=True)
            (req.out / "config.toml").write_text("# bound\n", encoding="utf-8")
            return 0, CommandResult("config bind", "prepared", "complete")

        run_counter = {"n": 0}

        async def fake_executor(req):
            run_counter["n"] += 1
            run_dir = fixture_run(req.output_root / f"slot-{run_counter['n']}")
            await asyncio.sleep(0.05)
            return 0, CommandResult("run", "finished", "complete", run_id=run_dir.name, evidence_dir=str(run_dir))

        runner = JobRunner(state_dir, supervisor, event_sink=sink, executor=fake_executor)
        rpc = NodeRPC(state_dir, supervisor, runner)

        with (
            patch("inferyard.node.job_orchestrator._prepare_candidates_sync", side_effect=fake_prepare),
            patch("inferyard.node.job_orchestrator._build_temp_service_plan", side_effect=lambda _c: fake_service_plan()),
            patch("inferyard.node.job_orchestrator.execute_community", side_effect=fake_bind),
            patch("inferyard.node.job_orchestrator.load_config", return_value=object()),
        ):
            started = await runner.start_request(
                {
                    "action": "candidate_run", "job_id": "job-cand-1",
                    "model_path": "/srv/models/Qwen3-8B.gguf", "model_name": "Qwen3-8B",
                    "engine_path": "/srv/engines/llama-server", "engine_name": "llama-cpp · b8500",
                    "bundles": ["quick-check"],
                }
            )
            assert started["state"] == "starting"
            await runner.tasks["job-cand-1"]

            final = runner.progress("job-cand-1")
            assert final["state"] == "done", final
            assert (final["remote_report_id"], final["exclusivity"]) == ("report-job-cand-1", "exclusive")
            assert supervisor.stopped_ids == ["temp-svc-1"]
            assert any(name == EVENT_JOB_PROGRESS for name, _ in emitted)
            assert any(name == EVENT_JOB_UPDATED and p.get("state") == "running" and p.get("preparation_stage") == "" for name, p in emitted)
            assert any(name == EVENT_JOB_UPDATED and p.get("remote_report_id") == "report-job-cand-1" for name, p in emitted)

            exported = await rpc.call("report.export", {"remote_report_id": "report-job-cand-1"})
            assert exported["verified_from_raw"] is True
            assert (exported["verification"], exported["exclusivity"]) == ("raw_evidence", "exclusive")
            assert exported["report"]["schema_version"] == 3

            supervisor.stopped_ids.clear()
            supervisor.seed_running("user-svc-1", port=48870)
            await runner.start_request(
                {
                    "action": "candidate_run", "job_id": "job-cand-reused",
                    "model_path": "/srv/models/Qwen3-8B.gguf", "engine_path": "/srv/engines/llama-server",
                    "bundles": ["quick-check"], "reuse_service_id": "user-svc-1",
                }
            )
            await runner.tasks["job-cand-reused"]
            assert runner.progress("job-cand-reused")["state"] == "done"
            assert supervisor.stopped_ids == [] and supervisor.services["user-svc-1"]["status"] == "running"

    asyncio.run(scenario())


def test_device_host_linux_and_windows_report_physical_cpus(monkeypatch) -> None:
    monkeypatch.setattr(device_host, "_physical_cpus", lambda: 8)
    linux = device_host._linux()
    assert linux["physical_cpus"] == 8 and linux["sources"]["physical_cpus"] == "psutil.cpu_count"

    fake_winreg = SimpleNamespace(
        HKEY_LOCAL_MACHINE=1,
        OpenKey=lambda *_a: contextlib.nullcontext(1),
        QueryValueEx=lambda *_a: ("AMD Ryzen 9 7950X", 1),
    )
    monkeypatch.setitem(sys.modules, "winreg", fake_winreg)
    win = device_host._windows()
    assert win["physical_cpus"] == 8 and win["sources"]["physical_cpus"] == "psutil.cpu_count"
    assert "physical_cpus" not in win["missing"]


def test_cancel_during_temp_service_loading_stops_started_service(tmp_path: Path) -> None:
    supervisor = FakeSupervisor()
    waiting = asyncio.Event()

    async def slow_wait(_sup, _svc_id, _cancel_marker):
        waiting.set()
        await asyncio.sleep(60)

    async def scenario() -> None:
        runner = JobRunner(tmp_path / "state", supervisor=supervisor)
        with (
            patch("inferyard.node.job_orchestrator._prepare_candidates_sync", return_value=([("zh-smoke", tmp_path / "c.toml")], 18080, "llama-cpp")),
            patch("inferyard.node.job_orchestrator._build_temp_service_plan", return_value=fake_service_plan()),
            patch("inferyard.node.job_orchestrator.wait_temp_service_ready", side_effect=slow_wait),
        ):
            await runner.start_request(
                {
                    "action": "candidate_run", "job_id": "job-cancel-loading",
                    "model_path": str(tmp_path / "m.gguf"), "model_name": "m",
                    "engine_path": str(tmp_path / "llama-server"), "engine_name": "llama",
                    "bundles": ["zh-smoke"], "context_size": 4096,
                }
            )
            await asyncio.wait_for(waiting.wait(), timeout=5)
            await runner.cancel("job-cancel-loading")
            await runner.tasks["job-cancel-loading"]
            assert runner.progress("job-cancel-loading")["state"] == "cancelled"
            assert len(supervisor.stopped_ids) == 1
            assert supervisor.services[supervisor.stopped_ids[0]]["status"] == "stopped"

    asyncio.run(scenario())
