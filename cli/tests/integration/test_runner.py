import asyncio
import json
import os
import sys
from copy import deepcopy
from dataclasses import replace
from pathlib import Path

import httpx
import pytest

import inferyard.runtime.lock as locking
import inferyard.runtime.runner as running
from inferyard.adapters.prism import BUILD, PrismAdapter
from inferyard.analysis.ledger import read_trial as rebuild
from inferyard.application.execution import execute_async
from inferyard.application.types import CommandRequest
from inferyard.config.loader import load_config
from inferyard.contracts.validation import Document
from inferyard.errors import EvidenceError, PreflightError
from inferyard.evidence.journal import TrialJournal
from inferyard.platforms.identity import environment_snapshot, process_start_ticks
from inferyard.runtime.runner import Dependencies
from tests.factories import sha256_hex
from tests.host_state_helpers import initialize


@pytest.fixture
def scenario(tmp_path, monkeypatch, config_path, *, initialize_host=True):
    monkeypatch.setattr("inferyard.runtime.trial_runner.memory_available", lambda: 16 * 1024**3)
    monkeypatch.setattr(locking, "LOCK_PATH", tmp_path / "host.lock")
    monkeypatch.setattr(locking, "STATE_PATH", tmp_path / "host.state.json")
    if initialize_host:
        initialize()
    loaded = load_config(config_path)
    config = loaded.config.to_dict()
    config["endpoint"].pop("api_key_env")
    config["endpoint"]["server_pid"] = os.getpid()
    if sys.platform not in ("linux", "win32", "darwin"):
        ticks = 123456
        monkeypatch.setattr(running, "process_start_ticks", lambda _pid: ticks)
    else:
        ticks = process_start_ticks(os.getpid())
    config["endpoint"]["process_start_ticks"] = ticks
    config["output"]["root"] = str(tmp_path / "runs")
    config["telemetry"].update(interval_ms=10, baseline_seconds=0.015)
    config["generation"]["seed_support"] = "supported"
    config["conditions"]["cache_policy"] = "disabled"
    template = tmp_path / "fixture.jinja"
    template.write_bytes(b"fixture-template")
    config["model"].update(template_sha256=sha256_hex(b"fixture-template"), template_path=str(template))
    libraries = tmp_path / "libraries.json"
    libraries.write_text('{"fixture.so":"' + "a" * 64 + '"}')
    config["engine"].update(
        startup_args=["-ngl", "0", "-t", "6", "-tb", "6", "--reasoning", "off", "--no-cache-prompt", "--no-cache-idle-slots", "--cache-ram", "0"],
        runtime_library_manifest=str(libraries),
    )
    bundle = loaded.bundle.to_dict()
    bundle["cases"].append(dict(deepcopy(bundle["cases"][0]), case_id="instruction-02"))
    loaded = replace(loaded, config=Document.parse("config", config), bundle=Document.parse("bundle", bundle))
    calls, settings, params = [], {"fail_index": None, "busy": False}, {}

    class Stream(httpx.AsyncByteStream):
        def __init__(self, content):
            self.content = content

        async def __aiter__(self):
            if isinstance(self.content, list):
                for part in self.content:
                    await asyncio.sleep(0.003)
                    yield part
                return
            await asyncio.sleep(settings.get("stream_delay", 0.03))
            yield self.content

    def handler(request):
        path = request.url.path
        if path == "/slots":
            return httpx.Response(200, json=[{"id": 0, "is_processing": settings["busy"], "params": params, "n_ctx": 4096}])
        if path == "/props":
            return httpx.Response(200, json={"build_info": BUILD, "total_slots": 1, "default_generation_settings": {"n_ctx": 4096}, "model_path": config["model"]["local_path"], "chat_template": "fixture-template"})
        if path == "/apply-template":
            return httpx.Response(200, json={"prompt": "rendered"})
        if path == "/tokenize":
            return httpx.Response(200, json={"tokens": [1]})
        assert path == "/v1/chat/completions"
        body = json.loads(request.content)
        index = len(calls)
        calls.append(body)
        params.update(body)
        if index == settings["fail_index"]:
            return httpx.Response(500, json={"error": "fixture"})
        answer = settings.get("answer", '{"name":"小明","age":12}' if "姓名" in body["messages"][0]["content"] else "北京")
        usage = {"prompt_tokens": 1, "completion_tokens": settings.get("completion_tokens", 2)}
        finish = settings.get("finish_reason", "stop")
        extra = {"timings": settings["timings"]} if "timings" in settings else {}
        if not body["stream"]:
            return httpx.Response(200, json={"choices": [{"index": 0, "finish_reason": finish, "message": {"role": "assistant", "content": answer}}], "usage": usage, **extra})
        event = {"choices": [{"index": 0, "finish_reason": finish, "delta": {"content": answer}}], "usage": usage, **extra}
        if settings.get("split_content"):
            parts = [("data: " + json.dumps({"choices": [{"index": 0, "delta": {"content": t}}]}) + "\n\n").encode() for t in answer]
            event["choices"][0]["delta"] = {}
            parts.append(("data: " + json.dumps(event) + "\n\ndata: [DONE]\n\n").encode())
            return httpx.Response(200, stream=Stream(parts))
        return httpx.Response(200, stream=Stream(("data: " + json.dumps(event, ensure_ascii=False) + "\n\ndata: [DONE]\n\n").encode()))

    deps = Dependencies(
        preflight=lambda _cfg: ({"origin": "http://127.0.0.1:8080", "environment": environment_snapshot(), "verification": "verified"}, []),
        adapter=lambda origin, secret: PrismAdapter(origin, secret=secret, transport=httpx.MockTransport(handler)),
        guard=lambda _cfg, _files: None,
    )
    monkeypatch.setattr(running, "require_review", lambda _b: None)
    return CommandRequest("run", config=loaded), deps, calls, settings


def test_f07_full_pipeline_warmups_failed_case_and_no_retries(scenario):
    request, deps, calls, settings = scenario
    settings["fail_index"] = 1
    code, result = asyncio.run(execute_async(request, deps))
    assert code == 0, result
    assert len(calls) == 3
    data = rebuild(Path(result.evidence_dir))
    assert [r["execution_state"] for r in data["requests"]] == ["completed", "failed", "completed"]
    assert (data["summary"]["counts"]["planned"], data["summary"]["counts"]["valid_executed"], data["summary"]["completeness"]) == (3, 3, "complete")
    assert result.details["evidence_only"] is True
    assert result.details["next_report_command"][:4] == ["inferyard", "report", "--runs", result.evidence_dir]
    assert (data["run"]["execution_mode"], data["run"]["origin"], data["run"]["schema_version"]) == ("single", "measured", 3)
    assert json.loads(locking.STATE_PATH.read_text())["dirty"] is False
    events = [json.loads(line) for line in (Path(result.evidence_dir) / "events.jsonl").read_text().splitlines()]
    idle = [event for event in events if event["event_type"] == "idle_observed"]
    assert idle and all(event["data"]["state"] == "idle" for event in idle)


def test_pid_change_between_requests_stops_without_new_generation(scenario):
    request, deps, calls, _ = scenario

    def guard(*_args):
        if len(calls) == 1:
            raise PreflightError("service_process_identity_changed")

    deps.guard = guard
    code, result = asyncio.run(execute_async(request, deps))
    assert code == 3 and len(calls) == 1
    assert rebuild(Path(result.evidence_dir))["summary"]["counts"]["not_executed"] == 2


def test_unconfirmed_residual_stops_and_keeps_dirty(scenario):
    request, deps, calls, _ = scenario
    factory = deps.adapter

    def adapter(*args, **kwargs):
        instance = factory(*args, **kwargs)

        async def idle(*_a, **_kw):
            return len(calls) < 1

        instance.wait_idle = idle
        return instance

    deps.adapter = adapter
    code, result = asyncio.run(execute_async(request, deps))
    assert code == 3 and len(calls) == 1
    data = rebuild(Path(result.evidence_dir))
    assert data["summary"]["completeness"] == "incomplete" and data["summary"]["counts"]["not_executed"] == 2
    assert json.loads(locking.STATE_PATH.read_text())["dirty"] is True


def test_credential_echo_all_artifacts_redacted_and_not_scored(scenario, monkeypatch):
    request, deps, _calls, settings = scenario
    secret = "fixture-secret-7f39"
    monkeypatch.setenv("LAB_BENCH_FIXTURE_TOKEN", secret)
    config = request.config.config.to_dict()
    config["endpoint"]["api_key_env"] = "LAB_BENCH_FIXTURE_TOKEN"
    request = replace(request, config=replace(request.config, config=Document.parse("config", config)))
    settings["answer"] = secret
    code, result = asyncio.run(execute_async(request, deps))
    assert code == 3, result
    root = Path(result.evidence_dir)
    assert all(secret.encode() not in path.read_bytes() for path in root.iterdir() if path.is_file())
    data = rebuild(root)
    assert data["requests"][0]["quality_state"] == "unscorable"
    assert data["requests"][0]["score"]["reason"] == "redacted_scoring_input"
    assert secret not in str(result)


def test_io_failure_mid_answer_stops_without_counting_model_failure(scenario, monkeypatch):
    request, deps, calls, _ = scenario
    original, injected = TrialJournal.event, False

    def event(self, kind, phase, key, data, **kwargs):
        nonlocal injected
        if phase == "formal" and kind == "content" and not injected:
            injected = True
            raise EvidenceError("fixture_ENOSPC")
        return original(self, kind, phase, key, data, **kwargs)

    monkeypatch.setattr(TrialJournal, "event", event)
    code, result = asyncio.run(execute_async(request, deps))
    assert code == 4 and injected and len(calls) == 1
    counts = rebuild(Path(result.evidence_dir))["summary"]["counts"]
    assert (counts["invalid"], counts["failed"], counts["not_executed"]) == (1, 0, 2)
    assert json.loads(locking.STATE_PATH.read_text())["dirty"]


@pytest.mark.parametrize(
    "section,key,value",
    [
        ("output", "root", "other-output"),
        ("endpoint", "url", "http://127.0.0.1:9090"),
        ("model", "revision", "other-revision"),
        ("device", "id", "OTHER-DEVICE-LABEL"),
    ],
)
def test_fixed_lock_prevents_generation_despite_changed_labels(scenario, section, key, value):
    request, deps, calls, _ = scenario
    config = request.config.config.to_dict()
    config[section][key] = str(Path(config["output"]["root"]).parent / value) if section == "output" else value
    request = replace(request, config=replace(request.config, config=Document.parse("config", config)))
    with locking.HostLock():
        code, result = asyncio.run(execute_async(request, deps))
    assert code == 2 and calls == [] and "host_lock_unavailable" in result.limitations
