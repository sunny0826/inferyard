"""Stage A Slice A1 baselines: 4-class evidence verification, rescore, and Studio report."""

from __future__ import annotations

import json
import shutil
from copy import deepcopy
from pathlib import Path

import pytest

from inferyard import SCHEMA_VERSION
from inferyard._io import sha256_bytes
from inferyard.analysis.quality import summarize_quality
from inferyard.analysis.scoring import ScoringContext, resolve, score_case, scorer_hash
from inferyard.application.types import CommandRequest
from inferyard.application.verification import execute as verify_execute
from inferyard.bundles.registry import bundle_bytes
from inferyard.cli import main as cli_main
from inferyard.config.loader import load_config
from inferyard.config.single_plan import compile_single_plan
from inferyard.contracts.validation import json_bytes
from inferyard.errors import EvidenceError
from inferyard.evidence.journal import TrialJournal
from inferyard.evidence.storage import verify_manifest
from inferyard.evidence.trial_reads import BASE_FILES
from inferyard.reporting.rescore import rescore_rows
from inferyard.reporting.studio_report import read_studio_report, write_studio_report

_REPO_ROOT = Path(__file__).resolve().parents[3]
_VALID_CONFIG_TOML = Path(__file__).resolve().parents[1] / "fixtures" / "config" / "valid.toml"
_STUDIO_PARTIAL_RUN_FIXTURE = _REPO_ROOT / "studio" / "internal" / "evidence" / "testdata" / "run"
_STUDIO_REPORT_FIXTURE = (
    _REPO_ROOT / "studio" / "internal" / "inferyard" / "testdata" / "studio-report.json"
)
_CORE_BUNDLE = json.loads(bundle_bytes("zh-core").decode("utf-8"))
_CORE_POLICY = _CORE_BUNDLE["answer_policy"]
_GEN_KEYS = (
    "seed", "temperature", "top_k", "top_p", "min_p",
    "presence_penalty", "repeat_penalty", "max_tokens",
)
_SYNTHETIC_ENV = {
    "platform": "Linux", "architecture": "x86_64", "kernel": "fixture-kernel",
    "os_release": {"ID": "fixture", "VERSION_ID": "1"}, "cpu_flags": ["fixture_flag"],
    "scaling_driver": "fixture_driver", "cpu_model": "fixture-cpu", "logical_cpus": 12,
    "memory_total_bytes": 40 * 1024**3, "ac_online": True, "profile": "balanced",
    "governor": "powersave", "epp": "balance_performance",
    "swap_pages": {"pswpin": 0, "pswpout": 0},
}


def _verify_via_cli(run_dir: Path, capsys) -> tuple[int, dict]:
    exit_code = cli_main(["verify", "--path", str(run_dir)])
    return exit_code, json.loads(capsys.readouterr().out)


def _record_request(
    store: TrialJournal, *, config: dict, policy: dict, case: dict,
    idx: int, state: str, passed: bool, start: int, end: int, include_samples: bool,
) -> None:
    key = f"req-{idx}"
    body = {
        "model": config["model"]["display_name"],
        "messages": [{"role": "user", "content": case["prompt"]}],
        "stream": True,
        "generation": config["generation"],
    }
    store.prepare_request(key, "formal", idx + 1, body)
    store.event(
        "request_started", "formal", key,
        {"case_id": case["case_id"], "plan_index": idx, "attempt": 1, "body": body},
        monotonic_ns=start - 1,
    )
    answer = case["reference_answer"] if passed else "wrong-synthetic-answer"
    store.event("content", "formal", key, {"text": answer}, monotonic_ns=start + 1)
    store.event(
        "usage", "formal", key,
        {
            "completion_tokens": 2, "prompt_tokens": 1,
            "source": "endpoint.usage", "scope": "completion_tokens",
        },
        monotonic_ns=start + 2,
    )
    finish = "stop" if state == "completed" else None
    if state == "completed":
        store.event("finish", "formal", key, {"raw_finish_reason": finish}, monotonic_ns=end - 1)
        store.event("protocol_end", "formal", key, {}, monotonic_ns=end)
    store.event(
        "request_finished", "formal", key,
        {
            "execution_state": state, "raw_finish_reason": finish, "budget_exhausted": False,
            "error_category": None if state == "completed" else f"fixture_{state}",
            "protocol_complete": state == "completed",
            "t_send_ns": start, "t_first_content_ns": start + 1,
            "t_first_answer_ns": start + 1, "t_terminal_ns": end,
            "content": answer, "reasoning": "", "completion_tokens": 2,
            "token_source": "endpoint.usage", "token_scope": "completion_tokens",
        },
        monotonic_ns=end,
    )
    if state == "completed":
        store.event(
            "score", "scoring", key, score_case(case, answer, policy), monotonic_ns=end + 1
        )
    if include_samples:
        ep = config["endpoint"]
        for metric, value in (("system_mem_available", 8 * 1024**3), ("service_rss", 6 * 1024**3)):
            is_rss = metric == "service_rss"
            store.sample({
                "phase": "formal", "request_id": key, "metric_name": metric, "value": value,
                "unit": "bytes", "source": "synthetic_fixture",
                "read_started_ns": start + 10, "read_finished_ns": start + 11,
                "server_pid": ep["server_pid"] if is_rss else None,
                "process_start_ticks": ep["process_start_ticks"] if is_rss else None,
                "missing_reason": None,
            })


def _build_sealed_v3_layout2_run(
    root: Path, *, run_id: str, states: list[str],
    passes: set[int] | None = None, include_samples: bool = True,
) -> Path:
    """Build and seal a real layout-2 v3 trial run via TrialJournal under tmp_path."""
    passes = {0} if passes is None else set(passes)
    loaded = load_config(_VALID_CONFIG_TOML)
    config = loaded.config.to_dict()
    config["schema_version"] = SCHEMA_VERSION
    config["model"]["display_name"] = "stage-a-synthetic"
    config["generation"]["seed_support"] = "supported"
    config["conditions"].update(cache_policy="disabled", model_loaded=True)
    config["output"]["root"] = str(root)

    bundle = loaded.bundle.to_dict()
    bundle["schema_version"] = SCHEMA_VERSION
    seed = deepcopy(bundle["cases"][0])
    bundle["cases"] = [dict(deepcopy(seed), case_id=f"case-{i}") for i in range(len(states))]

    plan = compile_single_plan(config, bundle)
    store = TrialJournal(
        root, plan, plan["trials"][0]["trial_id"], config, bundle,
        run_id=run_id, execution_mode="single", scoring_context=ScoringContext(),
    )
    store.observe("environment", deepcopy(_SYNTHETIC_ENV), stage="start")
    store.observe("environment", deepcopy(_SYNTHETIC_ENV), stage="end")
    params = {
        k: {
            "requested": config["generation"][k], "effective": config["generation"][k],
            "verification": "verified", "source": "synthetic_fixture",
        }
        for k in _GEN_KEYS
    }
    store.observe(
        "identity",
        {
            "verification": "verified", "source": "synthetic_fixture",
            "runtime_library_hashes": {"fixture.so": "a" * 64},
            "effective_parameters": {"parameters": params},
        },
        stage="post_probe",
    )

    cursor = 10**9
    for idx, state in enumerate(states):
        if state == "not_executed":
            continue
        start, end = cursor, cursor + (idx + 1) * 10**9
        cursor = end + 10**9
        _record_request(
            store, config=config, policy=bundle["answer_policy"], case=bundle["cases"][idx],
            idx=idx, state=state, passed=idx in passes, start=start, end=end,
            include_samples=include_samples,
        )

    stop = "plan_finished" if all(s in ("completed", "failed") for s in states) else "cancelled"
    store.event("run_stopped", "finalizing", None, {"reason": stop}, monotonic_ns=cursor + 10**9)
    store.seal()
    store.close()
    return store.path


def test_class1_complete_sealed_v3_run_verifies_cleanly(tmp_path: Path, capsys) -> None:
    run_dir = _build_sealed_v3_layout2_run(
        tmp_path, run_id="stage-a-complete", states=["completed", "completed"], passes={0, 1}
    )
    manifest = json.loads((run_dir / "manifest.json").read_text(encoding="utf-8"))
    assert manifest["schema_version"] == 3
    assert manifest["evidence_layout_version"] == 2
    assert manifest["sealed"] is True
    assert BASE_FILES.issubset(manifest["files"])
    assert verify_manifest(run_dir) == []

    exit_code, payload = _verify_via_cli(run_dir, capsys)
    assert exit_code == 0
    assert payload["command"] == "verify"
    assert payload["status"] == "verified"
    assert payload["completeness"] == "complete"
    assert payload["limitations"] == []
    assert payload.get("error") is None
    details = payload["details"]
    assert details["verified"] is True
    assert details["sealed"] is True
    assert details["integrity"] == "sealed"
    assert details["execution_completeness"] == "complete"
    assert details["stop_reason"] == "plan_finished"
    assert details["artifact_type"] == "run"
    assert "error" not in details


def test_class2_sealed_cancelled_v3_run_never_promotes_to_complete(tmp_path: Path, capsys) -> None:
    run_dir = _build_sealed_v3_layout2_run(
        tmp_path, run_id="stage-a-cancelled", states=["cancelled", "not_executed"], passes=set()
    )
    manifest = json.loads((run_dir / "manifest.json").read_text(encoding="utf-8"))
    assert manifest["schema_version"] == 3
    assert manifest["evidence_layout_version"] == 2
    assert manifest["sealed"] is True

    exit_code, payload = _verify_via_cli(run_dir, capsys)
    assert exit_code == 0
    assert payload["status"] == "verified"
    assert payload["completeness"] == "incomplete"
    assert payload["limitations"] == []
    details = payload["details"]
    assert details["verified"] is True
    assert details["sealed"] is True
    assert details["execution_completeness"] == "incomplete"
    assert details["execution_completeness"] != "complete"
    assert details["stop_reason"] == "cancelled"
    assert [row["execution_state"] for row in details["requests"]] == ["cancelled", "not_executed"]


def test_class3a_pinned_repo_partial_fixture_rejected_incomplete_layout_manifest(capsys) -> None:
    manifest = json.loads((_STUDIO_PARTIAL_RUN_FIXTURE / "manifest.json").read_text("utf-8"))
    assert manifest["schema_version"] == 3
    assert manifest["evidence_layout_version"] == 2
    assert manifest["sealed"] is True
    assert not BASE_FILES.issubset(manifest["files"])

    exit_code, payload = _verify_via_cli(_STUDIO_PARTIAL_RUN_FIXTURE, capsys)
    assert exit_code == 4
    assert payload["status"] == "error"
    assert payload["limitations"] == ["incomplete_layout_manifest"]

    with pytest.raises(EvidenceError, match=r"^incomplete_layout_manifest$"):
        verify_execute(CommandRequest("verify", run=_STUDIO_PARTIAL_RUN_FIXTURE))


def test_class3b_layout2_invalid_inputs_container_rejected(tmp_path: Path, capsys) -> None:
    run_dir = _build_sealed_v3_layout2_run(
        tmp_path, run_id="stage-a-bad-inputs", states=["completed"], passes={0}
    )
    bad_inputs = {
        "schema_version": 3, "evidence_layout_version": 2, "run_id": "stage-a-bad-inputs",
        "documents": {"run": {"payload": {"run_id": "stage-a-bad-inputs"}, "sha256": "0" * 64}},
        "configuration_source": None, "configuration_source_missing_reason": "not_persisted",
    }
    raw_bad = json_bytes(bad_inputs)
    (run_dir / "inputs.json").write_bytes(raw_bad)

    manifest = json.loads((run_dir / "manifest.json").read_text(encoding="utf-8"))
    manifest["files"]["inputs.json"]["sha256"] = sha256_bytes(raw_bad)
    manifest["files"]["inputs.json"]["bytes"] = len(raw_bad)
    (run_dir / "manifest.json").write_bytes(json_bytes(manifest))
    assert manifest["schema_version"] == 3 and manifest["evidence_layout_version"] == 2
    assert BASE_FILES.issubset(manifest["files"])

    exit_code, payload = _verify_via_cli(run_dir, capsys)
    assert exit_code == 4
    assert payload["status"] == "error"
    assert payload["limitations"] == ["invalid_inputs_container"]

    with pytest.raises(EvidenceError, match=r"^invalid_inputs_container$"):
        verify_execute(CommandRequest("verify", run=run_dir))


def test_class4_scorer_versions_decimal_observed_rescore_and_null_metrics() -> None:
    versions = ("phase2.v1", "phase2.v2", "phase2.v3")
    hashes = {ver: scorer_hash(ver) for ver in versions}
    assert len(set(hashes.values())) == 3
    for ver in versions:
        score_fn, identity_fn, _ = resolve(ver)
        assert callable(score_fn) and identity_fn() == hashes[ver]

    math_task = {
        "case_id": "math-decimal-01", "category": "math", "prompt": "计算",
        "reference_answer": "10.10米",
        "rules": {"expected": 10.1, "absolute_tolerance": 0, "relative_tolerance": 0, "unit": "米"},
    }
    big_math_task = {
        "case_id": "math-decimal-02", "category": "math", "prompt": "计算",
        "reference_answer": "12345678901234567890.25米",
        "rules": {
            "expected": 12345678901234567890,
            "absolute_tolerance": 1, "relative_tolerance": 0, "unit": "米",
        },
    }
    for ver in versions:
        rule_name = "numeric_with_unit" if ver == "phase2.v3" else "numeric_tolerance_match"
        exact = score_case(math_task, "10.10米", _CORE_POLICY, version=ver)
        rule = next(r for r in exact["rule_results"] if r["rule"] == rule_name)
        assert exact["quality_state"] == "pass" and exact["scorer_sha256"] == hashes[ver]
        assert json.loads(rule["observed"]) == "10.10"

        precise = score_case(big_math_task, "12345678901234567890.25米", _CORE_POLICY, version=ver)
        p_rule = next(r for r in precise["rule_results"] if r["rule"] == rule_name)
        assert precise["quality_state"] == "pass"
        assert json.loads(p_rule["observed"]) == "12345678901234567890.25"

    inst_task = next(c for c in _CORE_BUNDLE["cases"] if c["case_id"] == "instruction-17")
    indented = "\n".join(f"  {line}" for line in inst_task["reference_answer"].split("\n"))
    assert {
        ver: score_case(inst_task, indented, _CORE_POLICY, version=ver)["quality_state"]
        for ver in versions
    } == {"phase2.v3": "pass", "phase2.v2": "fail", "phase2.v1": "fail"}

    trunc_online = score_case(
        inst_task, inst_task["reference_answer"], _CORE_POLICY, finish_reason="length"
    )
    assert trunc_online["quality_state"] == "fail"
    assert trunc_online["explanation"] == "output_truncated"

    req_trunc = {
        "case_id": inst_task["case_id"], "category": inst_task["category"],
        "request_id": "req-trunc-1", "execution_state": "completed",
        "content": inst_task["reference_answer"], "raw_finish_reason": "length",
        "score": trunc_online,
    }
    online_q = summarize_quality([inst_task], [req_trunc], complete=True)
    assert online_q["Q02"]["denominator"] > 0

    for ver in versions:
        rescored, _ = rescore_rows([inst_task], [req_trunc], _CORE_POLICY, version=ver)
        assert rescored[0]["score"]["quality_state"] == "fail"
        assert rescored[0]["score"]["explanation"] == "output_truncated"
        assert rescored[0]["score"]["scorer_sha256"] == hashes[ver]
        rescore_q = summarize_quality([inst_task], rescored, complete=True)
        assert rescore_q["Q02"]["denominator"] == online_q["Q02"]["denominator"]

    incomplete_q = summarize_quality(
        [inst_task], [{**req_trunc, "execution_state": "cancelled", "score": None}], complete=False
    )
    assert incomplete_q["Q01"]["instruction"]["rate"]["value"] is None
    assert incomplete_q["Q02"]["value"] is None and incomplete_q["Q08"]["value"] is None
    assert '"value":null' in json_bytes(incomplete_q).decode("utf-8")


def test_class4_read_studio_report_v3_accepts_and_preserves_nulls(tmp_path: Path) -> None:
    run_dir = _build_sealed_v3_layout2_run(
        tmp_path / "runs", run_id="stage-a-null-metrics",
        states=["completed", "cancelled", "not_executed"], passes={0}, include_samples=False,
    )
    out_dir = tmp_path / "report-out"
    write_studio_report([run_dir], out_dir)
    raw_json = (out_dir / "studio.json").read_text(encoding="utf-8")
    loaded = read_studio_report(out_dir)

    assert loaded["schema_version"] == 3 and loaded["kind"] == "studio-report.v1"
    run_view = loaded["runs"][0]
    dash = run_view["dashboard"]
    assert dash["latency"]["p95"] is None
    assert dash["sampled_peak_rss_bytes"] is None and dash["sampled_peak_rss_reason"] is not None
    assert dash["sampled_minimum_available_bytes"] is None
    assert dash["minimum_available_reason"] is not None
    unexecuted = next(r for r in run_view["requests"] if r["state"] == "not_executed")
    assert unexecuted["quality"] is None and unexecuted["latency_ms"] is None
    assert '"p95":null' in raw_json and '"sampled_peak_rss_bytes":null' in raw_json

    fixture_dir = tmp_path / "fixture-report"
    fixture_dir.mkdir()
    shutil.copy2(_STUDIO_REPORT_FIXTURE, fixture_dir / "studio.json")
    fixture_doc = read_studio_report(fixture_dir)
    assert fixture_doc["schema_version"] == 3 and fixture_doc["kind"] == "studio-report.v1"
    f_dash = fixture_doc["runs"][0]["dashboard"]
    assert f_dash["latency"]["p95"] is None
    assert f_dash["sampled_peak_rss_bytes"] is None
    assert f_dash["sampled_minimum_available_bytes"] is None
    assert fixture_doc["runs"][0]["requests"][0]["quality"] is None
    assert fixture_doc["runs"][0]["requests"][0]["latency_ms"] is None
