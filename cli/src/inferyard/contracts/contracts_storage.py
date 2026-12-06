"""Semantic invariants for sealing, run containers, and fixed/duration summary accounting."""

import base64
import binascii
import hashlib

from inferyard.contracts.json_digest import check_contracts, digest, require_contract
from inferyard.contracts.validation import ExecutionState, _rate_invariants, validate_document, validate_value
from inferyard.errors import ContractError


def _manifest(data):
    from inferyard.contracts.contracts_experiment import validate_artifact_reference

    for name, rec in data["files"].items():
        require_contract(name != "manifest.json", "manifest.files", "manifest cannot contain itself")
        validate_artifact_reference({"path": name}, "manifest.files")
        require_contract(rec["derived"] == (name in ("summary.json", "report.html", "requests.jsonl")), "manifest.files.derived", "artifact classification is code-owned")
    identity = ("kind", "execution_mode", "origin", "experiment_id", "trial_id")
    require_contract(not any(k in data for k in identity) or all(k in data for k in identity), "manifest", "run identity must be complete when supplied")


def _distribution(data, path):
    count, vals = data["sample_count"], [data[k] for k in ("min", "p50", "max")]
    if count == 0:
        require_contract(all(v is None for v in vals), path, "empty distribution must have null bounds")
    else:
        require_contract(all(v is not None for v in vals) and vals[0] <= vals[1] <= vals[2], path, "invalid distribution bounds")
    if count < 20:
        require_contract(data["p95"] is None and data["p95_reason"] == "insufficient_samples", path, "p95 needs at least twenty observations")
    else:
        require_contract(data["p95"] is not None and data["p95_reason"] is None and vals[1] <= data["p95"] <= vals[2], path, "invalid p95 bounds")
    require_contract(data["p95_exploratory"] == (20 <= count < 100), path, "inconsistent p95 qualification")


def _quality(summary):
    data, counts, complete = summary["quality"], summary["counts"], summary["completeness"] == "complete"
    total_valid = total_excluded = 0
    for cat, g in data["Q01"].items():
        path = f"summary.quality.Q01.{cat}"
        _rate_invariants(g["rate"], f"{path}.rate")
        check_contracts(
            (
                (g["passed"] + g["unscorable"] <= g["valid"], "quality decisions exceed valid requests"),
                (all(g["rate"][k] == g[f] for k, f in (("numerator", "passed"), ("denominator", "valid"), ("excluded", "excluded"))), "quality rate differs from group counts"),
                (complete and not g["unscorable"] or g["rate"]["value"] is None, "incomplete quality must be null"),
                (not (complete and g["unscorable"]), "complete quality cannot retain unscorable requests"),
            ),
            path,
        )
        total_valid += g["valid"]
        total_excluded += g["excluded"]
    unscored = [summary["performance"].get(c, {}) for c in ("performance", "svg")]
    perf_valid = sum(g.get("completed", 0) + g.get("failed", 0) for g in unscored)
    perf_excl = sum(g.get("planned", 0) for g in unscored) - perf_valid
    require_contract(
        total_valid + perf_valid == counts["valid_executed"]
        and total_excluded + perf_excl == counts["planned"] - counts["valid_executed"],
        "summary.quality", "quality and performance counts must preserve ledger",
    )
    for code in ("Q02", "Q03", "Q04", "Q05", "Q06", "Q07"):
        _rate_invariants(data[code], f"summary.quality.{code}")
        require_contract(complete or data[code]["value"] is None, f"summary.quality.{code}", "incomplete quality must be null")
    q08 = data["Q08"]
    labels = [item["label"] for item in q08["classes"]]
    check_contracts(
        (
            ((q08["value"] is None) == (q08["reason"] is not None), "missing classification needs a reason"),
            (sum(i["count"] for i in q08["confusion"]) == q08["sample_count"], "confusion matrix differs from sample count"),
            (len(labels) == len(set(labels)), "duplicate classification label"),
        ),
        "summary.quality.Q08",
    )


def _duration(data):
    counts, win = data["counts"], data["duration"]
    check_contracts((
        (counts["planned"] is None and "request_limit" in counts, "summary.counts", "duration requires a request limit and null planned"),
        (not counts["not_executed"] and counts["executed"] <= counts["request_limit"], "summary.counts", "duration ledger only contains admitted requests"),
        ("Q01" not in data["quality"], "summary.quality", "duration probes are not independent quality cases"),
    ))
    if win["reason"] == "window_not_started":
        require_contract(not counts["executed"] and not data["scope_complete"], "summary.duration", "unstarted window cannot contain execution")
        return
    check_contracts(
        (
            (win["request_limit"] == counts["request_limit"] and win["admitted_requests"] == counts["executed"], "admission count or request limit differs"),
            (win["start_ns"] < win["admission_deadline_ns"] < win["drain_deadline_ns"], "invalid window and drain ordering"),
            (data["quality"]["independent_cases"] == win["independent_cases"], "probe denominator differs"),
            ((win["reason"] == "window_close_missing") == ("closed_ns" not in win), "window closure evidence differs from reason"),
        ),
        "summary.duration",
    )
    if win["window_completed"]:
        check_contracts(
            (
                (win["reason"] == "duration_elapsed" and win["admission_deadline_ns"] <= win["closed_ns"] <= win["drain_deadline_ns"], "complete window requires timely drain"),
                (counts["valid_executed"] == counts["executed"], "complete window must drain all admitted requests"),
            ),
            "summary.duration",
        )
    require_contract(not data["scope_complete"] or (win["window_completed"] and win["probe_coverage_complete"]), "summary.duration", "complete scope requires full window and probe coverage")
    started, cursor, probes = 0, win["start_ns"], None
    for idx, item in enumerate(win["windows"]):
        require_contract(item["index"] == idx and item["start_ns"] == cursor and item["end_ns"] > cursor, "summary.duration.windows", "noncontiguous or misordered windows")
        cursor = item["end_ns"]
        ids = [c["case_id"] for c in item["cases"]]
        require_contract(len(ids) == win["independent_cases"] and len(set(ids)) == len(ids) and (probes is None or probes == ids), "summary.duration.windows", "probe identities changed")
        probes = ids
        for c in item["cases"]:
            started += c["started"]
            st = c["execution_states"]
            require_contract(sum(st.values()) == c["started"] and c["valid_executed"] == st.get("completed", 0) + st.get("failed", 0), "summary.duration.windows", "probe cohort counts differ")
    require_contract(started == counts["executed"] and cursor == win["admission_deadline_ns"], "summary.duration.windows", "window coverage or admission total differs")


def _summary(data):
    from inferyard.contracts.contracts_experiment import _observation

    counts = data["counts"]
    total = sum(counts[s.value] for s in ExecutionState)
    valid = counts["completed"] + counts["failed"]
    rate = data["completion_rate"]
    check_contracts((
        (counts["executed"] == total - counts["not_executed"], "summary.counts.executed", "inconsistent executed count"),
        (counts["valid_executed"] == valid, "summary.counts.valid_executed", "inconsistent valid count"),
        (counts["budget_exhausted_completed"] <= counts["budget_exhausted"] <= valid and counts["budget_exhausted_completed"] <= counts["completed"], "summary.counts", "budget exhaustion differs from valid ledger"),
        (counts["budget_exhausted_other_diagnostic"] <= counts["cancelled"] + counts["invalid"], "summary.counts", "diagnostic exhaustion exceeds abnormal requests"),
    ))
    _rate_invariants(rate, "summary.completion_rate")
    check_contracts((
        (rate["numerator"] == counts["completed"] and rate["denominator"] == valid and rate["excluded"] == total - valid, "summary.completion_rate", "completion rate differs from ledger"),
        (data["completeness"] != "complete" or (data["scope_complete"] and data["evidence_complete"]), "summary.completeness", "complete summary requires complete scope and evidence"),
        (not data["scope_complete"] or (valid == total and data["stop_reason"] == "plan_finished"), "summary.scope_complete", "complete scope requires valid finalized execution"),
    ))
    if data["protocol_kind"] == "duration":
        require_contract("duration" in data and "idle_rss" in data, "summary.duration", "duration evidence and idle sampling required")
        _duration(data)
    else:
        check_contracts((
            (counts["planned"] == total and "request_limit" not in counts and "duration" not in data and "idle_rss" not in data, "summary.counts.planned", "fixed plan must preserve five terminal counts"),
            ("Q01" in data["quality"], "summary.quality", "fixed plan requires objective quality accounting"),
        ))
        _quality(data)
    for cat, g in data["performance"].items():
        require_contract(g["completed"] + g["failed"] <= g["planned"] and g["timeout_count"] <= g["failed"], f"summary.performance.{cat}", "invalid request cohort")
        for code, metric in g["metrics"].items():
            if code == "L05":
                for req in metric:
                    _distribution(req["distribution"], "summary.performance.L05")
            else:
                _distribution(metric, f"summary.performance.{code}")
                require_contract(metric["sample_count"] <= g["completed"] and metric["sample_count"] + metric["excluded"] == g["planned"], f"summary.performance.{code}", "latency denominator differs")
    require_contract(sum(g["planned"] for g in data["performance"].values()) == total, "summary.performance", "performance cohorts differ from ledger")
    for m in data["metric_observations"]:
        _observation(m)
        check_contracts(
            (
                (m["run_id"] == data["run_id"] and m["trial_id"] == data["trial_id"], "metric identity differs from summary"),
                (data["completeness"] == "complete" or not m["comparison_eligible"], "incomplete trial cannot qualify metrics"),
            ),
            "summary.metric_observations",
        )


def _layout(kind, data):
    if kind == "inputs":
        for name, member in data["documents"].items():
            validate_document(name, member["payload"])
            require_contract(member["sha256"] == digest(member["payload"]), "inputs.documents", "member content hash mismatch")
        run, sel = data["documents"]["run"]["payload"], data["documents"]["selection"]["payload"]
        check_contracts((
            (data["run_id"] == run["run_id"] and sel["run_id"] == run["run_id"], "inputs.run_id", "run identity mismatch"),
            (sel["trial_id"] == run["trial_id"], "inputs.documents.selection", "trial identity mismatch"),
            (all(sel[f"{n}_sha256"] == data["documents"][n]["sha256"] for n in ("config", "bundle")), "inputs.documents.selection", "frozen content hash mismatch"),
            ((data["configuration_source"] is None) == (data["configuration_source_missing_reason"] is not None), "inputs.configuration_source", "missing source requires a reason"),
        ))
        if (source := data["configuration_source"]) is not None:
            try:
                raw = base64.b64decode(source["content"], validate=True)
            except (ValueError, binascii.Error) as exc:
                raise ContractError("inputs.configuration_source", "invalid base64") from exc
            require_contract(len(raw) == source["bytes"] and hashlib.sha256(raw).hexdigest() == source["sha256"], "inputs.configuration_source", "source bytes hash mismatch")
    elif kind == "observation_record":
        require_contract(digest(data["payload"]) == data["payload_sha256"], "observation_record.payload_sha256", "content hash mismatch")
        if data["kind"] == "native_clean_receipt":
            require_contract(data["payload"].get("request_id") == data["key"] and data["payload"].get("run_id") == data["run_id"], "observation_record.key", "receipt identity mismatch")
    elif kind == "prepared_request":
        from inferyard.contracts.schemas_events import MESSAGES

        require_contract("messages" in data["body"], "prepared_request.body.messages", "original messages required")
        validate_value(data["body"]["messages"], MESSAGES, "prepared_request.body.messages")
        require_contract(digest(data["body"]) == data["body_sha256"], "prepared_request.body_sha256", "content hash mismatch")


def validate_storage(kind, data):
    if kind == "manifest":
        _manifest(data)
    elif kind == "summary":
        _summary(data)
    else:
        _layout(kind, data)
