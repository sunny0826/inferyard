"""Independent known-answer and denominator checks for quality scoring."""

import json
from pathlib import Path

import pytest

from inferyard.analysis.quality import summarize_quality
from inferyard.analysis.scoring import score_case
from inferyard.bundles.registry import bundle_bytes

BUNDLE = json.loads(bundle_bytes("zh-smoke").decode("utf-8"))
POLICY = BUNDLE["answer_policy"]
CORE_BUNDLE = json.loads(bundle_bytes("zh-core").decode("utf-8"))
CORE_POLICY = CORE_BUNDLE["answer_policy"]


def case(category, rules, case_id="new-01"):
    return dict(case_id=case_id, category=category, prompt="测试", reference_answer="", rules=rules)


def scored(task, answer, state="completed", *, finish_reason=None):
    return dict(
        case_id=task["case_id"],
        execution_state=state,
        score=score_case(task, answer, POLICY, finish_reason=finish_reason),
    )


@pytest.mark.parametrize(
    "answer,passed",
    [
        ("10米", True),
        ("10.1 米", True),
        ("9.9米", True),
        ("10.10001米", False),
        ("10", False),
        ("答案是10米", False),
        ("NaN米", False),
        ("true米", False),
        ("1e999999999米", False),
        ("1e-999999999米", False),
    ],
)
def test_numeric_tolerance_and_hostile_exponents(answer, passed):
    task = case("math", dict(expected=10, absolute_tolerance=0.1, relative_tolerance=0, unit="米"))
    assert (score_case(task, answer, POLICY)["quality_state"] == "pass") == passed


def structured(case_id="struct-01"):
    return case(
        "structured",
        dict(
            json_schema={
                "type": "object",
                "required": ["data"],
                "additionalProperties": False,
                "properties": {"data": {"type": "array", "minItems": 3, "maxItems": 3}},
            },
            expected={"data": [True, 2, None]},
            fields=["/data/0", "/data/1", "/data/2"],
            array_matching="ordered",
        ),
        case_id,
    )


def test_parse_failure_and_partial_correct_fields_keep_denominators():
    a, b = structured("a"), structured("b")
    metrics = summarize_quality(
        [a, b], [scored(a, '{"data":[false,2,null]}'), scored(b, "not JSON")], complete=True
    )
    assert metrics["Q03"]["value"] == 0.5
    assert metrics["Q04"]["value"] == 0.5
    assert metrics["Q05"]["numerator"] == 2
    assert metrics["Q05"]["denominator"] == 6
    assert metrics["Q01"]["structured"]["rate"]["value"] == 0


def test_failed_partial_answer_never_passes_quality():
    task = structured()
    metrics = summarize_quality(
        [task], [scored(task, '{"data":[true,2,null]}', "failed")], complete=True
    )
    assert metrics["Q05"]["numerator"] == 0
    assert metrics["Q05"]["denominator"] == 3
    assert metrics["Q03"]["value"] == 0


def test_classification_macro_f1_includes_invalid_and_failed_answers():
    tasks = [
        case("classification", dict(labels=["A", "B"], expected=label), str(i))
        for i, label in enumerate(["A", "A", "B", "B"])
    ]
    requests = [
        scored(t, answer, state)
        for t, answer, state in zip(
            tasks, ["A", "invalid", "B", "B"], ["completed"] * 3 + ["failed"], strict=True
        )
    ]
    metrics = summarize_quality(tasks, requests, complete=True)
    assert metrics["Q08"]["value"] == pytest.approx(2 / 3)
    assert metrics["Q08"]["sample_count"] == 4
    assert metrics["Q01"]["classification"]["rate"]["value"] == 0.5


def test_zh_smoke_all_reference_answers_pass_and_blank_answers_fail():
    cases = BUNDLE["cases"]
    assert len(cases) == 24
    passed = [scored(task, task["reference_answer"]) for task in cases]
    metrics_pass = summarize_quality(cases, passed, complete=True)
    for cat in ("instruction", "extraction", "qa", "math", "classification", "structured"):
        assert metrics_pass["Q01"][cat]["rate"]["value"] == 1.0
    for code in ("Q02", "Q03", "Q04", "Q05", "Q06", "Q07"):
        assert metrics_pass[code]["value"] == 1.0
    assert metrics_pass["Q08"]["value"] == 1.0
    failed = [scored(task, "") for task in cases]
    assert all(row["score"]["quality_state"] == "fail" for row in failed)
    truncated = [scored(task, task["reference_answer"], finish_reason="length") for task in cases]
    assert all(
        row["score"]["quality_state"] == "fail" and row["score"]["explanation"] == "output_truncated"
        for row in truncated
    )


def test_zh_core_all_120_reference_answers_pass_and_blank_answers_fail():
    core = json.loads(bundle_bytes("zh-core").decode("utf-8"))
    cases = core["cases"]
    policy = core["answer_policy"]
    assert core["bundle_id"] == "zh-core-v3"
    assert len(cases) == 120
    passed = [
        dict(case_id=task["case_id"], execution_state="completed", score=score_case(task, task["reference_answer"], policy))
        for task in cases
    ]
    metrics_pass = summarize_quality(cases, passed, complete=True)
    for cat in ("instruction", "extraction", "qa", "math", "classification", "structured"):
        assert metrics_pass["Q01"][cat]["valid"] == 20
        assert metrics_pass["Q01"][cat]["rate"]["value"] == 1.0
    for code in ("Q02", "Q03", "Q04", "Q05", "Q06", "Q07"):
        assert metrics_pass[code]["value"] == 1.0
    assert metrics_pass["Q08"]["value"] == 1.0
    assert all(
        score_case(task, "", policy)["quality_state"] == "fail"
        and score_case(task, task["reference_answer"], policy, finish_reason="length")["quality_state"] == "fail"
        for task in cases
    )


def test_instruction_extended_rules_and_truncation_guard():
    task = case(
        "instruction",
        dict(
            literal_contains=["缓存"],
            literal_forbidden=["绝对"],
            nonempty_line_count=2,
            min_chars=18,
            max_chars=60,
            regex_matches=[r"(?:[^\u4e00-\u9fff]*[\u4e00-\u9fff]){10,}"],
            regex_forbidden=[r"[0-9]"],
            line_prefixes=["优点：", "不足："],
            line_suffixes=["。", "。"],
        ),
        "inst-ext",
    )
    good = "优点：本地缓存可显著降低访问延迟。\n不足：节点扩容后同步开销增大。"
    ok = score_case(task, good, POLICY, finish_reason="stop")
    assert ok["quality_state"] == "pass"
    assert summarize_quality([task], [dict(case_id="inst-ext", execution_state="completed", score=ok)], complete=True)["Q02"]["value"] == 1.0
    assert score_case(task, "优点：缓存。\n不足：无。", POLICY)["quality_state"] == "fail"
    assert score_case(task, good.replace("延迟", "延迟10毫秒"), POLICY)["quality_state"] == "fail"
    trunc = score_case(task, good, POLICY, finish_reason="length")
    assert trunc["quality_state"] == "fail" and trunc["explanation"] == "output_truncated"
    assert summarize_quality([task], [dict(case_id="inst-ext", execution_state="completed", score=trunc)], complete=True)["Q01"]["instruction"]["rate"]["value"] == 0.0


@pytest.mark.parametrize(
    "answers,candidate,passed",
    [
        (["二层", "2层"], "二层。", True),
        (["二层", "2层"], "“二层。”", True),
        (["二层", "2层"], "**二层**", True),
        (["二层", "2层"], "`二层`", True),
        (["二层", "2层"], "**二层**\n理由如下", False),
        (["5月12日"], "5 月 12 日。", True),
        (["任务C"], "任务 C", True),
        (["New York"], "New York.", True),
        (["New York"], "NewYork", False),
        (["二层"], "三层", False),
    ],
)
def test_qa_zh_strict_normalization(answers, candidate, passed):
    task = case("qa", dict(answers=answers, normalization="zh_strict"))
    assert (score_case(task, candidate, POLICY)["quality_state"] == "pass") == passed


@pytest.mark.parametrize(
    "candidate,passed",
    [
        ("1200元", True),
        ("**1200元**", True),
        ("**1,200 元**。", True),
        ("`1200元`", True),
        ("1,200元", True),
        ("1,200 元。", True),
        ("1200人民币", True),
        ("计算结果：**1200元**", False),
        ("1,20元", False),
        ("1200", False),
    ],
)
def test_math_thousands_separator_and_unit_aliases(candidate, passed):
    task = case("math", dict(expected=1200, absolute_tolerance=0, relative_tolerance=0, unit="元", unit_aliases=["人民币"]))
    assert (score_case(task, candidate, POLICY)["quality_state"] == "pass") == passed


def test_classification_multi_label_sets_and_punctuation():
    tasks = [
        case("classification", dict(labels=["物流履约", "系统故障"], expected="物流履约"), "c1"),
        case("classification", dict(labels=["物流履约", "系统故障"], expected="系统故障"), "c2"),
        case("classification", dict(labels=["并发竞态", "内存泄漏"], expected="并发竞态"), "c3"),
        case("classification", dict(labels=["并发竞态", "内存泄漏"], expected="内存泄漏"), "c4"),
    ]
    rows = [
        scored(tasks[0], "**物流履约**"),
        scored(tasks[1], "“系统故障”"),
        scored(tasks[2], "`并发竞态`。"),
        scored(tasks[3], "物流履约"),
    ]
    assert scored(tasks[0], "**物流履约**\n因为发货延迟")["score"]["quality_state"] == "fail"
    assert rows[3]["score"]["predicted_label"] is None
    assert rows[3]["score"]["quality_state"] == "fail"
    metrics = summarize_quality(tasks, rows, complete=True)
    assert len(metrics["Q08"]["classes"]) == 4
    assert metrics["Q08"]["value"] == pytest.approx(0.75)
    assert metrics["Q01"]["classification"]["rate"]["value"] == 0.75


def test_structured_unordered_array_matching():
    schema = {
        "type": "object",
        "required": ["items"],
        "additionalProperties": False,
        "properties": {
            "items": {
                "type": "array",
                "items": {
                    "type": "object",
                    "required": ["id", "flag"],
                    "additionalProperties": False,
                    "properties": {"id": {"type": "integer"}, "flag": {"type": "boolean"}},
                },
            }
        },
    }
    expected = {"items": [{"id": 1, "flag": True}, {"id": 2, "flag": False}]}
    unordered_task = case("structured", dict(json_schema=schema, expected=expected, fields=["/items"], array_matching="unordered"), "s-unord")
    ordered_task = case("structured", dict(json_schema=schema, expected=expected, fields=["/items"], array_matching="ordered"), "s-ord")
    reordered = '{"items":[{"id":2,"flag":false},{"id":1,"flag":true}]}'
    from inferyard.analysis.scoring import typed_equal

    assert score_case(unordered_task, reordered, POLICY)["quality_state"] == "pass"
    assert score_case(ordered_task, reordered, POLICY)["quality_state"] == "fail"
    assert score_case(unordered_task, '{"items":[{"id":1,"flag":1},{"id":2,"flag":false}]}', POLICY)["quality_state"] == "fail"
    assert not typed_equal([10**30 + 1, 2], [2, 10**30 + 2], unordered_arrays=True)
    assert typed_equal([10**30 + 1, 2], [2, 10**30 + 1], unordered_arrays=True)


def test_rescoring_changes_only_scores_and_keeps_failed_attempts():
    from copy import deepcopy

    from inferyard.reporting.rescore import rescore_rows

    task = BUNDLE["cases"][0]
    base = {
        "case_id": task["case_id"], "category": task["category"], "request_id": "request-1",
        "execution_state": "completed", "content": task["reference_answer"], "score": None,
    }
    source = [base, *({**base, "request_id": st, "execution_state": st} for st in ("failed", "invalid", "cancelled", "not_executed"))]
    before = deepcopy(source)
    updated, changes = rescore_rows([task], source, POLICY)
    assert source == before and updated[0]["score"]["quality_state"] == "pass"
    assert all(row["score"] is None for row in updated[1:])
    assert [r["execution_state"] for r in updated] == [r["execution_state"] for r in before]
    assert len(changes) == len(source)


def test_rescore_phase2_v2_preserves_truncation_failure_and_q02_denominator():
    from inferyard.analysis.quality import summarize_quality
    from inferyard.analysis.scoring import resolve
    from inferyard.reporting.rescore import rescore_rows

    first_v2, second_v2 = resolve("phase2.v2")[0], resolve("phase2.v2")[0]
    assert first_v2 is second_v2
    task = CORE_BUNDLE["cases"][0]
    online_score = score_case(task, task["reference_answer"], CORE_POLICY, finish_reason="length")
    assert online_score["quality_state"] == "fail"
    assert online_score["explanation"] == "output_truncated"

    req = {
        "case_id": task["case_id"], "category": task["category"], "request_id": "req-trunc-1",
        "execution_state": "completed", "content": task["reference_answer"],
        "raw_finish_reason": "length", "score": online_score,
    }
    online_summary = summarize_quality([task], [req], complete=True)
    for ver in ("phase2.v1", "phase2.v2"):
        updated, _ = rescore_rows([task], [req], CORE_POLICY, version=ver)
        assert updated[0]["score"]["quality_state"] == "fail"
        assert updated[0]["score"]["explanation"] == "output_truncated"
        rescore_summary = summarize_quality([task], updated, complete=True)
        assert rescore_summary["Q02"]["denominator"] == online_summary["Q02"]["denominator"]


def test_markdown_wrapper_strips_single_layer_only_and_preserves_fullwidth_labels():
    qa_task = case("qa", dict(answers=["三层"], normalization="zh_strict"), "qa-md-nested")
    math_task = case("math", dict(expected=260, absolute_tolerance=0, relative_tolerance=0, unit="箱"), "math-md-nested")
    cls_task = case("classification", dict(labels=["技术故障", "账号权限"], expected="技术故障"), "cls-md-nested")
    assert score_case(qa_task, "**`三层`**", POLICY)["quality_state"] == "fail"
    assert score_case(math_task, "**`260箱`**", POLICY)["quality_state"] == "fail"
    assert score_case(cls_task, "**`技术故障`**", POLICY)["quality_state"] == "fail"

    fw_cls = case("classification", dict(labels=["Ａ类", "Ｂ类"], expected="Ａ类"), "cls-fullwidth")
    assert score_case(fw_cls, "Ａ类", POLICY)["quality_state"] == "pass"
    assert score_case(fw_cls, "**Ａ类**", POLICY)["quality_state"] == "pass"


def test_zh_core_instruction_line_binding_and_exact_rounded_math():
    by_id = {c["case_id"]: c for c in CORE_BUNDLE["cases"]}
    assert score_case(by_id["instruction-01"], "青岚班车07:30准点发车，请候车。", CORE_POLICY)["quality_state"] == "pass"
    moved_line1 = (
        "尊敬的锦川仪器团队：我方已于2026-11-18签署正式验收单。\n"
        "经工程部连续四十八小时烤机复测，各项温漂与噪声指标均符合协议要求。\n"
        "感谢贵司近期高效配合，此致敬礼"
    )
    assert score_case(by_id["instruction-11"], moved_line1, CORE_POLICY)["quality_state"] == "fail"
    ref_lines = by_id["instruction-11"]["reference_answer"].split("\n")
    with_fullwidth_blank = f"{ref_lines[0]}\n\u3000\n{ref_lines[1]}\n{ref_lines[2]}"
    assert score_case(by_id["instruction-11"], with_fullwidth_blank, CORE_POLICY)["quality_state"] == "pass"
    assert score_case(by_id["math-10"], "18.18%", CORE_POLICY)["quality_state"] == "pass"
    assert score_case(by_id["math-10"], "18.17%", CORE_POLICY)["quality_state"] == "fail"
    assert score_case(by_id["math-10"], "18.19%", CORE_POLICY)["quality_state"] == "fail"
    assert score_case(by_id["math-13"], "57.38%", CORE_POLICY)["quality_state"] == "pass"
    assert score_case(by_id["math-13"], "57.37%", CORE_POLICY)["quality_state"] == "fail"
    assert score_case(by_id["math-13"], "57.39%", CORE_POLICY)["quality_state"] == "fail"


def _core_case(case_id):
    return next(c for c in CORE_BUNDLE["cases"] if c["case_id"] == case_id)


@pytest.mark.parametrize("case_id", ["instruction-17", "instruction-18", "instruction-20"])
def test_indented_reference_passes_only_under_declared_line_policy(case_id):
    task = _core_case(case_id)
    indented = "\n".join(f"  {line}" for line in task["reference_answer"].split("\n"))
    states = {
        version: score_case(task, indented, CORE_POLICY, version=version)["quality_state"]
        for version in ("phase2.v3", "phase2.v2", "phase2.v1")
    }
    assert states == {"phase2.v3": "pass", "phase2.v2": "fail", "phase2.v1": "fail"}


@pytest.mark.parametrize(
    "case_id,filler",
    [
        (
            "instruction-13",
            "边缘节点本地存储高频访问数据，一致性靠版本号校验保障。\n第二行随便写一点内容凑够长度。\n第三行也随便写一点内容。",
        ),
        (
            "instruction-18",
            "项目=云杉风控路由网关压测\n版本=v3.2.0\n状态=全部核心指标通过验收\n耗时=42ms\n结论=" + "好" * 42,
        ),
    ],
)
def test_filler_answers_no_longer_pass_content_constrained_cases(case_id, filler):
    task = _core_case(case_id)
    assert score_case(task, task["reference_answer"], CORE_POLICY)["quality_state"] == "pass"
    assert score_case(task, filler, CORE_POLICY)["quality_state"] == "fail"
