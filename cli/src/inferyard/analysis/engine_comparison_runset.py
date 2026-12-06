"""Frozen v2 run-set classification, handoff, service, bundle and stop assembly (ADR 057c)."""

from __future__ import annotations

from inferyard.analysis.comparison_history import (
    DUPLICATE_ATTEMPT,
    HISTORY_IDENTITY_ERROR,
    REJECTION_CLASSIFICATIONS,
    RUN_PLAN_MISMATCH,
    UNPLANNED_TRIAL,
    comparison_history_stop,
)
from inferyard.config.comparison_plan import Slot
from inferyard.contracts.comparison_types import JSONRecord, JSONValue

PLAN_HASH_MISMATCH = "comparison_plan_hash_mismatch"
PLANNED_RUN_MISSING = "planned_run_missing"
HANDOFF_MISSING = "comparison_handoff_missing"
HANDOFF_BROKEN = "comparison_handoff_broken"
HANDOFF_SLOT_MISMATCH = "comparison_handoff_slot_mismatch"
SERVICE_IDENTITY_MISSING = "comparison_service_identity_missing"
SERVICE_IDENTITY_INVALID = "comparison_service_identity_invalid"
SERVICE_NOT_REPLACED = "comparison_service_not_replaced"


def append_diagnostic(diagnostics: list[JSONRecord], reason: str, **fields: JSONValue) -> None:
    row = {"reason": reason, **{k: v for k, v in fields.items() if v is not None}}
    if row not in diagnostics:
        diagnostics.append(row)


def slot_label(slot: Slot) -> JSONRecord:
    return {
        "trial_id": slot.trial_id,
        "workload_id": slot.workload_id,
        "block": slot.block,
        "side": slot.side,
        "bundle_key": slot.bundle_key,
    }


def _service_identity(entry: JSONRecord) -> tuple[int, int] | None:
    try:
        svc = entry["identity"]["local_engine"]["binding"]["service"]
    except (KeyError, TypeError):
        return None
    if type(svc.get("pid")) is not int or type(svc.get("start_ticks")) is not int:
        return None
    return svc["pid"], svc["start_ticks"]


def _service_diagnostics(
    slots: tuple[Slot, ...], selected: dict[str, JSONRecord], diagnostics: list[JSONRecord]
) -> None:
    seen: dict[tuple[int, int], str] = {}
    for slot in slots:
        if (entry := selected.get(slot.trial_id)) is None:
            continue
        svc = _service_identity(entry)
        if svc is None:
            reason = SERVICE_IDENTITY_MISSING if entry.get("identity") is None else SERVICE_IDENTITY_INVALID
            append_diagnostic(
                diagnostics,
                reason,
                trial_id=slot.trial_id,
                run_id=entry["run"]["run_id"],
                workload_id=slot.workload_id,
            )
        elif svc in seen:
            append_diagnostic(
                diagnostics,
                SERVICE_NOT_REPLACED,
                trial_id=slot.trial_id,
                run_id=entry["run"]["run_id"],
                detail=f"same_process_as:{seen[svc]}",
            )
        else:
            seen[svc] = slot.trial_id


def _handoff_rows(
    slots: tuple[Slot, ...], selected: dict[str, JSONRecord], diagnostics: list[JSONRecord]
) -> list[JSONRecord]:
    rows = []
    for position, slot in enumerate(slots):
        entry = selected.get(slot.trial_id)
        if entry is None:
            status, reason, previous = "not_selected", None, None
        elif (binding := entry.get("service_binding")) is None:
            status, reason, previous = HANDOFF_MISSING, "sealed_service_binding_absent", None
        elif "previous_run_id" not in binding:
            status, reason, previous = HANDOFF_MISSING, "previous_run_id_absent", None
        else:
            previous = binding["previous_run_id"]
            if position == 0:
                status, reason = (
                    (HANDOFF_SLOT_MISMATCH, "first_slot_has_predecessor")
                    if previous is not None
                    else ("ok", None)
                )
            elif (pred := selected.get(slots[position - 1].trial_id)) is None:
                status, reason = "not_checked", None
            elif previous is None:
                status, reason = HANDOFF_MISSING, "expected_predecessor_absent"
            elif previous != pred["run"]["run_id"]:
                status, reason = HANDOFF_BROKEN, "predecessor_is_not_previous_slot"
            else:
                status, reason = "ok", None
        run_id = None if entry is None else entry["run"]["run_id"]
        if reason is not None:
            append_diagnostic(
                diagnostics, status, trial_id=slot.trial_id, run_id=run_id, detail=reason
            )
        rows.append(
            {**slot_label(slot), "run_id": run_id, "previous_run_id": previous, "status": status}
        )
    return rows


def _bundle_groups(
    plan: JSONRecord, slots: tuple[Slot, ...], selected: dict[str, JSONRecord]
) -> JSONRecord:
    workloads = {item["workload_id"]: item for item in plan["experiment"]["workloads"]}
    groups: JSONRecord = {}
    for slot in slots:
        groups.setdefault(
            slot.bundle_key,
            {
                "bundle_sha256": workloads[slot.workload_id]["bundle"]["sha256"],
                "left": [],
                "right": [],
                "blocks": [],
            },
        )
    block_count = max(slot.block for slot in slots)
    by_key_block: dict[tuple[str, int], str] = {}
    for block in range(1, block_count + 1):
        for slot in slots:
            if slot.block != block or (entry := selected.get(slot.trial_id)) is None:
                continue
            run_id = entry["run"]["run_id"]
            groups[slot.bundle_key]["left" if slot.side == "a" else "right"].append(run_id)
            by_key_block.setdefault((slot.bundle_key, block), run_id)
    for key, group in groups.items():
        for pair in range(1, block_count // 2 + 1):
            left_block, right_block = pair * 2 - 1, pair * 2
            group["blocks"].append(
                {
                    "pair": pair,
                    "left_block": left_block,
                    "right_block": right_block,
                    "left_run_id": by_key_block.get((key, left_block)),
                    "right_run_id": by_key_block.get((key, right_block)),
                }
            )
    return groups


def _record_duplicate(
    run_set: JSONRecord, reported: set[tuple[str | None, str]], trial_id, run_id, path, detail
) -> None:
    key = (run_id, str(path))
    if key not in reported:
        reported.add(key)
        run_set["duplicates"].append(
            {"trial_id": trial_id, "run_id": run_id, "path": str(path), "detail": detail}
        )


def _register_identity(entry: JSONRecord, state: JSONRecord) -> None:
    run = entry["run"]
    if (run_id := run["run_id"]) is None:
        return
    seen, rejected, reported, run_set = (
        state["seen"],
        state["rejected"],
        state["duplicate_paths"],
        state["run_set"],
    )
    if run_id in seen:
        for item in (seen[run_id], entry):
            _record_duplicate(
                run_set,
                reported,
                item["run"]["trial_id"],
                run_id,
                item.get("path"),
                "duplicate_run_id",
            )
            rejected.add(item["run"]["trial_id"])
        return
    seen[run_id] = entry


def build_run_set(
    plan: JSONRecord,
    slots: tuple[Slot, ...],
    runs: list[JSONRecord],
    rejections: tuple[JSONRecord, ...] | list[JSONRecord],
    *,
    plan_hash_ok: bool,
) -> JSONRecord:
    diagnostics: list[JSONRecord] = []
    if not plan_hash_ok:
        append_diagnostic(diagnostics, PLAN_HASH_MISMATCH, detail="batch_plan_mismatch")
    run_set: JSONRecord = {
        "expected_trials": [s.trial_id for s in slots],
        "observed_runs": [],
        "missing": [],
        "unplanned": [],
        "mismatched": [],
        "duplicates": [],
    }
    by_slot = {s.trial_id: s for s in slots}
    by_trial: dict[str, list[JSONRecord]] = {}
    rejected: set[str] = set()
    state = {
        "run_set": run_set,
        "seen": {},
        "rejected": rejected,
        "duplicate_paths": set(),
    }
    experiment = plan["experiment"]
    for entry in runs:
        run = entry["run"]
        slot = by_slot.get(run["trial_id"])
        label = {
            "trial_id": run["trial_id"],
            "run_id": run["run_id"],
            "path": str(entry.get("path")),
            "workload_id": None if slot is None else slot.workload_id,
            "block": None if slot is None else slot.block,
            "side": None if slot is None else slot.side,
            "bundle_key": None if slot is None else slot.bundle_key,
        }
        run_set["observed_runs"].append(label)
        if entry.get("identity_error"):
            run_set["mismatched"].append(
                {**label, "detail": entry["identity_error"], "error": entry.get("identity_error_detail")}
            )
            rejected.add(run["trial_id"])
            _register_identity(entry, state)
            continue
        if slot is None:
            run_set["unplanned"].append(
                {"trial_id": run["trial_id"], "run_id": run["run_id"], "path": str(entry.get("path"))}
            )
            _register_identity(entry, state)
            continue
        plan_mismatch = (
            run["plan_sha256"] != plan["plan_sha256"]
            or run["experiment_id"] != experiment["experiment_id"]
            or run["definition_versions"] != experiment["definition_versions"]
        )
        duplicate = run["run_id"] in state["seen"]
        _register_identity(entry, state)
        if plan_mismatch:
            run_set["mismatched"].append(
                {
                    "trial_id": run["trial_id"],
                    "run_id": run["run_id"],
                    "path": str(entry.get("path")),
                    "detail": RUN_PLAN_MISMATCH,
                }
            )
            rejected.add(run["trial_id"])
        elif not duplicate:
            by_trial.setdefault(run["trial_id"], []).append(entry)
    for rej in rejections:
        trial_id, reason = rej.get("trial_id"), rej.get("reason")
        slot = by_slot.get(trial_id)
        _register_identity(
            {"run": {"trial_id": trial_id, "run_id": rej.get("run_id")}, "path": rej.get("path")},
            state,
        )
        if reason == UNPLANNED_TRIAL:
            run_set["unplanned"].append(
                {
                    "trial_id": trial_id,
                    "run_id": rej.get("run_id"),
                    "path": rej.get("path"),
                    "detail": "unplanned_run_present",
                    "error": rej.get("error"),
                }
            )
            continue
        if slot is None:
            canonical = reason if reason in REJECTION_CLASSIFICATIONS else HISTORY_IDENTITY_ERROR
            append_diagnostic(
                diagnostics,
                canonical,
                trial_id=trial_id,
                run_id=rej.get("run_id"),
                path=rej.get("path"),
                detail=rej.get("detail"),
                error=rej.get("error"),
            )
            continue
        rejected.add(slot.trial_id)
        run_set["observed_runs"].append(
            {**slot_label(slot), "run_id": rej.get("run_id"), "path": rej.get("path")}
        )
        if reason == DUPLICATE_ATTEMPT:
            _record_duplicate(
                run_set,
                state["duplicate_paths"],
                slot.trial_id,
                rej.get("run_id"),
                rej.get("path"),
                rej.get("detail") or "duplicate_trial_attempt",
            )
        else:
            run_set["mismatched"].append(
                {
                    "trial_id": slot.trial_id,
                    "run_id": rej.get("run_id"),
                    "path": rej.get("path"),
                    "detail": RUN_PLAN_MISMATCH
                    if reason == RUN_PLAN_MISMATCH
                    else (rej.get("detail") or "run_unreadable"),
                    "error": rej.get("error"),
                }
            )
    extra_rejections = [
        {
            "reason": RUN_PLAN_MISMATCH if r["detail"] == RUN_PLAN_MISMATCH else HISTORY_IDENTITY_ERROR,
            **r,
        }
        for r in run_set["mismatched"]
    ]
    extra_rejections += [{"reason": UNPLANNED_TRIAL, **r} for r in run_set["unplanned"]]
    extra_rejections += [
        {"reason": DUPLICATE_ATTEMPT, **r}
        for r in run_set["duplicates"]
        if r["detail"] == "duplicate_run_id"
    ]
    history_stop = comparison_history_stop(plan, runs, [*rejections, *extra_rejections])
    selected: dict[str, JSONRecord] = {}
    for slot in slots:
        if slot.trial_id in rejected:
            continue
        attempts = by_trial.get(slot.trial_id, [])
        if not attempts:
            run_set["missing"].append(slot_label(slot))
        elif len(attempts) != 1:
            run_set["duplicates"].append(
                {
                    "trial_id": slot.trial_id,
                    "run_ids": [e["run"]["run_id"] for e in attempts],
                    "detail": "multiple_attempts",
                }
            )
        else:
            selected[slot.trial_id] = attempts[0]
    stop_trial_id = None if history_stop is None else history_stop.get("trial_id")
    if stop_trial_id is not None:
        pos = {tid: i for i, tid in enumerate(run_set["expected_trials"])}
        if (stop_index := pos.get(stop_trial_id)) is not None:
            run_set["missing"] = [r for r in run_set["missing"] if pos.get(r["trial_id"], -1) <= stop_index]
    for row in run_set["missing"]:
        append_diagnostic(diagnostics, PLANNED_RUN_MISSING, trial_id=row["trial_id"], workload_id=row["workload_id"])
    for row in run_set["unplanned"]:
        append_diagnostic(
            diagnostics,
            UNPLANNED_TRIAL,
            trial_id=row["trial_id"],
            run_id=row["run_id"],
            detail=row.get("detail") or "unplanned_run_present",
            error=row.get("error"),
        )
    for row in run_set["mismatched"]:
        append_diagnostic(
            diagnostics,
            RUN_PLAN_MISMATCH if row["detail"] == RUN_PLAN_MISMATCH else HISTORY_IDENTITY_ERROR,
            trial_id=row["trial_id"],
            run_id=row["run_id"],
            detail=row["detail"],
            error=row.get("error"),
        )
    for row in run_set["duplicates"]:
        append_diagnostic(
            diagnostics, DUPLICATE_ATTEMPT, trial_id=row["trial_id"], run_id=row.get("run_id"), detail=row["detail"]
        )
    _service_diagnostics(slots, selected, diagnostics)
    handoff = _handoff_rows(slots, selected, diagnostics)
    if history_stop is not None:
        append_diagnostic(
            diagnostics,
            history_stop["reason"],
            trial_id=history_stop.get("trial_id"),
            run_id=history_stop.get("run_id"),
            detail=history_stop.get("detail"),
            error=history_stop.get("error"),
        )
    return {
        "run_set": run_set,
        "handoff": {
            "slots": handoff,
            "blockers": [r for r in handoff if r["status"] not in ("ok", "not_checked", "not_selected")],
        },
        "history_stop": history_stop,
        "bundles": _bundle_groups(plan, slots, selected),
        "diagnostics": diagnostics,
    }
