"""Quality reductions preserve every valid failure and all expected fields."""

from __future__ import annotations

from collections import Counter

from inferyard.analysis.run_projection import rate
from inferyard.contracts.json_digest import JSONRecord, JSONRows, require_contract
from inferyard.contracts.validation import validate_document

_NON_QUALITY = frozenset(("performance", "svg"))


def _expected_counts(case: JSONRecord) -> tuple[int, int]:
    if case["category"] == "instruction":
        r = case["rules"]
        return (
            len(r["literal_contains"])
            + len(r["literal_forbidden"])
            + (r["nonempty_line_count"] is not None)
            + (r.get("min_chars") is not None)
            + (r.get("max_chars") is not None)
            + len(r.get("regex_matches") or ())
            + len(r.get("regex_forbidden") or ())
            + len(r.get("line_prefixes") or ())
            + len(r.get("line_suffixes") or ())
        ), 0
    return (0, len(case["rules"]["fields"])) if case["category"] in ("extraction", "structured") else (0, 0)


def _init_groups_and_labels(cases: JSONRows) -> tuple[dict[str, JSONRecord], list[str]]:
    groups: dict[str, JSONRecord] = {}
    all_labels: list[str] = []
    seen_labels: set[str] = set()
    for case in cases:
        cat = str(case["category"])
        if cat in _NON_QUALITY:
            continue
        groups.setdefault(cat, {"valid": 0, "passed": 0, "unscorable": 0, "excluded": 0})
        if cat != "classification":
            continue
        for label in case["rules"]["labels"]:
            label_str = str(label)
            if label_str not in seen_labels:
                seen_labels.add(label_str)
                all_labels.append(label_str)
    return groups, all_labels


def _extract_valid_score(req: JSONRecord, cat: str, group: JSONRecord) -> tuple[JSONRecord | None, bool]:
    raw_score = req.get("score") if req["execution_state"] == "completed" else None
    score: JSONRecord | None = raw_score if isinstance(raw_score, dict) else None
    if score is not None:
        validate_document("score", score)
        require_contract(score["category"] == cat, "quality.score", "score category differs from frozen task")
    if req["execution_state"] == "completed" and (score is None or score["quality_state"] == "unscorable"):
        group["unscorable"] += 1
        return None, False
    if score:
        group["passed"] += score["quality_state"] == "pass"
    return score, True


def _accumulate_score_details(
    case: JSONRecord, score: JSONRecord | None, counts: Counter[str], confusion: Counter[tuple[str, str | None]],
) -> None:
    cat = case["category"]
    n_con, n_fld = _expected_counts(case)
    counts["constraints"] += n_con
    counts["fields"] += n_fld
    if score:
        require_contract(
            len(score["constraint_results"]) == n_con and len(score["field_results"]) == n_fld,
            "quality.score", "scored denominator differs from frozen task",
        )
        counts["constraints_passed"] += sum(bool(r["passed"]) for r in score["constraint_results"])
        counts["fields_passed"] += sum(bool(r["passed"]) for r in score["field_results"])
    if cat in ("structured", "extraction"):
        counts["structured"] += 1
        counts["parsed"] += bool(score and score["json_parse_ok"])
        counts["parse_unknown"] += bool(score and score["json_parse_ok"] is None)
        counts["schema"] += bool(score and score["schema_ok"])
    if cat == "classification":
        pred = score["predicted_label"] if score else None
        require_contract(pred is None or pred in case["rules"]["labels"], "quality.predicted_label", "invalid score label")
        confusion[(case["rules"]["expected"], pred)] += 1


def _class_f1_row(label: str, confusion: Counter[tuple[str, str | None]]) -> JSONRecord:
    tp = confusion[(label, label)]
    fn = sum(n for (t, p), n in confusion.items() if t == label and p != label)
    fp = sum(n for (t, p), n in confusion.items() if t != label and p == label)
    den = 2 * tp + fp + fn
    return {"label": label, "support": tp + fn, "tp": tp, "fp": fp, "fn": fn, "f1": 2 * tp / den if den else 0.0}


def _classification_summary(
    all_labels: list[str], confusion: Counter[tuple[str, str | None]], *, quality_complete: bool, reason: str | None,
) -> JSONRecord:
    classes = [_class_f1_row(label, confusion) for label in all_labels]
    total = sum(confusion.values())
    has_samples = bool(classes and total)
    return {
        "value": sum(float(c["f1"]) for c in classes) / len(classes) if has_samples and quality_complete else None,
        "reason": reason or (None if has_samples else "no_classification_samples"),
        "sample_count": total,
        "classes": classes,
        "zero_division": 0,
        "confusion": [{"expected": a, "predicted": b, "count": n} for (a, b), n in confusion.items()],
    }


def summarize_quality(cases: JSONRows, requests: JSONRows, *, complete: bool) -> JSONRecord:
    by_id = {c["case_id"]: c for c in cases}
    require_contract(len(by_id) == len(cases), "quality.cases", "duplicate case_id")
    groups, all_labels = _init_groups_and_labels(cases)
    seen: set[str] = set()
    counts: Counter[str] = Counter()
    confusion: Counter[tuple[str, str | None]] = Counter()
    quality_complete = complete
    for req in requests:
        cid = req["case_id"]
        require_contract(cid not in seen, "quality.requests", "duplicate case in a single trial")
        seen.add(cid)
        case = by_id.get(cid)
        require_contract(case is not None, "quality.case_id", "unknown case")
        cat = case["category"]
        if cat in _NON_QUALITY:
            continue
        group = groups[cat]
        if req["execution_state"] not in ("completed", "failed"):
            group["excluded"] += 1
            quality_complete = False
            continue
        group["valid"] += 1
        score, scorable = _extract_valid_score(req, cat, group)
        quality_complete = quality_complete and scorable
        _accumulate_score_details(case, score, counts, confusion)
    for cid in by_id.keys() - seen:
        if (cat := by_id[cid]["category"]) not in _NON_QUALITY:
            groups[cat]["excluded"] += 1
            quality_complete = False
    reason = None if quality_complete else "incomplete_run"
    for group in groups.values():
        group["rate"] = rate(group["passed"], group["valid"], group["excluded"], reason)
    return {
        "Q01": groups,
        "Q02": rate(counts["constraints_passed"], counts["constraints"], reason=reason),
        "Q03": rate(counts["parsed"], counts["structured"], reason=reason or ("legacy_json_parse_result_unavailable" if counts["parse_unknown"] else None)),
        "Q04": rate(counts["schema"], counts["structured"], reason=reason),
        "Q05": rate(counts["fields_passed"], counts["fields"], reason=reason),
        "Q06": groups.get("qa", {}).get("rate", rate(0, 0)),
        "Q07": groups.get("math", {}).get("rate", rate(0, 0)),
        "Q08": _classification_summary(all_labels, confusion, quality_complete=quality_complete, reason=reason),
    }
