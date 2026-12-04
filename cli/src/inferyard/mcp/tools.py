"""Matrix tools for a local agent: schema, validate, detached start and lock-based status."""

from __future__ import annotations

import json
import os
import subprocess
import sys
import time
import uuid
from pathlib import Path

from inferyard import __version__
from inferyard.contracts.schemas import export_schema
from inferyard.matrix.plan import check_plan, expand, load_plan
from inferyard.matrix.runner import (
    MATRIX_LOG,
    MAX_REPORT_TRIALS,
    START_TOKEN_ENV,
    STARTED_MARKER,
    output_running,
)

LOG_TAIL_LINES = 20
START_TIMEOUT = 20.0
TRIAL_STATES = ("done", "failed", "smoke_blocked", "running", "pending")


class ToolError(Exception):
    """A stable, credential-free reason returned to the agent as a tool error."""


def _path(arguments: dict, key: str) -> Path:
    value = arguments.get(key)
    if not isinstance(value, str) or not value:
        raise ToolError(f"{key} is required")
    return Path(value).expanduser().resolve()


def _schema(arguments: dict) -> dict:
    name = arguments.get("name")
    if name not in ("matrix_plan", "matrix_summary"):
        raise ToolError("name must be matrix_plan or matrix_summary")
    return export_schema(name)


def _checked(arguments: dict) -> tuple[dict, list]:
    if "plan" in arguments:
        plan = check_plan(arguments["plan"])
    else:
        plan = load_plan(_path(arguments, "plan_path"))
    return plan, expand(plan)


def _validate(arguments: dict) -> dict:
    plan, trials = _checked(arguments)
    expected = plan.get("expected_version")
    problems = []
    if expected is not None and expected != __version__:
        problems.append("version_mismatch")
    if len(trials) > MAX_REPORT_TRIALS:
        problems.append("too_many_trials")
    return {
        "valid": not problems,
        "problems": problems,
        "inferyard_version": __version__,
        "trial_count": len(trials),
        "trials": [trial.trial_id for trial in trials],
    }


def _spawn(argv: list[str], log, token: str) -> subprocess.Popen:
    """Detach so the run outlives this server; the output lock still prevents duplicates."""
    if os.name == "nt":
        flags = subprocess.DETACHED_PROCESS | subprocess.CREATE_NEW_PROCESS_GROUP
        options = {"creationflags": flags}
    else:
        options = {"start_new_session": True}
    return subprocess.Popen(
        argv,
        stdin=subprocess.DEVNULL,
        stdout=log,
        stderr=log,
        close_fds=True,
        env={**os.environ, START_TOKEN_ENV: token, "INFERYARD_NO_DAEMON": "1"},
        **options,
    )


def _await_start(process: subprocess.Popen, log_path: Path, offset: int, token: str) -> None:
    """Return once this child confirms it holds the output lock; surface why it exited."""
    marker = f"{STARTED_MARKER} token={token} "
    deadline = time.monotonic() + START_TIMEOUT
    while time.monotonic() < deadline:
        exited = process.poll() is not None
        lines = _log_lines(log_path, offset)
        if exited:
            if process.returncode in (0, 3):  # already finished, e.g. a resume with nothing left
                return
            result = _last_result(lines) or {}
            raise ToolError(", ".join(result.get("limitations") or ()) or "matrix_start_failed")
        if any(line.startswith(marker) for line in lines):
            return
        time.sleep(0.2)
    raise ToolError("matrix_start_unconfirmed; check matrix_status before starting again")


def _start(arguments: dict) -> dict:
    plan_path, out = _path(arguments, "plan_path"), _path(arguments, "out")
    report = _validate({"plan_path": str(plan_path)})
    if not report["valid"]:
        raise ToolError(", ".join(report["problems"]))
    if output_running(out):
        raise ToolError("matrix_already_running")
    out.mkdir(parents=True, exist_ok=True)
    argv = [sys.executable, "-m", "inferyard", "matrix", "run"]
    argv += ["--plan", str(plan_path), "--out", str(out)]
    log_path = out / MATRIX_LOG
    with log_path.open("ab") as log:
        offset, token = log.tell(), uuid.uuid4().hex
        process = _spawn(argv, log, token)
    _await_start(process, log_path, offset, token)
    return {
        "started": True,
        "pid": process.pid,
        "out": str(out),
        "log": str(log_path),
        "trial_count": report["trial_count"],
    }


def _read_json(path: Path):
    try:
        return json.loads(path.read_text(encoding="utf-8"))
    except (OSError, ValueError):
        return None


def _log_lines(path: Path, offset: int = 0) -> list[str]:
    try:
        with path.open("rb") as handle:
            handle.seek(offset)
            return handle.read().decode("utf-8", errors="replace").splitlines()
    except OSError:
        return []


def _last_result(lines: list[str]) -> dict | None:
    """The command prints one JSON result as its final stdout line per attempt."""
    for line in reversed(lines):
        if line.startswith("{"):
            try:
                value = json.loads(line)
            except ValueError:
                continue
            if not isinstance(value, dict) or value.get("command") != "matrix run":
                continue
            if value.get("limitations") == ["matrix_already_running"]:
                continue  # a refused duplicate, not the run that owns this segment
            return value
    return None


def _current_attempt(lines: list[str]) -> list[str] | None:
    """Lines since the latest run took the output lock; None if no run ever did."""
    for index in range(len(lines) - 1, -1, -1):
        if lines[index].startswith(STARTED_MARKER):
            return lines[index:]
    return None


def _status(arguments: dict) -> dict:
    out = _path(arguments, "out")
    running = output_running(out)
    state = _read_json(out / "state.json")
    progress = None
    if isinstance(state, dict):
        statuses = [trial.get("status") for trial in state.get("trials", {}).values()]
        progress = {name: statuses.count(name) for name in TRIAL_STATES}
    lines = _log_lines(out / MATRIX_LOG)
    attempt = _current_attempt(lines)
    result = None if running or attempt is None else _last_result(attempt)
    if running:
        outcome = "running"
    elif result is not None:
        outcome = result.get("status")
    else:
        outcome = None if attempt is None else "stopped_without_result"
    has_summary = bool(((result or {}).get("details") or {}).get("summary"))
    return {
        "out": str(out),
        "running": running,
        "outcome": outcome,
        "progress": progress,
        "result": result,
        # Only this directory's own summary, and only when this attempt reported one.
        "summary": _read_json(out / "matrix-summary.json") if has_summary else None,
        "log_tail": lines[-LOG_TAIL_LINES:],
    }


_PLAN_INPUT = {
    "plan": {"type": "object", "description": "matrix_plan document (or pass plan_path)"},
    "plan_path": {"type": "string", "description": "path to a matrix_plan JSON file"},
}
_OUT = {"type": "string", "description": "matrix output directory"}

TOOLS = {
    "schema": (
        _schema,
        "Return the JSON Schema of matrix_plan or matrix_summary.",
        {
            "type": "object",
            "properties": {"name": {"type": "string", "enum": ["matrix_plan", "matrix_summary"]}},
            "required": ["name"],
        },
    ),
    "matrix_validate": (
        _validate,
        "Validate a matrix plan and list its trial ids without touching any service.",
        {"type": "object", "properties": _PLAN_INPUT},
    ),
    "matrix_start": (
        _start,
        "Start `inferyard matrix run` in the background and return immediately. "
        "Reuse the same plan_path and out to resume. Poll with matrix_status.",
        {
            "type": "object",
            "properties": {"plan_path": _PLAN_INPUT["plan_path"], "out": _OUT},
            "required": ["plan_path", "out"],
        },
    ),
    "matrix_status": (
        _status,
        "Report whether a matrix run is active in out (outcome: running, complete, partial, "
        "blocked, or stopped_without_result), trial progress, and the latest attempt's "
        "result and matrix-summary.json.",
        {"type": "object", "properties": {"out": _OUT}, "required": ["out"]},
    ),
}
