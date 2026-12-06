"""Specified four-request example and contract-bound metric evidence."""

from copy import deepcopy

from inferyard.analysis.observations import build_observations
from inferyard.analysis.scoring import score_case
from inferyard.contracts.validation import validate_document
from tests.unit.test_scoring_contract import POLICY, case

RUN = {
    "origin": "measured",
    "run_id": "r1",
    "trial_id": "t1",
    "definition_versions": {
        "measurement": "phase2.v1",
        "scoring": "phase2.v1",
        "comparison": "phase2.v1",
    },
}
EVIDENCE = [{"path": "events.jsonl", "sha256": "a" * 64}]


def examples():
    cases = [case("qa", {"answers": ["yes"], "normalization": "strip"}, f"c{i}") for i in range(4)]
    rows = []
    for i, (task, answer) in enumerate(zip(cases, ["yes", "no", "yes", "yes"], strict=True)):
        rows.append(
            {
                "case_id": task["case_id"],
                "category": "qa",
                "request_id": f"request-{i}",
                "execution_state": "completed" if i < 3 else "failed",
                "error_category": None if i < 3 else "total_timeout",
                "budget_exhausted": i == 2,
                "score": score_case(task, answer, POLICY),
                "t_send_ns": 0,
                "t_first_content_ns": 200_000_000,
                "t_first_answer_ns": 300_000_000,
                "t_terminal_ns": (i + 1) * 1_000_000_000,
                "completion_tokens": 12,
                "token_source": "endpoint.usage",
                "token_scope": "completion_tokens",
            }
        )
    return cases, rows


def build(cases, rows, complete=True):
    return build_observations(RUN, "workload-1", cases, rows, EVIDENCE, complete=complete)


def metric(items, code, statistic=None, request=None, category="qa"):
    matches = [
        m
        for m in items
        if m["metric_id"] == code
        and m["request_id"] == request
        and m["group"]["category"] == category
        and (statistic is None or m["statistic"] == statistic)
    ]
    assert len(matches) == 1
    return matches[0]


def test_four_attempts_keep_failures_and_budget_exhaustion_in_denominator():
    items = build(*examples())
    for code, expected in [
        ("R01", 0.75),
        ("R02", 0.25),
        ("R03", 0.25),
        ("R04", 0.25),
        ("Q01", 0.5),
        ("Q06", 0.5),
    ]:
        item = metric(items, code)
        assert item["value"] == expected
        assert item["denominator"] == 4
        assert item["comparison_eligible"]
        assert item["evidence_refs"] == EVIDENCE
    assert metric(items, "R03")["group"]["error_category"] == "total_timeout"
    assert metric(items, "L03", "max")["value"] == 3000
    assert metric(items, "L03", "max")["excluded"] == 1
    assert metric(items, "L03", "p95")["missing_reason"] == "insufficient_samples"
    assert metric(items, "L02", "failed_first_event", "request-3")["value"] == 300
    assert not metric(items, "L02", "failed_first_event", "request-3")["comparison_eligible"]
    for item in items:
        validate_document("metric_observation", item)


def test_cancelled_attempt_never_improves_quality_or_budget_rate():
    cases, rows = examples()
    cases.append({**deepcopy(cases[0]), "case_id": "cancelled"})
    rows.append(
        {
            **deepcopy(rows[0]),
            "case_id": "cancelled",
            "request_id": "cancelled",
            "execution_state": "cancelled",
            "budget_exhausted": True,
        }
    )
    items = build(cases, rows, complete=False)
    assert metric(items, "R01")["value"] == 0.75
    assert metric(items, "R04")["numerator"] == 1
    assert metric(items, "Q01")["value"] is None
    assert metric(items, "Q01")["numerator"] == 2
    assert metric(items, "Q01")["denominator"] == 4
    assert metric(items, "Q01")["excluded"] == 1
    assert all(not m["comparison_eligible"] for m in items)


def test_absent_attempts_have_zero_denominator_not_zero_score():
    cases, rows = examples()
    for row in rows:
        row.update(execution_state="not_executed", request_id=None)
    items = build(cases, rows, complete=False)
    assert metric(items, "R01")["value"] is None
    assert metric(items, "R01")["denominator"] == 0
    assert metric(items, "L03", "min")["value"] is None
    assert metric(items, "L03", "min")["sample_count"] == 0


def test_missing_tokens_never_become_zero_or_target_failure():
    from inferyard.analysis.output_budget import output_budget_observations

    task = {"case_id": "performance-1", "category": "performance", "rules": {"output_target_tokens": 16}}
    rows = [
        {"case_id": "performance-1", "category": "performance", "request_id": "r1", "execution_state": "completed", "raw_finish_reason": "stop", "budget_exhausted": False, "completion_tokens": None, "token_source": "endpoint.usage", "token_scope": "completion_tokens"},
        {"case_id": "performance-1", "category": "performance", "request_id": "r2", "execution_state": "failed", "raw_finish_reason": None, "budget_exhausted": False, "completion_tokens": None, "token_source": None, "token_scope": None},
    ]
    workload = {"workload_id": "w", "protocol": {"kind": "fixed"}, "output_budget_tokens": 32}
    for m in output_budget_observations(RUN, workload, [task], rows, EVIDENCE, complete=True):
        if m["statistic"] in ("actual_output_tokens", "observed_target_reached"):
            assert m["value"] is None and m["status"] == "missing"


def test_cache_unknown_never_becomes_zero_or_verified():
    from inferyard.analysis.cache_observations import observe
    from inferyard.contracts.engine_timing import capture_timings

    for change in ("missing", "ambiguous", "build", "state", "definition", "speculative", "invalid", "bool"):
        records = [capture_timings(dict(cache_n=3, prompt_n=4, predicted_n=2, prompt_ms=0, predicted_ms=1), final=True)]
        build_ok, state = True, "completed"
        if change == "missing":
            records = []
        elif change == "ambiguous":
            records *= 2
        elif change == "build":
            build_ok = False
        elif change == "state":
            state = "failed"
        elif change == "definition":
            records[0]["definition"] = "other"
        elif change == "speculative":
            records[0]["speculative"] = True
        elif change == "invalid":
            records[0]["missing_reason"] = "invalid_engine_timings"
        else:
            records[0]["cache_n"] = True
        result = observe(records, state, build_ok, True)
        assert result["missing_reason"] and result["cached_prompt_tokens"] is None and result["policy_consistent"] is None
