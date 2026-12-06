"""Frozen repeat groups & cross-run S03/S04 analysis records."""

import math
from statistics import median

from inferyard import SCHEMA_VERSION
from inferyard.contracts.json_digest import digest
from inferyard.contracts.validation import validate_document
from inferyard.errors import EvidenceError
from inferyard.evidence.storage import sha256_file
from inferyard.provenance import tool_source_hash


def repetition_metrics(plan, runs):
    trial_ids, seen = {t["trial_id"] for t in plan["trials"]}, set()
    for data in runs:
        run = data["run"]
        if run["run_id"] in seen or run["trial_id"] not in trial_ids or run["plan_sha256"] != plan["plan_sha256"]:
            raise EvidenceError("invalid_repetition_run_binding")
        seen.add(run["run_id"])
    groups = []
    for workload in plan["experiment"]["workloads"]:
        if workload["protocol"]["kind"] != "fixed" or workload["repeats"] < 2:
            continue
        trials = [t for t in plan["trials"] if t["workload_id"] == workload["workload_id"]]
        selected, reasons = [], []
        for trial in trials:
            cands = [d for d in runs if d["run"]["trial_id"] == trial["trial_id"] and d["run"]["relation"] != "resume"]
            if len(cands) != 1:
                reasons.append("missing_or_ambiguous_repeat")
                selected.append(None)
                continue
            data = cands[0]
            selected.append(data)
            if data["summary"]["completeness"] != "complete":
                reasons.append("incomplete_repeat")
            if [r["case_id"] for r in data["requests"]] != trial["case_order"]:
                raise EvidenceError("repetition_case_order_mismatch")
        cases = []
        for cid in workload["protocol"]["case_ids"]:
            rows = [next((r for r in d["requests"] if r["case_id"] == cid), None) if d else None for d in selected]
            quality = [r["quality_state"] if r else "missing" for r in rows]
            latency = [
                (r["t_terminal_ns"] - r["t_send_ns"]) / 1e6
                if r and r["execution_state"] == "completed"
                and r.get("t_terminal_ns") is not None and r.get("t_send_ns") is not None
                and r["t_terminal_ns"] >= r["t_send_ns"]
                else None
                for r in rows
            ]
            cases.append({
                "case_id": cid,
                "quality_applicable": next((r["category"] not in ("performance", "svg") for r in rows if r), None),
                "quality_by_repeat": quality,
                "all_repeats_passed": all(q == "pass" for q in quality),
                "latency_ms_by_repeat": latency,
                "paired_latency_difference_ms": [
                    v - latency[0] if v is not None and latency[0] is not None and not reasons else None
                    for v in latency
                ],
            })
        q_cases = [c for c in cases if c["quality_applicable"] is not False]
        q_ready = bool(q_cases) and not reasons and all(all(q in ("pass", "fail") for q in c["quality_by_repeat"]) for c in q_cases)
        num = sum(c["all_repeats_passed"] for c in q_cases)
        medians = [
            median(vals) if (vals := [c["latency_ms_by_repeat"][i] for c in cases]) and all(v is not None for v in vals) else None
            for i in range(len(trials))
        ]
        ordered = sorted(medians) if not reasons and all(v is not None for v in medians) else []
        iqr = (
            ordered[max(0, math.ceil(len(ordered) * 0.75) - 1)]
            - ordered[max(0, math.ceil(len(ordered) * 0.25) - 1)]
            if ordered
            else None
        )
        groups.append({
            "workload_id": workload["workload_id"],
            "expected_repeats": workload["repeats"],
            "run_ids": [d["run"]["run_id"] if d else None for d in selected],
            "cases": cases,
            "S03": {
                "numerator": num if q_ready else None,
                "denominator": len(q_cases),
                "value": num / len(q_cases) if q_ready else None,
                "reason": None if q_ready else "incomplete_or_unscorable_repeat_group",
            },
            "S04": {
                "trial_medians_ms": medians,
                "range_ms": max(ordered) - min(ordered) if ordered else None,
                "iqr_ms": iqr,
                "reason": None if ordered else "incomplete_or_unmatched_completed_cases",
                "quantile_definition": "nearest_rank",
                "comparison_eligible": False,
            },
            "limitations": sorted(set(reasons + [
                "repeats_are_not_independent_cases",
                "observed_variation_not_population_confidence",
                "environment_comparison_gate_pending",
            ])),
        })
    return groups


def make_analysis(group, runs, versions, evidence, *, producer=None):
    by_id = {d["run"]["run_id"]: d for d in runs}
    ids = [rid for rid in group["run_ids"] if rid is not None]
    if not ids:
        return None
    selected = [by_id[rid] for rid in ids]
    scoring_versions = {d["run"].get("definition_versions", versions)["scoring"] for d in selected}
    scorers = {d["selection"]["scorer_sha256"] for d in selected}
    policies = {digest(d["bundle"]["answer_policy"]) for d in selected}
    if len(scoring_versions) != 1 or len(policies) != 1:
        raise EvidenceError("repeat_scoring_definition_mismatch")
    if len(scorers) == 1:
        scorer_digest = next(iter(scorers))
    else:
        from inferyard.analysis.scoring import ScoringContext

        scorer_digest = ScoringContext().identity(next(iter(scoring_versions)))
    sources = []
    for d in selected:
        mp = d["path"] / "manifest.json"
        if not d.get("manifest_sealed") or not mp.is_file():
            raise EvidenceError("original_evidence_unsealed")
        sources.append({"run_id": d["run"]["run_id"], "manifest_sha256": sha256_file(mp)})
    aid = "repeat-" + digest({"group": group, "sources": sources, "tool": producer or tool_source_hash()})[:32]
    metrics = []

    def add(code, stat, val, *, unit, count, reason=None, numerator=None, denominator=None, source="frozen_repeat_ledger", excluded=0):
        item = {
            "schema_version": SCHEMA_VERSION,
            "metric_id": code,
            "definition_version": "phase2.v1",
            "analysis_id": aid,
            "source_run_ids": ids,
            "run_id": None,
            "trial_id": None,
            "request_id": None,
            "group": {"workload_id": group["workload_id"], "category": None, "error_category": None},
            "statistic": stat,
            "value": val,
            "unit": unit,
            "layer": "experiment",
            "source": source,
            "status": "missing" if val is None else "derived",
            "missing_reason": (reason or "incomplete_repeat_evidence") if val is None else None,
            "sample_count": count,
            "numerator": numerator,
            "denominator": denominator,
            "excluded": excluded,
            "sampled_start_ns": None,
            "sampled_end_ns": None,
            "coverage_ratio": None,
            "comparison_eligible": False,
            "limitations": [*group["limitations"], "cross_run_no_shared_monotonic_interval"],
            "evidence_refs": evidence,
        }
        validate_document("metric_observation", item)
        metrics.append(item)

    q, perf = group["S03"], group["S04"]
    add(
        "S03", "all_planned_repeats_pass_rate", q["value"], unit="ratio",
        count=q["denominator"] if q["value"] is not None else 0,
        numerator=q["numerator"], denominator=q["denominator"] if q["numerator"] is not None else None,
        reason=q["reason"],
    )
    observed = sum(v is not None for v in perf["trial_medians_ms"])
    for stat, key in (("trial_median_range", "range_ms"), ("trial_median_iqr", "iqr_ms")):
        add("S04", stat, perf[key], unit="ms", count=observed, reason=perf["reason"], excluded=group["expected_repeats"] - observed)
    for i, val in enumerate(perf["trial_medians_ms"]):
        add("S04", "trial_median", val, unit="ms", count=len(group["cases"]) if val is not None else 0, source=f"frozen_repeat_ledger:repeat={i}", reason=perf["reason"])
    for case in group["cases"]:
        for i, val in enumerate(case["paired_latency_difference_ms"]):
            add(
                "S04", "paired_case_latency_difference", val, unit="ms",
                count=(1 if i == 0 else 2) if val is not None else 0,
                source=f"frozen_repeat_ledger:case={case['case_id']}:repeat={i}", reason=perf["reason"],
            )
    result = {
        "schema_version": SCHEMA_VERSION,
        "analysis_id": aid,
        "source_runs": sources,
        "parent_analysis_id": None,
        "reason": "frozen_repetition_summary",
        "definition_versions": versions,
        "scorer_id": versions["scoring"],
        "scorer_sha256": scorer_digest,
        "answer_policy_sha256": next(iter(policies)),
        "metrics": metrics,
        "limitations": group["limitations"],
    }
    validate_document("analysis", result)
    return result
