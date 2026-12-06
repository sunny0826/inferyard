"""Exited-process detection in the Windows process start reader."""

from __future__ import annotations

import errno

import pytest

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
    assert excinfo.value.errno == errno.ESRCH
    # Windows exposes the fourth OSError argument as winerror; POSIX keeps it in args.
    assert getattr(excinfo.value, "winerror", excinfo.value.args[3]) == 87
    assert "GetProcessTimes" not in fake.calls
    assert fake.closed == [_HANDLE]


def test_unreadable_exit_code_closes_the_handle(kernel, monkeypatch):
    monkeypatch.setattr(windows_api, "_error", lambda: OSError("exit code unreadable"))
    fake = kernel(exit_code=None)
    with pytest.raises(OSError):
        windows_api.process_start(4321)
    assert fake.closed == [_HANDLE]
