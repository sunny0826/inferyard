"""Bounded Windows inventory. No command lines, environments or service actions."""

import os
import sys
from pathlib import Path

from inferyard.platforms.memory_worker import (
    collect_worker,
    parent_identity,
    reading,
    reconcile_parent,
    run_worker,
)
from inferyard.platforms.windows_api import owner_session, process_start

IDENTITY_SOURCE = "GetProcessTimes:creation_FILETIME_100ns_since_1601"
RSS_SOURCE = "psutil:Windows:WorkingSetSize:bytes"
PRIVATE_SOURCE = "psutil:Windows:PrivateUsage:bytes"


def _number(value):
    if type(value) is not int or value < 0:
        raise ValueError("invalid_measurement")
    return value


def _executable(path):
    if not path:
        return None
    try:
        resolved = Path(path).resolve(strict=True)
        stamp = resolved.stat()
        if not stamp.st_ino or not resolved.is_file():
            return None
        return {
            "key": f"{str(resolved).casefold()}:{stamp.st_dev}:{stamp.st_ino}",
            "name": resolved.name, "path": str(resolved),
        }
    except OSError:
        return None


def observe(pid, psutil):
    row = {
        "pid": pid, "start_identity": None, "parent_pid": 0, "parent_start_identity": None,
        "parent_identity_missing_reason": None, "name": "unavailable", "owner": None, "session": None,
        "ownership_missing_reason": "ownership_or_session_unavailable", "executable": None,
        "image": None, "rss": reading(None, RSS_SOURCE, "unavailable"),
        "private_commit": reading(None, PRIVATE_SOURCE, "unavailable"), "missing_reason": None,
    }
    try:
        row["start_identity"], process = process_start(pid), psutil.Process(pid)
        row["name"], row["parent_pid"] = (process.name() or "unavailable")[:128], process.ppid()
        row["parent_start_identity"], row["parent_identity_missing_reason"] = parent_identity(
            row["parent_pid"], process_start, (OSError,)
        )
        try:
            row["owner"], row["session"] = owner_session(pid)
            row["ownership_missing_reason"] = None
        except OSError:
            pass
        try:
            row["executable"] = process.exe() or None
            row["image"] = _executable(row["executable"])
        except psutil.Error, OSError:
            pass
        info = process.memory_info()
        row["rss"] = reading(_number(info.rss), RSS_SOURCE)
        try:
            row["private_commit"] = reading(_number(info.private), PRIVATE_SOURCE)
        except AttributeError, ValueError:
            row["private_commit"] = reading(None, PRIVATE_SOURCE, "private_commit_unavailable")
        reconcile_parent(row, process.ppid(), process_start, (OSError,), check_after_child=True)
        if row["owner"] is not None:
            try:
                if (row["owner"], row["session"]) != owner_session(pid):
                    row["missing_reason"] = "identity_changed"
            except OSError:
                row["owner"] = row["session"] = None
                row["ownership_missing_reason"] = "ownership_or_session_unavailable"
        if row["start_identity"] != process_start(pid):
            row["missing_reason"] = "identity_changed"
    except psutil.NoSuchProcess, psutil.ZombieProcess:
        row["missing_reason"] = "process_exited"
    except psutil.AccessDenied, PermissionError:
        row["missing_reason"] = "access_denied"
    except OSError as exc:
        winerr = getattr(exc, "winerror", None)
        row["missing_reason"] = (
            "system_identity_unavailable" if pid in (0, 4)
            else "access_denied" if winerr == 5
            else "process_exited" if winerr == 87
            else "identity_or_query_unavailable"
        )
    except psutil.Error, ValueError:
        row["missing_reason"] = "identity_or_query_unavailable"
    if reason := row["missing_reason"]:
        row.update(
            start_identity=None, parent_start_identity=None, image=None,
            parent_identity_missing_reason=None, owner=None, session=None,
            rss=reading(None, RSS_SOURCE, reason), private_commit=reading(None, PRIVATE_SOURCE, reason),
            ownership_missing_reason="ownership_or_session_unavailable",
        )
    return row


def _build_host(psutil, pids):
    try:
        memory = psutil.virtual_memory()
        total = reading(_number(memory.total), "GlobalMemoryStatusEx:ullTotalPhys")
        available = reading(_number(memory.available), "GlobalMemoryStatusEx:ullAvailPhys")
    except OSError, psutil.Error, ValueError:
        total = reading(None, "GlobalMemoryStatusEx:ullTotalPhys", "host_memory_unavailable")
        available = reading(None, "GlobalMemoryStatusEx:ullAvailPhys", "host_memory_unavailable")
    try:
        caller_owner, caller_session = owner_session(os.getppid())
    except OSError:
        caller_owner = caller_session = None
    return {
        "total_pids": len(pids), "memory_total": total, "memory_available": available,
        "caller_owner": caller_owner, "caller_session": caller_session,
        "collector_pid": os.getpid(), "system_root": os.environ.get("SystemRoot"),
    }


def _worker_command(max_processes):
    bootstrap = (
        f"import runpy, sys; sys.path = {sys.path!r}; "
        f"sys.argv = [{__name__!r}, {str(max_processes)!r}]; "
        f"runpy.run_module({__name__!r}, run_name='__main__')"
    )
    return [getattr(sys, "_base_executable", sys.executable), "-c", bootstrap]


def collect(*, deadline_seconds, max_processes, command=None):
    return collect_worker(
        command=command or _worker_command(max_processes),
        deadline_seconds=deadline_seconds,
        max_processes=max_processes,
        fallback_host=lambda proc, _rows: {
            "total_pids": 0, "caller_owner": None, "caller_session": None,
            "collector_pid": proc.pid, "system_root": None,
            "memory_total": reading(None, "GlobalMemoryStatusEx:ullTotalPhys", "deadline"),
            "memory_available": reading(None, "GlobalMemoryStatusEx:ullAvailPhys", "deadline"),
        },
        stream=False,
    )


if __name__ == "__main__":
    run_worker(int(sys.argv[1]), build_host=_build_host, observe_pid=observe, sort_pids=True)
