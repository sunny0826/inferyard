"""Wave 3 regression tests: evidence integrity, analysis, reporting, and bundles."""

from __future__ import annotations

import hashlib
import json
from pathlib import Path
from types import SimpleNamespace

import pytest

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


def test_verify_reference_handles_windows_extended_prefix_mismatch(monkeypatch, tmp_path: Path):
    f = tmp_path / "run.json"
    f.write_bytes(b"{}")
    digest = hashlib.sha256(b"{}").hexdigest()
    reads = SimpleNamespace(
        root=tmp_path.resolve(),
        projection=False,
        hashes={"run.json": digest},
    )
    extended = Path("\\\\?\\" + str(f.resolve()))
    monkeypatch.setattr("inferyard.evidence.reference.local_file", lambda _root, _rel: extended)
    verify_reference(tmp_path, {"path": "run.json", "sha256": digest}, reads=reads)


def test_projection_stamp_files_cover_all_trial_jsonl():
    expected = {
        "manifest.json",
        "inputs.json",
        "observations.jsonl",
        "events.jsonl",
        "memory.jsonl",
        "environment.jsonl",
        "schedule.jsonl",
        "external-cpu.jsonl",
        "request-bodies.jsonl",
    }
    assert expected <= set(_PROJECTION_STAMP_FILES)


def test_memory_view_excludes_residual_cycle_confirmed_idle_samples():
    samples = [
        {
            "phase": "formal",
            "metric_name": "service_rss",
            "source": "/proc/<pid>/status:VmRSS",
            "clock_id": "boot:CLOCK_MONOTONIC",
            "value": 512 * 1024**2,
        },
        {
            "phase": "residual",
            "metric_name": "service_rss",
            "source": "/proc/<pid>/status:VmRSS:cycle_confirmed_idle",
            "clock_id": "boot:CLOCK_MONOTONIC",
            "value": 500 * 1024**2,
        },
    ]
    view = memory_view(samples)
    value, reason = _memory(view, "service_rss")
    assert reason is None
    assert value == 512 * 1024**2


def test_qualify_boundary_environment_handles_not_executed_none_request_id(tmp_path: Path):
    contract = boundary_contract(collector="linux-resource.v2")

    class FakeReads:
        def has_observation(self, kind, **_kwargs):
            return kind == "boundary_observer"

        def observation(self, kind, **_kwargs):
            return contract if kind == "boundary_observer" else {}

        def observation_reference(self, kind, **_kwargs):
            return {"path": f"{kind}.json", "sha256": "0" * 64}

        def checked_jsonl(self, _name):
            return [], []

        def log_reference(self, name):
            return {"path": name, "sha256": "0" * 64}

    data = {
        "plan": {"experiment": {"performance_environment": None}},
        "config": {"endpoint": {}, "conditions": {}},
        "requests": [
            {
                "case_id": "c1",
                "request_id": None,
                "execution_state": "not_executed",
            }
        ],
    }
    result = qualify_boundary_environment(
        tmp_path,
        data,
        {"request-environment.jsonl": {}, "boundary_observer.json": {}},
        reads=FakeReads(),
    )
    assert result["eligible"] is False
    assert "boundary_window_incomplete:c1" in result["reasons"]


def test_engine_blocks_uses_jointly_non_null_pairs_for_cross_format_medians(monkeypatch):
    def make_trial(run_id, family, decode_values):
        return {
            "run": {"run_id": run_id},
            "config": {"engine": {"family": family}},
            "requests": [
                {
                    "plan_index": i,
                    "case_id": f"c{i}",
                    "request_id": f"r{i}",
                    "execution_state": "completed",
                    "prompt_tokens": 10,
                    "cached_tokens": 0,
                    "completion_tokens": 2 if val is not None else 1,
                    "t_send_ns": 1000,
                    "t_first_content_ns": 2000,
                    "t_first_body_ns": 2000,
                    "t_terminal_ns": 2000 + int(val * 1_000_000) if val is not None else 5000,
                }
                for i, val in enumerate(decode_values)
            ],
        }

    left = make_trial("r-left", "llama-cpp", [100.0, 200.0])
    right = make_trial("r-right", "mlx-lm", [100.0, None])
    monkeypatch.setattr(
        "inferyard.analysis.engine_blocks._structure", lambda ordered, _b: ([ordered[0]], [ordered[1]])
    )
    monkeypatch.setattr(
        "inferyard.analysis.comparison.compare_trials",
        lambda _a, _b, mode="engine": {"conditions": [], "blockers": []},
    )
    monkeypatch.setattr("inferyard.analysis.engine_blocks._tuning", lambda _a, _b: ({}, "engine"))
    res = compare_blocks([left, right])
    decode_med = res["blocks"][0]["medians"]["client_decode_interval_ms"]
    assert decode_med["left"] == 100.0
    assert decode_med["right"] == 100.0
    assert decode_med["difference"] == 0.0


def test_first_body_times_skips_empty_think_and_keeps_short_prefix_answer():
    events = [
        {"request_id": "r1", "event_type": "content", "monotonic_ns": 10, "data": {"text": "<think>"}},
        {"request_id": "r1", "event_type": "content", "monotonic_ns": 20, "data": {"text": "\n</think>\n"}},
        {"request_id": "r1", "event_type": "content", "monotonic_ns": 30, "data": {"text": "正文"}},
        {"request_id": "r2", "event_type": "content", "monotonic_ns": 40, "data": {"text": "<t"}},
        {"request_id": "r3", "event_type": "content", "monotonic_ns": 50, "data": {"text": "<think>\n</think>"}},
    ]
    found = first_body_times(events)
    assert found["r1"] == 30
    assert found["r2"] == 40
    assert "r3" not in found


def test_verify_bundles_local_filename_collision_and_bad_utf8(tmp_path: Path):
    bundle_doc = json.loads(bundle_bytes("zh-smoke").decode("utf-8"))
    bundle_doc["bundle_id"] = "my-custom-bundle"
    custom = tmp_path / "zh-context-speed.json"
    custom.write_text(json.dumps(bundle_doc), encoding="utf-8")
    res = verify_bundles(custom)
    assert res["verified"] is True
    assert res["items"][0]["bundle_id"] == "my-custom-bundle"
    assert res["items"][0]["execution_hints"] == {}

    bad_utf8 = tmp_path / "bad.json"
    bad_utf8.write_bytes(b"\xff\xfe\x00")
    with pytest.raises(ContractError):
        verify_bundles(bad_utf8)


def test_probe_budget_requires_probe_phase():
    bad_doc = {
        "definition": "token-budgets.v2",
        "entries": [{"phase": "formal", "case_id": "c1", "budget": {"input_tokens": 10}}],
    }
    with pytest.raises(EvidenceError, match="token_budget_inventory_mismatch"):
        probe_budget(bad_doc)


def test_verify_native_tolerates_lab_usage_before_native_wire(monkeypatch, tmp_path: Path):
    events = [
        {
            "event_type": "request_started",
            "phase": "formal",
            "request_id": "r1",
            "monotonic_ns": 1,
            "data": {"case_id": "c1", "body": {"stream": False}},
        },
        {
            "event_type": "lab_usage",
            "phase": "formal",
            "request_id": "r1",
            "monotonic_ns": 2,
            "data": {
                "prompt_tokens": 5,
                "completion_tokens": 1,
                "cached_tokens": 0,
                "reasoning_tokens": 0,
                "usage_missing_reasons": {
                    "prompt_tokens": None,
                    "completion_tokens": None,
                    "cached_tokens": None,
                    "reasoning_tokens": None,
                },
            },
        },
        {
            "event_type": "native_wire",
            "phase": "formal",
            "request_id": "r1",
            "monotonic_ns": 3,
            "data": {
                "client_request_id": "cid-1",
                "text": json.dumps(
                    {
                        "choices": [
                            {
                                "index": 0,
                                "message": {"content": "ok"},
                                "finish_reason": "stop",
                            }
                        ],
                        "usage": {
                            "prompt_tokens": 5,
                            "completion_tokens": 1,
                            "total_tokens": 6,
                            "prompt_tokens_details": {"cached_tokens": 0},
                            "completion_tokens_details": {"reasoning_tokens": 0},
                        },
                    }
                ),
            },
        },
        {
            "event_type": "request_finished",
            "phase": "formal",
            "request_id": "r1",
            "monotonic_ns": 4,
            "data": {
                "execution_state": "completed",
                "content": "ok",
                "reasoning": "",
                "completion_tokens": 1,
                "raw_finish_reason": "stop",
            },
        },
    ]
    config = {
        "model": {"name": "m"},
        "engine": {"adapter": "local_openai_v1", "family": "llama-cpp", "served_model": "m"},
        "generation": {
            "max_tokens": 8,
            "temperature": 0.0,
            "top_p": 1.0,
            "seed": 1,
            "reasoning_mode": "off",
        },
        "execution": {"probe_prompt": "hi", "warmup_prompt": "hi"},
    }
    bundle = {"cases": [{"case_id": "c1", "prompt": "hi"}]}
    from inferyard.adapters.requests import request_body

    expected_body = request_body(config, "hi", stream=False)

    class FakeReads:
        manifest = None

        def request_reference(self, _ev):
            return {"path": "request-bodies.jsonl"}

        def request_body(self, _ev):
            return expected_body

    monkeypatch.setattr(
        "inferyard.evidence.native.verify_clean_receipts", lambda *_args, **_kwargs: None
    )
    verify_native(tmp_path, config, bundle, events, {}, reads=FakeReads())


def test_svg_extract_lowercase_cdata_does_not_swallow_svg():
    raw = "<![cdata[note]]><svg viewBox='0 0 10 10'><rect width='5' height='5'/></svg>"
    stripped = _strip_reasoning(raw)
    assert "<svg" in stripped and "</svg>" in stripped
