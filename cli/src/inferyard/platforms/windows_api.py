"""Small Windows APIs with explicit handle ownership and exact process creation identity."""

import ctypes
import errno
import os
from ctypes import wintypes

_STILL_ACTIVE = 259
_ERROR_INVALID_PARAMETER = 87


def _kernel():
    return ctypes.WinDLL("kernel32", use_last_error=True)


def _function(library, name, arguments, result=wintypes.BOOL):
    fn = getattr(library, name)
    fn.argtypes, fn.restype = arguments, result
    return fn


def _error():
    return ctypes.WinError(ctypes.get_last_error())


def _long_path(path):
    value = os.path.abspath(str(path))
    if value.startswith("\\\\?\\"):
        return value
    return "\\\\?\\UNC\\" + value[2:] if value.startswith("\\\\") else "\\\\?\\" + value


def open_process_handle(pid, access=0x1000, *, inherit=False, library=None):
    lib = _kernel() if library is None else library
    handle = _function(lib, "OpenProcess", [wintypes.DWORD, wintypes.BOOL, wintypes.DWORD], wintypes.HANDLE)(
        access, inherit, pid
    )
    if not handle:
        raise _error()
    return handle


def close_handle(handle, *, check=False, library=None):
    lib = _kernel() if library is None else library
    if not _function(lib, "CloseHandle", [wintypes.HANDLE])(handle) and check:
        raise _error()


def handle_creation_filetime(handle, *, library=None):
    lib = _kernel() if library is None else library
    get_times = _function(lib, "GetProcessTimes", [wintypes.HANDLE] + [ctypes.POINTER(wintypes.FILETIME)] * 4)
    values = [wintypes.FILETIME() for _ in range(4)]
    if not get_times(handle, *(ctypes.byref(value) for value in values)):
        raise _error()
    return (values[0].dwHighDateTime << 32) | values[0].dwLowDateTime


def process_start(pid):
    library = _kernel()
    get_exit_code = _function(library, "GetExitCodeProcess", [wintypes.HANDLE, ctypes.POINTER(wintypes.DWORD)])
    handle = open_process_handle(pid, 0x1000, inherit=False, library=library)
    try:
        exit_code = wintypes.DWORD()
        if not get_exit_code(handle, ctypes.byref(exit_code)):
            raise _error()
        if exit_code.value != _STILL_ACTIVE:
            raise OSError(errno.ESRCH, "process has exited", None, _ERROR_INVALID_PARAMETER)
        return handle_creation_filetime(handle, library=library)
    finally:
        close_handle(handle, library=library)


class FileInformation(ctypes.Structure):
    _fields_ = [
        ("attributes", wintypes.DWORD), ("creation", wintypes.FILETIME),
        ("access", wintypes.FILETIME), ("write", wintypes.FILETIME),
        ("volume", wintypes.DWORD), ("size_high", wintypes.DWORD), ("size_low", wintypes.DWORD),
        ("links", wintypes.DWORD), ("index_high", wintypes.DWORD), ("index_low", wintypes.DWORD),
    ]


_FileInfo = FileInformation


def create_file_handle(path, access, share_mode, disposition, flags=0x02200000, *, library=None):
    lib = _kernel() if library is None else library
    create = _function(
        lib, "CreateFileW",
        [wintypes.LPCWSTR, wintypes.DWORD, wintypes.DWORD, ctypes.c_void_p, wintypes.DWORD, wintypes.DWORD, wintypes.HANDLE],
        wintypes.HANDLE,
    )
    handle = create(_long_path(path), access, share_mode, None, disposition, flags, None)
    if handle == ctypes.c_void_p(-1).value:
        raise _error()
    return handle


def file_info_by_handle(handle, *, library=None):
    lib = _kernel() if library is None else library
    info = FileInformation()
    if not _function(lib, "GetFileInformationByHandle", [wintypes.HANDLE, ctypes.POINTER(FileInformation)])(
        handle, ctypes.byref(info)
    ):
        raise _error()
    return info


def open_file(path, flags):
    import msvcrt

    library = _kernel()
    access = 0xC0000000 if flags & os.O_RDWR else 0x40000000 if flags & os.O_WRONLY else 0x80000000
    disposition = 1 if flags & os.O_EXCL else 4 if flags & os.O_CREAT else 3
    handle = create_file_handle(path, access, 7, disposition, library=library)
    try:
        if file_info_by_handle(handle, library=library).attributes & 0x400:
            raise OSError("reparse_point_rejected")
        return msvcrt.open_osfhandle(handle, (flags & (os.O_WRONLY | os.O_RDWR)) | os.O_BINARY)
    except BaseException:
        close_handle(handle, library=library)
        raise


def move_file(temporary, path, overwrite):
    if not _function(_kernel(), "MoveFileExW", [wintypes.LPCWSTR, wintypes.LPCWSTR, wintypes.DWORD])(
        _long_path(temporary), _long_path(path), 8 | int(overwrite)
    ):
        raise _error()


def owner_session(pid):
    """Read-only token SID hex and session id for one Windows PID."""
    kernel, security = _kernel(), ctypes.WinDLL("advapi32", use_last_error=True)
    open_token = _function(security, "OpenProcessToken", [wintypes.HANDLE, wintypes.DWORD, ctypes.POINTER(wintypes.HANDLE)])
    token_info = _function(
        security, "GetTokenInformation",
        [wintypes.HANDLE, ctypes.c_int, ctypes.c_void_p, wintypes.DWORD, ctypes.POINTER(wintypes.DWORD)],
    )
    sid_length = _function(security, "GetLengthSid", [ctypes.c_void_p], wintypes.DWORD)
    session_id = _function(kernel, "ProcessIdToSessionId", [wintypes.DWORD, ctypes.POINTER(wintypes.DWORD)])
    handle, token = open_process_handle(pid, 0x1000, inherit=False, library=kernel), wintypes.HANDLE()
    try:
        if not open_token(handle, 0x0008, ctypes.byref(token)):
            raise _error()
        size = wintypes.DWORD()
        token_info(token, 1, None, 0, ctypes.byref(size))
        if not 0 < size.value <= 65536:
            raise OSError("token_size_unavailable")
        buffer = ctypes.create_string_buffer(size.value)
        if not token_info(token, 1, buffer, size, ctypes.byref(size)):
            raise _error()
        sid = ctypes.cast(buffer, ctypes.POINTER(ctypes.c_void_p))[0]
        if not 0 < (length := sid_length(sid)) <= 68:
            raise OSError("sid_unavailable")
        session = wintypes.DWORD()
        if not session_id(pid, ctypes.byref(session)):
            raise _error()
        return ctypes.string_at(sid, length).hex(), session.value
    finally:
        if token:
            close_handle(token, library=kernel)
        close_handle(handle, library=kernel)
