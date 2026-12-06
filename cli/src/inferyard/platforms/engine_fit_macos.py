"""Read-only Darwin engine identity and stable observed process-tree resources."""

import os
import time
from pathlib import Path

from inferyard.errors import ContractError, PreflightError
from inferyard.platforms.engine_fit_macos_listener import unique_listener
from inferyard.platforms.engine_fit_observer_io import (
    build_resource_snapshot,
    collect_psutil_tree,
    format_service_binding,
    psutil_process_row,
)
from inferyard.platforms.identity import service_origin
from inferyard.platforms.macos_identity import (
    _listener_identity,
    memory_available,
    process_arguments,
    process_start_ticks,
)
from inferyard.platforms.macos_native import psutil_module
from inferyard.platforms.macos_process import tcp_listener_records

_MACOS_SCOPE = {
    "processes": "bound_pid_and_observed_live_descendants_via_psutil_Process_children",
    "rss": "psutil:Process.memory_info:rss_bytes; summed_shared_pages_may_be_counted_more_than_once",
    "cpu": "psutil:Process.cpu_times:user+system_seconds; cumulative_live_processes_excludes_exited_children",
    "memory_available": "psutil:virtual_memory:available_bytes; host_not_model_attribution",
    "process_start": "psutil:macos:raw_kernel_starttime:microseconds",
}
_REAL_PSUTIL_PROCESS = None
_DEFAULT_PSUTIL_CHILDREN = None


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
            from inferyard.platforms.engine_fit_lmstudio_files import lsof_records as lms_files, verify_model_file
            from inferyard.platforms.engine_fit_observer_io import remaining

            listener = _listener_identity(pid, address, port, lms_files(pid, [], deadline=deadline))
            unique_listener(pid, address, port, timeout=remaining(deadline))
            verify_model_file(pid, start, model, psutil=psutil, deadline=deadline)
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
