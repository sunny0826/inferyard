"""Engine-comparison.v2 history stop, run-set evaluation, and per-bundle comparisons."""

from __future__ import annotations

from dataclasses import dataclass
from pathlib import Path

from inferyard.config.comparison_plan import Slot, comparison_slots, is_comparison_plan
from inferyard.contracts.json_digest import JSONRecord
from inferyard.errors import ContractError, EvidenceError

DEFINITION = "engine-comparison.v2"
PLAN_REQUIRED = "comparison_plan_required"
HISTORY_IDENTITY_ERROR = "comparison_history_identity_error"
HISTORY_CANCELLED = "comparison_history_cancelled"
HISTORY_FAILED = "comparison_history_failed"
HISTORY_INCOMPLETE = "comparison_history_incomplete"
UNPLANNED_TRIAL = "comparison_unplanned_trial"
RUN_PLAN_MISMATCH = "run_plan_mismatch"
DUPLICATE_ATTEMPT = "comparison_duplicate_trial_attempt"
REJECTION_CLASSIFICATIONS = frozenset({HISTORY_IDENTITY_ERROR, UNPLANNED_TRIAL, RUN_PLAN_MISMATCH, DUPLICATE_ATTEMPT})


@dataclass(frozen=True, slots=True)
class StopEvidence:
    subsequent: tuple[str, ...] = ()
    run_id: str | None = None
    error: JSONRecord | None = None


def _stop(slot: Slot, entry: JSONRecord | None, reason: str, detail: str, evidence: StopEvidence | None = None) -> JSONRecord:
    ev = evidence or StopEvidence()
    label = {
        "trial_id": slot.trial_id, "workload_id": slot.workload_id, "block": slot.block,
        "side": slot.side, "bundle_key": slot.bundle_key,
        "run_id": ev.run_id if ev.run_id is not None else (None if entry is None else entry["run"]["run_id"]),
    }
    return {
        **{k: v for k, v in label.items() if v is not None},
        "reason": reason, "detail": detail, "subsequent_run_ids": list(ev.subsequent),
        **({"error": ev.error} if ev.error is not None else {}),
    }


def _later_run_ids(slots: tuple[Slot, ...], pos: int, by_trial: dict[str, list[JSONRecord]]) -> list[str]:
    return [str(later["run"]["run_id"]) for s in slots[pos + 1 :] for later in by_trial.get(s.trial_id, [])]


def _batch_rejection_stop(plan: JSONRecord, rejections) -> JSONRecord | None:
    planned = {t["trial_id"] for t in plan["trials"]}
    for rej in rejections:
        if rej.get("trial_id") in planned and rej.get("reason") != UNPLANNED_TRIAL:
            continue
        detail = "rejection_outside_planned_slots"
        return {
            "reason": HISTORY_IDENTITY_ERROR, "detail": detail, "subsequent_run_ids": [],
            "error": rej.get("error") or {"reason": rej.get("detail") or rej.get("reason") or detail},
            **{k: rej[k] for k in ("trial_id", "run_id") if rej.get(k) is not None},
        }
    return None


def _rejection_priority(rej: JSONRecord) -> tuple[int, str, str, str]:
    return (
        2 if rej.get("reason") == DUPLICATE_ATTEMPT else 1,
        str(rej.get("detail") or ""), str(rej.get("run_id") or ""), str(rej.get("path") or ""),
    )


def _terminal_stop(slot: Slot, entry: JSONRecord) -> JSONRecord | None:
    summary = entry["summary"]
    stop_reason, states = summary.get("stop_reason"), [r["execution_state"] for r in entry["requests"]]
    if stop_reason == "user_cancelled" or "cancelled" in states:
        return _stop(slot, entry, HISTORY_CANCELLED, "user_cancelled")
    if stop_reason != "plan_finished" or any(s in ("failed", "invalid", "not_executed") for s in states):
        return _stop(slot, entry, HISTORY_FAILED, stop_reason if stop_reason != "plan_finished" else "failed_request")
    if any(s != "completed" for s in states) or not summary.get("scope_complete") or not summary.get("evidence_complete"):
        return _stop(slot, entry, HISTORY_INCOMPLETE, "incomplete_success")
    return None


def _group_by_trial(
    runs: list[JSONRecord], rejections: tuple[JSONRecord, ...] | list[JSONRecord]
) -> tuple[dict[str, list[JSONRecord]], dict[str, list[JSONRecord]]]:
    by_trial: dict[str, list[JSONRecord]] = {}
    for entry in runs:
        by_trial.setdefault(str(entry["run"]["trial_id"]), []).append(entry)
    rejected_by_trial: dict[str, list[JSONRecord]] = {}
    for rej in rejections:
        if (trial_id := rej.get("trial_id")) is not None:
            rejected_by_trial.setdefault(str(trial_id), []).append(rej)
    return by_trial, rejected_by_trial


def comparison_history_stop(
    plan: JSONRecord, runs: list[JSONRecord], rejections: tuple[JSONRecord, ...] | list[JSONRecord] = ()
) -> JSONRecord | None:
    """Return the earliest comparison-specific stop in frozen slot order."""
    slots = comparison_slots(plan)
    by_trial, rejected_by_trial = _group_by_trial(runs, rejections)
    for pos, slot in enumerate(slots):
        if rejected := rejected_by_trial.get(slot.trial_id):
            chosen = min(rejected, key=_rejection_priority)
            err = chosen.get("error")
            detail = chosen.get("detail") or (err.get("reason") if err is not None else chosen.get("reason"))
            return _stop(
                slot, None, HISTORY_IDENTITY_ERROR, detail,
                StopEvidence(tuple(_later_run_ids(slots, pos, by_trial)), chosen.get("run_id"), err or {"reason": detail}),
            )
        if attempts := by_trial.get(slot.trial_id):
            later = _later_run_ids(slots, pos, by_trial)
            if len(attempts) != 1:
                return _stop(slot, attempts[0], HISTORY_IDENTITY_ERROR, "duplicate_trial_attempt", StopEvidence(tuple(later)))
            if (stop := _terminal_stop(slot, attempts[0])) is not None:
                stop["subsequent_run_ids"] = later
                return stop
            continue
        if later := _later_run_ids(slots, pos, by_trial):
            return _stop(slot, None, HISTORY_IDENTITY_ERROR, "subsequent_run_present", StopEvidence(tuple(later)))
    return _batch_rejection_stop(plan, rejections)


def empty_comparison_document(plan: JSONRecord | None, plan_path: Path | str, issue: JSONRecord, *, plan_hash_ok: bool = True) -> JSONRecord:
    from inferyard.analysis.engine_comparison_runset import PLAN_HASH_MISMATCH, append_diagnostic

    diagnostics: list[JSONRecord] = []
    append_diagnostic(diagnostics, issue["reason"], detail=issue["detail"], error=issue.get("error"))
    if not plan_hash_ok:
        append_diagnostic(diagnostics, PLAN_HASH_MISMATCH, detail="batch_plan_mismatch")
    return {
        "definition": DEFINITION,
        "plan": {"path": str(plan_path), "sha256": None if plan is None else plan.get("plan_sha256")},
        "run_set": {"expected_trials": [], "observed_runs": [], "missing": [], "unplanned": [], "mismatched": [], "duplicates": []},
        "handoff": {"slots": [], "blockers": []}, "history_stop": None, "bundles": {},
        "diagnostics": diagnostics, "eligible": False,
    }


def evaluate_comparison(
    plan: JSONRecord, runs: list[JSONRecord], *, plan_path: Path | str | None = None,
    plan_hash_ok: bool = True, evidence_errors: tuple[JSONRecord, ...] | list[JSONRecord] = (),
) -> JSONRecord:
    from inferyard.analysis.engine_comparison_runset import build_run_set

    try:
        slots = comparison_slots(plan)
    except (ContractError, KeyError, TypeError, ValueError) as exc:
        return empty_comparison_document(plan, plan_path, {"reason": PLAN_REQUIRED, "detail": str(exc)}, plan_hash_ok=plan_hash_ok)
    parts = build_run_set(plan, slots, runs, evidence_errors, plan_hash_ok=plan_hash_ok)
    return {"definition": DEFINITION, "plan": {"path": str(plan_path), "sha256": plan["plan_sha256"]}, **parts, "eligible": not parts["diagnostics"]}


def bundle_comparisons(document: JSONRecord, data_by_run_id: dict[str, JSONRecord]) -> JSONRecord:
    """Judge each bundle only for a fully eligible whole-plan run set."""
    from inferyard.analysis.engine_blocks import METRIC_IDS, METRICS, compare_paired_blocks

    if not document["eligible"]:
        blocked = {
            "definition": "engine-comparison.v1", "eligible": False,
            "blockers": sorted({row["reason"] for row in document["diagnostics"]} | {"comparison_overall_blocked"}),
            "overall_diagnostics": document["diagnostics"], "blocks": [],
            "verdicts": {m: {"metric_id": METRIC_IDS[m], "higher_is_better": hi, "verdict": "not_eligible"} for m, hi in METRICS.items()},
        }
        return {str(key): dict(blocked) for key in document["bundles"]}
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
