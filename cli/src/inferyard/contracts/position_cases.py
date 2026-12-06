"""Frozen character spans bind position variants to a shared question family."""

import hashlib

from inferyard.contracts.json_digest import require_contract
from inferyard.contracts.validation import json_bytes


def validate_position_cases(workload, bundle):
    records = workload.get("position_cases", [])
    if workload["purpose"] != "position":
        require_contract(not records, "position_cases", "requires position purpose")
        return {}
    selected = workload["protocol"]["case_ids"]
    require_contract(len(records) == len(selected) and {r["case_id"] for r in records} == set(selected), "position_cases", "must cover each frozen case exactly once")
    cases, families = {c["case_id"]: c for c in bundle["cases"]}, {}
    for rec in records:
        case = cases[rec["case_id"]]
        prompt, start, end = case["prompt"], rec["body_start"], rec["body_end"]
        require_contract(case["category"] not in ("performance", "svg"), "position_cases", "requires a quality-scored case")
        require_contract(hashlib.sha256(prompt.encode()).hexdigest() == rec["prompt_sha256"], "position_cases.prompt_sha256", "differs from frozen text")
        require_contract(0 <= start < end <= len(prompt), "position_cases.body", "invalid character bounds")
        spans = rec["evidence_spans"]
        require_contract(len(spans) == (1 if rec["task_kind"] == "retrieval" else 2), "position_cases.evidence_spans", "wrong evidence count")
        prev = start
        for span in spans:
            require_contract(prev <= span["start"] < span["end"] <= end, "position_cases.evidence_spans", "unordered or overlapping spans")
            require_contract(hashlib.sha256(prompt[span["start"] : span["end"]].encode()).hexdigest() == span["sha256"], "position_cases.evidence_spans", "evidence text hash mismatch")
            prev = span["end"]
        sig = json_bytes({
            "category": case["category"],
            "rules": case["rules"],
            "reference_answer": case.get("reference_answer", ""),
            "answer_policy": bundle.get("answer_policy"),
            "prefix": prompt[:start],
            "suffix": prompt[end:],
            "kind": rec["task_kind"],
            "evidence": [s["sha256"] for s in spans],
        })
        require_contract(families.setdefault(rec["family_id"], sig) == sig, "position_cases.family_id", "family changes evidence or scoring rules")
    return families


def register_position_families(workload, bundle, families):
    """A family retains question, evidence and scoring across every workload."""
    for family, sig in validate_position_cases(workload, bundle).items():
        require_contract(families.setdefault(family, sig) == sig, "position_cases.family_id", "family changes question, evidence or scoring across workloads")
