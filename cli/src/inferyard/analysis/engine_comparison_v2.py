"""Internal engine-comparison.v2 run-set construction (ADR 057c)."""

from __future__ import annotations

from pathlib import Path

from inferyard.analysis.comparison_history import comparison_history_stop
from inferyard.analysis.engine_comparison_runset import (
    DUPLICATE_ATTEMPT,
    HANDOFF_BROKEN,
    HANDOFF_MISSING,
    HANDOFF_SLOT_MISMATCH,
    PLAN_HASH_MISMATCH,
    PLANNED_RUN_MISSING,
    RUN_PLAN_MISMATCH,
    SERVICE_IDENTITY_INVALID,
    SERVICE_IDENTITY_MISSING,
    SERVICE_NOT_REPLACED,
    UNPLANNED_TRIAL,
    append_diagnostic,
    build_run_set,
)
from inferyard.config.comparison_plan import comparison_slots, is_comparison_plan
from inferyard.contracts.comparison_types import JSONRecord
from inferyard.errors import ContractError, EvidenceError

DEFINITION = "engine-comparison.v2"
PLAN_REQUIRED = "comparison_plan_required"

__all__ = [
    "DEFINITION",
    "DUPLICATE_ATTEMPT",
    "HANDOFF_BROKEN",
    "HANDOFF_MISSING",
    "HANDOFF_SLOT_MISMATCH",
    "PLANNED_RUN_MISSING",
    "RUN_PLAN_MISMATCH",
    "SERVICE_IDENTITY_INVALID",
    "SERVICE_IDENTITY_MISSING",
    "SERVICE_NOT_REPLACED",
    "UNPLANNED_TRIAL",
    "bundle_comparisons",
    "comparison_history_stop",
    "empty_comparison_document",
    "evaluate_comparison",
    "is_comparison_plan",
]


def empty_comparison_document(
    plan: JSONRecord | None,
    plan_path: Path | str,
    issue: JSONRecord,
    *,
    plan_hash_ok: bool = True,
) -> JSONRecord:
    diagnostics: list[JSONRecord] = []
    append_diagnostic(diagnostics, issue["reason"], detail=issue["detail"], error=issue.get("error"))
    if not plan_hash_ok:
        append_diagnostic(diagnostics, PLAN_HASH_MISMATCH, detail="batch_plan_mismatch")
    return {
        "definition": DEFINITION,
        "plan": {"path": str(plan_path), "sha256": None if plan is None else plan.get("plan_sha256")},
        "run_set": {
            "expected_trials": [],
            "observed_runs": [],
            "missing": [],
            "unplanned": [],
            "mismatched": [],
            "duplicates": [],
        },
        "handoff": {"slots": [], "blockers": []},
        "history_stop": None,
        "bundles": {},
        "diagnostics": diagnostics,
        "eligible": False,
    }


def evaluate_comparison(
    plan: JSONRecord,
    runs: list[JSONRecord],
    *,
    plan_path: Path | str | None = None,
    plan_hash_ok: bool = True,
    evidence_errors: tuple[JSONRecord, ...] | list[JSONRecord] = (),
) -> JSONRecord:
    """Build the v2 run set, handoff chain, history stop and bundle slots."""
    try:
        slots = comparison_slots(plan)
    except (ContractError, KeyError, TypeError, ValueError) as exc:
        return empty_comparison_document(
            plan, plan_path, {"reason": PLAN_REQUIRED, "detail": str(exc)}, plan_hash_ok=plan_hash_ok
        )
    parts = build_run_set(plan, slots, runs, evidence_errors, plan_hash_ok=plan_hash_ok)
    return {
        "definition": DEFINITION,
        "plan": {"path": str(plan_path), "sha256": plan["plan_sha256"]},
        **parts,
        "eligible": not parts["diagnostics"],
    }


def bundle_comparisons(
    document: JSONRecord, data_by_run_id: dict[str, JSONRecord]
) -> JSONRecord:
    """Judge each bundle only for a fully eligible whole-plan run set."""
    from inferyard.analysis.engine_blocks import METRIC_IDS, METRICS, compare_paired_blocks

    if not document["eligible"]:
        blocked = {
            "definition": "engine-comparison.v1",
            "eligible": False,
            "blockers": sorted(
                {row["reason"] for row in document["diagnostics"]} | {"comparison_overall_blocked"}
            ),
            "overall_diagnostics": document["diagnostics"],
            "blocks": [],
            "verdicts": {
                metric: {
                    "metric_id": METRIC_IDS[metric],
                    "higher_is_better": higher,
                    "verdict": "not_eligible",
                }
                for metric, higher in METRICS.items()
            },
        }
        return {key: dict(blocked) for key in document["bundles"]}
    results = {}
    for key, group in document["bundles"].items():
        ordered = []
        for block in group["blocks"]:
            for identifier in (block["left_run_id"], block["right_run_id"]):
                if identifier is None or identifier not in data_by_run_id:
                    raise EvidenceError("comparison_bundle_run_missing")
                ordered.append(data_by_run_id[identifier])
        results[key] = compare_paired_blocks(ordered)
    return results
