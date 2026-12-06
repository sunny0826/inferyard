"""Read-only Windows single-GGUF service identity, using exact creation FILETIME."""

import os
import socket
import time
from pathlib import Path

import psutil

from inferyard.contracts.engine_fit_native_sources import (
    WINDOWS_LISTENER_SOURCE,
    WINDOWS_SCOPE,
    WINDOWS_START_SOURCE,
)
from inferyard.errors import ContractError, PreflightError
from inferyard.platforms.engine_fit_observer_io import (
    build_resource_snapshot,
    collect_psutil_tree,
    format_service_binding,
    psutil_process_row,
)
from inferyard.platforms.identity import service_origin


def _remaining(deadline):
    if time.monotonic() >= deadline:
        raise PreflightError("engine_fit_windows_observation_timeout")


def _start(pid):
    from inferyard.platforms.windows_api import process_start

    value = process_start(pid)
    if type(value) is not int or not 0 < value <= 2**63 - 1:
        raise PreflightError("engine_fit_service_identity_unavailable")
    return value


def _listener(pid, address, port):
    family = socket.AF_INET6 if ":" in address else socket.AF_INET
    matches = [
        row for row in psutil.net_connections(kind="tcp")
        if row.status == psutil.CONN_LISTEN and row.laddr.port == port and (
            (row.family == family and row.laddr.ip in (address, "::", "0.0.0.0"))
            or (family == socket.AF_INET and row.family == socket.AF_INET6 and row.laddr.ip == "::")
        )
    ]
    if not matches or any(row.pid != pid for row in matches):
        raise PreflightError("endpoint_pid_mismatch")
    return f"windows:tcp:{address}:{port}:pid:{pid}"


def _state(pid, deadline):
    _remaining(deadline)
    start, process = _start(pid), psutil.Process(pid)
    current_user, owner = psutil.Process().username(), process.username()
    if any(type(v) is not str or not v for v in (current_user, owner)) or current_user.casefold() != owner.casefold():
        raise PreflightError("engine_fit_service_user_mismatch")
    arguments = process.cmdline()
    if not arguments or len(arguments) > 1024 or any(type(v) is not str or "\0" in v for v in arguments):
        raise PreflightError("engine_fit_arguments_unavailable")
    raw = b"\0".join(os.fsencode(v) for v in arguments) + b"\0"
    if len(raw) > 128 * 1024:
        raise PreflightError("engine_fit_arguments_unavailable")
    executable, cwd = Path(process.exe()), Path(process.cwd())
    if not executable.is_absolute() or not cwd.is_absolute():
        raise PreflightError("engine_fit_service_identity_unavailable")
    executable, cwd = executable.resolve(strict=True), cwd.resolve(strict=True)
    if not cwd.is_dir() or _start(pid) != start:
        raise PreflightError("engine_fit_service_identity_changed")
    _remaining(deadline)
    return start, arguments, raw, executable, cwd, owner


def bind_service(engine, model_path, pid, url, *, lms_path=None, models_root=None, served_model=None):
    from inferyard.platforms.engine_fit import file_stamp, stable_file_digest
    from inferyard.platforms.engine_fit_entrypoints import startup_binding, validate_model

    if engine != "llama-cpp" or type(pid) is not int or pid < 1:
        raise PreflightError("engine_fit_windows_engine_unavailable")
    if lms_path is not None or models_root is not None:
        raise PreflightError("engine_fit_lms_options_wrong_engine")
    deadline = time.monotonic() + 10.0
    try:
        origin, address, port = service_origin(url)
        state = _state(pid, deadline)
        start, arguments, raw, executable, cwd, _owner = state
        startup, source, extras = startup_binding(engine, arguments, executable, cwd)
        model = validate_model(startup, model_path, source)
        model_stat, executable_stat = model.stat(), executable.stat()
        digest, _size = stable_file_digest(executable)
        listener = _listener(pid, address, port)
        if (
            _state(pid, deadline) != state
            or file_stamp(executable.stat()) != file_stamp(executable_stat)
            or (model.stat().st_dev, model.stat().st_ino) != (model_stat.st_dev, model_stat.st_ino)
            or not os.path.samefile(startup, model)
            or _listener(pid, address, port) != listener
        ):
            raise PreflightError("engine_fit_service_identity_changed")
        _remaining(deadline)
        return format_service_binding(
            pid=pid, start_ticks=start, origin=origin, address=address, port=port,
            executable_sha256=digest, raw_argv=raw, cwd=cwd, engine=engine, model=model,
            model_stat=model_stat, source=source, extras=extras, listener_identity=listener,
            listener_source=WINDOWS_LISTENER_SOURCE, process_start_source=WINDOWS_START_SOURCE,
        )
    except (OSError, ValueError, IndexError, ContractError, psutil.Error) as exc:
        raise PreflightError("engine_fit_service_identity_unavailable") from exc


def _children(process):
    children = [child.pid for child in process.children(recursive=False)]
    if any(type(c) is not int or c < 1 for c in children) or len(children) != len(set(children)):
        raise PreflightError("engine_fit_process_counter_unavailable")
    return set(children)


def resource_snapshot(binding):
    deadline = time.monotonic() + 10.0

    def _read_memory():
        _remaining(deadline)
        memory = psutil.virtual_memory().available
        if type(memory) is not int or memory < 0:
            raise PreflightError("system_memory_unavailable")
        _remaining(deadline)
        return memory

    def _read_tree():
        rows = collect_psutil_tree(
            binding,
            lambda pid: psutil_process_row(pid, psutil, _start, _children, check_deadline=lambda: _remaining(deadline)),
            max_nodes=256,
        )
        return sum(r["rss"] for r in rows.values()), sum(r["cpu"] for r in rows.values()), len(rows), None

    return build_resource_snapshot(
        WINDOWS_SCOPE, _read_memory, _read_tree,
        memory_errors=(OSError, psutil.Error, PreflightError),
        tree_errors=(OSError, psutil.Error, PreflightError),
    )
