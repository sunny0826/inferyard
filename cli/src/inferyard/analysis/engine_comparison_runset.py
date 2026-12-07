"""Frozen v2 run-set classification, handoff, service, bundle and stop assembly (ADR 057c)."""

from __future__ import annotations

from collections.abc import Mapping, Sequence
from dataclasses import dataclass, field

from inferyard.analysis.engine_comparison_v2 import (
    DUPLICATE_ATTEMPT, HISTORY_IDENTITY_ERROR, REJECTION_CLASSIFICATIONS, RUN_PLAN_MISMATCH,
    UNPLANNED_TRIAL, comparison_history_stop,
)
from inferyard.config.comparison_plan import Slot
from inferyard.contracts.json_digest import JSONRecord, JSONValue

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
        "trial_id": slot.trial_id, "workload_id": slot.workload_id, "block": slot.block,
        "side": slot.side, "bundle_key": slot.bundle_key,
    }


def _service_identity(entry: JSONRecord) -> tuple[int, int] | None:
    try:
        svc = entry["identity"]["local_engine"]["binding"]["service"]
    except (KeyError, TypeError):
        return None
    if not isinstance(svc, Mapping):
        return None
    pid, start_ticks = svc.get("pid"), svc.get("start_ticks")
    if (
        isinstance(pid, bool) or not isinstance(pid, int)
        or isinstance(start_ticks, bool) or not isinstance(start_ticks, int)
    ):
        return None
    return pid, start_ticks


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
                diagnostics, reason, trial_id=slot.trial_id, run_id=entry["run"]["run_id"],
                workload_id=slot.workload_id,
            )
        elif svc in seen:
            append_diagnostic(
                diagnostics, SERVICE_NOT_REPLACED, trial_id=slot.trial_id,
                run_id=entry["run"]["run_id"], detail=f"same_process_as:{seen[svc]}",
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
                "bundle_sha256": workloads[slot.workload_id]["bundle"]["sha256"], "left": [],
                "right": [], "blocks": [],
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
            by_key_block.setdefault((slot.bundle_key, block), str(run_id))
    for key, group in groups.items():
        for pair in range(1, block_count // 2 + 1):
            left_block, right_block = pair * 2 - 1, pair * 2
            group["blocks"].append(
                {
                    "pair": pair, "left_block": left_block, "right_block": right_block,
                    "left_run_id": by_key_block.get((key, left_block)),
                    "right_run_id": by_key_block.get((key, right_block)),
                }
            )
    return groups


@dataclass
class _RunSetState:
    run_set: JSONRecord
    seen: dict[str, JSONRecord] = field(default_factory=dict)
    rejected: set[str] = field(default_factory=set)
    duplicate_paths: set[tuple[str | None, str]] = field(default_factory=set)


def _record_duplicate(
    state: _RunSetState, trial_id: JSONValue, run_id: JSONValue, path: JSONValue, detail: str
) -> None:
    key = (run_id if isinstance(run_id, str) else None, str(path))
    if key not in state.duplicate_paths:
        state.duplicate_paths.add(key)
        state.run_set["duplicates"].append(
            {"trial_id": trial_id, "run_id": run_id, "path": str(path), "detail": detail}
        )


def _register_identity(entry: JSONRecord, state: _RunSetState) -> None:
    run = entry["run"]
    if not isinstance(run_id := run["run_id"], str):
        return
    if run_id in state.seen:
        for item in (state.seen[run_id], entry):
            _record_duplicate(state, item["run"]["trial_id"], run_id, item.get("path"), "duplicate_run_id")
            state.rejected.add(str(item["run"]["trial_id"]))
        return
    state.seen[run_id] = entry


def _classify_runs(
    plan: JSONRecord, by_slot: dict[str, Slot], runs: list[JSONRecord], state: _RunSetState
) -> dict[str, list[JSONRecord]]:
    by_trial: dict[str, list[JSONRecord]] = {}
    experiment, run_set = plan["experiment"], state.run_set
    for entry in runs:
        run = entry["run"]
        trial_id = str(run["trial_id"])
        slot = by_slot.get(trial_id)
        label: JSONRecord = {
            "trial_id": run["trial_id"], "run_id": run["run_id"], "path": str(entry.get("path")),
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
            state.rejected.add(trial_id)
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
        duplicate = run["run_id"] in state.seen
        _register_identity(entry, state)
        if plan_mismatch:
            run_set["mismatched"].append(
                {
                    "trial_id": run["trial_id"], "run_id": run["run_id"],
                    "path": str(entry.get("path")), "detail": RUN_PLAN_MISMATCH,
                }
            )
            state.rejected.add(trial_id)
        elif not duplicate:
            by_trial.setdefault(trial_id, []).append(entry)
    return by_trial


def _classify_rejections(
    by_slot: dict[str, Slot], rejections: Sequence[JSONRecord], state: _RunSetState, diagnostics: list[JSONRecord]
) -> None:
    run_set = state.run_set
    for rej in rejections:
        trial_id, reason = rej.get("trial_id"), rej.get("reason")
        slot = by_slot.get(trial_id) if isinstance(trial_id, str) else None
        _register_identity(
            {"run": {"trial_id": trial_id, "run_id": rej.get("run_id")}, "path": rej.get("path")},
            state,
        )
        if reason == UNPLANNED_TRIAL:
            run_set["unplanned"].append(
                {
                    "trial_id": trial_id, "run_id": rej.get("run_id"), "path": rej.get("path"),
                    "detail": "unplanned_run_present", "error": rej.get("error"),
                }
            )
            continue
        if slot is None:
            canonical = reason if isinstance(reason, str) and reason in REJECTION_CLASSIFICATIONS else HISTORY_IDENTITY_ERROR
            append_diagnostic(
                diagnostics, canonical, trial_id=trial_id, run_id=rej.get("run_id"),
                path=rej.get("path"), detail=rej.get("detail"), error=rej.get("error"),
            )
            continue
        state.rejected.add(slot.trial_id)
        run_set["observed_runs"].append(
            {**slot_label(slot), "run_id": rej.get("run_id"), "path": rej.get("path")}
        )
        if reason == DUPLICATE_ATTEMPT:
            detail = rej.get("detail")
            _record_duplicate(
                state, slot.trial_id, rej.get("run_id"), rej.get("path"),
                detail if isinstance(detail, str) and detail else "duplicate_trial_attempt",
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


def _extra_rejections(run_set: JSONRecord) -> list[JSONRecord]:
    rows: list[JSONRecord] = [
        {"reason": RUN_PLAN_MISMATCH if r["detail"] == RUN_PLAN_MISMATCH else HISTORY_IDENTITY_ERROR, **r}
        for r in run_set["mismatched"]
    ]
    rows += [{"reason": UNPLANNED_TRIAL, **r} for r in run_set["unplanned"]]
    rows += [
        {"reason": DUPLICATE_ATTEMPT, **r}
        for r in run_set["duplicates"]
        if r["detail"] == "duplicate_run_id"
    ]
    return rows


def _select_slot_attempts(
    slots: tuple[Slot, ...], by_trial: dict[str, list[JSONRecord]],
    state: _RunSetState, history_stop: JSONRecord | None,
) -> dict[str, JSONRecord]:
    selected: dict[str, JSONRecord] = {}
    run_set = state.run_set
    for slot in slots:
        if slot.trial_id in state.rejected:
            continue
        attempts = by_trial.get(slot.trial_id, [])
        if not attempts:
            run_set["missing"].append(slot_label(slot))
        elif len(attempts) != 1:
            run_set["duplicates"].append(
                {
                    "trial_id": slot.trial_id, "run_ids": [e["run"]["run_id"] for e in attempts],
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
    return selected


def _collect_run_set_diagnostics(
    slots: tuple[Slot, ...], run_set: JSONRecord, selected: dict[str, JSONRecord],
    history_stop: JSONRecord | None, diagnostics: list[JSONRecord],
) -> list[JSONRecord]:
    for row in run_set["missing"]:
        append_diagnostic(diagnostics, PLANNED_RUN_MISSING, trial_id=row["trial_id"], workload_id=row["workload_id"])
    for row in run_set["unplanned"]:
        append_diagnostic(
            diagnostics, UNPLANNED_TRIAL, trial_id=row["trial_id"], run_id=row["run_id"],
            detail=row.get("detail") or "unplanned_run_present", error=row.get("error"),
        )
    for row in run_set["mismatched"]:
        append_diagnostic(
            diagnostics,
            RUN_PLAN_MISMATCH if row["detail"] == RUN_PLAN_MISMATCH else HISTORY_IDENTITY_ERROR,
            trial_id=row["trial_id"], run_id=row["run_id"], detail=row["detail"],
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
            diagnostics, str(history_stop["reason"]), trial_id=history_stop.get("trial_id"),
            run_id=history_stop.get("run_id"), detail=history_stop.get("detail"),
            error=history_stop.get("error"),
        )
    return handoff


def build_run_set(
    plan: JSONRecord, slots: tuple[Slot, ...], runs: list[JSONRecord],
    rejections: tuple[JSONRecord, ...] | list[JSONRecord], *, plan_hash_ok: bool,
) -> JSONRecord:
    diagnostics: list[JSONRecord] = []
    if not plan_hash_ok:
        append_diagnostic(diagnostics, PLAN_HASH_MISMATCH, detail="batch_plan_mismatch")
    run_set: JSONRecord = {
        "expected_trials": [s.trial_id for s in slots], "observed_runs": [], "missing": [],
        "unplanned": [], "mismatched": [], "duplicates": [],
    }
    by_slot = {s.trial_id: s for s in slots}
    state = _RunSetState(run_set=run_set)
    by_trial = _classify_runs(plan, by_slot, runs, state)
    _classify_rejections(by_slot, rejections, state, diagnostics)
    history_stop = comparison_history_stop(plan, runs, [*rejections, *_extra_rejections(run_set)])
    selected = _select_slot_attempts(slots, by_trial, state, history_stop)
    handoff = _collect_run_set_diagnostics(slots, run_set, selected, history_stop, diagnostics)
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
