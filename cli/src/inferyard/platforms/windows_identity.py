"""Read-only Windows process, listener and host identity; no service lifecycle actions."""

import errno
import os
import platform
import socket
import winreg
from pathlib import Path

import psutil

from inferyard.errors import PreflightError
from inferyard.platforms.startup_arguments import verify_process_pipeline
from inferyard.platforms.platform_io import durability
from inferyard.platforms.windows_api import process_start


def process_start_ticks(pid):
    try:
        return process_start(pid)
    except OSError as exc:
        exited = getattr(exc, "winerror", None) == 87 or exc.errno == errno.ESRCH
        reason = "service_process_unavailable" if exited else "service_identity_unreadable"
        raise PreflightError(reason) from exc


def process_arguments(pid):
    try:
        arguments = psutil.Process(pid).cmdline()
        if not arguments:
            raise PreflightError("service_identity_unreadable")
        return arguments
    except psutil.Error as exc:
        raise PreflightError("service_identity_unreadable") from exc


def memory_available():
    try:
        return psutil.virtual_memory().available
    except OSError as exc:
        raise PreflightError("system_memory_unavailable") from exc


def verify_listener(pid, address, port):
    family = socket.AF_INET6 if ":" in address else socket.AF_INET
    try:
        matches = [
            row
            for row in psutil.net_connections(kind="tcp")
            if row.family == family
            and row.status == psutil.CONN_LISTEN
            and row.laddr.port == port
            and row.laddr.ip in (address, "::" if family == socket.AF_INET6 else "0.0.0.0")
        ]
        if len(matches) == 1 and matches[0].pid == pid:
            return f"windows:tcp:{address}:{port}:pid:{pid}"
    except (OSError, psutil.Error) as exc:
        raise PreflightError("listener_identity_unavailable") from exc
    raise PreflightError("endpoint_pid_mismatch")


def _cuda_backend(process, engine):
    cuda = Path(engine.path).parent / "ggml-cuda.dll"
    if not cuda.is_file() or not any(
        Path(mapping.path).name.lower() == "ggml-cuda.dll" and os.path.samefile(mapping.path, cuda)
        for mapping in process.memory_maps(grouped=True)
    ):
        raise PreflightError("cuda_backend_library_not_loaded")
    return {
        "gpu_backend": {
            "backend": "cuda",
            "loaded_library": str(cuda),
            "source": "process_memory_maps",
        }
    }


def verify_process(config, model, engine, address, port):
    return verify_process_pipeline(
        config,
        model,
        engine,
        get_start_ticks=process_start_ticks,
        open_process=psutil.Process,
        match_exe=lambda proc, eng: os.path.samefile(proc.exe(), eng.path),
        read_args=lambda _proc, pid: process_arguments(pid)[1:],
        has_slots_debug=lambda proc: proc.environ().get("LLAMA_SERVER_SLOTS_DEBUG") == "1",
        read_cwd=lambda proc: Path(proc.cwd()),
        check_listener=lambda _proc, pid, _pre: {
            "process_start_source": "GetProcessTimes:creation_FILETIME_100ns_since_1601",
            "listener_inode": None,
            "listener_identity": verify_listener(pid, address, port),
            "listener_source": "GetExtendedTcpTable:owner_pid",
        },
        after_recheck=(
            (lambda proc, _pid: _cuda_backend(proc, engine))
            if config["engine"].get("backend") == "cuda"
            else None
        ),
        model_binding="verified_startup_file_identity",
        error_types=(OSError, psutil.Error),
    )


def _cpu_model():
    try:
        with winreg.OpenKey(
            winreg.HKEY_LOCAL_MACHINE, r"HARDWARE\DESCRIPTION\System\CentralProcessor\0"
        ) as key:
            return winreg.QueryValueEx(key, "ProcessorNameString")[0].strip()
    except OSError:
        return None


def environment_snapshot(constants=None):
    from inferyard.platforms.environment_constants import (
        base_environment_snapshot,
        constant_value,
    )

    memory = psutil.virtual_memory()
    battery = psutil.sensors_battery()
    return base_environment_snapshot(
        constants,
        platform_value="Windows",
        os_release=constant_value(
            constants, "os_release", lambda: {"ID": "Windows", "VERSION_ID": platform.version()}
        ),
        cpu_model=constant_value(constants, "cpu_model", _cpu_model),
        memory_total_bytes=memory.total,
        mem_available_bytes=memory.available,
        memory_source="GlobalMemoryStatusEx:ullAvailPhys",
        ac_online=battery.power_plugged if battery is not None else None,
        evidence_durability=constant_value(constants, "evidence_durability", durability),
        limitations=["windows_thermal_power_policy_and_swap_counters_unavailable"],
    )
