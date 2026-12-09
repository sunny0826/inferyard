from __future__ import annotations

import asyncio
import json
import platform
import tomllib
from pathlib import Path
from unittest.mock import patch

import pytest

from inferyard.application.preparation import execute_community
from inferyard.application.types import CommandRequest, CommandResult
from inferyard.contracts.environment_admission import admission
from inferyard.contracts.node_protocol import EVENT_JOB_UPDATED
from inferyard.node import job_context_speed
from inferyard.node._common import write_atomic_json
from inferyard.node.job_context_speed import (
    build_initial_speed_record,
    run_context_speed_job,
    validate_context_speed_params,
)
from inferyard.node.rpc_job_worker import handle_job_prepare
from tests.factories import (
    FakeSupervisor,
    fake_service_plan,
    write_executable,
    write_gguf,
    write_json,
)


def test_validate_context_speed_rejects_installation_engines(tmp_path: Path) -> None:
    inst_dir = tmp_path / "vllm-env"
    inst_json = write_json(inst_dir / "installation.json", {})
    for engine_path, ctx, reason in (
        (str(inst_json), 65536, "local_engine_context_speed_unsupported"),
        (str(inst_dir), 65536, "local_engine_context_speed_unsupported"),
        ("/llama-server", 8192, "context_unsupported"),
    ):
        with pytest.raises(ValueError, match=reason):
            validate_context_speed_params(
                {"model_path": "/m.gguf", "engine_path": engine_path, "context_size": ctx}
            )


def test_context_speed_job_stages_trial_polling_and_writes_result_file(tmp_path: Path) -> None:
    async def scenario() -> None:
        state_dir = tmp_path / "state"
        supervisor = FakeSupervisor(default_sid="speed-temp-svc", default_port=48880)
        events: list[tuple[str, dict]] = []

        async def sink(name: str, payload: dict) -> None:
            events.append((name, payload))

        def fake_prepare(_spec: dict, ops_dir: Path, _batch_dir: Path) -> tuple[Path, int]:
            cand = ops_dir / "candidates" / "selected" / "candidate.toml"
            cand.parent.mkdir(parents=True, exist_ok=True)
            cand.write_text("# speed candidate\n", encoding="utf-8")
            return cand, 48880

        def fake_bind_and_plan(_cand: Path, ops_dir: Path, _pid: int, _url: str) -> Path:
            return write_json(ops_dir / "plans" / "selected" / "plan.json", {})

        async def fake_executor(req):
            for idx in range(1, 6):
                write_json(req.output_root / "runs" / f"trial-{idx}" / "manifest.json", {})
                await asyncio.sleep(0.06)
            return 0, CommandResult("run", "finished", "complete", evidence_dir=str(req.output_root))

        synthetic_speed_result = {
            "schema_version": 3,
            "kind": "context_speed_result.v1",
            "read_state": "readable",
            "profile": "context-speed.v1",
            "samples": [{"execution_state": "completed"} for _ in range(5)],
        }
        params = {
            "action": "context_speed",
            "job_id": "job-speed-1",
            "model_path": "/srv/models/Qwen3-8B.gguf",
            "model_name": "Qwen3-8B",
            "engine_path": "/srv/engines/llama-server",
            "engine_name": "llama-cpp · b8500",
            "context_size": 65536,
        }
        prepared = handle_job_prepare({"state_dir": str(state_dir), "queued": False, "params": params})
        assert prepared["batch"] is False
        started = prepared["jobs"][0]["record"]
        assert started["kind"] == "context_speed"
        assert started["context_speed"]["display_model"] == "Qwen3-8B"

        job_dir = state_dir / "jobs" / "job-speed-1"
        spec = validate_context_speed_params(params)
        record = build_initial_speed_record("job-speed-1", job_dir, spec, queued=False)
        result_file = job_dir / "context_speed_result.json"
        assert not result_file.exists()

        with (
            patch("inferyard.node.job_context_speed._prepare_speed_candidate_sync", side_effect=fake_prepare),
            patch(
                "inferyard.node.job_context_speed._build_speed_service_plan",
                side_effect=lambda _c: fake_service_plan(port=48880, adapter="prism_llama_server_v1"),
            ),
            patch("inferyard.node.job_context_speed._bind_and_plan_speed_sync", side_effect=fake_bind_and_plan),
            patch(
                "inferyard.node.job_context_speed.context_speed_app.execute",
                side_effect=lambda _req: (
                    0,
                    CommandResult("speed-results", "finished", "complete", details=synthetic_speed_result),
                ),
            ),
        ):
            await run_context_speed_job(
                job_dir=job_dir,
                spec=spec,
                record=record,
                supervisor=supervisor,
                executor=fake_executor,
                exec_lock=asyncio.Lock(),
                save_fn=lambda rec: write_atomic_json(job_dir / "job.json", rec),
                event_fn=sink,
            )

        assert record["state"] == "done" and record["context_speed"]["stage"] == "done"
        assert record["context_speed"]["completed"] == 5
        assert supervisor.stopped_ids == ["speed-temp-svc"]

        stages = [
            p["context_speed"]["stage"]
            for name, p in events
            if name == EVENT_JOB_UPDATED and isinstance(p.get("context_speed"), dict)
        ]
        for expected in ("preparing", "binding", "planning", "measuring", "reading", "done"):
            assert expected in stages
        assert json.loads(result_file.read_text(encoding="utf-8")) == synthetic_speed_result

    asyncio.run(scenario())


@pytest.mark.parametrize(
    ("env_snap", "expected"),
    [
        (
            {"platform": "Linux", "ac_online": True, "profile": "performance", "governor": "performance", "epp": "performance"},
            {"ac_online": True, "profile": "performance", "governor": "performance", "epp": "performance", "require_epp_match": True},
        ),
        (
            {"platform": "Linux", "ac_online": True, "profile": "performance", "governor": "performance", "epp": None},
            {"ac_online": True, "profile": "performance", "governor": "performance", "epp": "unknown", "require_epp_match": False},
        ),
        (
            {"platform": "Linux", "ac_online": None, "profile": None, "governor": None, "epp": None},
            {"profile": "unknown", "governor": "unknown", "epp": "unknown", "require_epp_match": False},
        ),
    ],
    ids=["full-sensors", "no-epp", "cloud-vm-without-sensors"],
)
def test_linux_fallback_candidate_admits_observed_environment(
    tmp_path: Path, env_snap: dict, expected: dict
) -> None:
    ops_dir = tmp_path / "ops"
    assert execute_community(CommandRequest("init", community_bundle="zh-context-speed", out=ops_dir))[0] == 0
    model = write_gguf(
        tmp_path / "Fake.gguf", name="Fake", arch="llama", context_length=262144, chat_template="{{ messages }}", payload=b""
    )
    engine = write_executable(tmp_path / "llama-server", "#!/bin/sh\necho 'version: b9000'\n")
    preflight = write_json(
        ops_dir / "preflight" / "selected" / "device-preflight.json",
        {
            "details": {
                "hardware": {"platform": "Linux"},
                "recommendation": {
                    "status": "recommended",
                    "selected": {
                        "model_path": str(model), "threads": 4, "context_size": 262144,
                        "min_available_memory_bytes": 1024**3, "min_disk_bytes": 5 * 1024**3, "mode": "cpu",
                    },
                },
            }
        },
    )
    with (
        patch.object(job_context_speed, "environment_snapshot", lambda: env_snap),
        patch.object(platform, "system", lambda: "Linux"),
    ):
        candidate = job_context_speed._create_fallback_prism_candidate(
            job_context_speed._FallbackCandidateInputs(
                preflight_json=preflight,
                bundle_json=ops_dir / "bundles" / "zh-context-speed.json",
                results_dir=tmp_path / "results",
                cand_dir=ops_dir / "candidates" / "selected",
                engine_bin=engine,
                context_size=262144,
                port=48857,
            )
        )
    conditions = tomllib.loads(candidate.read_text(encoding="utf-8"))["conditions"]
    for field, value in expected.items():
        assert conditions[field] == value, field
    assert admission(conditions, env_snap)["blockers"] == []
    if env_snap["profile"] is None:
        assert conditions["environment_admission"] == {
            "definition": "environment-admission.v2", "required_fields": [],
        }
    else:
        assert "environment_admission" not in conditions
