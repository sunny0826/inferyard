"""Unattended, resumable matrix execution: admission, smoke gate, trials, report, summary."""

from __future__ import annotations

import json
import platform
import shutil
import sys
from collections.abc import Awaitable, Callable
from dataclasses import dataclass
from pathlib import Path
from typing import TYPE_CHECKING, TypedDict

from inferyard import SCHEMA_VERSION, __version__
from inferyard._io import atomic_write_json, now_iso as _now
from inferyard.contracts.validation import validate_document
from inferyard.matrix.plan import Trial, expand, load_plan
from inferyard.matrix.preflight import Probes, admit
from inferyard.matrix.trial import TrialOutcome, unsupported_trial_reason

if TYPE_CHECKING:
    from inferyard.contracts.json_digest import JSONRecord


class _MatrixState(TypedDict):
    started_at: str
    trials: dict[str, JSONRecord]
    smoke: dict[str, JSONRecord]

MAX_REPORT_TRIALS = 100
NODE_STATE = ".node-state"
OUTPUT_LOCK = ".matrix.lock"
MATRIX_LOG = "matrix.log"
STARTED_MARKER = "[matrix] started"
START_TOKEN_ENV = "INFERYARD_MATRIX_START_TOKEN"
PRIVATE_ENTRIES = frozenset({NODE_STATE, OUTPUT_LOCK, MATRIX_LOG})
BLOCKING_REASONS = frozenset({"host_lock_unavailable"})
TERMINAL = ("done", "failed", "smoke_blocked")
EXIT_CODES = {"complete": 0, "partial": 3, "blocked": 2}

TrialRunner = Callable[[Path, dict], Awaitable[TrialOutcome]]
ReportExporter = Callable[[list[str], Path], str]


class MatrixBlocked(Exception):
    def __init__(self, reason: str):
        super().__init__(reason)
        self.reason = reason


@dataclass(frozen=True, slots=True)
class MatrixDeps:
    run_trial: TrialRunner
    export_report: ReportExporter
    probes: Probes = Probes()
    settle_seconds: float = 5.0


def _log(message: str) -> None:
    print(f"[matrix] {message}", file=sys.stderr, flush=True)


def _canonical(value) -> str:
    return json.dumps(value, ensure_ascii=False, sort_keys=True, separators=(",", ":"))


def _write_json(path: Path, value) -> None:
    atomic_write_json(path, value, mode=None, sync_parent=False)


def acquire_output_lock(out: Path, *, wait: float = 0.0) -> int:
    """Hold an exclusive OS lock on the output directory for the whole command lifetime.

    `wait` tolerates momentary status probes, which take and release the same lock.
    """
    import os
    import time

    from inferyard.runtime.lock import _lock

    out.mkdir(parents=True, exist_ok=True)
    fd = os.open(out / OUTPUT_LOCK, os.O_RDWR | os.O_CREAT, 0o600)
    deadline = time.monotonic() + wait
    while True:
        try:
            _lock(fd)
            return fd
        except OSError:
            if time.monotonic() >= deadline:
                os.close(fd)
                raise MatrixBlocked("matrix_already_running") from None
            time.sleep(0.05)


def output_running(out: Path) -> bool:
    """A live `matrix run` holds the output lock; probing never creates the directory."""
    import os

    from inferyard.runtime.lock import _lock

    if not (out / OUTPUT_LOCK).is_file():
        return False
    try:
        fd = acquire_output_lock(out)
    except MatrixBlocked:
        return True
    _lock(fd, release=True)
    os.close(fd)
    return False


def _open_output(plan: JSONRecord, out: Path) -> _MatrixState:
    """Freeze the plan on first use; a later call must pass the identical plan to resume."""
    effective_plan: JSONRecord = {**plan, "reasoning_mode": plan.get("reasoning_mode") or "on"}
    frozen = out / "matrix-plan.json"
    if frozen.is_file():
        if _canonical(json.loads(frozen.read_text(encoding="utf-8"))) != _canonical(effective_plan):
            raise MatrixBlocked("matrix_plan_mismatch")
        return json.loads((out / "state.json").read_text(encoding="utf-8"))
    if out.exists() and any(entry.name not in PRIVATE_ENTRIES for entry in out.iterdir()):
        raise MatrixBlocked("output_not_empty")
    out.mkdir(parents=True, exist_ok=True)
    _write_json(frozen, effective_plan)
    state: _MatrixState = {"started_at": _now(), "trials": {}, "smoke": {}}
    _write_json(out / "state.json", state)
    return state


def _params(plan: JSONRecord, trial: Trial, suite: str) -> JSONRecord:
    params: JSONRecord = {
        "model_path": trial.model["path"], "model_name": trial.model["name"],
        "engine_path": trial.engine["path"], "engine_name": trial.engine["name"],
        "bundles": [suite], "context_size": trial.context_size,
    }
    if trial.engine.get("family"):
        params["engine_family"] = trial.engine["family"]
    params["reasoning_mode"] = plan.get("reasoning_mode") or "on"
    if trial.gpu_layers is not None:
        params["gpu_layers"] = trial.gpu_layers
    if trial.extra_args:
        params["extra_args"] = list(trial.extra_args)
    return params


def _attempt_dir(root: Path) -> Path:
    root.mkdir(parents=True, exist_ok=True)
    highest = 0
    for entry in root.iterdir():
        name = entry.name
        if name.startswith("attempt-") and (suffix := name.removeprefix("attempt-")).isascii() and suffix.isdigit():
            highest = max(highest, int(suffix))
    return root / f"attempt-{highest + 1}"


def _speed(trial: Trial, metrics: dict) -> tuple[str | None, bool | None]:
    for metric in ("decode_tokens_per_second", "output_tokens_per_second"):
        value = metrics.get(metric)
        if value is not None:
            floor = trial.min_speed_tps
            return metric, (value < floor if floor is not None else None)
    return None, None


def _trial_record(plan: dict, trial: Trial) -> dict:
    return {
        "trial_id": trial.trial_id, "group": trial.group, "engine": trial.engine["name"],
        "model": trial.model["name"], "context_size": trial.context_size, "variant": trial.variant,
        "extra_args": list(trial.extra_args), "suite": plan["suite"], "status": "pending",
        "reason": None, "passed": None, "total": None, "decode_tokens_per_second": None,
        "output_tokens_per_second": None, "speed_metric": None, "below_speed_floor": None,
        "peak_rss_bytes": None, "run_path": None,
    }


async def _smoke(plan, trial, out, state, deps) -> dict:
    smoke = plan["smoke"]
    _log(f"smoke {smoke['suite']} · {trial.engine['name']} × {trial.model['name']}")
    outcome = await deps.run_trial(
        _attempt_dir(out / "smoke" / trial.trial_id), _params(plan, trial, smoke["suite"])
    )
    if outcome.reason in BLOCKING_REASONS:
        raise MatrixBlocked(outcome.reason)
    passed, total = outcome.metrics.get("passed"), outcome.metrics.get("total")
    if outcome.state != "done":
        status, reason = "failed", outcome.reason
    elif passed is None or not total:
        status, reason = "failed", "smoke_quality_missing"
    elif passed / total < smoke["min_pass_rate"]:
        status, reason = "failed", "smoke_below_threshold"
    else:
        status, reason = "passed", None
    record = {
        "engine": trial.engine["name"], "model": trial.model["name"], "suite": smoke["suite"],
        "status": status, "reason": reason, "passed": passed, "total": total,
        "run_path": outcome.run_path,
    }
    state["smoke"][trial.pair_key] = record
    _write_json(out / "state.json", state)
    _log(f"smoke {status}" + (f" ({reason})" if reason else f" {passed}/{total}"))
    return record


def _admit(trial: Trial, deps: MatrixDeps) -> None:
    reason = admit(trial.preflight, deps.probes, settle=deps.settle_seconds)
    if reason is not None:
        _log(f"preflight blocked before {trial.trial_id}: {reason}")
        raise MatrixBlocked(reason)


async def _run_trial(
    plan: JSONRecord, trial: Trial, out: Path, state: _MatrixState, deps: MatrixDeps, record: JSONRecord,
) -> None:
    suite = str(plan["suite"])
    if reason := unsupported_trial_reason(_params(plan, trial, suite)):
        record.update(status="failed", reason=reason)
        return
    _admit(trial, deps)
    if plan.get("smoke"):
        smoke = state["smoke"].get(trial.pair_key) or await _smoke(plan, trial, out, state, deps)
        if smoke["status"] != "passed":
            record.update(status="smoke_blocked", reason=smoke["reason"])
            return
        _admit(trial, deps)
    record["status"] = "running"
    _write_json(out / "state.json", state)
    _log(f"run {trial.trial_id}")
    outcome = await deps.run_trial(
        _attempt_dir(out / "trials" / trial.trial_id), _params(plan, trial, suite)
    )
    if outcome.reason in BLOCKING_REASONS:
        raise MatrixBlocked(outcome.reason)
    record.update(status=outcome.state, reason=outcome.reason, run_path=outcome.run_path)
    if outcome.state == "done":
        record.update({key: outcome.metrics.get(key) for key in (
            "passed", "total", "decode_tokens_per_second", "output_tokens_per_second",
            "peak_rss_bytes",
        )})
        record["speed_metric"], record["below_speed_floor"] = _speed(trial, outcome.metrics)


def _summary(
    plan: JSONRecord,
    state: _MatrixState,
    records: list[JSONRecord],
    status: str,
    blocked_reason: str | None,
    studio_report: str | None,
) -> JSONRecord:
    summary = {
        "schema_version": SCHEMA_VERSION, "run_id": plan["run_id"], "node": plan["node"],
        "platform": platform.system().lower(), "inferyard_version": __version__,
        "reasoning_mode": plan.get("reasoning_mode") or "on", "status": status,
        "blocked_reason": blocked_reason, "studio_report": studio_report,
        "started_at": state["started_at"], "finished_at": _now(),
        "smoke": list(state["smoke"].values()), "trials": records,
    }
    validate_document("matrix_summary", summary)
    return summary


def _export(records: list[dict], out: Path, deps: MatrixDeps) -> tuple[str | None, str | None]:
    runs = [record["run_path"] for record in records if record["status"] == "done"]
    if not runs:
        return None, None
    report_dir = out / "report"
    shutil.rmtree(report_dir, ignore_errors=True)
    try:
        return deps.export_report(runs, report_dir), None
    except Exception as exc:
        _log(f"report export failed: {exc}")
        return None, "report_export_failed"


async def run_matrix(plan_path: Path, out: Path, deps: MatrixDeps) -> tuple[int, dict]:
    plan = load_plan(plan_path)
    expected = plan.get("expected_version")
    if expected is not None and expected != __version__:
        raise MatrixBlocked("version_mismatch")
    trials = expand(plan)
    if len(trials) > MAX_REPORT_TRIALS:
        raise MatrixBlocked("too_many_trials")
    state = _open_output(plan, out)
    records = []
    for trial in trials:
        record = state["trials"].setdefault(trial.trial_id, _trial_record(plan, trial))
        if record["status"] == "running":
            record["status"] = "pending"
        records.append(record)
    _write_json(out / "state.json", state)

    blocked_reason = None
    for index, (trial, record) in enumerate(zip(trials, records, strict=True), start=1):
        if record["status"] in TERMINAL:
            continue
        _log(f"{index}/{len(trials)} {trial.trial_id}")
        try:
            await _run_trial(plan, trial, out, state, deps, record)
        except MatrixBlocked as exc:
            blocked_reason = exc.reason
            break
        finally:
            if record["status"] == "running":
                record["status"] = "pending"
            _write_json(out / "state.json", state)
        _log(f"{trial.trial_id} -> {record['status']}" + (
            f" ({record['reason']})" if record["reason"] else ""
        ))

    studio_report, export_problem = _export(records, out, deps)
    if blocked_reason is not None:
        status = "blocked"
    elif export_problem or any(record["status"] != "done" for record in records):
        status = "partial"
    else:
        status = "complete"
    summary = _summary(
        plan, state, records, status, blocked_reason or export_problem, studio_report
    )
    _write_json(out / "matrix-summary.json", summary)
    return EXIT_CODES[status], summary
