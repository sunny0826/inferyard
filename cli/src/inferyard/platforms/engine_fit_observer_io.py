"""Shared process-tree resource and binding helpers."""

import hashlib
import math
import os

from inferyard.errors import PreflightError

_RESOURCE_MEASURES = ("process_tree_rss_bytes", "process_tree_cpu_seconds", "process_count")


def format_service_binding(
    *, pid, start_ticks, origin, address, port, executable_sha256, raw_argv,
    engine, model, model_stat, source, extras, listener_inode=None, cwd=None, **extra_fields,
):
    return {
        "pid": pid, "start_ticks": start_ticks, "origin": origin, "address": address, "port": port,
        "executable_sha256": executable_sha256,
        "argv_sha256": hashlib.sha256(raw_argv).hexdigest(),
        **({"cwd_sha256": hashlib.sha256(os.fsencode(cwd)).hexdigest()} if cwd is not None else {}),
        "listener_inode": listener_inode,
        **extra_fields,
        "model_binding": {
            "engine": engine, "path": str(model),
            "device": model_stat.st_dev, "inode": model_stat.st_ino, "source": source,
        },
        **extras,
    }


def psutil_process_row(pid, psutil, start_fn, children_fn, *, check_deadline=None):
    if check_deadline is not None:
        check_deadline()
    start, process = start_fn(pid), psutil.Process(pid)
    parent, cpu, rss, children = process.ppid(), process.cpu_times(), process.memory_info().rss, children_fn(process)
    if (
        type(parent) is not int or parent < 0 or type(rss) is not int or rss < 0
        or any(type(v) not in (int, float) or not math.isfinite(v) or v < 0 for v in (cpu.user, cpu.system))
        or process.status() in (psutil.STATUS_ZOMBIE, psutil.STATUS_DEAD)
    ):
        raise PreflightError("engine_fit_process_counter_unavailable")
    if start_fn(pid) != start or process.ppid() != parent:
        raise PreflightError("engine_fit_process_tree_changed")
    if check_deadline is not None:
        check_deadline()
    return {"start": start, "parent": parent, "rss": rss, "cpu": cpu.user + cpu.system, "children": children}


def collect_psutil_tree(binding, row_fn, *, max_nodes):
    if any(type(binding[k]) is not int or binding[k] < 1 for k in ("pid", "start_ticks")):
        raise PreflightError("engine_fit_service_identity_changed")
    rows, pending = {}, [(binding["pid"], None)]
    while pending:
        pid, parent = pending.pop()
        if pid in rows or len(rows) >= max_nodes:
            raise PreflightError("engine_fit_process_tree_changed")
        row = row_fn(pid)
        if (parent is None and row["start"] != binding["start_ticks"]) or (parent is not None and row["parent"] != parent):
            raise PreflightError("engine_fit_service_identity_changed")
        rows[pid] = row
        pending.extend((child, pid) for child in row["children"])
    for pid, row in rows.items():
        after = row_fn(pid)
        if any(after[k] != row[k] for k in ("start", "parent", "children")):
            raise PreflightError("engine_fit_process_tree_changed")
        if after["cpu"] < row["cpu"]:
            raise PreflightError("engine_fit_process_counter_unavailable")
    return rows


def build_resource_snapshot(
    scope, read_memory, read_tree, *,
    memory_errors=(PreflightError,), memory_fallback="system_memory_unavailable",
    tree_errors=(OSError, ValueError, PreflightError),
):
    result = {**dict.fromkeys(("memory_available_bytes", *_RESOURCE_MEASURES)), "scope": dict(scope), "missing_reasons": {}}
    try:
        result["memory_available_bytes"] = read_memory()
    except memory_errors as exc:
        result["missing_reasons"]["memory_available_bytes"] = str(exc) if isinstance(exc, PreflightError) else memory_fallback
    try:
        rss, cpu, count, scope_extra = read_tree()
        if not math.isfinite(cpu):
            raise PreflightError("engine_fit_process_counter_unavailable")
        result.update(process_tree_rss_bytes=rss, process_tree_cpu_seconds=cpu, process_count=count)
        if scope_extra:
            result["scope"].update(scope_extra)
    except tree_errors as exc:
        reason = str(exc) if isinstance(exc, PreflightError) else "engine_fit_resource_unreadable"
        result["missing_reasons"].update(dict.fromkeys(_RESOURCE_MEASURES, reason))
    return result
