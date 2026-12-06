"""Pure semantic validation; physical evidence verification belongs to the reader."""

import math
from collections import Counter
from statistics import median

from inferyard.contracts.context_speed_profile import CASES, PROFILE
from inferyard.contracts.engine_timing import capture_timings, engine_rates
from inferyard.contracts.json_digest import check_contracts, require_contract

_RESPONSE_KEYS = frozenset(
    "command status completeness run_id evidence_dir limitations details".split()
)


def require(condition, reason):
    require_contract(condition, "context_speed_result", reason)


def _value(val):
    require((val["value"] is None) == (val["missing_reason"] is not None), "value_missing_reason_mismatch")
    require(val["value"] is None or bool(val["evidence_refs"]), "value_evidence_missing")


def _refs(val):
    if isinstance(val, dict):
        if "path" in val and "sha256" in val:
            yield val
        else:
            for child in val.values():
                yield from _refs(child)
    elif isinstance(val, list):
        for child in val:
            yield from _refs(child)


def _contained(path):
    return (
        bool(path) and not path.startswith("/") and "\\" not in path and ":" not in path
        and all(p and not p.startswith(".") for p in path.split("/"))
    )


def _unique(values, reason):
    require(len(values) == len(set(values)), reason)


def sample_reasons(sample, selected_context):
    """Return deterministic protocol defects, independently of declared validity."""
    run, proof, cols = sample["run"], sample["proof"], sample["columns"]
    actual = cols["prompt_length"]["value"]
    reasons = [
        reason
        for bad, reason in (
            (sample["execution_state"] != "completed", "request_not_completed"),
            (run is None or run["integrity"] != "sealed", "sealed_run_required"),
            (sample["request_id"] is None, "request_missing"),
            (not proof["identity"], "identity_evidence_missing"),
            (proof["token_budget"] is None, "token_budget_evidence_missing"),
            (proof["request"] is None, "request_evidence_missing"),
            (not proof["fixed_output"], "fixed_output_evidence_missing"),
            (cols["context"]["value"] != selected_context, "context_unverified"),
            (actual is None, "actual_input_unknown"),
            (actual is not None and actual + 256 > selected_context, "context_budget_exceeded"),
        )
        if bad
    ]
    timing = proof["final_timing"]
    if timing is None:
        reasons.append("final_timing_missing")
    else:
        rec = timing["record"]
        reasons.extend(
            reason
            for bad, reason in (
                (not rec["final"] or rec["speculative"] or rec["missing_reason"], "final_timing_unqualified"),
                (rec["cache_n"] != 0, "cold_cache_unproven"),
                (
                    actual is None or rec["prompt_n"] is None or rec["cache_n"] is None
                    or rec["prompt_n"] + rec["cache_n"] != actual,
                    "input_token_mismatch",
                ),
                (rec["predicted_n"] != 256, "fixed_output_not_reached"),
            )
            if bad
        )
    if any(cols[k]["value"] is None for k in ("time", "prefill", "decode")):
        reasons.append("metric_missing")
    return reasons


def aggregate_reasons(samples):
    """Summary eligibility; null cohorts never compare equal."""
    reasons = ["five_valid_samples_required"] if not all(s["measurement"]["valid"] for s in samples) else []
    cohorts = [s["measurement"]["cohort_sha256"] for s in samples]
    if any(c is None for c in cohorts):
        reasons.append("cohort_unknown")
    elif len(set(cohorts)) != 1:
        reasons.append("cohort_mismatch")
    for key in ("context", "prompt_length"):
        vals = [s["columns"][key]["value"] for s in samples]
        if any(v is None for v in vals) or len(set(vals)) != 1:
            reasons.append(f"aggregate_{key}_mismatch")
    return reasons


def _sample(sample, context):
    for val in [sample["stop_reason"], *sample["columns"].values()]:
        _value(val)
    require(sample["case_id"] == CASES[context], "case_context_mismatch")
    run, proof, req = sample["run"], sample["proof"], sample["request_id"]
    if run is None:
        check_contracts(
            (
                (sample["execution_state"] == "not_executed" and req is None, "run_missing_for_execution"),
                (not list(_refs(proof)), "proof_without_run"),
                (sample["measurement"]["cohort_sha256"] is None, "cohort_without_run"),
                (all(v["value"] is None for v in sample["columns"].values()), "observations_without_run"),
            ),
            "context_speed_result",
        )
    else:
        require(_contained(run["path"]), "run_path_invalid")
        require(run["integrity"] != "sealed" or run["manifest_sha256"] is not None, "manifest_integrity_mismatch")
        for ref in [run["inputs"], *list(_refs(proof)), *list(_refs(sample["columns"]))]:
            require(ref["path"].startswith(run["path"] + "/"), "run_reference_mismatch")
            member = ref.get("member", {})
            if member.get("kind") == "request":
                require(member["request_id"] == req, "request_reference_mismatch")
        if proof["request"] is not None:
            member = proof["request"].get("member", {})
            require(member.get("kind") == "request" and member.get("request_id") == req, "request_reference_mismatch")
    timing = proof["final_timing"]
    if timing is not None:
        rec = timing["record"]
        norm = {**capture_timings(rec, final=rec["final"]), "speculative": rec["speculative"]}
        require(rec == norm, "timing_record_inconsistent")
        rates = engine_rates({"engine_timings": [rec], "engine_build_verified": True, "execution_state": sample["execution_state"]})
        for col, code in (("prefill", "L06"), ("decode", "L07")):
            val = sample["columns"][col]["value"]
            if val is not None:
                require(rates[code]["value"] is not None and math.isclose(val, rates[code]["value"], rel_tol=1e-12), "timing_value_mismatch")
        val = sample["columns"]["time"]["value"]
        if val is not None:
            require(
                rec["final"] and not rec["speculative"] and rec["prompt_ms"] is not None
                and rec["prompt_ms"] > 0 and math.isclose(val, rec["prompt_ms"] / 1000, rel_tol=1e-12),
                "timing_value_mismatch",
            )
    else:
        require(all(sample["columns"][k]["value"] is None for k in ("time", "prefill", "decode")), "timing_evidence_missing")
    defects, validity = sample_reasons(sample, context), sample["measurement"]
    _unique(validity["reasons"], "duplicate_measurement_reason")
    check_contracts(
        (
            (validity["valid"] == (not validity["reasons"]), "sample_validity_mismatch"),
            (set(defects).issubset(validity["reasons"]), "sample_defect_unreported"),
            (not validity["valid"] or not defects, "invalid_measurement_claim"),
        ),
        "context_speed_result",
    )


def validate_result(data):
    """Semantic hook after context_speed_result structural validation."""
    if data["read_state"] == "error":
        return
    for ref in _refs(data):
        require(_contained(ref["path"]), "evidence_path_invalid")
    _value(data["execution"]["stop_reason"])
    samples = data["samples"]
    require([s["repeat_index"] for s in samples] == list(range(5)), "repeat_order_mismatch")
    for key in ("trial_id", "request_id"):
        _unique([s[key] for s in samples if s[key] is not None], f"duplicate_{key}")
    for key in ("run_id", "path"):
        _unique([s["run"][key] for s in samples if s["run"] is not None], f"duplicate_run_{key}")
    for sample in samples:
        _sample(sample, data["metadata"]["selected_context_tokens"])
    counts = Counter(s["execution_state"] for s in samples)
    require(all(counts[k] == v for k, v in data["execution"]["counts"].items() if k != "planned"), "execution_count_mismatch")
    if all(s["run"] is None for s in samples):
        stop = data["execution"]["stop_reason"]
        require(stop["value"] is None and stop["missing_reason"] == "unknown", "zero_run_stop_unknown")
    meas = data["measurement"]
    require(meas["valid_count"] == sum(s["measurement"]["valid"] for s in samples), "valid_count_mismatch")
    reasons = aggregate_reasons(samples)
    _unique(meas["reasons"], "duplicate_measurement_reason")
    complete = not meas["reasons"]
    check_contracts(
        (
            (set(reasons).issubset(meas["reasons"]), "aggregate_defect_unreported"),
            ((meas["status"] == "complete") == complete, "measurement_status_mismatch"),
            ((data["summary"] is not None) == complete, "summary_eligibility_mismatch"),
        ),
        "context_speed_result",
    )
    if complete:
        summary = data["summary"]
        require(summary["trial_ids"] == [s["trial_id"] for s in samples], "summary_trials_mismatch")
        for key in ("context", "prompt_length"):
            _value(summary["columns"][key])
            require(summary["columns"][key]["value"] == samples[0]["columns"][key]["value"], "summary_input_mismatch")
        for key in ("time", "prefill", "decode"):
            vals = [s["columns"][key]["value"] for s in samples]
            require(summary["columns"][key] == {"median": median(vals), "min": min(vals), "max": max(vals)}, "summary_statistics_mismatch")


def validate_result_bindings(data, plan, runs):
    """Bind a readable projection to already verified plan and run documents."""
    from inferyard.contracts.validation import validate_document

    validate_document("context_speed_result", data)
    require(data["read_state"] == "readable", "readable_result_required")
    validate_document("plan", plan)
    src, workload = data["source"], plan["experiment"]["workloads"][0]
    check_contracts(
        (
            (plan["experiment"].get("profile") == PROFILE, "profile_mismatch"),
            (src["plan_sha256"] == plan["plan_sha256"] and src["experiment_id"] == plan["experiment"]["experiment_id"], "source_plan_mismatch"),
            (src["workload_id"] == workload["workload_id"], "source_workload_mismatch"),
            (len(plan["trials"]) == 5, "source_trials_mismatch"),
        ),
        "context_speed_result",
    )
    for sample, trial in zip(data["samples"], plan["trials"], strict=True):
        require(
            sample["trial_id"] == trial["trial_id"]
            and sample["repeat_index"] == trial["repeat_index"]
            and [sample["case_id"]] == trial["case_order"],
            "source_trial_mismatch",
        )
        if sample["run"] is not None:
            run = runs.get(sample["run"]["run_id"])
            require(run is not None, "source_run_missing")
            validate_document("run", run)
            require(
                run["run_id"] == sample["run"]["run_id"]
                and run["trial_id"] == sample["trial_id"]
                and run["plan_sha256"] == src["plan_sha256"]
                and run["experiment_id"] == src["experiment_id"]
                and run["origin"] == "measured" and run["kind"] == "run"
                and run["definition_versions"] == plan["experiment"]["definition_versions"],
                "source_run_mismatch",
            )


def validate_response(response, exit_code):
    """Validate the shared CommandResult envelope and its exit-code relationship."""
    from inferyard.contracts.validation import validate_document

    check_contracts(
        (
            (set(response) == _RESPONSE_KEYS, "response_fields_mismatch"),
            (response["command"] == "speed-results" and response["run_id"] is None, "response_identity_mismatch"),
            (type(response["limitations"]) is list and all(type(v) is str for v in response["limitations"]), "response_limitations_invalid"),
            (type(exit_code) is int, "exit_code_invalid"),
        ),
        "context_speed_result",
    )
    data = response["details"]
    validate_document("context_speed_result", data)
    if data["read_state"] == "error":
        require(exit_code in (2, 4) and response["status"] == "error" and response["completeness"] == "incomplete", "error_response_mismatch")
        require(response["evidence_dir"] is None or type(response["evidence_dir"]) is str, "response_path_invalid")
        return
    require(type(response["evidence_dir"]) is str and bool(response["evidence_dir"]), "response_path_invalid")
    if exit_code == 0:
        require(response["status"] == "finished" and response["completeness"] == "complete", "complete_response_mismatch")
        require(
            all(
                s["execution_state"] in ("completed", "failed")
                and s["run"] is not None and s["run"]["integrity"] == "sealed"
                for s in data["samples"]
            )
            and data["execution"]["stop_reason"]["value"] == "plan_finished",
            "execution_incomplete",
        )
    else:
        require(exit_code == 3 and response["status"] == "partial" and response["completeness"] == "incomplete", "partial_response_mismatch")
