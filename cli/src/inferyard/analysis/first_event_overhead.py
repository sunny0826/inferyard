"""Predeclared ABBA qualification for first-event latency and shared ABBA pair helpers."""

from statistics import median

from inferyard.contracts.json_digest import is_finite
from inferyard.errors import EvidenceError

FIELDS = {"L01": "t_first_content_ns", "L02": "t_first_answer_ns"}


def abba_pairs(arms, diff_fn, changes_key, median_key):
    """Compute adjacent ABBA pair differences and worst absolute pair median."""
    pairs = []
    for off, on in ((0, 1), (3, 2)):
        changes = [diff_fn(a, b) for a, b in zip(arms[off], arms[on], strict=True)]
        pairs.append(
            {
                "off_run": off + 1,
                "on_run": on + 1,
                changes_key: changes,
                median_key: median(changes),
            }
        )
    worst = max((abs(p[median_key]) for p in pairs), default=None)
    return pairs, worst


def contract(tolerance):
    if not is_finite(tolerance) or not 0 <= tolerance < 1:
        raise EvidenceError("invalid_first_event_overhead_tolerance")
    return {
        "definition": "first_event_abba.v1",
        "metric_ids": list(FIELDS),
        "tolerance_ratio": tolerance,
        "statistic": "max_absolute_adjacent_pair_case_median_relative_latency_change",
        "missing_policy": "every_case_in_every_arm_requires_positive_first_event_latency",
    }


def projection(row):
    start, end = row.get("t_send_ns"), row.get("t_terminal_ns")
    valid_span = type(start) is int and type(end) is int and 0 <= start <= end
    return {
        code: (
            event - start
            if valid_span and type(event) is int and start < event <= end
            else None
        )
        for code, field in FIELDS.items()
        for event in (row.get(field),)
    }


def assess(protocol, trials):
    """Caller has validated complete ordered arms with identical output work."""
    frozen = protocol["first_event_contract"]
    results = {}
    for code in FIELDS:
        values = [[r.get("first_event_ns", {}).get(code) for r in t["requests"]] for t in trials]
        valid = len(values) == 4 and all(
            len(v) == len(protocol["case_ids"]) and all(type(x) is int and x > 0 for x in v)
            for v in values
        )
        pairs, worst = (
            abba_pairs(
                values,
                lambda a, b: (b - a) / a,
                "case_relative_latency_changes",
                "median_relative_latency_change",
            )
            if valid
            else ([], None)
        )
        passed = valid and worst <= frozen["tolerance_ratio"]
        results[code] = {
            "definition": frozen["definition"],
            "passed": passed,
            "tolerance_ratio": frozen["tolerance_ratio"],
            "pairs": pairs,
            "max_absolute_pair_median_change": worst,
            "reasons": []
            if passed
            else [
                "first_event_missing_invalid_or_zero"
                if not valid
                else "first_event_perturbation_exceeds_frozen_tolerance"
            ],
        }
    return results
