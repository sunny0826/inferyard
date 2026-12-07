"""Quality reductions preserve every valid failure and all expected fields."""

from collections import Counter

from inferyard.analysis.run_projection import rate
from inferyard.contracts.json_digest import require_contract
from inferyard.contracts.validation import validate_document


def _expected_counts(case):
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


def summarize_quality(cases, requests, *, complete):
    by_id = {c["case_id"]: c for c in cases}
    require_contract(len(by_id) == len(cases), "quality.cases", "duplicate case_id")
    seen, groups, confusion, all_labels = set(), {}, Counter(), []
    seen_labels = set()
    for case in cases:
        cat = case["category"]
        if cat in ("performance", "svg"):
            continue
        groups.setdefault(cat, {"valid": 0, "passed": 0, "unscorable": 0, "excluded": 0})
        if cat == "classification":
            for label in case["rules"]["labels"]:
                if label not in seen_labels:
                    seen_labels.add(label)
                    all_labels.append(label)
    counts, quality_complete = Counter(), complete
    for req in requests:
        cid = req["case_id"]
        require_contract(cid not in seen, "quality.requests", "duplicate case in a single trial")
        seen.add(cid)
        case = by_id.get(cid)
        require_contract(case is not None, "quality.case_id", "unknown case")
        cat = case["category"]
        if cat in ("performance", "svg"):
            continue
        group = groups[cat]
        if req["execution_state"] not in ("completed", "failed"):
            group["excluded"] += 1
            quality_complete = False
            continue
        group["valid"] += 1
        score = req.get("score") if req["execution_state"] == "completed" else None
        if score is not None:
            validate_document("score", score)
            require_contract(score["category"] == cat, "quality.score", "score category differs from frozen task")
        if req["execution_state"] == "completed" and (score is None or score["quality_state"] == "unscorable"):
            group["unscorable"] += 1
            quality_complete = False
            score = None
        if score:
            group["passed"] += score["quality_state"] == "pass"
        n_con, n_fld = _expected_counts(case)
        counts["constraints"] += n_con
        counts["fields"] += n_fld
        if score:
            require_contract(
                len(score["constraint_results"]) == n_con and len(score["field_results"]) == n_fld,
                "quality.score", "scored denominator differs from frozen task",
            )
            counts["constraints_passed"] += sum(r["passed"] for r in score["constraint_results"])
            counts["fields_passed"] += sum(r["passed"] for r in score["field_results"])
        if cat in ("structured", "extraction"):
            counts["structured"] += 1
            counts["parsed"] += bool(score and score["json_parse_ok"])
            counts["parse_unknown"] += bool(score and score["json_parse_ok"] is None)
            counts["schema"] += bool(score and score["schema_ok"])
        if cat == "classification":
            pred = score["predicted_label"] if score else None
            require_contract(pred is None or pred in case["rules"]["labels"], "quality.predicted_label", "invalid score label")
            confusion[(case["rules"]["expected"], pred)] += 1
    for cid in by_id.keys() - seen:
        if (cat := by_id[cid]["category"]) not in ("performance", "svg"):
            groups[cat]["excluded"] += 1
            quality_complete = False
    reason = None if quality_complete else "incomplete_run"
    for group in groups.values():
        group["rate"] = rate(group["passed"], group["valid"], group["excluded"], reason)
    classes = []
    for label in all_labels:
        tp = confusion[(label, label)]
        fn = sum(n for (t, p), n in confusion.items() if t == label and p != label)
        fp = sum(n for (t, p), n in confusion.items() if t != label and p == label)
        den = 2 * tp + fp + fn
        classes.append({"label": label, "support": tp + fn, "tp": tp, "fp": fp, "fn": fn, "f1": 2 * tp / den if den else 0.0})
    total = sum(confusion.values())
    return {
        "Q01": groups,
        "Q02": rate(counts["constraints_passed"], counts["constraints"], reason=reason),
        "Q03": rate(counts["parsed"], counts["structured"], reason=reason or ("legacy_json_parse_result_unavailable" if counts["parse_unknown"] else None)),
        "Q04": rate(counts["schema"], counts["structured"], reason=reason),
        "Q05": rate(counts["fields_passed"], counts["fields"], reason=reason),
        "Q06": groups.get("qa", {}).get("rate", rate(0, 0)),
        "Q07": groups.get("math", {}).get("rate", rate(0, 0)),
        "Q08": {
            "value": sum(c["f1"] for c in classes) / len(classes) if classes and total and quality_complete else None,
            "reason": reason or (None if classes and total else "no_classification_samples"),
            "sample_count": total,
            "classes": classes,
            "zero_division": 0,
            "confusion": [{"expected": a, "predicted": b, "count": n} for (a, b), n in confusion.items()],
        },
    }
