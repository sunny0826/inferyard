"""Real local model-file ownership in a stable LM Studio service process tree."""

import os
import re
import time
from pathlib import Path

from inferyard.errors import PreflightError
from inferyard.platforms.engine_fit_observer_io import TOTAL_TIMEOUT, read_process, remaining
from inferyard.platforms.macos_identity import process_start_ticks
from inferyard.platforms.macos_native import psutil_module
from inferyard.platforms.macos_process import parse_lsof_records

MAX_PROCESSES = 8


def lsof_records(pid, selectors, *, deadline):
    code, output, errors = read_process(
        ["/usr/sbin/lsof", "-nP", "-a", "-p", str(pid), *selectors, "-F0pftPDinT"],
        deadline=deadline, limit=1024 * 1024, prefix="engine_fit_lms_files", capture_stderr=True,
    )
    try:
        if code not in (0, 1) or errors.strip() or (code == 1 and output.strip()):
            raise ValueError
        return parse_lsof_records(output.decode("utf-8"), strict_pid_fd=True)
    except (UnicodeError, ValueError) as exc:
        raise PreflightError("engine_fit_lms_model_file_unavailable") from exc


def _identity(pid, psutil):
    start, process = process_start_ticks(pid), psutil.Process(pid)
    parent, uids = process.ppid(), tuple(process.uids())
    children = [child.pid for child in process.children(recursive=False)]
    if (
        type(parent) is not int or parent < 0 or len(uids) != 3
        or any(type(uid) is not int or uid != os.getuid() for uid in uids)
        or any(type(child) is not int or child < 1 for child in children)
        or len(set(children)) != len(children)
        or process.status() in (psutil.STATUS_ZOMBIE, psutil.STATUS_DEAD)
    ):
        raise PreflightError("engine_fit_lms_file_owner_unverified")
    if process_start_ticks(pid) != start or process.ppid() != parent:
        raise PreflightError("engine_fit_lms_file_owner_changed")
    return start, parent, uids, frozenset(children)


def _tree(pid, start, psutil, deadline):
    result, pending = {}, [(pid, None)]
    while pending:
        remaining(deadline)
        current, parent = pending.pop()
        if current in result or len(result) >= MAX_PROCESSES:
            raise PreflightError("engine_fit_lms_file_owner_unverified")
        row = _identity(current, psutil)
        if (parent is None and row[0] != start) or (parent is not None and row[1] != parent):
            raise PreflightError("engine_fit_lms_file_owner_changed")
        result[current] = row
        pending.extend((child, current) for child in row[3])
    return result


def _is_reg_fd(row, pid):
    fd = row.get("f")
    return (
        type(row.get("p")) is int and row["p"] == pid and row.get("t") == "REG"
        and isinstance(fd, str) and (fd == "txt" or re.fullmatch(r"[0-9]+", fd) is not None)
    )


def _matches(row, pid, stat_info):
    try:
        return (
            _is_reg_fd(row, pid)
            and int(row.get("D", ""), 16) == stat_info.st_dev
            and int(row.get("i", "")) == stat_info.st_ino
        )
    except ValueError, TypeError:
        return False


def _additional_gguf(row, pid):
    name = row.get("n")
    return _is_reg_fd(row, pid) and isinstance(name, str) and name.lower().endswith(".gguf")


def verify_model_file(pid, start, model, *, psutil=None, deadline=None):
    """Require an observed mapping/FD, never only a model-root path declaration."""
    from inferyard.platforms.engine_fit import file_stamp

    psutil = psutil or psutil_module()
    deadline = deadline if deadline is not None else time.monotonic() + TOTAL_TIMEOUT
    try:
        model = Path(model)
        before, tree, found = model.stat(), _tree(pid, start, psutil, deadline), False
        for owner in tree:
            remaining(deadline)
            for row in lsof_records(owner, [], deadline=deadline):
                if _matches(row, owner, before):
                    found = True
                elif _additional_gguf(row, owner):
                    raise PreflightError("engine_fit_lms_additional_gguf_observed")
        if _tree(pid, start, psutil, deadline) != tree or file_stamp(model.stat()) != file_stamp(before):
            raise PreflightError("engine_fit_lms_file_owner_changed")
        if not found:
            raise PreflightError("engine_fit_lms_model_file_not_observed")
    except (OSError, ValueError, psutil.Error) as exc:
        raise PreflightError("engine_fit_lms_model_file_unavailable") from exc
