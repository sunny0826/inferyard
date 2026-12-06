"""Injectable Windows lab API. WinDLL loads only on a real Windows call."""

from __future__ import annotations

import os
import sys
from pathlib import Path

from inferyard.errors import PreflightError

PROCESS_QUERY_LIMITED_INFORMATION = 0x1000
SYNCHRONIZE = 0x00100000
PROCESS_ACCESS = PROCESS_QUERY_LIMITED_INFORMATION | SYNCHRONIZE
WAIT_FAILED = 0xFFFFFFFF

_REAL = None


def _bounded_open_process(open_process, pid: int):
    """Open with query+synchronize only. ``open_process`` receives that mask."""
    from inferyard.platforms.windows_lab_checks import require_pid

    require_pid(pid)
    return open_process(PROCESS_ACCESS, False, pid)


def current_windows_lab_api():
    if sys.platform != "win32":
        raise PreflightError("lab_windows_api_unavailable")
    global _REAL
    if _REAL is None:
        _REAL = WindowsLabApi()
    return _REAL


class WindowsLabApi:
    """Real WinAPI adapter. Methods refuse before WinDLL when not running on Windows."""

    @staticmethod
    def _windows_only() -> None:
        if sys.platform != "win32":
            raise PreflightError("lab_windows_api_unavailable")

    def open_process(self, pid: int):
        self._windows_only()
        from inferyard.platforms.windows_api import open_process_handle

        return _bounded_open_process(lambda acc, inh, v: open_process_handle(v, acc, inherit=inh), pid)

    def close_handle(self, handle) -> None:
        self._windows_only()
        from inferyard.platforms.windows_api import close_handle

        close_handle(handle, check=True)

    def creation_filetime(self, handle) -> int:
        self._windows_only()
        from inferyard.platforms.windows_api import handle_creation_filetime

        return handle_creation_filetime(handle)

    def wait_result(self, handle) -> int:
        self._windows_only()
        from ctypes import wintypes

        from inferyard.platforms.windows_api import _error, _function, _kernel

        result = _function(_kernel(), "WaitForSingleObject", [wintypes.HANDLE, wintypes.DWORD], wintypes.DWORD)(handle, 0)
        if result == WAIT_FAILED:
            raise _error()
        return int(result)

    def _psutil_call(self, fn):
        self._windows_only()
        import psutil

        try:
            return fn(psutil)
        except (OSError, psutil.Error) as exc:
            raise PreflightError("lab_windows_identity_incomplete") from exc

    def current_account(self) -> str:
        return self._psutil_call(lambda ps: ps.Process().username())

    def process_account(self, pid: int) -> str:
        return self._psutil_call(lambda ps: ps.Process(pid).username())

    def process_executable(self, pid: int) -> str:
        return self._psutil_call(lambda ps: ps.Process(pid).exe())

    def process_argv(self, pid: int) -> list[str]:
        return self._psutil_call(lambda ps: ps.Process(pid).cmdline())

    def process_cwd(self, pid: int) -> str:
        return self._psutil_call(lambda ps: str(Path(ps.Process(pid).cwd()).resolve(strict=True)))

    def tcp_listeners(self) -> list[tuple[str, int, int | None]]:
        return self._psutil_call(
            lambda ps: [(r.laddr.ip, r.laddr.port, r.pid) for r in ps.net_connections(kind="tcp") if r.status == ps.CONN_LISTEN]
        )

    def executable_sha256(self, path: str) -> str:
        """Reuse the existing Windows file hash. It has no per-chunk deadline."""
        self._windows_only()
        from inferyard.platforms.engine_fit_windows_files import file_hash

        try:
            digest, _size = file_hash(path)
        except (OSError, PreflightError) as exc:
            raise PreflightError("lab_windows_executable_unreadable") from exc
        if type(digest) is not str:
            raise PreflightError("lab_windows_executable_unreadable")
        return digest

    def reject_reparse(self, path: str) -> None:
        os.close(self.open_read(path))

    def path_stamp(self, path: str):
        self._windows_only()
        from inferyard.platforms.engine_fit_windows_files import path_stamp

        return path_stamp(path)

    def open_read(self, path: str):
        self._windows_only()
        from inferyard.platforms.windows_api import open_file

        return open_file(Path(path), os.O_RDONLY)

    def descriptor_stamp(self, handle):
        self._windows_only()
        from inferyard.platforms.engine_fit_windows_files import descriptor_stamp

        return descriptor_stamp(handle)

    def read_file(self, handle, size: int) -> bytes:
        self._windows_only()
        return os.read(handle, size)

    def close_file(self, handle) -> None:
        self._windows_only()
        os.close(handle)
