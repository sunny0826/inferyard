"""Controlled transport through the production formal runner and offline reader."""

import asyncio
from copy import deepcopy
from dataclasses import replace
from pathlib import Path

import pytest

import inferyard.runtime.lock as locking
from inferyard.cli import main
from inferyard.contracts.validation import Document
from inferyard.errors import EvidenceError
from inferyard.analysis.ledger import read_trial
from inferyard.evidence.storage import read_json
from inferyard.evidence.trial_evidence import TrialEvidence
from inferyard.application.execution import execute_async
from inferyard.runtime.trial_runner import TrialDependencies
from tests.integration.test_runner import scenario  # noqa: F401
from tests.local_engine_runtime.identity import freeze
from tests.local_engine_transport.conftest import rig  # noqa: F401
from tests.unit.local_engine_helpers import local_config


class ControlledSafety:
    def __init__(self, policy, config, environment):
        self.policy, self.last = policy, None

    def metadata(self):
        return {"policy": self.policy, "sensors": [], "scope": "controlled_test"}

    def check(self, *, periodic=False):
        self.last = {
            "temperature_samples": [],
            "environment": None,
            "external_cpu_percent": None,
        }


@pytest.fixture
def local_run(scenario, local_config, rig, tmp_path):  # noqa: F811
    command, old_deps, _, _ = scenario
    config = deepcopy(local_config)
    original = command.config.config.to_dict()
    for key in ("endpoint", "output", "telemetry", "execution"):
        config[key] = original[key]
    config["engine"].update(family="vllm", served_model="fixture")
    config["model"]["local_path"] = "/fixture/model"
    state = rig("vllm")
    config["endpoint"]["url"] = state.binding["origin"]
    state.binding.update(
        pid=config["endpoint"]["server_pid"],
        start_ticks=config["endpoint"]["process_start_ticks"],
    )
    config["execution"]["warmup_count"] = 0
    state.adapter._verify_binding = lambda _: deepcopy(state.binding)
    old_preflight = old_deps.preflight
    local, files = freeze(config, state, tmp_path)

    def preflight(value):
        identity, _ = old_preflight(value)
        from inferyard.platforms.identity import hash_file

        frozen = deepcopy(local)
        frozen["binding"] = read_json(Path(value["endpoint"]["binding_path"]))
        binding_file = hash_file(
            Path(value["endpoint"]["binding_path"]), value["endpoint"]["binding_sha256"]
        )
        identity.update(origin=state.binding["origin"], local_engine=frozen)
        return identity, [
            *(item for item in files if item.path != config["endpoint"]["binding_path"]),
            binding_file,
        ]

    deps = TrialDependencies(
        preflight=preflight,
        guard=old_deps.guard,
        sampler=old_deps.sampler,
        adapter=lambda origin, secret: state.adapter,
        safety=ControlledSafety,
    )
    command = replace(
        command, config=replace(command.config, config=Document.parse("config", config))
    )
    return command, deps, state


def test_formal_local_run_seals_and_renders_offline(local_run, tmp_path, capsys):
    command, deps, state = local_run
    verified, guarded = [], []
    verifier, guard = state.adapter._verify_binding, deps.guard
    state.adapter._verify_binding = lambda config: verified.append(None) or verifier(config)
    deps = replace(deps, guard=lambda config, files: guarded.append(None) or guard(config, files))
    code, result = asyncio.run(execute_async(command, deps))
    root = Path(result.evidence_dir)
    data = read_trial(root)
    assert code == 0, result.limitations
    assert len(verified) == 3
    assert len(guarded) == 2
    assert data["summary"]["counts"]["completed"] == len(command.config.bundle.to_dict()["cases"])
    assert len(state.posts) == data["summary"]["counts"]["planned"]
    assert read_json(locking.STATE_PATH)["dirty"] is False
    assert TrialEvidence(root).observation("safety_policy")["policy"]["check_environment"] is True
    assert data["summary"]["engine_observation"]["request_id_scope"] == "client_only"
    assert all(body["stream"] is True for body in state.posts)
    before = len(state.posts)
    import shutil

    shutil.rmtree(tmp_path / "synthetic-runtime")
    shutil.rmtree(tmp_path / "synthetic-model")
    for name in ("runtime.json", "binding.json"):
        (tmp_path / name).unlink()
    report = tmp_path / "report"
    assert main(["report", "--runs", str(root), "--out", str(report)]) == 0
    capsys.readouterr()
    document = read_json(report / "studio.json")
    assert document["runs"][0]["threads"] is None
    assert document["runs"][0]["profile"]["engine"]["adapter"]
    assert main(["verify", "--path", str(report)]) == 4
    capsys.readouterr()
    assert len(state.posts) == before


def intercept(state, fault):
    """Fault the HTTP boundary, retaining production adapter parsing and lifecycle."""
    import httpx

    original = state.adapter.client._transport.handle_async_request

    async def handler(request):
        response = await original(request)
        if len(state.posts) >= 1:
            return await fault(request, response)
        return response

    state.adapter.client._transport = httpx.MockTransport(handler)


def assert_stopped(result, *, terminal):
    data = read_trial(Path(result.evidence_dir))
    assert [row["execution_state"] for row in data["requests"]] == [
        terminal,
        "not_executed",
        "not_executed",
    ]
    counts = data["summary"]["counts"]
    assert counts["planned"] == 3
    assert (
        sum(counts[key] for key in ("completed", "failed", "cancelled", "invalid", "not_executed"))
        == 3
    )
    assert data["summary"]["completeness"] == "incomplete"
    assert read_json(locking.STATE_PATH)["dirty"] is True
    return data


@pytest.mark.parametrize("fault_kind", ["truncated", "cancelled", "safety"])
def test_uncertain_generation_stays_dirty_even_with_zero_queue(local_run, fault_kind):
    import httpx

    from inferyard.evidence.storage import read_jsonl
    from inferyard.runtime.safety import SafetyGuard

    command, deps, state = local_run
    started = asyncio.Event()

    class Stream(httpx.AsyncByteStream):
        async def __aiter__(self):
            started.set()
            yield b'data: {"choices":[{"index":0,"delta":{"content":"partial"}}]}\n\n'
            if fault_kind != "truncated":
                await asyncio.sleep(10)

    async def fault(request, response):
        if request.method == "POST":
            return httpx.Response(
                200, stream=Stream(), headers={"content-type": "text/event-stream"}
            )
        return response

    class Sensors:
        sources = [{"metric_name": "temperature"}]

        def collect(self, *_):
            return [{"value": 85 if started.is_set() else 40}]

        def metadata(self):
            return []

    if fault_kind == "safety":
        deps.safety = lambda policy, config, environment: SafetyGuard(
            policy,
            config,
            lambda: {**config["conditions"], "ac_online": not started.is_set()},
            sensors=Sensors(),
        )
    intercept(state, fault)

    async def run():
        task = asyncio.create_task(execute_async(command, deps))
        if fault_kind == "cancelled":
            await asyncio.wait_for(started.wait(), 5)
            task.cancel()
        return await task

    code, result = asyncio.run(run())
    assert code == (130 if fault_kind == "cancelled" else 3)
    assert len(state.posts) == 1
    assert_stopped(result, terminal="failed" if fault_kind == "truncated" else "cancelled")
    assert "num_requests_running 0" in state.metrics
    events, issues = read_jsonl(Path(result.evidence_dir) / "events.jsonl")
    assert not issues
    assert not any(row["event_type"] == "idle_observed" for row in events)
    assert any(row["event_type"] == "content" for row in events)
    if fault_kind == "safety":
        trace, issues = read_jsonl(Path(result.evidence_dir) / "safety-checks.jsonl")
        assert not issues
        errors = [row for row in trace if row["outcome"] == "error"]
        assert len(errors) == 1
        assert errors[0]["trigger"] == "periodic"
        assert errors[0]["observation"]["temperature_samples"] == [{"value": 85}]
        assert errors[0]["error"] == {
            "type": "PreflightError",
            "reason": "environment_safety_condition_changed",
        }


def test_sealed_queue_tampering_rejected_before_report(local_run, tmp_path, capsys):
    import json

    from inferyard.evidence.storage import read_jsonl

    command, deps, _ = local_run
    code, result = asyncio.run(execute_async(command, deps))
    assert code == 0
    root = Path(result.evidence_dir)
    (root / "manifest.json").unlink()
    events, _ = read_jsonl(root / "events.jsonl")
    observed = next(row for row in events if row["event_type"] == "native_observed")
    observed["data"]["signals"]["queue_snapshot"]["observation"]["idle"] = False
    (root / "events.jsonl").write_text("".join(json.dumps(row) + "\n" for row in events))
    with pytest.raises(EvidenceError, match="local_engine_queue"):
        read_trial(root)
    assert main(["report", "--runs", str(root), "--out", str(tmp_path / "tampered-report")]) == 4
    capsys.readouterr()
    assert not (tmp_path / "tampered-report" / "index.html").exists()


def test_formal_omlx_run_seals_verifies_and_reports_decode_tps(
    scenario, local_config, rig, tmp_path, capsys  # noqa: F811
):
    import json

    import httpx

    command, old_deps, _, _ = scenario
    config = deepcopy(local_config)
    original = command.config.config.to_dict()
    for key in ("endpoint", "output", "telemetry", "execution"):
        config[key] = original[key]
    config["engine"].update(family="omlx", served_model="fixture")
    config["model"]["local_path"] = "/fixture/model"

    async def omlx_completion(_request):
        usage = {
            "prompt_tokens": 20,
            "completion_tokens": 20,
            "total_tokens": 40,
            "prompt_tokens_details": {"cached_tokens": 0},
            "prompt_eval_duration": 0.0,
            "prompt_tokens_per_second": 1428.57,
            "generation_duration": 0.4,
            "generation_tokens_per_second": 55.0,
        }
        chunks = [
            {"choices": [{"index": 0, "delta": {"content": "ok"}, "finish_reason": None}]},
            {"choices": [{"index": 0, "delta": {}, "finish_reason": "stop"}]},
            {"choices": [], "usage": usage},
        ]
        raw = "".join("data: " + json.dumps(c) + "\n\n" for c in chunks) + "data: [DONE]\n\n"
        return httpx.Response(200, text=raw, headers={"content-type": "text/event-stream"})

    state = rig("omlx", completion=omlx_completion)
    config["endpoint"]["url"] = state.binding["origin"]
    state.binding.update(
        pid=config["endpoint"]["server_pid"],
        start_ticks=config["endpoint"]["process_start_ticks"],
    )
    config["execution"]["warmup_count"] = 0
    state.adapter._verify_binding = lambda _: deepcopy(state.binding)
    old_preflight = old_deps.preflight
    local, files = freeze(config, state, tmp_path)

    def preflight(value):
        identity, _ = old_preflight(value)
        from inferyard.platforms.identity import hash_file

        frozen = deepcopy(local)
        frozen["binding"] = read_json(Path(value["endpoint"]["binding_path"]))
        binding_file = hash_file(
            Path(value["endpoint"]["binding_path"]), value["endpoint"]["binding_sha256"]
        )
        identity.update(origin=state.binding["origin"], local_engine=frozen)
        return identity, [
            *(item for item in files if item.path != config["endpoint"]["binding_path"]),
            binding_file,
        ]

    deps = TrialDependencies(
        preflight=preflight,
        guard=old_deps.guard,
        sampler=old_deps.sampler,
        adapter=lambda origin, secret: state.adapter,
        safety=ControlledSafety,
    )
    command = replace(
        command, config=replace(command.config, config=Document.parse("config", config))
    )
    code, result = asyncio.run(execute_async(command, deps))
    assert code == 0, result.limitations
    root = Path(result.evidence_dir)
    data = read_trial(root)
    assert data["summary"]["counts"]["completed"] == len(command.config.bundle.to_dict()["cases"])
    assert data["summary"]["engine_observation"]["family"] == "omlx"
    assert "/v1/models/status" in data["summary"]["engine_observation"]["endpoints"]
    l06_p50 = [
        m for m in data["summary"]["metric_observations"]
        if m["metric_id"] == "L06" and m["statistic"] == "p50"
    ]
    assert l06_p50 and l06_p50[0]["value"] == 1428.57
    l06_req = [
        m for m in data["summary"]["metric_observations"]
        if m["metric_id"] == "L06" and m["statistic"] == "request_value"
    ]
    assert l06_req and all(m["value"] == 1428.57 for m in l06_req)
    report = tmp_path / "omlx-report"
    assert main(["report", "--runs", str(root), "--out", str(report)]) == 0
    capsys.readouterr()
    document = read_json(report / "studio.json")
    assert document["runs"][0]["dashboard"]["throughput"]["decode_tokens_per_second"] == 55.0
