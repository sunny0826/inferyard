"""Verify decoupled benchmarks/ catalog and custom local bundle contracts."""

from __future__ import annotations

import json
from pathlib import Path

import pytest

from inferyard.application.workspace_progress import inspect_workspace
from inferyard.bundles.registry import (
    bundle_names,
    default_bundles,
    list_bundles,
    verify_bundles,
    workspace_bundles,
)
from inferyard.cli import main
from inferyard.errors import ContractError


def _custom_bundle(bundle_id: str = "en-custom-v1") -> dict:
    return {
        "schema_version": 3,
        "bundle_id": bundle_id,
        "version": "1.0.0",
        "language": "en-US",
        "license_note": "Synthetic custom test bundle.",
        "task_protocol": "quality",
        "metadata": {
            "display_name": {"en": "Custom English Pack", "zh-Hans": "自定义英文题集"},
            "description": {"en": "Custom standalone test suite", "zh-Hans": "本地自定义测试题集"},
            "tags": ["custom", "en"],
        },
        "execution_hints": {
            "default_max_tokens": 1024,
            "reasoning_max_tokens": 3072,
        },
        "answer_policy": {
            "instruction_newlines": "crlf_to_lf",
            "strip_line_edges": True,
            "ignore_empty_lines": True,
            "unicode_normalization": "none",
            "reasoning": "separate_channel_excluded_content_unchanged",
        },
        "cases": [
            {
                "case_id": "inst-01",
                "category": "instruction",
                "prompt": "Write one line containing hello.",
                "reference_answer": "hello world",
                "rules": {
                    "literal_contains": ["hello"],
                    "literal_forbidden": [],
                    "nonempty_line_count": 1,
                },
            }
        ],
    }


def test_registered_benchmarks_catalog_and_verify() -> None:
    names = bundle_names()
    assert "zh-core" in names
    assert "zh-svg-pelican" in names
    assert "zh-context-speed" in names
    assert "zh-smoke" in names
    assert default_bundles() == ("zh-core",)
    assert workspace_bundles() == ("zh-core", "zh-svg-pelican")

    listed = list_bundles()
    assert listed["default_bundles"] == ["zh-core"]
    assert len(listed["items"]) == len(names)

    verified = verify_bundles()
    assert verified["verified"] is True
    assert len(verified["items"]) == len(names)


def test_default_init_progress_completes_on_zh_core_without_pelican(
    tmp_path: Path, monkeypatch: pytest.MonkeyPatch, capsys: pytest.CaptureFixture[str]
) -> None:
    monkeypatch.setattr("platform.system", lambda: "Darwin")
    monkeypatch.setattr("platform.machine", lambda: "arm64")

    ws = tmp_path / "default-ws"
    assert main(["init", "--out", str(ws)]) == 0
    init_out = json.loads(capsys.readouterr().out)
    assert [item["bundle"] for item in init_out["details"]["bundles"]] == ["zh-core", "zh-svg-pelican"]
    assert init_out["details"]["default_bundles"] == ["zh-core"]
    assert (ws / "bundles" / "zh-core.json").is_file()
    assert (ws / "bundles" / "zh-svg-pelican.json").is_file()

    from inferyard.application import workspace_progress as wp

    def _fake_bundle_state(workspace, name, bundle_path, *args, **kwargs):
        if name == "zh-core":
            return (
                {"bundle": "zh-core", "phase": "run_complete", "next_action": "none", "next_command": None, "runs": []},
                [str(workspace / "results" / "core-run")],
            )
        return (
            {"bundle": name, "phase": "candidate_missing", "next_action": "prepare_candidate", "next_command": "cmd", "runs": []},
            None,
        )

    monkeypatch.setattr(wp, "bundle_state", _fake_bundle_state)
    monkeypatch.setattr(wp, "latest_preflight", lambda _ws: ws / "preflight" / "device-1" / "device.json")
    monkeypatch.setattr(wp, "candidates", lambda _ws: [])
    monkeypatch.setattr(wp, "bindings", lambda _ws: [])
    monkeypatch.setattr(wp, "run_records", lambda _ws, _res: [])

    # Before report exists, progress asks to generate the report for zh-core (not pelican).
    monkeypatch.setattr(wp, "report_state", lambda _ws, completed, _rep: {"status": "missing", "path": None, "runs": []})
    before = inspect_workspace(ws)
    assert [b["bundle"] for b in before["bundles"]] == ["zh-core", "zh-svg-pelican"]
    assert before["next_action"] == "report"
    assert before["default_scope_complete"] is False

    # Once zh-core report exists, progress marks default scope complete even though pelican wasn't run.
    monkeypatch.setattr(
        wp,
        "report_state",
        lambda _ws, completed, _rep: {
            "status": "present" if completed == [str(ws / "results" / "core-run")] else "missing",
            "path": str(ws / "reports" / "summary-1"),
            "runs": list(completed),
        },
    )
    after = inspect_workspace(ws)
    assert after["next_action"] == "done"
    assert after["report"]["status"] == "present"
    assert after["default_scope_complete"] is True

    # Running optional zh-svg-pelican later must NOT invalidate the existing zh-core report.
    def _both_complete(workspace, name, bundle_path, *args, **kwargs):
        return (
            {"bundle": name, "phase": "run_complete", "next_action": "none", "next_command": None, "runs": []},
            [str(workspace / "results" / f"{name}-run")],
        )

    monkeypatch.setattr(wp, "bundle_state", _both_complete)
    monkeypatch.setattr(
        wp,
        "report_state",
        lambda _ws, completed, _rep: {
            "status": "present" if set(completed).issubset({str(ws / "results" / "zh-core-run")}) else "missing",
            "path": str(ws / "reports" / "summary-1"),
            "runs": list(completed),
        },
    )
    after_optional = inspect_workspace(ws)
    assert after_optional["next_action"] == "done"
    assert after_optional["report"]["status"] == "present"
    assert after_optional["default_scope_complete"] is True

    # Explicit two-bundle init still requires both bundles in the report.
    ws_explicit = tmp_path / "explicit-ws"
    assert main(["init", "--out", str(ws_explicit), "--bundle", "zh-core", "--bundle", "zh-svg-pelican"]) == 0
    capsys.readouterr()
    monkeypatch.setattr(
        wp,
        "report_state",
        lambda _ws, completed, _rep: {
            "status": "present" if set(completed).issubset({str(ws_explicit / "results" / "zh-core-run")}) else "missing",
            "path": None,
            "runs": [],
        },
    )
    explicit_state = inspect_workspace(ws_explicit)
    assert explicit_state["report"]["status"] == "missing"
    assert explicit_state["next_action"] == "report"
    assert explicit_state["default_scope_complete"] is False


def test_init_and_progress_accept_custom_local_bundle(
    tmp_path: Path, monkeypatch: pytest.MonkeyPatch, capsys: pytest.CaptureFixture[str]
) -> None:
    monkeypatch.setattr("platform.system", lambda: "Darwin")
    monkeypatch.setattr("platform.machine", lambda: "arm64")

    custom_path = tmp_path / "my-custom.json"
    custom_doc = _custom_bundle()
    custom_path.write_text(json.dumps(custom_doc, ensure_ascii=False), encoding="utf-8")

    assert main(["bundles", "verify", str(custom_path)]) == 0
    verify_out = json.loads(capsys.readouterr().out)
    assert verify_out["details"]["verified"] is True
    assert verify_out["details"]["items"][0]["bundle_id"] == "en-custom-v1"

    ws = tmp_path / "ws"
    assert main(["init", "--out", str(ws), "--bundle", "zh-smoke", "--bundle", str(custom_path)]) == 0
    init_out = json.loads(capsys.readouterr().out)
    exported = [item["bundle"] for item in init_out["details"]["bundles"]]
    assert exported == ["zh-smoke", "my-custom"]
    assert (ws / "bundles" / "my-custom.json").is_file()

    progress = inspect_workspace(ws)
    assert [b["bundle"] for b in progress["bundles"]] == ["zh-smoke", "my-custom"]
    custom_progress = progress["bundles"][1]
    assert custom_progress["display_name"]["en"] == "Custom English Pack"
    assert custom_progress["description"]["zh-Hans"] == "本地自定义测试题集"


def test_verify_rejects_mismatched_context_speed_profile(tmp_path: Path) -> None:
    bad = _custom_bundle("fake-speed")
    bad["task_protocol"] = "performance"
    bad["execution_hints"] = {"profile": "context-speed.v1"}
    bad["cases"] = [
        {
            "case_id": "perf-01",
            "category": "performance",
            "prompt": "hello",
            "reference_answer": "",
            "rules": {"output_target_tokens": 256},
        }
    ]
    path = tmp_path / "fake-speed.json"
    path.write_text(json.dumps(bad, ensure_ascii=False), encoding="utf-8")
    with pytest.raises(ContractError):
        verify_bundles(path)
