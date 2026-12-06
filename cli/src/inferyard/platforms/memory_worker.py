"""Shared bounded subprocess runner and parent-race checks for OS memory inventory."""

import json
import os
import selectors
import signal
import subprocess
import time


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


def _collect_streaming(process, deadline):
    state, buffer = {"host": None, "rows": [], "done": False, "truncation": None}, b""
    try:
        with selectors.DefaultSelector() as selector:
            selector.register(process.stdout, selectors.EVENT_READ)
            while not state["done"]:
                if (remaining := deadline - time.monotonic()) <= 0:
                    state["truncation"] = "deadline"
                    break
                if not selector.select(min(remaining, 0.05)):
                    continue
                if not (chunk := os.read(process.stdout.fileno(), 65536)):
                    raise OSError("memory_collector_failed")
                buffer += chunk
                while b"\n" in buffer:
                    line, buffer = buffer.split(b"\n", 1)
                    _apply_message(line, state)
                    if state["done"]:
                        break
    finally:
        process.stdout.close()
        try:
            process.wait(timeout=0.1)
        except subprocess.TimeoutExpired:
            if process.poll() is None:
                process.terminate()
            try:
                process.wait(timeout=0.2)
            except subprocess.TimeoutExpired:
                process.kill()
                process.wait(timeout=0.2)
    return state["host"], state["rows"], state["truncation"]


def _collect_buffered(process, started, deadline_seconds, max_processes):
    timed_out = False
    try:
        remaining = max(0, deadline_seconds - (time.monotonic_ns() - started) / 1e9)
        try:
            output, _ = process.communicate(timeout=remaining)
        except subprocess.TimeoutExpired:
            timed_out = True
            process.kill()
            output, _ = process.communicate(timeout=0.5)
    finally:
        if process.poll() is None:
            process.kill()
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
    if host is None:
        host = fallback_host(process, rows)
    return {
        **host, "rows": rows, "truncation_reason": truncation,
        "collection_ns": time.monotonic_ns() - started, "caller_pid": os.getpid(),
    }
