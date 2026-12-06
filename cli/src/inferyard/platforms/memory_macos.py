"""Bounded, isolated macOS process enumeration; no arguments or environments are read."""

import plistlib
import sys
from pathlib import Path

from inferyard.errors import PreflightError
from inferyard.platforms.identity import process_start_ticks
from inferyard.platforms.memory_worker import (
    collect_worker,
    parent_identity,
    reading,
    reconcile_parent,
    run_worker,
)

IDENTITY_SOURCE = "psutil:macos:raw_kernel_starttime:microseconds"
RSS_SOURCE = "psutil:Process.memory_info:rss_bytes"
_PARENT_ERRORS = (PreflightError, OSError, ValueError)


def bundle_identity(executable):
    if not executable:
        return None
    try:
        executable = Path(executable).resolve(strict=True)
        candidates = [p for p in executable.parents if p.suffix == ".app"]
        if not candidates:
            return None
        bundle = candidates[-1]
        metadata = bundle / "Contents/Info.plist"
        if metadata.stat().st_size > 1024 * 1024:
            return None
        with metadata.open("rb") as handle:
            info = plistlib.load(handle)
        if not isinstance(info, dict) or info.get("CFBundlePackageType") != "APPL":
            return None
        stamp = bundle.stat()
        return {"key": f"{bundle}:{stamp.st_dev}:{stamp.st_ino}", "name": bundle.stem, "path": str(bundle)}
    except OSError, ValueError, plistlib.InvalidFileException:
        return None


def observe(pid, psutil):
    row = {
        "pid": pid,
        "start_identity": None,
        "parent_pid": 0,
        "parent_start_identity": None,
        "parent_identity_missing_reason": None,
        "name": "unavailable",
        "uid": None,
        "executable": None,
        "bundle": None,
        "rss": reading(None, RSS_SOURCE, "unavailable"),
        "missing_reason": None,
    }
    try:
        process = psutil.Process(pid)
        row["uid"] = process.uids().real
        row["start_identity"] = process_start_ticks(pid)
        row["uid"] = process.uids().real
        row["parent_pid"] = process.ppid()
        row["name"] = process.name() or "unavailable"
        row["executable"] = process.exe() or None
        row["parent_start_identity"], row["parent_identity_missing_reason"] = parent_identity(
            row["parent_pid"], process_start_ticks, _PARENT_ERRORS
        )
        rss = process.memory_info().rss
        if type(rss) is not int or rss < 0:
            raise ValueError
        row["rss"] = reading(rss, RSS_SOURCE)
        row["bundle"] = bundle_identity(row["executable"])
        reconcile_parent(row, process.ppid(), process_start_ticks, _PARENT_ERRORS)
        if row["start_identity"] != process_start_ticks(pid) or row["uid"] != process.uids().real:
            row["missing_reason"] = "identity_changed"
    except psutil.AccessDenied, PermissionError:
        row["missing_reason"] = "access_denied"
    except psutil.NoSuchProcess, psutil.ZombieProcess:
        row["missing_reason"] = "process_exited"
    except PreflightError, psutil.Error, OSError, ValueError:
        row["missing_reason"] = "identity_or_query_unavailable"
    if row["missing_reason"]:
        row["rss"] = reading(None, RSS_SOURCE, row["missing_reason"])
        row["bundle"] = row["start_identity"] = row["parent_start_identity"] = None
        row["parent_identity_missing_reason"] = None
    return row


def _build_host(psutil, pids):
    memory = psutil.virtual_memory()
    return {
        "memory_total": reading(memory.total, "psutil:virtual_memory:total_bytes"),
        "memory_available": reading(memory.available, "psutil:virtual_memory:available_bytes"),
        "total_pids": len(pids),
    }


def collect(*, deadline_seconds, max_processes, command=None):
    return collect_worker(
        command=command or [sys.executable, "-m", __name__, str(max_processes)],
        deadline_seconds=deadline_seconds,
        max_processes=max_processes,
        fallback_host=lambda _proc, rows: {
            "memory_total": reading(None, "psutil:virtual_memory:total_bytes", "deadline"),
            "memory_available": reading(None, "psutil:virtual_memory:available_bytes", "deadline"),
            "total_pids": len(rows),
        },
        stream=True,
    )


if __name__ == "__main__":
    run_worker(int(sys.argv[1]), build_host=_build_host, observe_pid=observe)
