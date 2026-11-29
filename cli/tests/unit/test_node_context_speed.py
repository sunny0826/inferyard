from __future__ import annotations

import asyncio
import os
from pathlib import Path
from unittest.mock import patch

import pytest

from inferyard.application.types import CommandResult
from inferyard.contracts.node_protocol import EVENT_JOB_UPDATED, METHOD_JOB_SPEED_RESULT
from inferyard.node.job_context_speed import validate_context_speed_params
from inferyard.node.job_runner import JobRunner
from inferyard.node.rpc import NodeRPC, RPCError
from inferyard.platforms.identity import process_start_ticks


class _SpeedFakeSupervisor:
    def __init__(self) -> None:
        self.services: dict[str, dict] = {}
        self.stopped_ids: list[str] = []
        self._pid = os.getpid()
        self._ticks = process_start_ticks(self._pid)

    async def start(self, params: dict) -> dict:
        sid = "speed-temp-svc"
        port = int(params.get("port") or 48880)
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
        return {
            "url": f"http://127.0.0.1:{rec['port']}",
            "server_pid": rec["pid"],
            "process_start_ticks": rec["start_ticks"],
        }

    def list(self) -> list[dict]:
        return list(self.services.values())


def test_validate_context_speed_rejects_installation_engines(tmp_path: Path) -> None:
    inst_dir = tmp_path / "vllm-env"
    inst_dir.mkdir()
    inst_json = inst_dir / "installation.json"
    inst_json.write_text("{}", encoding="utf-8")

    with pytest.raises(ValueError, match="local_engine_context_speed_unsupported"):
        validate_context_speed_params(
            {"model_path": "/m.gguf", "engine_path": str(inst_json), "context_size": 65536}
        )
    with pytest.raises(ValueError, match="local_engine_context_speed_unsupported"):
        validate_context_speed_params(
            {"model_path": "/m.gguf", "engine_path": str(inst_dir), "context_size": 65536}
        )
    with pytest.raises(ValueError, match="context_unsupported"):
        validate_context_speed_params(
            {"model_path": "/m.gguf", "engine_path": "/llama-server", "context_size": 8192}
        )


def test_context_speed_job_stages_trial_polling_and_speed_result_rpc(tmp_path: Path) -> None:
    asyncio.run(_run_context_speed_check(tmp_path))


async def _run_context_speed_check(tmp_path: Path) -> None:
    state_dir = tmp_path / "state"
    supervisor = _SpeedFakeSupervisor()
    events: list[tuple[str, dict]] = []

    async def sink(name: str, payload: dict) -> None:
        events.append((name, payload))

    def fake_prepare(_spec: dict, ops_dir: Path, _batch_dir: Path) -> tuple[Path, int]:
        cand_dir = ops_dir / "candidates" / "selected"
        cand_dir.mkdir(parents=True, exist_ok=True)
        cand = cand_dir / "candidate.toml"
        cand.write_text("# speed candidate\n", encoding="utf-8")
        return cand, 48880

    def fake_plan(_cand: Path) -> dict:
        return {
            "argv": ["llama-server", "-m", "m.gguf"],
            "endpoint": "http://127.0.0.1:48880",
            "family": "llama-cpp",
            "adapter": "prism_llama_server_v1",
            "model_path": "/srv/models/m.gguf",
            "context_size": 8192,
        }

    def fake_bind_and_plan(_cand: Path, ops_dir: Path, _pid: int, _url: str) -> Path:
        plan_dir = ops_dir / "plans" / "selected"
        plan_dir.mkdir(parents=True, exist_ok=True)
        plan_file = plan_dir / "plan.json"
        plan_file.write_text("{}", encoding="utf-8")
        return plan_file

    async def fake_executor(req):
        runs_dir = req.output_root / "runs"
        for idx in range(1, 6):
            trial_dir = runs_dir / f"trial-{idx}"
            trial_dir.mkdir(parents=True, exist_ok=True)
            (trial_dir / "manifest.json").write_text("{}", encoding="utf-8")
            await asyncio.sleep(0.06)
        return 0, CommandResult(
            "run", "finished", "complete", evidence_dir=str(req.output_root)
        )

    synthetic_speed_result = {
        "schema_version": 3,
        "kind": "context_speed_result.v1",
        "read_state": "readable",
        "profile": "context-speed.v1",
        "samples": [{"execution_state": "completed"} for _ in range(5)],
    }

    def fake_speed_results(_req):
        return 0, CommandResult(
            "speed-results",
            "finished",
            "complete",
            details=synthetic_speed_result,
        )

    runner = JobRunner(state_dir, supervisor, event_sink=sink, executor=fake_executor)
    rpc = NodeRPC(state_dir, supervisor, runner)

    with (
        patch(
            "inferyard.node.job_context_speed._prepare_speed_candidate_sync",
            side_effect=fake_prepare,
        ),
        patch(
            "inferyard.node.job_context_speed._build_speed_service_plan",
            side_effect=fake_plan,
        ),
        patch(
            "inferyard.node.job_context_speed._bind_and_plan_speed_sync",
            side_effect=fake_bind_and_plan,
        ),
        patch(
            "inferyard.node.job_context_speed.context_speed_app.execute",
            side_effect=fake_speed_results,
        ),
    ):
        started = await rpc.call(
            "job.start",
            {
                "action": "context_speed",
                "job_id": "job-speed-1",
                "model_path": "/srv/models/Qwen3-8B.gguf",
                "model_name": "Qwen3-8B",
                "engine_path": "/srv/engines/llama-server",
                "engine_name": "llama-cpp · b8500",
                "context_size": 65536,
            },
        )
        assert started["kind"] == "context_speed"
        assert started["context_speed"]["display_model"] == "Qwen3-8B"

        # Before completion, job.speed_result fails cleanly.
        with pytest.raises(RPCError) as exc_info:
            await rpc.call(METHOD_JOB_SPEED_RESULT, {"job_id": "job-speed-1"})
        assert exc_info.value.code == "invalid_params"

        await runner.tasks["job-speed-1"]

        final = runner.progress("job-speed-1")
        assert final["state"] == "done"
        assert final["context_speed"]["stage"] == "done"
        assert final["context_speed"]["completed"] == 5
        assert supervisor.stopped_ids == ["speed-temp-svc"]

        stages = [
            p["context_speed"]["stage"]
            for name, p in events
            if name == EVENT_JOB_UPDATED and isinstance(p.get("context_speed"), dict)
        ]
        for expected in ("preparing", "binding", "planning", "measuring", "reading", "done"):
            assert expected in stages

        fetched = await rpc.call(METHOD_JOB_SPEED_RESULT, {"job_id": "job-speed-1"})
        assert fetched == synthetic_speed_result
