"""Wave 3 regression tests: evidence integrity, analysis, reporting, and bundles."""

from __future__ import annotations

import json
from pathlib import Path
from types import SimpleNamespace

import pytest

from inferyard.adapters.requests import request_body
from inferyard.analysis.boundary_environment import qualify_boundary_environment
from inferyard.analysis.engine_blocks import compare_blocks
from inferyard.analysis.first_body import first_body_times
from inferyard.bundles.registry import bundle_bytes, verify_bundles
from inferyard.errors import ContractError, EvidenceError
from inferyard.evidence.native import verify_native
from inferyard.evidence.reference import verify_reference
from inferyard.evidence.token_budgets import probe_budget
from inferyard.evidence.trial_evidence import _PROJECTION_STAMP_FILES
from inferyard.platforms.boundary_observer import boundary_contract
from inferyard.reporting.studio_dashboard import _memory
from inferyard.reporting.studio_resources import memory_view
from inferyard.reporting.svg_extract import _strip_reasoning
from tests.factories import sha256_hex


def test_verify_reference_projection_stamps_and_memory_view(monkeypatch, tmp_path: Path):
    f = tmp_path / "run.json"
    f.write_bytes(b"{}")
    digest = sha256_hex(b"{}")
    reads = SimpleNamespace(root=tmp_path.resolve(), projection=False, hashes={"run.json": digest})
    monkeypatch.setattr("inferyard.evidence.reference.local_file", lambda _r, _rel: Path("\\\\?\\" + str(f.resolve())))
    verify_reference(tmp_path, {"path": "run.json", "sha256": digest}, reads=reads)

    assert {
        "manifest.json", "inputs.json", "observations.jsonl", "events.jsonl",
        "memory.jsonl", "environment.jsonl", "schedule.jsonl", "external-cpu.jsonl", "request-bodies.jsonl",
    } <= set(_PROJECTION_STAMP_FILES)

    samples = [
        {"phase": "formal", "metric_name": "service_rss", "source": "/proc/<pid>/status:VmRSS", "clock_id": "boot:CLOCK_MONOTONIC", "value": 512 * 1024**2},
        {"phase": "residual", "metric_name": "service_rss", "source": "/proc/<pid>/status:VmRSS:cycle_confirmed_idle", "clock_id": "boot:CLOCK_MONOTONIC", "value": 500 * 1024**2},
    ]
    assert _memory(memory_view(samples), "service_rss") == (512 * 1024**2, None)


def test_qualify_boundary_environment_handles_not_executed_none_request_id(tmp_path: Path):
    contract = boundary_contract(collector="linux-resource.v2")
    reads = SimpleNamespace(
        has_observation=lambda kind, **_kw: kind == "boundary_observer",
        observation=lambda kind, **_kw: contract if kind == "boundary_observer" else {},
        observation_reference=lambda kind, **_kw: {"path": f"{kind}.json", "sha256": "0" * 64},
        checked_jsonl=lambda _name: ([], []),
        log_reference=lambda name: {"path": name, "sha256": "0" * 64},
    )
    data = {
        "plan": {"experiment": {"performance_environment": None}},
        "config": {"endpoint": {}, "conditions": {}},
        "requests": [{"case_id": "c1", "request_id": None, "execution_state": "not_executed"}],
    }
    result = qualify_boundary_environment(tmp_path, data, {"request-environment.jsonl": {}, "boundary_observer.json": {}}, reads=reads)
    assert result["eligible"] is False and "boundary_window_incomplete:c1" in result["reasons"]


def test_engine_blocks_uses_jointly_non_null_pairs_for_cross_format_medians(monkeypatch):
    def make_trial(run_id, family, decode_values):
        return {
            "run": {"run_id": run_id},
            "config": {"engine": {"family": family}},
            "requests": [
                {
                    "plan_index": i, "case_id": f"c{i}", "request_id": f"r{i}", "execution_state": "completed",
                    "prompt_tokens": 10, "cached_tokens": 0, "completion_tokens": 2 if val is not None else 1,
                    "t_send_ns": 1000, "t_first_content_ns": 2000, "t_first_body_ns": 2000,
                    "t_terminal_ns": 2000 + int(val * 1_000_000) if val is not None else 5000,
                }
                for i, val in enumerate(decode_values)
            ],
        }

    monkeypatch.setattr("inferyard.analysis.engine_blocks._structure", lambda ordered, _b: ([ordered[0]], [ordered[1]]))
    monkeypatch.setattr("inferyard.analysis.comparison.compare_trials", lambda _a, _b, mode="engine": {"conditions": [], "blockers": []})
    monkeypatch.setattr("inferyard.analysis.engine_blocks._tuning", lambda _a, _b: ({}, "engine"))
    decode_med = compare_blocks([make_trial("r-left", "llama-cpp", [100.0, 200.0]), make_trial("r-right", "mlx-lm", [100.0, None])])["blocks"][0]["medians"]["client_decode_interval_ms"]
    assert (decode_med["left"], decode_med["right"], decode_med["difference"]) == (100.0, 100.0, 0.0)


def test_first_body_times_bundles_probe_budget_and_svg_cdata(tmp_path: Path):
    events = [
        {"request_id": "r1", "event_type": "content", "monotonic_ns": 10, "data": {"text": "<think>"}},
        {"request_id": "r1", "event_type": "content", "monotonic_ns": 20, "data": {"text": "\n</think>\n"}},
        {"request_id": "r1", "event_type": "content", "monotonic_ns": 30, "data": {"text": "正文"}},
        {"request_id": "r2", "event_type": "content", "monotonic_ns": 40, "data": {"text": "<t"}},
        {"request_id": "r3", "event_type": "content", "monotonic_ns": 50, "data": {"text": "<think>\n</think>"}},
    ]
    found = first_body_times(events)
    assert found["r1"] == 30 and found["r2"] == 40 and "r3" not in found

    bundle_doc = json.loads(bundle_bytes("zh-smoke").decode("utf-8"))
    bundle_doc["bundle_id"] = "my-custom-bundle"
    custom = tmp_path / "zh-context-speed.json"
    custom.write_text(json.dumps(bundle_doc), encoding="utf-8")
    res = verify_bundles(custom)
    assert res["verified"] is True and res["items"][0]["bundle_id"] == "my-custom-bundle" and res["items"][0]["execution_hints"] == {}

    bad_utf8 = tmp_path / "bad.json"
    bad_utf8.write_bytes(b"\xff\xfe\x00")
    with pytest.raises(ContractError):
        verify_bundles(bad_utf8)

    with pytest.raises(EvidenceError, match="token_budget_inventory_mismatch"):
        probe_budget({"definition": "token-budgets.v2", "entries": [{"phase": "formal", "case_id": "c1", "budget": {"input_tokens": 10}}]})

    stripped = _strip_reasoning("<![cdata[note]]><svg viewBox='0 0 10 10'><rect width='5' height='5'/></svg>")
    assert "<svg" in stripped and "</svg>" in stripped


def test_verify_native_tolerates_lab_usage_before_native_wire(monkeypatch, tmp_path: Path):
    base = {"phase": "formal", "request_id": "r1"}
    wire_body = {
        "choices": [{"index": 0, "message": {"content": "ok"}, "finish_reason": "stop"}],
        "usage": {"prompt_tokens": 5, "completion_tokens": 1, "total_tokens": 6, "prompt_tokens_details": {"cached_tokens": 0}, "completion_tokens_details": {"reasoning_tokens": 0}},
    }
    events = [
        {**base, "event_type": "request_started", "monotonic_ns": 1, "data": {"case_id": "c1", "body": {"stream": False}}},
        {**base, "event_type": "lab_usage", "monotonic_ns": 2, "data": {"prompt_tokens": 5, "completion_tokens": 1, "cached_tokens": 0, "reasoning_tokens": 0, "usage_missing_reasons": dict.fromkeys(("prompt_tokens", "completion_tokens", "cached_tokens", "reasoning_tokens"), None)}},
        {**base, "event_type": "native_wire", "monotonic_ns": 3, "data": {"client_request_id": "cid-1", "text": json.dumps(wire_body)}},
        {**base, "event_type": "request_finished", "monotonic_ns": 4, "data": {"execution_state": "completed", "content": "ok", "reasoning": "", "completion_tokens": 1, "raw_finish_reason": "stop"}},
    ]
    config = {
        "model": {"name": "m"},
        "engine": {"adapter": "local_openai_v1", "family": "llama-cpp", "served_model": "m"},
        "generation": {"max_tokens": 8, "temperature": 0.0, "top_p": 1.0, "seed": 1, "reasoning_mode": "off"},
        "execution": {"probe_prompt": "hi", "warmup_prompt": "hi"},
    }
    expected_body = request_body(config, "hi", stream=False)
    reads = SimpleNamespace(manifest=None, request_reference=lambda _e: {"path": "request-bodies.jsonl"}, request_body=lambda _e: expected_body)
    monkeypatch.setattr("inferyard.evidence.native.verify_clean_receipts", lambda *_a, **_kw: None)
    verify_native(tmp_path, config, {"cases": [{"case_id": "c1", "prompt": "hi"}]}, events, {}, reads=reads)
