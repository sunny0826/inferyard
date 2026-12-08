"""Content regression checks for the packaged zh-core bundle."""

import json

import pytest

from inferyard.analysis.quality import summarize_quality
from inferyard.analysis.scoring import score_case
from inferyard.bundles.registry import bundle_bytes

CORE_BUNDLE = json.loads(bundle_bytes("zh-core").decode("utf-8"))
CORE_POLICY = CORE_BUNDLE["answer_policy"]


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


@pytest.mark.parametrize(
    "case_id,answer",
    [
        (
            "instruction-13",
            "边缘节点把热点数据缓存在本地，加快终端访问速度，减轻回源压力。\n"
            "多点同时写入时由中心节点串行合并冲突，保证各副本一致性。\n"
            "网络异常期间写入进入待发队列，连通后按序送达上游。",
        ),
        (
            "instruction-18",
            "项目=云杉风控路由网关压测\n版本=v3.2.0\n状态=全部核心指标通过验收\n耗时=42ms\n"
            "结论=千并发规模下内存水位持续平稳，各核心接口平均延迟低于五十毫秒，评估结论为满足本周生产灰度上线要求。",
        ),
        (
            "instruction-18",
            "项目=云杉风控路由网关压测\n版本=v3.2.0\n状态=全部核心指标通过验收\n耗时=42ms\n"
            "结论=压测期间各接口响应时延低于五十毫秒，内存占用保持平稳，千并发规模下运行稳定，满足上线要求。",
        ),
    ],
)
def test_content_rules_accept_wording_the_prompt_allows(case_id, answer):
    task = _core_case(case_id)
    assert score_case(task, answer, CORE_POLICY)["quality_state"] == "pass"


def test_instruction_13_keeps_each_topic_on_its_own_line():
    task = _core_case("instruction-13")
    first, second, third = task["reference_answer"].split("\n")
    for swapped in ("\n".join([second, first, third]), "\n".join([first, third, second])):
        assert score_case(task, swapped, CORE_POLICY)["quality_state"] == "fail"
