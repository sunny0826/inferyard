"""Read-only Windows single-GGUF service identity, native file stamps, and NVIDIA temperature."""

from __future__ import annotations

import csv
import ctypes as c
import io
import math
import os
import shutil
import socket
import stat
import subprocess
import threading
import time
from contextlib import suppress
from ctypes import wintypes
from pathlib import Path
from typing import TYPE_CHECKING

import psutil

from inferyard.contracts.json_digest import (
    WINDOWS_LISTENER_SOURCE, WINDOWS_SCOPE, WINDOWS_START_SOURCE,
)

if TYPE_CHECKING:
    from inferyard.contracts.json_digest import JSONRecord
from inferyard.errors import ContractError, PreflightError
from inferyard.platforms.engine_fit_observer_io import (
    build_resource_snapshot, collect_psutil_tree, format_service_binding, psutil_process_row,
)
from inferyard.platforms.environment_constants import sensor_sample
from inferyard.platforms.identity import service_origin

_TEMP_OUTPUT_LIMIT = 64 * 1024
_NOT_REPORTED = frozenset({"N/A", "[N/A]", "Not Supported", "[Not Supported]"})


class _BasicInfo(c.Structure):
    _fields_ = [
        ("creation", c.c_int64), ("access", c.c_int64), ("write", c.c_int64),
        ("change", c.c_int64), ("attributes", c.c_uint32),
    ]


class _StandardInfo(c.Structure):
    _fields_ = [
        ("allocation", c.c_int64), ("size", c.c_int64), ("links", c.c_uint32),
        ("delete_pending", c.c_ubyte), ("directory", c.c_ubyte),
    ]


class _IdInfo(c.Structure):
    _fields_ = [("volume", c.c_uint64), ("identifier", c.c_ubyte * 16)]


def descriptor_stamp(descriptor):
    import msvcrt
    from inferyard.platforms.windows_api import _error, _function, _kernel

    handle, library = msvcrt.get_osfhandle(descriptor), _kernel()
    if _function(library, "GetFileType", [wintypes.HANDLE], c.c_uint32)(handle) != 1:
        raise PreflightError("engine_fit_not_regular_file")
    query = _function(
        library, "GetFileInformationByHandleEx", [wintypes.HANDLE, c.c_int, c.c_void_p, c.c_uint32]
    )
    basic, standard, identity = _BasicInfo(), _StandardInfo(), _IdInfo()
    for kind, info in ((0, basic), (1, standard), (18, identity)):
        if not query(handle, kind, c.byref(info), c.sizeof(info)):
            raise _error()
    if basic.attributes & (0x10 | 0x400) or standard.directory or standard.size < 0:
        raise PreflightError("engine_fit_not_regular_file")
    if standard.delete_pending:
        raise PreflightError("engine_fit_file_changed")
    return (
        identity.volume, bytes(identity.identifier), basic.attributes,
        standard.size, basic.creation, basic.write, basic.change,
    )


def path_stamp(path):
    from inferyard.platforms.windows_api import open_file

    descriptor = open_file(Path(path), os.O_RDONLY)
    try:
        return descriptor_stamp(descriptor)
    finally:
        os.close(descriptor)


def file_hash(path):
    from inferyard.platforms.engine_fit import bounded_stream_sha256, file_stamp
    from inferyard.platforms.windows_api import open_file

    path = Path(path)
    before, link = path.stat(), path.lstat()
    if not stat.S_ISREG(before.st_mode):
        raise PreflightError("engine_fit_not_regular_file")
    resolved = path.resolve(strict=True)
    expected = path_stamp(resolved)
    with os.fdopen(open_file(resolved, os.O_RDONLY), "rb") as stream:
        if descriptor_stamp(stream.fileno()) != expected:
            raise PreflightError("engine_fit_file_changed")
        digest = bounded_stream_sha256(stream, expected[3])
        if descriptor_stamp(stream.fileno()) != expected:
            raise PreflightError("engine_fit_file_changed")
    if (
        path_stamp(path.resolve(strict=True)) != expected
        or file_stamp(path.stat()) != file_stamp(before)
        or file_stamp(path.lstat()) != file_stamp(link)
    ):
        raise PreflightError("engine_fit_file_changed")
    return digest, expected[3]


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


def bind_service(
    engine: str,
    model_path: str | Path,
    pid: int,
    url: str,
    *,
    served_model: str | None = None,
) -> JSONRecord:
    from inferyard.platforms.engine_fit import file_stamp, stable_file_digest
    from inferyard.platforms.engine_fit_entrypoints import startup_binding, validate_model

    _ = served_model
    if engine != "llama-cpp" or type(pid) is not int or pid < 1:
        raise PreflightError("engine_fit_windows_engine_unavailable")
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


def _read_temp_query(executable):
    deadline = time.monotonic() + 2.0
    process = subprocess.Popen(
        [executable, "--query-gpu=index,temperature.gpu", "--format=csv,noheader,nounits"],
        stdin=subprocess.DEVNULL, stdout=subprocess.PIPE, stderr=subprocess.DEVNULL,
        creationflags=subprocess.CREATE_NO_WINDOW if os.name == "nt" else 0,
    )
    output, done = {}, threading.Event()

    def _read():
        try:
            output["data"] = process.stdout.read(_TEMP_OUTPUT_LIMIT + 1)
        except OSError:
            output["failed"] = True
        finally:
            done.set()

    reader = threading.Thread(target=_read, daemon=True)
    reader.start()
    try:
        if not done.wait(max(0, deadline - time.monotonic())):
            raise PreflightError("nvidia_temperature_query_timeout")
        if output.get("failed"):
            raise PreflightError("nvidia_temperature_query_unreadable")
        if len(raw := output["data"]) > _TEMP_OUTPUT_LIMIT:
            raise PreflightError("nvidia_temperature_output_too_large")
        if (rem := deadline - time.monotonic()) <= 0:
            raise PreflightError("nvidia_temperature_query_timeout")
        if process.wait(timeout=rem) != 0:
            raise PreflightError("nvidia_temperature_query_failed")
        return raw.decode("ascii", "strict")
    except subprocess.TimeoutExpired as exc:
        raise PreflightError("nvidia_temperature_query_timeout") from exc
    finally:
        if process.poll() is None:
            with suppress(OSError):
                process.kill()
        try:
            process.wait(timeout=1.0)
        except subprocess.TimeoutExpired:
            with suppress(OSError):
                process.kill()
            with suppress(subprocess.TimeoutExpired):
                process.wait(timeout=0.5)
        reader.join(timeout=1.0)
        if not reader.is_alive():
            process.stdout.close()


def _parse_temp_values(raw):
    values, seen = [], set()
    for row in csv.reader(io.StringIO(raw)):
        if len(row) != 2:
            raise ValueError("nvidia_temperature_invalid_output")
        index_s, reported = (cell.strip() for cell in row)
        if not index_s.isascii() or not index_s.isdigit() or len(index_s) > 5 or (idx := int(index_s)) in seen or len(seen) >= 256:
            raise ValueError("nvidia_temperature_invalid_output")
        seen.add(idx)
        if reported in _NOT_REPORTED:
            value, reason = None, "nvidia_temperature_not_reported"
        else:
            value, reason = float(reported), None
            if not math.isfinite(value) or not -273.15 <= value <= 200:
                raise ValueError("nvidia_temperature_invalid_output")
        values.append((f"nvidia-smi:gpu:{idx}:temperature.gpu", value, reason))
    if not values:
        raise ValueError("nvidia_temperature_no_devices")
    return values


class WindowsTemperature:
    sources = [{"metric_name": "temperature"}]

    def collect(self, phase, request_id):
        started = time.monotonic_ns()
        try:
            if (executable := shutil.which("nvidia-smi")) is None:
                raise PreflightError("nvidia_temperature_tool_unavailable")
            values = _parse_temp_values(_read_temp_query(executable))
        except (OSError, UnicodeError, ValueError, PreflightError, subprocess.TimeoutExpired) as exc:
            reason = str(exc) if isinstance(exc, PreflightError) else "nvidia_temperature_query_unavailable"
            values = [("nvidia-smi:unavailable", None, reason)]
        finished = time.monotonic_ns()
        return [
            sensor_sample(
                "windows-nvidia-temperature.v1", phase, request_id, "temperature", source,
                "celsius", "gpu_temperature_reported", value, value, reason, started, finished,
            )
            for source, value, reason in values
        ]
