"""ABBA overhead qualification for first-event latency, engine rates, block gaps, and environments."""

from statistics import median
from types import SimpleNamespace

from inferyard.analysis.environment import fields as identity_fields
from inferyard.analysis.performance import distribution
from inferyard.contracts.engine_timing import DEFINITION, engine_rates
from inferyard.contracts.json_digest import digest, is_finite
from inferyard.errors import EvidenceError
from inferyard.evidence.trial_evidence import observation_sealed, TrialEvidence

FIRST_EVENT_FIELDS = {"L01": "t_first_content_ns", "L02": "t_first_answer_ns"}
CODES = ("L06", "L07")
CONTRACT = "engine_rate_abba.v1"
BLOCK_DEFINITION = "block_gap_abba.v1"
BLOCK_STATISTICS = ("min", "p50", "p95", "max")
ENV_LIMITATIONS = [
    "endpoint_agreement_does_not_prove_request_window_stationarity",
    "resource_off_arms_without_observations_remain_unqualified",
    "no_environment_eligibility_inherited_from_other_arms",
    "performance_comparison_requires_other_metric_and_protocol_gates",
]


def abba_pairs(arms, diff_fn, changes_key, median_key):
    pairs = [
        {"off_run": off + 1, "on_run": on + 1, changes_key: changes, median_key: median(changes)}
        for off, on in ((0, 1), (3, 2))
        for changes in ([diff_fn(a, b) for a, b in zip(arms[off], arms[on], strict=True)],)
    ]
    return pairs, max((abs(p[median_key]) for p in pairs), default=None)


def first_event_contract(tolerance):
    if not is_finite(tolerance) or not 0 <= tolerance < 1:
        raise EvidenceError("invalid_first_event_overhead_tolerance")
    return {
        "definition": "first_event_abba.v1", "metric_ids": list(FIRST_EVENT_FIELDS),
        "tolerance_ratio": tolerance, "statistic": "max_absolute_adjacent_pair_case_median_relative_latency_change",
        "missing_policy": "every_case_in_every_arm_requires_positive_first_event_latency",
    }


def first_event_projection(row):
    start, end = row.get("t_send_ns"), row.get("t_terminal_ns")
    valid_span = type(start) is int and type(end) is int and 0 <= start <= end
    return {
        code: (event - start if valid_span and type(event) is int and start < event <= end else None)
        for code, field in FIRST_EVENT_FIELDS.items()
        for event in (row.get(field),)
    }


def assess_first_event(protocol, trials):
    frozen, results = protocol["first_event_contract"], {}
    for code in FIRST_EVENT_FIELDS:
        values = [[r.get("first_event_ns", {}).get(code) for r in t["requests"]] for t in trials]
        valid = len(values) == 4 and all(len(v) == len(protocol["case_ids"]) and all(type(x) is int and x > 0 for x in v) for v in values)
        pairs, worst = abba_pairs(values, lambda a, b: (b - a) / a, "case_relative_latency_changes", "median_relative_latency_change") if valid else ([], None)
        passed = valid and worst <= frozen["tolerance_ratio"]
        results[code] = {
            "definition": frozen["definition"], "passed": passed, "tolerance_ratio": frozen["tolerance_ratio"],
            "pairs": pairs, "max_absolute_pair_median_change": worst,
            "reasons": [] if passed else ["first_event_missing_invalid_or_zero" if not valid else "first_event_perturbation_exceeds_frozen_tolerance"],
        }
    return results


def positive(value):
    return is_finite(value) and value > 0


def contract(tolerance):
    if not is_finite(tolerance) or not 0 <= tolerance < 1:
        raise EvidenceError("invalid_engine_rate_overhead_tolerance")
    return {
        "definition": CONTRACT, "metric_ids": list(CODES), "timing_definition": DEFINITION,
        "tolerance_ratio": tolerance, "statistic": "max_absolute_adjacent_pair_case_median_relative_rate_change",
        "work_policy": "equal_processed_and_cache_tokens_per_case_across_four_arms",
        "missing_policy": "every_case_in_every_arm_requires_positive_verified_engine_rate",
    }


def projection(row):
    return {code: {k: rate[k] for k in ("value", "source", "processed_tokens", "cache_tokens", "reason")} for code, rate in engine_rates(row).items()}


def work(rate):
    if (
        rate.get("source") != DEFINITION or rate.get("reason") is not None or not positive(rate.get("value"))
        or type(rate.get("processed_tokens")) is not int or rate["processed_tokens"] <= 0
        or type(rate.get("cache_tokens")) is not int or rate["cache_tokens"] < 0
    ):
        return None
    return rate["processed_tokens"], rate["cache_tokens"]


def assess(protocol, trials):
    frozen, results = protocol["engine_rate_contract"], {}
    for code in CODES:
        rows = [[r.get("engine_rates", {}).get(code, {}) for r in t["requests"]] for t in trials]
        valid = len(rows) == 4 and all(len(r) == len(protocol["case_ids"]) and all(work(v) is not None for v in r) for r in rows)
        matched = valid and all(len({work(arm[i]) for arm in rows}) == 1 for i in range(len(protocol["case_ids"])))
        pairs, worst = abba_pairs(rows, lambda a, b: (b["value"] - a["value"]) / a["value"], "case_relative_rate_changes", "median_relative_rate_change") if matched else ([], None)
        passed = matched and worst <= frozen["tolerance_ratio"]
        results[code] = {
            "definition": CONTRACT, "timing_definition": DEFINITION, "passed": passed,
            "tolerance_ratio": frozen["tolerance_ratio"], "pairs": pairs, "max_absolute_pair_median_change": worst,
            "reasons": [] if passed else [
                "engine_rate_missing_or_invalid" if not valid
                else "engine_processed_or_cache_work_differs" if not matched
                else "engine_rate_perturbation_exceeds_frozen_tolerance"
            ],
        }
    return results


def pair_reasons(code, assessments, cohorts):
    reasons = []
    if any(a.get("passed") is not True for a in assessments):
        reasons.append("engine_rate_overhead_not_qualified_on_both_sides")
    if (
        any(a.get("definition") != CONTRACT or a.get("timing_definition") != DEFINITION for a in assessments)
        or assessments[0].get("tolerance_ratio") is None
        or assessments[0].get("tolerance_ratio") != assessments[1].get("tolerance_ratio")
    ):
        reasons.append("engine_rate_overhead_contract_mismatch")
    indexed = [{r["case_id"]: projection(r)[code] for r in rows} for rows in cohorts]
    if (
        not indexed[0] or indexed[0].keys() != indexed[1].keys()
        or any(len(rows) != len(idx) for rows, idx in zip(cohorts, indexed, strict=True))
        or any(work(indexed[0][c]) is None or work(indexed[0][c]) != work(indexed[1][c]) for c in indexed[0].keys() & indexed[1].keys())
    ):
        reasons.append("engine_target_processed_or_cache_work_unknown_or_different")
    return reasons


def block_gap_contract(tolerance_ms):
    if not is_finite(tolerance_ms) or tolerance_ms < 0:
        raise EvidenceError("invalid_block_gap_overhead_tolerance")
    return {
        "definition": BLOCK_DEFINITION, "metric_id": "L05",
        "statistics": ["within_request_" + s for s in BLOCK_STATISTICS], "tolerance_ms": tolerance_ms,
        "statistic": "max_absolute_adjacent_pair_case_median_gap_change_ms",
        "shape_policy": "equal_decoded_delta_channel_sequence_per_case",
        "missing_policy": "every_case_every_arm_finite_nonnegative_statistic_p95_requires_20_gaps",
        "quantile_method": "nearest_rank.phase2.v1",
        "scope": "client_decoded_chunks_not_token_itl_or_exact_text_boundary_identity",
    }


def block_gap_projection(row):
    capture, blocks = row.get("arrival_capture"), row.get("block_arrivals", [])
    start, end = row.get("t_send_ns"), row.get("t_terminal_ns")
    valid = (
        row.get("execution_state") == "completed" and capture == {"streaming": True, "source": "decoded_delta"}
        and type(start) is int and type(end) is int and 0 <= start <= end and len(blocks) >= 2
    )
    last = start
    for index, block in enumerate(blocks, 1):
        stamp = block.get("monotonic_ns")
        valid = valid and (
            type(block.get("index")) is int and block["index"] == index
            and block.get("channel") in ("content", "reasoning")
            and type(stamp) is int and last <= stamp <= end
        )
        if not valid:
            break
        last = stamp
    gaps = [(b["monotonic_ns"] - a["monotonic_ns"]) / 1e6 for a, b in zip(blocks, blocks[1:], strict=False)] if valid else []
    stats = distribution(gaps)
    return {
        "shape": digest({"capture": capture, "channels": [b["channel"] for b in blocks]}) if valid else None,
        "gap_count": len(gaps), "statistics": {"within_request_" + s: stats[s] for s in BLOCK_STATISTICS},
    }


def _block_known(row, statistic):
    value, count = row.get("statistics", {}).get(statistic), row.get("gap_count")
    return (
        is_finite(value) and value >= 0 and type(count) is int
        and count >= (20 if statistic == "within_request_p95" else 1)
        and isinstance(row.get("shape"), str) and len(row["shape"]) == 64
    )


def assess_block_gap(protocol, trials):
    frozen, rows, results = protocol["block_gap_contract"], [[r.get("block_gaps", {}) for r in t["requests"]] for t in trials], {}
    for statistic in frozen["statistics"]:
        valid = len(rows) == 4 and all(len(arm) == len(protocol["case_ids"]) and all(_block_known(r, statistic) for r in arm) for arm in rows)
        matched = valid and all(len({(arm[i]["shape"], arm[i]["gap_count"]) for arm in rows}) == 1 for i in range(len(protocol["case_ids"])))
        pairs, worst = abba_pairs(rows, lambda a, b, s=statistic: b["statistics"][s] - a["statistics"][s], "case_gap_changes_ms", "median_gap_change_ms") if matched else ([], None)
        passed = matched and worst <= frozen["tolerance_ms"]
        results[statistic] = {
            "definition": BLOCK_DEFINITION, "passed": passed, "tolerance_ms": frozen["tolerance_ms"],
            "pairs": pairs, "max_absolute_pair_median_change_ms": worst,
            "reasons": [] if passed else [
                "block_statistic_missing_or_invalid" if not valid
                else "block_shape_differs" if not matched
                else "block_gap_perturbation_exceeds_frozen_tolerance"
            ],
        }
    return results


def block_pair_reasons(statistic, assessments, cohorts):
    reasons = []
    if any(a.get("passed") is not True for a in assessments):
        reasons.append("block_gap_overhead_not_qualified_on_both_sides")
    if (
        any(a.get("definition") != BLOCK_DEFINITION for a in assessments)
        or assessments[0].get("tolerance_ms") is None
        or assessments[0].get("tolerance_ms") != assessments[1].get("tolerance_ms")
    ):
        reasons.append("block_gap_overhead_contract_mismatch")
    if any(len(rows) != 1 for rows in cohorts):
        return reasons + ["block_gaps_require_one_request_per_case"]
    a, b = (block_gap_projection(rows[0]) for rows in cohorts)
    if not _block_known(a, statistic) or not _block_known(b, statistic) or a["shape"] != b["shape"] or a["gap_count"] != b["gap_count"]:
        reasons.append("block_target_shape_or_statistic_unknown_or_different")
    return reasons


def environment_record(root, data, *, require_boundary=False, reads=None):
    reads = TrialEvidence(root) if reads is None else reads
    if reads.manifest is None:
        raise EvidenceError("invalid_json_evidence")
    sealed, endpoints, evidence, reasons = set(reads.manifest["files"]), [], [], []
    for stage in ("start", "end"):
        if not observation_sealed(reads, "environment", sealed, stage=stage):
            reasons.append(f"environment_endpoint_unsealed_or_missing:environment.{stage}.json")
            endpoints.append({})
        else:
            endpoints.append(reads.observation("environment", stage=stage))
            evidence.append(reads.observation_reference("environment", stage=stage))
    qual = data["summary"]["measurement_context"]["environment_qualification"]
    boundary_only = observation_sealed(reads, "collector", sealed) and reads.observation("collector").get("collector") == "boundary-only.v1"
    if boundary_only or require_boundary:
        from inferyard.analysis.boundary_environment import qualify_boundary_environment

        bracketed = qualify_boundary_environment(root, data, sealed, reads=reads)
        evidence.extend(bracketed["evidence_refs"])
        qual = bracketed if boundary_only else {
            "definition": "periodic_and_outside_request_environment.v1",
            "eligible": qual["eligible"] and bracketed["eligible"],
            "reasons": sorted(set(qual["reasons"] + bracketed["reasons"])),
            "limitations": qual.get("limitations", []) + bracketed.get("limitations", []),
        }
    return {"run_id": data["run"]["run_id"], "endpoints": endpoints, "evidence_refs": evidence, "endpoint_reasons": reasons, "qualification": qual}


def assess_environments(arms, target):
    records = [*arms, target]
    reasons = {"four_arm_environments_required"} if len(arms) != 4 else set()
    fields = identity_fields([e for r in records for e in r["endpoints"]], include_policy=True)
    baseline, details = None, []
    for index, record in enumerate(records):
        label, local = ("target" if index == len(arms) else f"arm_{index + 1}"), set(record["endpoint_reasons"])
        for endpoint in record["endpoints"]:
            identity = {f: endpoint.get(f) for f in fields}
            local.update(f"environment_identity_unknown:{f}" for f, v in identity.items() if v is None)
            if baseline is None:
                baseline = identity
            else:
                local.update(f"environment_identity_changed:{f}" for f in fields if identity[f] != baseline[f])
        qual = record["qualification"]
        if not qual["eligible"]:
            local.update(("request_window_environment_not_qualified", *qual["reasons"]))
        reasons.update(f"{label}:{r}" for r in local)
        details.append({
            "role": label, "run_id": record["run_id"], "eligible": not local, "reasons": sorted(local),
            "evidence_refs": record["evidence_refs"], "qualification_definition": qual.get("definition"),
            "limitations": qual.get("limitations", []),
        })
    return {
        "definition": "abba_target_environment_qualification.v1", "eligible": not reasons,
        "reasons": sorted(reasons), "runs": details, "limitations": list(ENV_LIMITATIONS),
    }


OVERHEAD_HANDLERS = {
    "first_event_overhead": SimpleNamespace(contract=first_event_contract, projection=first_event_projection, assess=assess_first_event),
    "engine_overhead": SimpleNamespace(contract=contract, projection=projection, assess=assess),
    "block_overhead": SimpleNamespace(contract=block_gap_contract, projection=block_gap_projection, assess=assess_block_gap),
}
