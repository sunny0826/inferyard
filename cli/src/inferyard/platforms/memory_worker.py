"""Bounded, isolated macOS & Windows memory inventory worker and parent-race checks."""

from __future__ import annotations

import json
import os
import plistlib
import queue
import selectors
import signal
import subprocess
import sys
import threading
import time
from contextlib import suppress
from pathlib import Path
from typing import IO, TYPE_CHECKING

from inferyard.errors import PreflightError

if TYPE_CHECKING:
    from inferyard.contracts.json_digest import JSONRecord, JSONValue

MACOS_IDENTITY_SOURCE = "psutil:macos:raw_kernel_starttime:microseconds"
MACOS_RSS_SOURCE = "psutil:Process.memory_info:rss_bytes"
WINDOWS_IDENTITY_SOURCE = "GetProcessTimes:creation_FILETIME_100ns_since_1601"
WINDOWS_RSS_SOURCE = "psutil:Windows:WorkingSetSize:bytes"
WINDOWS_PRIVATE_SOURCE = "psutil:Windows:PrivateUsage:bytes"
_MACOS_PARENT_ERRORS = (PreflightError, OSError, ValueError)


def reading(value, source, reason=None):
    return {"value": value, "source": source, "missing_reason": reason}


def parent_identity(pid, start_fn, error_types):
    if not pid:
        return None, None
    try:
        return start_fn(pid), None
    except error_types:
        return None, "parent_identity_unavailable"


def reconcile_parent(row, final_pid, start_fn, error_types, *, check_after_child=False):
    final_start, final_reason = parent_identity(final_pid, start_fn, error_types)
    changed = final_pid != row["parent_pid"] or (
        final_start is not None and row["parent_start_identity"] is not None
        and (final_start != row["parent_start_identity"] or (check_after_child and final_start > row["start_identity"]))
    )
    if changed:
        row.update(parent_pid=final_pid, parent_start_identity=None, parent_identity_missing_reason="parent_identity_changed")
    elif row["parent_identity_missing_reason"] or final_reason:
        row["parent_start_identity"] = None
        row["parent_identity_missing_reason"] = row["parent_identity_missing_reason"] or final_reason


def emit(tag, data):
    print(json.dumps((tag, data), ensure_ascii=True, allow_nan=False), flush=True)


def run_worker(max_processes, *, build_host, observe_pid, sort_pids=False):
    signal.signal(signal.SIGINT, signal.SIG_IGN)
    try:
        import psutil

        pids = sorted(set(psutil.pids())) if sort_pids else psutil.pids()
        emit("host", build_host(psutil, pids))
        for pid in pids[:max_processes]:
            emit("process", observe_pid(pid, psutil))
        emit("done", "process_limit" if len(pids) > max_processes else None)
    except Exception:
        emit("error", None)


def _apply_message(line, state, *, max_processes=None, timed_out=False):
    tag, data = json.loads(line)
    if tag == "host" and (max_processes is None or state["host"] is None):
        state["host"] = data
    elif tag == "process":
        if max_processes is None or len(state["rows"]) < max_processes:
            state["rows"].append(data)
    elif tag == "done":
        state["done"] = True
        if not timed_out:
            state["truncation"] = data
    else:
        raise OSError("memory_collector_failed")


def _force_kill_worker(process: subprocess.Popen[bytes]) -> None:
    if process.poll() is None:
        with suppress(OSError):
            process.terminate()
    try:
        process.wait(timeout=0.2)
    except subprocess.TimeoutExpired:
        with suppress(OSError):
            process.kill()
        with suppress(subprocess.TimeoutExpired):
            process.wait(timeout=0.2)


def _terminate_worker_process(
    process: subprocess.Popen[bytes], reader: threading.Thread | None = None
) -> None:
    try:
        try:
            process.wait(timeout=0.1)
        except subprocess.TimeoutExpired:
            _force_kill_worker(process)
    finally:
        if reader is not None:
            reader.join(timeout=0.2)
        if process.stdout is not None:
            with suppress(OSError):
                process.stdout.close()


def _drain_worker_lines(buffer: bytes, state: JSONRecord) -> bytes:
    while b"\n" in buffer:
        line, buffer = buffer.split(b"\n", 1)
        _apply_message(line, state)
        if state["done"]:
            break
    return buffer


def _stream_pipe_selector(stdout: IO[bytes], deadline: float, state: JSONRecord) -> None:
    buffer = b""
    with selectors.DefaultSelector() as selector:
        selector.register(stdout, selectors.EVENT_READ)
        while not state["done"]:
            if (remaining := deadline - time.monotonic()) <= 0:
                state["truncation"] = "deadline"
                break
            if not selector.select(min(remaining, 0.05)):
                continue
            if not (chunk := os.read(stdout.fileno(), 65536)):
                raise OSError("memory_collector_failed")
            buffer = _drain_worker_lines(buffer + chunk, state)


def _stream_pipe_threaded(
    stdout: IO[bytes], deadline: float, state: JSONRecord
) -> threading.Thread:
    chunks: queue.Queue[bytes | None] = queue.Queue()

    def _reader() -> None:
        with suppress(OSError):
            while chunk := os.read(stdout.fileno(), 65536):
                chunks.put(chunk)
        chunks.put(None)

    reader = threading.Thread(target=_reader, daemon=True)
    reader.start()
    buffer = b""
    while not state["done"]:
        if (remaining := deadline - time.monotonic()) <= 0:
            state["truncation"] = "deadline"
            break
        try:
            chunk = chunks.get(timeout=min(remaining, 0.05))
        except queue.Empty:
            continue
        if chunk is None:
            raise OSError("memory_collector_failed")
        buffer = _drain_worker_lines(buffer + chunk, state)
    return reader


def _collect_streaming(process: subprocess.Popen[bytes], deadline: float) -> tuple[JSONValue, JSONValue, JSONValue]:
    state: JSONRecord = {"host": None, "rows": [], "done": False, "truncation": None}
    reader: threading.Thread | None = None
    try:
        assert process.stdout is not None
        if os.name == "nt":
            reader = _stream_pipe_threaded(process.stdout, deadline, state)
        else:
            _stream_pipe_selector(process.stdout, deadline, state)
    finally:
        _terminate_worker_process(process, reader)
    return state["host"], state["rows"], state["truncation"]


def _collect_buffered(process, started, deadline_seconds, max_processes):
    timed_out = False
    try:
        remaining = max(0, deadline_seconds - (time.monotonic_ns() - started) / 1e9)
        try:
            output, _ = process.communicate(timeout=remaining)
        except subprocess.TimeoutExpired:
            timed_out = True
            with suppress(OSError):
                process.kill()
            try:
                output, _ = process.communicate(timeout=0.5)
            except subprocess.TimeoutExpired as exc:
                output = exc.output or b""
    finally:
        if process.poll() is None:
            with suppress(OSError):
                process.kill()
            with suppress(subprocess.TimeoutExpired):
                process.wait(timeout=0.5)
        process.stdout.close()
    state = {"host": None, "rows": [], "done": False, "truncation": "deadline" if timed_out else None}
    for line in output.splitlines(keepends=True):
        if not line.endswith(b"\n") and timed_out:
            break
        _apply_message(line, state, max_processes=max_processes, timed_out=timed_out)
    if not timed_out and (process.returncode != 0 or not state["done"] or state["host"] is None):
        raise OSError("memory_collector_failed")
    return state["host"], state["rows"], state["truncation"]


def collect_worker(*, command, deadline_seconds, max_processes, fallback_host, stream=True):
    started = time.monotonic_ns()
    process = subprocess.Popen(command, stdin=subprocess.DEVNULL, stdout=subprocess.PIPE, stderr=subprocess.DEVNULL)
    host, rows, truncation = (
        _collect_streaming(process, time.monotonic() + deadline_seconds) if stream
        else _collect_buffered(process, started, deadline_seconds, max_processes)
    )
    return {
        **(host if host is not None else fallback_host(process, rows)),
        "rows": rows, "truncation_reason": truncation,
        "collection_ns": time.monotonic_ns() - started, "caller_pid": os.getpid(),
    }


def _bundle_identity(executable):
    if not executable:
        return None
    try:
        executable = Path(executable).resolve(strict=True)
        if not (candidates := [p for p in executable.parents if p.suffix == ".app"]):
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


def _observe_macos(pid, psutil):
    from inferyard.platforms.identity import process_start_ticks

    row = {
        "pid": pid, "start_identity": None, "parent_pid": 0, "parent_start_identity": None,
        "parent_identity_missing_reason": None, "name": "unavailable", "uid": None, "executable": None,
        "bundle": None, "rss": reading(None, MACOS_RSS_SOURCE, "unavailable"), "missing_reason": None,
    }
    try:
        process = psutil.Process(pid)
        row["uid"], row["start_identity"] = process.uids().real, process_start_ticks(pid)
        row["uid"], row["parent_pid"] = process.uids().real, process.ppid()
        row["name"], row["executable"] = process.name() or "unavailable", process.exe() or None
        row["parent_start_identity"], row["parent_identity_missing_reason"] = parent_identity(
            row["parent_pid"], process_start_ticks, _MACOS_PARENT_ERRORS
        )
        rss = process.memory_info().rss
        if type(rss) is not int or rss < 0:
            raise ValueError
        row["rss"], row["bundle"] = reading(rss, MACOS_RSS_SOURCE), _bundle_identity(row["executable"])
        reconcile_parent(row, process.ppid(), process_start_ticks, _MACOS_PARENT_ERRORS)
        if row["start_identity"] != process_start_ticks(pid) or row["uid"] != process.uids().real:
            row["missing_reason"] = "identity_changed"
    except psutil.AccessDenied, PermissionError:
        row["missing_reason"] = "access_denied"
    except psutil.NoSuchProcess, psutil.ZombieProcess:
        row["missing_reason"] = "process_exited"
    except PreflightError, psutil.Error, OSError, ValueError:
        row["missing_reason"] = "identity_or_query_unavailable"
    if row["missing_reason"]:
        row.update(
            rss=reading(None, MACOS_RSS_SOURCE, row["missing_reason"]),
            bundle=None, start_identity=None, parent_start_identity=None, parent_identity_missing_reason=None,
        )
    return row


def _build_macos_host(psutil, pids):
    memory = psutil.virtual_memory()
    return {
        "memory_total": reading(memory.total, "psutil:virtual_memory:total_bytes"),
        "memory_available": reading(memory.available, "psutil:virtual_memory:available_bytes"),
        "total_pids": len(pids),
    }


def collect_macos(*, deadline_seconds, max_processes, command=None):
    return collect_worker(
        command=command or [sys.executable, "-m", __name__, "macos", str(max_processes)],
        deadline_seconds=deadline_seconds, max_processes=max_processes,
        fallback_host=lambda _proc, rows: {
            "memory_total": reading(None, "psutil:virtual_memory:total_bytes", "deadline"),
            "memory_available": reading(None, "psutil:virtual_memory:available_bytes", "deadline"),
            "total_pids": len(rows),
        },
        stream=True,
    )


def _win_number(value):
    if type(value) is not int or value < 0:
        raise ValueError("invalid_measurement")
    return value


def _win_executable(path):
    if not path:
        return None
    try:
        resolved = Path(path).resolve(strict=True)
        stamp = resolved.stat()
        if not stamp.st_ino or not resolved.is_file():
            return None
        return {"key": f"{str(resolved).casefold()}:{stamp.st_dev}:{stamp.st_ino}", "name": resolved.name, "path": str(resolved)}
    except OSError:
        return None


def _observe_windows(pid, psutil):
    from inferyard.platforms.windows_api import owner_session, process_start

    row = {
        "pid": pid, "start_identity": None, "parent_pid": 0, "parent_start_identity": None,
        "parent_identity_missing_reason": None, "name": "unavailable", "owner": None, "session": None,
        "ownership_missing_reason": "ownership_or_session_unavailable", "executable": None, "image": None,
        "rss": reading(None, WINDOWS_RSS_SOURCE, "unavailable"),
        "private_commit": reading(None, WINDOWS_PRIVATE_SOURCE, "unavailable"), "missing_reason": None,
    }
    try:
        row["start_identity"], process = process_start(pid), psutil.Process(pid)
        row["name"], row["parent_pid"] = (process.name() or "unavailable")[:128], process.ppid()
        row["parent_start_identity"], row["parent_identity_missing_reason"] = parent_identity(row["parent_pid"], process_start, (OSError,))
        try:
            row["owner"], row["session"] = owner_session(pid)
            row["ownership_missing_reason"] = None
        except OSError:
            pass
        try:
            row["executable"] = process.exe() or None
            row["image"] = _win_executable(row["executable"])
        except psutil.Error, OSError:
            pass
        info = process.memory_info()
        row["rss"] = reading(_win_number(info.rss), WINDOWS_RSS_SOURCE)
        try:
            row["private_commit"] = reading(_win_number(info.private), WINDOWS_PRIVATE_SOURCE)
        except AttributeError, ValueError:
            row["private_commit"] = reading(None, WINDOWS_PRIVATE_SOURCE, "private_commit_unavailable")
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
            rss=reading(None, WINDOWS_RSS_SOURCE, reason), private_commit=reading(None, WINDOWS_PRIVATE_SOURCE, reason),
            ownership_missing_reason="ownership_or_session_unavailable",
        )
    return row


def _build_windows_host(psutil, pids):
    from inferyard.platforms.windows_api import owner_session

    try:
        memory = psutil.virtual_memory()
        total = reading(_win_number(memory.total), "GlobalMemoryStatusEx:ullTotalPhys")
        available = reading(_win_number(memory.available), "GlobalMemoryStatusEx:ullAvailPhys")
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


def collect_windows(*, deadline_seconds, max_processes, command=None):
    bootstrap = (
        f"import runpy, sys; sys.path = {sys.path!r}; "
        f"sys.argv = [{__name__!r}, 'windows', {str(max_processes)!r}]; "
        f"runpy.run_module({__name__!r}, run_name='__main__')"
    )
    return collect_worker(
        command=command or [getattr(sys, "_base_executable", sys.executable), "-c", bootstrap],
        deadline_seconds=deadline_seconds, max_processes=max_processes,
        fallback_host=lambda proc, _rows: {
            "total_pids": 0, "caller_owner": None, "caller_session": None,
            "collector_pid": proc.pid, "system_root": None,
            "memory_total": reading(None, "GlobalMemoryStatusEx:ullTotalPhys", "deadline"),
            "memory_available": reading(None, "GlobalMemoryStatusEx:ullAvailPhys", "deadline"),
        },
        stream=False,
    )


if __name__ == "__main__":
    if sys.argv[1] == "windows":
        run_worker(int(sys.argv[2]), build_host=_build_windows_host, observe_pid=_observe_windows, sort_pids=True)
    else:
        run_worker(int(sys.argv[2]), build_host=_build_macos_host, observe_pid=_observe_macos)
