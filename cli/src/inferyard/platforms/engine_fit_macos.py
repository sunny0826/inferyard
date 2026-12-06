"""Read-only Darwin engine identity, LM Studio model-file verification, and process-tree resources."""

import os
import re
import time
from pathlib import Path

from inferyard.errors import ContractError, PreflightError
from inferyard.platforms.engine_fit_macos_listener import unique_listener
from inferyard.platforms.engine_fit_observer_io import (
    TOTAL_TIMEOUT, build_resource_snapshot, collect_psutil_tree, format_service_binding,
    psutil_process_row, read_process, remaining,
)
from inferyard.platforms.identity import service_origin
from inferyard.platforms.macos_identity import (
    _listener_identity, memory_available, process_arguments, process_start_ticks,
)
from inferyard.platforms.macos_native import psutil_module
from inferyard.platforms.macos_process import parse_lsof_records, tcp_listener_records

_MACOS_SCOPE = {
    "processes": "bound_pid_and_observed_live_descendants_via_psutil_Process_children",
    "rss": "psutil:Process.memory_info:rss_bytes; summed_shared_pages_may_be_counted_more_than_once",
    "cpu": "psutil:Process.cpu_times:user+system_seconds; cumulative_live_processes_excludes_exited_children",
    "memory_available": "psutil:virtual_memory:available_bytes; host_not_model_attribution",
    "process_start": "psutil:macos:raw_kernel_starttime:microseconds",
}
_REAL_PSUTIL_PROCESS = None
_DEFAULT_PSUTIL_CHILDREN = None
_LMS_MAX_PROCESSES = 8


def _lms_lsof_records(pid, selectors, *, deadline):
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


def _lms_identity(pid, psutil):
    start, process = process_start_ticks(pid), psutil.Process(pid)
    parent, uids, children = process.ppid(), tuple(process.uids()), [c.pid for c in process.children(recursive=False)]
    if (
        type(parent) is not int or parent < 0 or len(uids) != 3
        or any(type(uid) is not int or uid != os.getuid() for uid in uids)
        or any(type(c) is not int or c < 1 for c in children) or len(set(children)) != len(children)
        or process.status() in (psutil.STATUS_ZOMBIE, psutil.STATUS_DEAD)
    ):
        raise PreflightError("engine_fit_lms_file_owner_unverified")
    if process_start_ticks(pid) != start or process.ppid() != parent:
        raise PreflightError("engine_fit_lms_file_owner_changed")
    return start, parent, uids, frozenset(children)


def _lms_tree(pid, start, psutil, deadline):
    result, pending = {}, [(pid, None)]
    while pending:
        remaining(deadline)
        current, parent = pending.pop()
        if current in result or len(result) >= _LMS_MAX_PROCESSES:
            raise PreflightError("engine_fit_lms_file_owner_unverified")
        row = _lms_identity(current, psutil)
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


def _verify_lms_model_file(pid, start, model, *, psutil=None, deadline=None):
    from inferyard.platforms.engine_fit import file_stamp

    psutil = psutil or psutil_module()
    deadline = deadline if deadline is not None else time.monotonic() + TOTAL_TIMEOUT
    try:
        model = Path(model)
        before, tree, found = model.stat(), _lms_tree(pid, start, psutil, deadline), False
        for owner in tree:
            remaining(deadline)
            for row in _lms_lsof_records(owner, [], deadline=deadline):
                if not _is_reg_fd(row, owner):
                    continue
                try:
                    matched = int(row.get("D", ""), 16) == before.st_dev and int(row.get("i", "")) == before.st_ino
                except ValueError, TypeError:
                    matched = False
                if matched:
                    found = True
                elif isinstance(name := row.get("n"), str) and name.lower().endswith(".gguf"):
                    raise PreflightError("engine_fit_lms_additional_gguf_observed")
        if _lms_tree(pid, start, psutil, deadline) != tree or file_stamp(model.stat()) != file_stamp(before):
            raise PreflightError("engine_fit_lms_file_owner_changed")
        if not found:
            raise PreflightError("engine_fit_lms_model_file_not_observed")
    except (OSError, ValueError, psutil.Error) as exc:
        raise PreflightError("engine_fit_lms_model_file_unavailable") from exc


def service_process_state(pid, psutil):
    start, process, user = process_start_ticks(pid), psutil.Process(pid), os.getuid()
    uids = process.uids()
    if os.geteuid() != user or len(uids) != 3 or any(type(v) is not int or v != user for v in uids):
        raise PreflightError("engine_fit_service_user_mismatch")
    arguments = process_arguments(pid)
    if any("\0" in value for value in arguments):
        raise PreflightError("engine_fit_arguments_unavailable")
    raw = b"\0".join(os.fsencode(value) for value in arguments) + b"\0"
    executable, cwd = Path(process.exe()), Path(process.cwd())
    if not executable.is_absolute() or not cwd.is_absolute():
        raise PreflightError("engine_fit_service_identity_unavailable")
    executable, cwd = executable.resolve(strict=True), cwd.resolve(strict=True)
    if not cwd.is_dir() or process_start_ticks(pid) != start:
        raise PreflightError("engine_fit_service_identity_changed")
    return start, arguments, raw, executable, cwd


def bind_service(engine, model_path, pid, url, *, lms_path=None, models_root=None, served_model=None):
    """Bind fresh PID, startup, mapped executable, model directory and TCP evidence."""
    from inferyard.platforms.engine_fit import file_stamp, stable_file_digest
    from inferyard.platforms.engine_fit_entrypoints import lmstudio_executable, startup_binding, validate_model

    if engine not in ("vllm", "llama-cpp", "mlx-lm", "lmstudio") or type(pid) is not int or pid < 1:
        raise PreflightError("engine_fit_invalid_service")
    if engine != "lmstudio" and (lms_path is not None or models_root is not None):
        raise PreflightError("engine_fit_lms_options_wrong_engine")
    psutil, deadline = psutil_module(), time.monotonic() + 10.0
    try:
        origin, address, port = service_origin(url)
        state = service_process_state(pid, psutil)
        start, arguments, raw, executable, cwd = state
        if engine == "lmstudio":
            from inferyard.platforms.engine_fit_lmstudio import bind_observer

            lmstudio_executable(executable)
            startup_model, source = Path(model_path).resolve(strict=True), "lms_loaded_instance_path"
            extras = {
                "observer": bind_observer(
                    lms_path, models_root, served_model, startup_model, address, port, deadline=deadline
                )
            }
        else:
            startup_model, source, extras = startup_binding(engine, arguments, executable, cwd)
        model = validate_model(startup_model, model_path, source)
        model_stat, before = model.stat(), executable.stat()
        digest, _size = stable_file_digest(executable)
        if engine == "lmstudio":
            listener = _listener_identity(pid, address, port, _lms_lsof_records(pid, [], deadline=deadline))
            unique_listener(pid, address, port, timeout=remaining(deadline))
            _verify_lms_model_file(pid, start, model, psutil=psutil, deadline=deadline)
        else:
            listener = _listener_identity(pid, address, port, tcp_listener_records(pid))
            unique_listener(pid, address, port)
        if engine == "mlx-lm" and startup_binding(engine, arguments, executable, cwd) != (startup_model, source, extras):
            raise PreflightError("engine_fit_service_identity_changed")
        final_model = model.stat()
        if (
            service_process_state(pid, psutil) != state
            or file_stamp(executable.stat()) != file_stamp(before)
            or (final_model.st_dev, final_model.st_ino) != (model_stat.st_dev, model_stat.st_ino)
            or not os.path.samefile(startup_model, model)
        ):
            raise PreflightError("engine_fit_service_identity_changed")
        if engine == "lmstudio":
            remaining(deadline)
        return format_service_binding(
            pid=pid, start_ticks=start, origin=origin, address=address, port=port,
            executable_sha256=digest, raw_argv=raw, cwd=cwd, engine=engine, model=model,
            model_stat=model_stat, source=source, extras=extras,
            listener_identity=listener, listener_source="lsof:TCP:LISTEN:pid",
        )
    except (OSError, ValueError, IndexError, ContractError, psutil.Error) as exc:
        raise PreflightError("engine_fit_service_identity_unavailable") from exc


def _children(process):
    global _REAL_PSUTIL_PROCESS, _DEFAULT_PSUTIL_CHILDREN
    if _REAL_PSUTIL_PROCESS is None:
        import psutil as _real_psutil

        _REAL_PSUTIL_PROCESS, _DEFAULT_PSUTIL_CHILDREN = _real_psutil.Process, _real_psutil.Process.children
    children = None
    if (
        type(process) is _REAL_PSUTIL_PROCESS
        and _REAL_PSUTIL_PROCESS.children is _DEFAULT_PSUTIL_CHILDREN
        and "children" not in getattr(process, "__dict__", {})
    ):
        from inferyard.platforms.macos_native import child_pids

        children = child_pids(process.pid)
    if children is None:
        children = [child.pid for child in process.children(recursive=False)]
    if any(type(pid) is not int or pid < 1 for pid in children) or len(children) != len(set(children)):
        raise PreflightError("engine_fit_process_tree_changed")
    return set(children)


def _tree_counters(binding, psutil):
    return collect_psutil_tree(
        binding, lambda pid: psutil_process_row(pid, psutil, process_start_ticks, _children), max_nodes=10000
    )


def resource_snapshot(binding):
    """Only stable live trees are summed; missing members never become partial sums."""
    psutil = psutil_module()

    def _read_tree():
        rows = _tree_counters(binding, psutil)
        return sum(r["rss"] for r in rows.values()), sum(r["cpu"] for r in rows.values()), len(rows), None

    return build_resource_snapshot(
        _MACOS_SCOPE, memory_available, _read_tree,
        tree_errors=(OSError, ValueError, OverflowError, PreflightError, psutil.Error),
    )
