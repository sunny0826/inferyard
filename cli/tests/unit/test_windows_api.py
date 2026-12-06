"""Exited-process detection in the Windows process start reader."""

from __future__ import annotations

import errno
import importlib
import sys
from types import SimpleNamespace

import pytest

from inferyard.errors import PreflightError
from inferyard.platforms import windows_api

_HANDLE = 4242
_CREATION = (7 << 32) | 11


class _Function:
    """Callable stand-in that records the argument types the reader declares."""

    def __init__(self, name: str, call):
        self.name = name
        self._call = call
        self.argtypes = None
        self.restype = None

    def __call__(self, *arguments):
        return self._call(*arguments)


class _Kernel:
    def __init__(self, *, exit_code: int | None, times: bool = True):
        self.closed: list[int] = []
        self.calls: list[str] = []
        self._exit_code = exit_code
        self._times = times

    def __getattr__(self, name: str) -> _Function:
        table = {
            "OpenProcess": self._open_process,
            "CloseHandle": self._close,
            "GetProcessTimes": self._process_times,
            "GetExitCodeProcess": self._exit,
        }
        return _Function(name, table[name])

    def _open_process(self, access, inherit, pid):
        self.calls.append("OpenProcess")
        assert access == 0x1000 and inherit is False
        return _HANDLE

    def _close(self, handle):
        self.closed.append(handle)
        return 1

    def _process_times(self, handle, *values):
        self.calls.append("GetProcessTimes")
        if not self._times:
            return 0
        for index, value in enumerate(values):
            value._obj.dwHighDateTime = 7
            value._obj.dwLowDateTime = 11 + index
        return 1

    def _exit(self, handle, code):
        self.calls.append("GetExitCodeProcess")
        if self._exit_code is None:
            return 0
        code._obj.value = self._exit_code
        return 1


@pytest.fixture
def kernel(monkeypatch):
    def install(**options):
        fake = _Kernel(**options)
        monkeypatch.setattr(windows_api, "_kernel", lambda: fake)
        return fake

    return install


@pytest.fixture
def windows_identity(monkeypatch):
    monkeypatch.setitem(sys.modules, "winreg", SimpleNamespace())
    return importlib.import_module("inferyard.platforms.windows_identity")


def _process_error(code: int, message: str, *, winerror: int | None = None) -> OSError:
    error = OSError(code, message)
    if winerror is not None:
        error.winerror = winerror
    return error


def test_live_process_returns_creation_time(kernel):
    fake = kernel(exit_code=259)
    assert windows_api.process_start(4321) == _CREATION
    assert fake.calls == ["OpenProcess", "GetExitCodeProcess", "GetProcessTimes"]
    assert fake.closed == [_HANDLE]


def test_exited_process_is_reported_as_gone(kernel):
    # Any caller still holding the terminated process HANDLE keeps OpenProcess succeeding.
    fake = kernel(exit_code=1)
    with pytest.raises(OSError) as excinfo:
        windows_api.process_start(4321)
    if hasattr(excinfo.value, "winerror"):
        assert excinfo.value.winerror == 87
        assert excinfo.value.errno == errno.EINVAL
    else:
        assert excinfo.value.errno == errno.ESRCH
        assert excinfo.value.args[3] == 87
    assert "GetProcessTimes" not in fake.calls
    assert fake.closed == [_HANDLE]


def test_unreadable_exit_code_closes_the_handle(kernel, monkeypatch):
    monkeypatch.setattr(windows_api, "_error", lambda: OSError("exit code unreadable"))
    fake = kernel(exit_code=None)
    with pytest.raises(OSError):
        windows_api.process_start(4321)
    assert fake.closed == [_HANDLE]


@pytest.mark.parametrize(
    ("error", "reason"),
    [
        pytest.param(
            _process_error(errno.EINVAL, "invalid parameter", winerror=87),
            "service_process_unavailable",
            id="windows-exited",
        ),
        pytest.param(
            _process_error(errno.ESRCH, "process has exited"),
            "service_process_unavailable",
            id="posix-exited",
        ),
        pytest.param(
            _process_error(errno.EACCES, "access denied"),
            "service_identity_unreadable",
            id="access-denied",
        ),
    ],
)
def test_process_start_ticks_maps_os_errors(windows_identity, monkeypatch, error, reason):
    def fail(_pid):
        raise error

    monkeypatch.setattr(windows_identity, "process_start", fail)
    with pytest.raises(PreflightError) as excinfo:
        windows_identity.process_start_ticks(4321)
    assert str(excinfo.value) == reason
