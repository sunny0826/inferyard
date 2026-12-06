"""Read a frozen comparison plan and batch into the internal v2 run set.

The reader validates the whole batch first and selects runs by frozen slot order.
"""

from __future__ import annotations

from pathlib import Path

from inferyard.analysis.comparison_history import HISTORY_IDENTITY_ERROR
from inferyard.analysis.engine_comparison_v2 import (
    PLAN_REQUIRED,
    empty_comparison_document,
    evaluate_comparison,
)
from inferyard.config.comparison_plan import validate_comparison_plan
from inferyard.config.plan_inputs import read_frozen_plan
from inferyard.contracts.batch_envelope import validate_batch_envelope
from inferyard.contracts.comparison_types import JSONRecord
from inferyard.errors import ContractError, EvidenceError, UnsupportedFormat
from inferyard.evidence.storage import read_json
from inferyard.runtime.batch_state import history_diagnostics

_ERRORS = (EvidenceError, ContractError, UnsupportedFormat, OSError, ValueError, TypeError, KeyError, IndexError)


def _fail(
    plan: JSONRecord | None,
    plan_path: Path,
    reason: str,
    detail: str,
    *,
    exc: Exception | None = None,
    include_type: bool = True,
    plan_hash_ok: bool | None = None,
) -> JSONRecord:
    payload: JSONRecord = {"reason": reason, "detail": detail}
    if exc is not None:
        payload["error"] = (
            {"type": type(exc).__name__, "reason": str(exc)}
            if include_type
            else {"reason": str(exc) or type(exc).__name__}
        )
    kw = {"plan_hash_ok": plan_hash_ok} if plan_hash_ok is not None else {}
    return empty_comparison_document(plan, plan_path, payload, **kw)


def derive_comparison_v2(
    plan_path: Path | str, batch_root: Path | str
) -> tuple[JSONRecord, list[JSONRecord]]:
    """Read one batch and retain the verified run data used for v2 metrics."""
    path = Path(plan_path)
    plan_path = path / "plan.json" if path.is_dir() else path
    root = Path(batch_root).resolve()
    try:
        plan, loaded = read_frozen_plan(plan_path)
    except _ERRORS as exc:
        return _fail(None, plan_path, PLAN_REQUIRED, "plan_unreadable", exc=exc), []
    try:
        validate_comparison_plan(plan, loaded)
    except (ContractError, KeyError, TypeError, ValueError) as exc:
        return _fail(plan, plan_path, PLAN_REQUIRED, str(exc), exc=exc), []
    try:
        metadata = read_json(root / "batch.json")
        validate_batch_envelope(metadata)
    except _ERRORS as exc:
        return _fail(plan, plan_path, HISTORY_IDENTITY_ERROR, "batch_envelope_invalid", exc=exc, include_type=False), []
    plan_hash_ok = metadata["plan_sha256"] == plan["plan_sha256"]
    runs_root = root / "runs"
    if not runs_root.is_dir() or runs_root.is_symlink():
        return _fail(plan, plan_path, HISTORY_IDENTITY_ERROR, "batch_runs_invalid", plan_hash_ok=plan_hash_ok), []
    try:
        runs, errors = history_diagnostics(root, plan, loaded)
    except (EvidenceError, ContractError, OSError, ValueError, TypeError) as exc:
        return _fail(plan, plan_path, HISTORY_IDENTITY_ERROR, "batch_history_unreadable", exc=exc, plan_hash_ok=plan_hash_ok), []
    return (
        evaluate_comparison(
            plan, runs, plan_path=plan_path, plan_hash_ok=plan_hash_ok, evidence_errors=errors
        ),
        runs,
    )
