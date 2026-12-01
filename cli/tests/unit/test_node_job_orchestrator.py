from __future__ import annotations

import asyncio
import json
import os
from pathlib import Path
from unittest.mock import patch

import pytest

from inferyard.application.types import CommandResult
from inferyard.contracts.node_protocol import EVENT_JOB_PROGRESS, EVENT_JOB_UPDATED
from inferyard.node.job_live_tail import LiveRunTailer
from inferyard.node.job_runner import JobRunner
from inferyard.node.rpc import NodeRPC
from inferyard.platforms.identity import process_start_ticks
from tests.helpers import fixture_run


def test_live_run_tailer_parses_events_and_cpu_percent(tmp_path: Path) -> None:
    run_dir = tmp_path / "run-live-1"
    run_dir.mkdir()
    inputs = {
        "documents": {
            "config": {"payload": {"telemetry": {"interval_ms": 1000}}},
            "bundle": {
                "payload": {
                    "cases": [
                        {
                            "case_id": "c-1",
                            "category": "reasoning",
                            "prompt": "2+2?",
                            "reference_answer": "4",
                        }
                    ]
                }
            },
            "selection": {"payload": {"case_ids": ["c-1"]}},
        }
    }
    (run_dir / "inputs.json").write_text(json.dumps(inputs), encoding="utf-8")

    tailer = LiveRunTailer(run_dir)
    changed, prog, pts = tailer.poll()
    assert not changed
    assert prog["total"] == 1
    assert prog["cases"][0]["prompt"] == "2+2?"
    assert prog["cases"][0]["reference_answer"] == "4"

    events_lines = [
        {
            "seq": 1,
            "phase": "formal",
            "utc": "2026-11-29T12:00:00Z",
            "request_id": "req-1",
            "event_type": "request_started",
            "data": {"case_id": "c-1", "plan_index": 0},
        },
        {
            "seq": 2,
            "phase": "formal",
            "utc": "2026-11-29T12:00:01Z",
            "request_id": "req-1",
            "event_type": "content",
            "data": {"text": "4"},
        },
    ]
    (run_dir / "events.jsonl").write_text(
        "\n".join(json.dumps(row) for row in events_lines) + "\n", encoding="utf-8"
    )
    mem_base = {
        "collector": "psutil",
        "source": "server_tree",
        "clock_id": "monotonic_ns",
        "unit": "ticks",
        "semantics": "cumulative",
        "capture": "periodic",
        "server_pid": 1234,
        "process_start_ticks": 999,
        "boot_id": "boot-1",
        "clock_ticks_per_second": 100,
        "phase": "formal",
    }
    mem_lines = [
        {
            "seq": 1,
            "metric_name": "service_rss",
            "collector": "psutil",
            "source": "server_tree",
            "clock_id": "monotonic_ns",
            "unit": "bytes",
            "semantics": "instant",
            "utc": "2026-11-29T12:00:00Z",
            "read_started_ns": 1_000_000_000,
            "read_finished_ns": 1_001_000_000,
            "phase": "formal",
            "value": 536870912,
        },
        {
            **mem_base,
            "seq": 2,
            "metric_name": "service_cpu_ticks",
            "utc": "2026-11-29T12:00:00Z",
            "read_started_ns": 1_000_000_000,
            "read_finished_ns": 1_000_000_000,
            "value": 100,
            "raw_cpu": {"user_ticks": 80, "system_ticks": 20},
        },
        {
            **mem_base,
            "seq": 3,
            "metric_name": "service_cpu_ticks",
            "utc": "2026-11-29T12:00:01Z",
            "read_started_ns": 2_000_000_000,
            "read_finished_ns": 2_000_000_000,
            "value": 150,
            "raw_cpu": {"user_ticks": 120, "system_ticks": 30},
        },
    ]
    (run_dir / "memory.jsonl").write_text(
        "\n".join(json.dumps(row) for row in mem_lines) + "\n", encoding="utf-8"
    )

    changed, prog, pts = tailer.poll()
    assert changed
    assert prog["current_case_id"] == "c-1"
    assert prog["cases"][0]["response"] == "4"
    assert len(pts) == 3
    assert pts[0]["source"]["metric"] == "service_rss"
    assert pts[1]["source"]["metric"] == "service_cpu_percent"
    assert pts[1]["missing_reason"] == "baseline_required"
    assert pts[1]["value"] is None
    assert pts[2]["source"]["metric"] == "service_cpu_percent"
    assert pts[2]["value"] == pytest.approx(50.0)

    # Append completion and score incrementally.
    with (run_dir / "events.jsonl").open("a", encoding="utf-8") as stream:
        stream.write(
            json.dumps(
                {
                    "seq": 3,
                    "phase": "formal",
                    "utc": "2026-11-29T12:00:02Z",
                    "request_id": "req-1",
                    "event_type": "request_finished",
                    "data": {
                        "execution_state": "completed",
                        "content": "4",
                        "t_send_ns": 1_000_000,
                        "t_terminal_ns": 26_000_000,
                    },
                }
            )
            + "\n"
        )
        stream.write(
            json.dumps(
                {
                    "seq": 4,
                    "phase": "formal",
                    "utc": "2026-11-29T12:00:02Z",
                    "request_id": "req-1",
                    "event_type": "score",
                    "data": {"category": "reasoning", "quality_state": "pass"},
                }
            )
            + "\n"
        )
    changed, prog, pts = tailer.poll()
    assert changed
    assert prog["done"] == 1
    assert prog["current_case_id"] is None
    assert prog["cases"][0]["duration_ms"] == pytest.approx(25.0)
    assert prog["cases"][0]["quality_state"] == "pass"
    assert pts == []


class _FakeSupervisor:
    def __init__(self) -> None:
        self.services: dict[str, dict] = {}
        self.started_calls: list[dict] = []
        self.stopped_ids: list[str] = []
        self._pid = os.getpid()
        self._ticks = process_start_ticks(self._pid)

    def seed_running(self, service_id: str, port: int = 48870) -> None:
        self.services[service_id] = {
            "service_id": service_id,
            "status": "running",
            "state": "running",
            "port": port,
            "pid": self._pid,
            "start_ticks": self._ticks,
        }

    async def start(self, params: dict) -> dict:
        self.started_calls.append(params)
        sid = "temp-svc-1"
        port = int(params.get("port") or 48871)
        rec = {
            "service_id": sid,
            "status": "running",
            "state": "running",
            "port": port,
            "pid": self._pid,
            "start_ticks": self._ticks,
        }
        self.services[sid] = rec
        return dict(rec)

    async def stop(self, service_id: str, **_kwargs) -> dict:
        self.stopped_ids.append(service_id)
        if service_id in self.services:
            self.services[service_id]["status"] = "stopped"
        return {"service_id": service_id, "status": "stopped"}

    def endpoint(self, service_id: str) -> dict:
        rec = self.services[service_id]
        if rec["status"] != "running":
            raise ValueError("service_not_running")
        return {
            "url": f"http://127.0.0.1:{rec['port']}",
            "server_pid": rec["pid"],
            "process_start_ticks": rec["start_ticks"],
        }

    def list(self) -> list[dict]:
        return list(self.services.values())


def test_candidate_run_temp_and_reused_service_exports_verified_report(
    tmp_path: Path,
) -> None:
    asyncio.run(_run_candidate_orchestrator_check(tmp_path))


async def _run_candidate_orchestrator_check(tmp_path: Path) -> None:
    state_dir = tmp_path / "state"
    supervisor = _FakeSupervisor()
    emitted: list[tuple[str, dict]] = []

    async def sink(name: str, payload: dict) -> None:
        emitted.append((name, payload))

    def fake_prepare(spec, ops_dir: Path, _results_root: Path, reused_ep):
        ops_dir.mkdir(parents=True, exist_ok=True)
        cands = []
        for bid in spec["bundles"]:
            cdir = ops_dir / "candidates" / bid
            cdir.mkdir(parents=True, exist_ok=True)
            ctoml = cdir / "candidate.toml"
            ctoml.write_text("# candidate\n", encoding="utf-8")
            cands.append((bid, ctoml))
        port = 48870 if reused_ep else 48871
        return cands, port, "llama-cpp"

    def fake_plan(_ctoml: Path) -> dict:
        return {
            "argv": ["llama-server", "-m", "m.gguf"],
            "endpoint": "http://127.0.0.1:48871",
            "family": "llama-cpp",
            "adapter": "local_openai_v1",
            "model_path": "/srv/models/m.gguf",
            "context_size": 8192,
        }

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
        return 0, CommandResult(
            "run",
            "finished",
            "complete",
            run_id=run_dir.name,
            evidence_dir=str(run_dir),
        )

    runner = JobRunner(state_dir, supervisor, event_sink=sink, executor=fake_executor)
    rpc = NodeRPC(state_dir, supervisor, runner)

    with (
        patch("inferyard.node.job_orchestrator._prepare_candidates_sync", side_effect=fake_prepare),
        patch("inferyard.node.job_orchestrator._build_temp_service_plan", side_effect=fake_plan),
        patch("inferyard.node.job_orchestrator.community.execute", side_effect=fake_bind),
        patch("inferyard.node.job_orchestrator.load_config", return_value=object()),
    ):
        started = await runner.start_request(
            {
                "action": "candidate_run",
                "job_id": "job-cand-1",
                "model_path": "/srv/models/Qwen3-8B.gguf",
                "model_name": "Qwen3-8B",
                "engine_path": "/srv/engines/llama-server",
                "engine_name": "llama-cpp · b8500",
                "bundles": ["quick-check"],
            }
        )
        assert started["state"] == "starting"
        await runner.tasks["job-cand-1"]

        final = runner.progress("job-cand-1")
        assert final["state"] == "done", final
        assert final["remote_report_id"] == "report-job-cand-1"
        assert final["exclusivity"] == "exclusive"
        assert supervisor.stopped_ids == ["temp-svc-1"]
        assert any(name == EVENT_JOB_PROGRESS for name, _ in emitted)
        assert any(
            name == EVENT_JOB_UPDATED
            and p.get("state") == "running"
            and p.get("preparation_stage") == ""
            for name, p in emitted
        )
        assert any(
            name == EVENT_JOB_UPDATED and p.get("remote_report_id") == "report-job-cand-1"
            for name, p in emitted
        )

        # Verify RPC report.export preserves verified_from_raw=True and exclusivity.
        exported = await rpc.call("report.export", {"remote_report_id": "report-job-cand-1"})
        assert exported["verified_from_raw"] is True
        assert exported["verification"] == "raw_evidence"
        assert exported["exclusivity"] == "exclusive"
        assert exported["report"]["schema_version"] == 3

        # Reused standalone service must NOT be stopped after candidate_run completes.
        supervisor.stopped_ids.clear()
        supervisor.seed_running("user-svc-1", port=48870)
        await runner.start_request(
            {
                "action": "candidate_run",
                "job_id": "job-cand-reused",
                "model_path": "/srv/models/Qwen3-8B.gguf",
                "engine_path": "/srv/engines/llama-server",
                "bundles": ["quick-check"],
                "reuse_service_id": "user-svc-1",
            }
        )
        await runner.tasks["job-cand-reused"]
        assert runner.progress("job-cand-reused")["state"] == "done"
        assert supervisor.stopped_ids == []
        assert supervisor.services["user-svc-1"]["status"] == "running"


def test_device_host_linux_and_windows_report_physical_cpus(monkeypatch) -> None:
    import contextlib
    import sys
    from types import SimpleNamespace

    from inferyard.platforms import device_host

    monkeypatch.setattr(device_host, "_physical_cpus", lambda: 8)
    linux = device_host._linux()
    assert linux["physical_cpus"] == 8
    assert linux["sources"]["physical_cpus"] == "psutil.cpu_count"

    fake_winreg = SimpleNamespace(
        HKEY_LOCAL_MACHINE=1,
        OpenKey=lambda *_a: contextlib.nullcontext(1),
        QueryValueEx=lambda *_a: ("AMD Ryzen 9 7950X", 1),
    )
    monkeypatch.setitem(sys.modules, "winreg", fake_winreg)
    win = device_host._windows()
    assert win["physical_cpus"] == 8
    assert win["sources"]["physical_cpus"] == "psutil.cpu_count"
    assert "physical_cpus" not in win["missing"]
