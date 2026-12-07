"""Frozen batch history validation, single-run verification/projection, and comparison stops."""

from __future__ import annotations

import os

from collections.abc import Callable
from copy import deepcopy
from dataclasses import dataclass
from pathlib import Path
from typing import Protocol

from inferyard.analysis.engine_comparison_v2 import (
    DUPLICATE_ATTEMPT, HISTORY_IDENTITY_ERROR, REJECTION_CLASSIFICATIONS, RUN_PLAN_MISMATCH,
    UNPLANNED_TRIAL, comparison_history_stop,
)
from inferyard.analysis.ledger import read_run_projection, read_trial
from inferyard.config.loader import LoadedConfig
from inferyard.contracts.json_digest import validate_batch_envelope, JSONRecord, JSONValue
from inferyard.contracts.engine_profiles import is_local
from inferyard.contracts.validation import validate_document
from inferyard.errors import ContractError, EvidenceError, UnsupportedFormat
from inferyard.evidence.storage import read_json
from inferyard.evidence.trial_evidence import cached_projection_evidence, verify_reference

_READ_ERRORS = (EvidenceError, ContractError, UnsupportedFormat, OSError, ValueError, KeyError, TypeError, IndexError)


def _args_without_endpoint(args: list[str]) -> list[str]:
    result, i = [], 0
    while i < len(args):
        if args[i] in ("--host", "--port", "-p"):
            i += 2
            continue
        if not args[i].startswith(("--host=", "--port=", "-p=")):
            result.append(args[i])
        i += 1
    return result


type RunRecord = dict[str, JSONValue | os.PathLike[str]]


def immutable_config(config: JSONRecord) -> JSONRecord:
    value = deepcopy(config)
    value.pop("endpoint")
    engine = value["engine"]
    assert isinstance(engine, dict)
    engine["startup_args"] = _args_without_endpoint(engine["startup_args"])
    value["bundle"].pop("path")
    return value


@dataclass(frozen=True, slots=True)
class HistoryContext:
    root: Path
    plan: JSONRecord
    loaded: dict[str, LoadedConfig]
    metadata: JSONRecord
    full_verification: bool
    retain_binding: bool


@dataclass(frozen=True, slots=True)
class HistoryOptions:
    source_identity: str | None = None
    full_verification: bool = True


@dataclass(frozen=True, slots=True)
class RunRead:
    path: Path
    data: RunRecord | None = None
    code: str | None = None
    error: Exception | None = None
    trial_id: str | None = None
    run_id: str | None = None
    classification: str | None = None
    detail: str | None = None


class HistoryLoader(Protocol):
    def __call__(
        self, root: Path, plan: JSONRecord, loaded: dict[str, LoadedConfig], **options: JSONValue
    ) -> list[RunRecord]: ...


@dataclass(frozen=True, slots=True)
class HistoryLoadOptions:
    source_identity: str
    history_loader: HistoryLoader


def _rejected(
    path: Path, code: str, run: JSONRecord | None = None, *, classification: str | None = None, detail: str | None = None
) -> RunRead:
    return RunRead(
        path, code=code, trial_id=None if run is None else run.get("trial_id"),
        run_id=None if run is None else run.get("run_id"), classification=classification or code,
        detail=detail or code,
    )


def _identity_classification(run: JSONRecord, plan: JSONRecord) -> tuple[str | None, str | None]:
    if run["trial_id"] not in {t["trial_id"] for t in plan["trials"]}:
        return UNPLANNED_TRIAL, None
    exp = plan["experiment"]
    if (
        run["plan_sha256"] != plan["plan_sha256"]
        or run["experiment_id"] != exp["experiment_id"]
        or run["definition_versions"] != exp["definition_versions"]
    ):
        return RUN_PLAN_MISMATCH, RUN_PLAN_MISMATCH
    return None, None


def _failure_identity(path: Path, plan: JSONRecord) -> RunRead | None:
    try:
        reads = cached_projection_evidence(path.resolve())
        if reads.layout_version != 2:
            raise EvidenceError("identity_fallback_requires_layout2")
        run = reads.input("run")
        reads.input("selection")
        classification, detail = _identity_classification(run, plan)
    except _READ_ERRORS:
        return None
    reason = classification or HISTORY_IDENTITY_ERROR
    return _rejected(path, reason, run, classification=reason, detail=detail)


def _load_run(path: Path, context: HistoryContext) -> tuple[JSONRecord, JSONRecord]:
    meta: JSONRecord = {}
    if context.full_verification:
        data = read_trial(path, metadata=meta)
        data.update(manifest_sealed=meta["manifest"] is not None, service_drain=meta.get("service_drain"))
        if is_local(data["config"]):
            data["identity"] = meta["identity"]
    else:
        data = read_run_projection(path)
        data["manifest_sealed"] = data.get("manifest_sealed", False)
    try:
        validate_document("run", data["run"])
        validate_document("selection", data["selection"])
    except ContractError as exc:
        raise EvidenceError("invalid_trial_input") from exc
    return data, meta


def _identity_code(data: JSONRecord, context: HistoryContext) -> str | None:
    run, exp = data["run"], context.plan["experiment"]
    if context.metadata["plan_sha256"] != context.plan["plan_sha256"]:
        return "batch_plan_identity_mismatch"
    if (
        run["plan_sha256"] != context.plan["plan_sha256"]
        or run["experiment_id"] != exp["experiment_id"]
        or run["definition_versions"] != exp["definition_versions"]
        or run["trial_id"] not in {t["trial_id"] for t in context.plan["trials"]}
    ):
        return "batch_run_identity_mismatch"
    if run["diagnostic"] != context.metadata["diagnostic"]:
        return "batch_diagnostic_mode_changed"
    return None


def _binding(
    path: Path, data: JSONRecord, trial_metadata: JSONRecord, context: HistoryContext
) -> tuple[JSONRecord | None, bool, str | None]:
    evidence = trial_metadata["evidence"] if context.full_verification else cached_projection_evidence(path)
    binding, sealed = evidence.observation("service_binding", stage="prepare"), False
    if binding is not None:
        if binding.get("effective_endpoint") != data["config"]["endpoint"]:
            return binding, False, "service_binding_differs_from_execution"
        ref = evidence.observation_reference("service_binding", stage="prepare")
        if evidence.manifest is not None:
            if ref["path"] not in evidence.manifest["files"]:
                return binding, False, "service_binding_not_sealed"
            verify_reference(path, ref, reads=evidence if context.full_verification else None)
            sealed = True
    elif data["summary"]["counts"]["executed"] or evidence.manifest is not None:
        return binding, False, "service_binding_missing"
    return binding, sealed, None


def _matches_frozen_inputs(data: JSONRecord, run: JSONRecord, context: HistoryContext) -> bool:
    trial = next(t for t in context.plan["trials"] if t["trial_id"] == run["trial_id"])
    base = context.loaded[trial["workload_id"]]
    return immutable_config(data["config"]) == immutable_config(base.config.to_dict()) and data["bundle"] == base.bundle.to_dict()


def _read_run(path: Path, context: HistoryContext) -> RunRead:
    if not path.is_dir() or path.is_symlink():
        return _rejected(path, "unexpected_batch_entry")
    data, trial_metadata = _load_run(path, context)
    run = data["run"]
    if (code := _identity_code(data, context)) is not None:
        classification, detail = _identity_classification(run, context.plan)
        return _rejected(path, code, run, classification=classification or code, detail=detail or code)
    binding, sealed, code = _binding(path, data, trial_metadata, context)
    if code is not None:
        return _rejected(path, code, run)
    if not _matches_frozen_inputs(data, run, context):
        return _rejected(path, "batch_frozen_inputs_changed", run)
    record: RunRecord = {**data, "path": path}
    if context.retain_binding:
        record.update(service_binding=binding if sealed else None, service_binding_sealed=sealed)
    return RunRead(path, data=record)


def _resume_parent_code(tid: str, current: RunRecord, by_id: dict[str, RunRecord]) -> str | None:
    run = current["run"]
    if run["parent_run_id"] is None:
        return None
    parent = by_id.get(run["parent_run_id"])
    if parent is None or current["selection"]["parent_events_sha256"] != parent["events_sha256"]:
        return "parent_events_changed_or_missing"
    if run["relation"] != "resume":
        return None
    expected = [r["case_id"] for r in parent["requests"] if r["execution_state"] == "not_executed"]
    if parent["run"]["trial_id"] != tid or current["selection"]["case_ids"] != expected:
        return "resume_replaces_attempted_cases"
    return None


def _ordered_group(
    tid: str, group: list[RunRecord], by_id: dict[str, RunRecord]
) -> tuple[list[RunRecord], str | None]:
    roots = [d for d in group if d["run"]["relation"] != "resume"]
    if len(roots) != 1:
        return [], "trial_history_has_multiple_or_missing_roots"
    ordered, current, visited = [], roots[0], set()
    while current is not None:
        run_id = current["run"]["run_id"]
        if run_id in visited:
            return [], "cyclic_resume_history"
        visited.add(run_id)
        if (code := _resume_parent_code(tid, current, by_id)) is not None:
            return [], code
        children = [d for d in group if d["run"]["parent_run_id"] == run_id]
        if len(children) > 1:
            return [], "branched_resume_history"
        ordered.append(current)
        current = children[0] if children else None
    return (ordered, None) if len(visited) == len(group) else ([], "disconnected_resume_history")


@dataclass(frozen=True, slots=True)
class _RunIdentity:
    path: Path
    run_id: str | None
    trial_id: str | None


@dataclass(slots=True)
class _CollectState:
    by_id: dict[str, RunRecord]
    groups: dict[str, list[RunRecord]]
    on_error: Callable[[RunRead], None]
    reported_duplicates: set[str]
    seen: dict[str, _RunIdentity]


def _register_identity(state: _CollectState, identity: _RunIdentity) -> bool:
    if identity.run_id is None:
        return False
    if identity.run_id in state.seen:
        to_report = [identity]
        if identity.run_id not in state.reported_duplicates:
            state.reported_duplicates.add(identity.run_id)
            to_report.insert(0, state.seen[identity.run_id])
        for item in to_report:
            state.on_error(_rejected(
                item.path, "batch_run_identity_mismatch", {"run_id": item.run_id, "trial_id": item.trial_id},
                classification=DUPLICATE_ATTEMPT, detail="duplicate_run_id",
            ))
        return True
    state.seen[identity.run_id] = identity
    return False


def _collect_run(path: Path, context: HistoryContext, state: _CollectState) -> None:
    try:
        outcome = _read_run(path, context)
    except _READ_ERRORS as exc:
        if (identity := _failure_identity(path, context.plan)) is None:
            state.on_error(RunRead(path, error=exc))
            return
        detail = str(exc) or identity.detail if identity.classification == HISTORY_IDENTITY_ERROR else identity.detail
        _register_identity(state, _RunIdentity(path, identity.run_id, identity.trial_id))
        state.on_error(RunRead(
            path, code=identity.code, error=exc, trial_id=identity.trial_id,
            run_id=identity.run_id, classification=identity.classification, detail=detail,
        ))
        return
    if outcome.code is not None or outcome.error is not None:
        _register_identity(state, _RunIdentity(outcome.path, outcome.run_id, outcome.trial_id))
        state.on_error(outcome)
        return
    if outcome.data is None:
        state.on_error(RunRead(path, error=EvidenceError("invalid_run_projection")))
        return
    run = outcome.data["run"]
    run_id, trial_id = str(run["run_id"]), str(run["trial_id"])
    if not _register_identity(state, _RunIdentity(path, run_id, trial_id)):
        state.by_id[run_id] = outcome.data
        state.groups[trial_id].append(outcome.data)


def _collect_history(context: HistoryContext, on_error: Callable[[RunRead], None]) -> list[RunRecord]:
    state = _CollectState({}, {t["trial_id"]: [] for t in context.plan["trials"]}, on_error, set(), {})
    for path in sorted((context.root / "runs").iterdir()):
        _collect_run(path, context, state)
    ordered = []
    for tid, group in state.groups.items():
        if not group:
            continue
        group_ordered, code = _ordered_group(tid, group, state.by_id)
        if code is not None:
            first = group[0]
            classification = DUPLICATE_ATTEMPT if code == "trial_history_has_multiple_or_missing_roots" else HISTORY_IDENTITY_ERROR
            on_error(RunRead(first["path"], code=code, trial_id=tid, run_id=first["run"]["run_id"], classification=classification, detail=code))
        else:
            ordered.extend(group_ordered)
    return ordered


def _history_scope(root: Path) -> JSONRecord:
    metadata = read_json(root / "batch.json")
    validate_batch_envelope(metadata)
    return metadata


def _raise_history_error(outcome: RunRead) -> None:
    if outcome.error is not None:
        raise outcome.error
    raise EvidenceError(outcome.code)


def history(
    root: Path, plan: JSONRecord, loaded: dict[str, LoadedConfig], *,
    allow_tool_change: bool = False, source_identity: str | None = None, full_verification: bool = False,
) -> list[RunRecord]:
    del allow_tool_change, source_identity
    return _collect_history(HistoryContext(root, plan, loaded, _history_scope(root), full_verification, False), _raise_history_error)


def history_diagnostics(
    root: Path, plan: JSONRecord, loaded: dict[str, LoadedConfig], options: HistoryOptions | None = None,
) -> tuple[list[RunRecord], list[JSONRecord]]:
    """Collect per-run rejection reasons for comparison readers (fail-fast stays in history)."""
    opts = options or HistoryOptions()
    ctx = HistoryContext(root, plan, loaded, _history_scope(root), opts.full_verification, True)
    diagnostics: list[JSONRecord] = []

    def collect(outcome: RunRead) -> None:
        exc = outcome.error
        reason = outcome.classification or outcome.code
        diagnostics.append({
            "reason": reason if reason in REJECTION_CLASSIFICATIONS else HISTORY_IDENTITY_ERROR,
            "path": str(outcome.path), "trial_id": outcome.trial_id, "run_id": outcome.run_id,
            "error": None if exc is None else {"type": type(exc).__name__, "reason": str(exc)},
            "detail": outcome.detail or outcome.code,
        })

    return _collect_history(ctx, collect), diagnostics


def load_plan_history(
    root: Path, plan: JSONRecord, loaded: dict[str, LoadedConfig], *, options: HistoryLoadOptions,
) -> tuple[list[RunRecord], JSONRecord | None]:
    from inferyard.analysis.engine_comparison_v2 import is_comparison_plan

    if not is_comparison_plan(plan):
        return options.history_loader(root, plan, loaded, source_identity=options.source_identity), None
    runs, rejections = history_diagnostics(
        root, plan, loaded, HistoryOptions(source_identity=options.source_identity, full_verification=False)
    )
    return runs, comparison_history_stop(plan, runs, rejections)


def _v2_fail(
    plan: JSONRecord | None, plan_path: Path, reason: str, detail: str, *,
    exc: Exception | None = None, include_type: bool = True, plan_hash_ok: bool | None = None,
) -> JSONRecord:
    from inferyard.analysis.engine_comparison_v2 import empty_comparison_document

    payload: JSONRecord = {"reason": reason, "detail": detail}
    if exc is not None:
        payload["error"] = (
            {"type": type(exc).__name__, "reason": str(exc)}
            if include_type
            else {"reason": str(exc) or type(exc).__name__}
        )
    kw = {"plan_hash_ok": plan_hash_ok} if plan_hash_ok is not None else {}
    return empty_comparison_document(plan, plan_path, payload, **kw)


def derive_comparison_v2(plan_path: Path | str, batch_root: Path | str) -> tuple[JSONRecord, list[RunRecord]]:
    """Read one batch and retain the verified run data used for v2 metrics."""
    from inferyard.analysis.engine_comparison_v2 import PLAN_REQUIRED, evaluate_comparison
    from inferyard.config.comparison_plan import validate_comparison_plan
    from inferyard.config.plan_inputs import read_frozen_plan
    from inferyard.contracts.json_digest import validate_batch_envelope
    from inferyard.errors import UnsupportedFormat

    errs = (EvidenceError, ContractError, UnsupportedFormat, OSError, ValueError, TypeError, KeyError, IndexError)
    path = Path(plan_path)
    plan_path, root = (path / "plan.json" if path.is_dir() else path), Path(batch_root).resolve()
    try:
        plan, loaded = read_frozen_plan(plan_path)
    except errs as exc:
        return _v2_fail(None, plan_path, PLAN_REQUIRED, "plan_unreadable", exc=exc), []
    try:
        validate_comparison_plan(plan, loaded)
    except (ContractError, KeyError, TypeError, ValueError) as exc:
        return _v2_fail(plan, plan_path, PLAN_REQUIRED, str(exc), exc=exc), []
    try:
        metadata = read_json(root / "batch.json")
        validate_batch_envelope(metadata)
    except errs as exc:
        return _v2_fail(plan, plan_path, HISTORY_IDENTITY_ERROR, "batch_envelope_invalid", exc=exc, include_type=False), []
    plan_hash_ok, runs_root = metadata["plan_sha256"] == plan["plan_sha256"], root / "runs"
    if not runs_root.is_dir() or runs_root.is_symlink():
        return _v2_fail(plan, plan_path, HISTORY_IDENTITY_ERROR, "batch_runs_invalid", plan_hash_ok=plan_hash_ok), []
    try:
        runs, errors = history_diagnostics(root, plan, loaded)
    except (EvidenceError, ContractError, OSError, ValueError, TypeError) as exc:
        return _v2_fail(plan, plan_path, HISTORY_IDENTITY_ERROR, "batch_history_unreadable", exc=exc, plan_hash_ok=plan_hash_ok), []
    return evaluate_comparison(plan, runs, plan_path=plan_path, plan_hash_ok=plan_hash_ok, evidence_errors=errors), runs
