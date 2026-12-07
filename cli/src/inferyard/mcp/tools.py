"""Matrix tools for a local agent: schema, validate, detached start and lock-based status."""

from __future__ import annotations

import json
import os
import subprocess
import sys
import time
import uuid
from pathlib import Path
from typing import IO, Any

from inferyard import __version__
from inferyard._io import read_json_dict
from inferyard.contracts.schemas import export_schema
from inferyard.matrix.plan import check_plan, expand, load_plan
from inferyard.matrix.runner import MATRIX_LOG, MAX_REPORT_TRIALS, START_TOKEN_ENV, STARTED_MARKER, output_running

LOG_TAIL_LINES, START_TIMEOUT = 20, 20.0
LOG_TAIL_BYTES, LOG_SCAN_MAX_BYTES = 256 * 1024, 4 * 1024 * 1024
_STARTED_MARKER_BYTES = STARTED_MARKER.encode("utf-8")
TRIAL_STATES = ("done", "failed", "smoke_blocked", "running", "pending")
_SPAWNED_CHILDREN: list[Any] = []


def _reap_children() -> None:
    """Reap exited matrix children spawned by this MCP server to prevent zombie buildup."""
    still_running: list[Any] = []
    for child in _SPAWNED_CHILDREN:
        try:
            if child.poll() is None:
                still_running.append(child)
        except OSError:
            continue
    _SPAWNED_CHILDREN[:] = still_running


class ToolError(Exception):
    """A stable, credential-free reason returned to the agent as a tool error."""


def _path(arguments: dict, key: str) -> Path:
    if not isinstance(value := arguments.get(key), str) or not value:
        raise ToolError(f"{key} is required")
    return Path(value).expanduser().resolve()


def _schema(arguments: dict) -> dict:
    if (name := arguments.get("name")) not in ("matrix_plan", "matrix_summary"):
        raise ToolError("name must be matrix_plan or matrix_summary")
    return export_schema(name)


def _checked(arguments: dict) -> tuple[dict, list]:
    plan = check_plan(arguments["plan"]) if "plan" in arguments else load_plan(_path(arguments, "plan_path"))
    return plan, expand(plan)


def _validate(arguments: dict) -> dict:
    plan, trials = _checked(arguments)
    problems = [
        *(["version_mismatch"] if (exp := plan.get("expected_version")) is not None and exp != __version__ else []),
        *(["too_many_trials"] if len(trials) > MAX_REPORT_TRIALS else []),
    ]
    return {
        "valid": not problems, "problems": problems, "inferyard_version": __version__,
        "trial_count": len(trials), "trials": [t.trial_id for t in trials],
    }


def _spawn(argv: list[str], log: IO[str] | IO[bytes] | int | None, token: str) -> subprocess.Popen[bytes]:
    """Detach so the run outlives this server; the output lock still prevents duplicates."""
    env = {**os.environ, START_TOKEN_ENV: token, "INFERYARD_NO_DAEMON": "1"}
    if sys.platform == "win32":
        return subprocess.Popen(
            argv, stdin=subprocess.DEVNULL, stdout=log, stderr=log, close_fds=True,
            env=env, creationflags=subprocess.DETACHED_PROCESS | subprocess.CREATE_NEW_PROCESS_GROUP,
        )
    return subprocess.Popen(
        argv, stdin=subprocess.DEVNULL, stdout=log, stderr=log, close_fds=True,
        env=env, start_new_session=True,
    )


def _await_start(process: subprocess.Popen, log_path: Path, offset: int, token: str) -> None:
    """Return once this child confirms it holds the output lock; surface why it exited."""
    marker, deadline = f"{STARTED_MARKER} token={token} ", time.monotonic() + START_TIMEOUT
    while time.monotonic() < deadline:
        exited, lines = process.poll() is not None, _log_lines(log_path, offset)
        if exited:
            if process.returncode in (0, 3):
                return
            raise ToolError(", ".join((_last_result(lines) or {}).get("limitations") or ()) or "matrix_start_failed")
        if any(line.startswith(marker) for line in lines):
            return
        time.sleep(0.2)
    raise ToolError("matrix_start_unconfirmed; check matrix_status before starting again")


def _start(arguments: dict) -> dict:
    _reap_children()
    plan_path, out = _path(arguments, "plan_path"), _path(arguments, "out")
    if not (report := _validate({"plan_path": str(plan_path)}))["valid"]:
        raise ToolError(", ".join(report["problems"]))
    if output_running(out):
        raise ToolError("matrix_already_running")
    out.mkdir(parents=True, exist_ok=True)
    argv = [sys.executable, "-m", "inferyard", "matrix", "run", "--plan", str(plan_path), "--out", str(out)]
    log_path = out / MATRIX_LOG
    with log_path.open("ab") as log:
        offset, token = log.tell(), uuid.uuid4().hex
        process = _spawn(argv, log, token)
    _SPAWNED_CHILDREN.append(process)
    try:
        _await_start(process, log_path, offset, token)
    finally:
        _reap_children()
    return {"started": True, "pid": process.pid, "out": str(out), "log": str(log_path), "trial_count": report["trial_count"]}


def _log_lines(path: Path, offset: int = 0) -> list[str]:
    try:
        with path.open("rb") as handle:
            handle.seek(offset)
            return handle.read().decode("utf-8", errors="replace").splitlines()
    except OSError:
        return []


def _has_started_before(handle, end_offset: int, *, max_scan_bytes: int = LOG_SCAN_MAX_BYTES) -> bool:
    """Scan backwards in bounded chunks for a STARTED_MARKER line without buffering the file."""
    needle_nl = b"\n" + _STARTED_MARKER_BYTES
    overlap = len(needle_nl)
    floor = max(0, end_offset - max_scan_bytes)
    pos, tail = end_offset, b""
    while pos > floor:
        read_start = max(floor, pos - 65536)
        handle.seek(read_start)
        window = handle.read(pos - read_start) + tail
        if needle_nl in window or (read_start == 0 and window.startswith(_STARTED_MARKER_BYTES)):
            return True
        tail, pos = window[:overlap], read_start
    return False


def _tail_status_log(path: Path, *, max_bytes: int = LOG_TAIL_BYTES) -> tuple[list[str], list[str] | None]:
    """Read only a bounded tail window of matrix.log and resolve the latest attempt lines."""
    try:
        with path.open("rb") as handle:
            handle.seek(0, os.SEEK_END)
            size = handle.tell()
            start = max(0, size - max_bytes)
            handle.seek(start)
            raw = handle.read(size - start)
            if start > 0:
                nl = raw.find(b"\n")
                raw = raw[nl + 1 :] if nl != -1 else b""
            lines = raw.decode("utf-8", errors="replace").splitlines()
            if (attempt := _current_attempt(lines)) is not None or start == 0:
                return lines, attempt
            scan_end = min(size, start + len(_STARTED_MARKER_BYTES) + 1)
            return (lines, lines) if _has_started_before(handle, scan_end) else (lines, None)
    except OSError:
        return [], None


def _last_result(lines: list[str]) -> dict | None:
    """The command prints one JSON result as its final stdout line per attempt."""
    for line in reversed(lines):
        if line.startswith("{"):
            try:
                value = json.loads(line)
            except ValueError:
                continue
            if isinstance(value, dict) and value.get("command") == "matrix run" and value.get("limitations") != ["matrix_already_running"]:
                return value
    return None


def _current_attempt(lines: list[str]) -> list[str] | None:
    """Lines since the latest run took the output lock; None if no run ever did."""
    for index in range(len(lines) - 1, -1, -1):
        if lines[index].startswith(STARTED_MARKER):
            return lines[index:]
    return None


def _status(arguments: dict) -> dict:
    _reap_children()
    out = _path(arguments, "out")
    running, state = output_running(out), read_json_dict(out / "state.json")
    trials = state.get("trials") if state is not None else None
    if isinstance(trials, dict):
        statuses = [t.get("status") for t in trials.values() if isinstance(t, dict)]
        progress: dict[str, int] | None = {name: statuses.count(name) for name in TRIAL_STATES}
    else:
        progress = None
    lines, attempt = _tail_status_log(out / MATRIX_LOG)
    result = None if running or attempt is None else _last_result(attempt)
    outcome = "running" if running else (result.get("status") if result is not None else (None if attempt is None else "stopped_without_result"))
    has_summary = bool(((result or {}).get("details") or {}).get("summary"))
    return {
        "out": str(out), "running": running, "outcome": outcome, "progress": progress,
        "result": result, "summary": read_json_dict(out / "matrix-summary.json") if has_summary else None,
        "log_tail": lines[-LOG_TAIL_LINES:],
    }


_PLAN_INPUT = {
    "plan": {"type": "object", "description": "matrix_plan document (or pass plan_path)"},
    "plan_path": {"type": "string", "description": "path to a matrix_plan JSON file"},
}
_OUT = {"type": "string", "description": "matrix output directory"}

TOOLS = {
    "schema": (
        _schema, "Return the JSON Schema of matrix_plan or matrix_summary.",
        {"type": "object", "properties": {"name": {"type": "string", "enum": ["matrix_plan", "matrix_summary"]}}, "required": ["name"]},
    ),
    "matrix_validate": (
        _validate, "Validate a matrix plan and list its trial ids without touching any service.",
        {"type": "object", "properties": _PLAN_INPUT},
    ),
    "matrix_start": (
        _start,
        "Start `inferyard matrix run` in the background and return immediately. Reuse the same plan_path and out to resume. Poll with matrix_status.",
        {"type": "object", "properties": {"plan_path": _PLAN_INPUT["plan_path"], "out": _OUT}, "required": ["plan_path", "out"]},
    ),
    "matrix_status": (
        _status,
        "Report whether a matrix run is active in out (outcome: running, complete, partial, blocked, or stopped_without_result), trial progress, and the latest attempt's result and matrix-summary.json.",
        {"type": "object", "properties": {"out": _OUT}, "required": ["out"]},
    ),
}
