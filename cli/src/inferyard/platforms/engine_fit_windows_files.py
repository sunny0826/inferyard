"""Uniform native Windows file stamps; never mix Python stat/fstat semantics."""

import ctypes as c
import os
import stat
from ctypes import wintypes
from pathlib import Path

from inferyard.errors import PreflightError
from inferyard.platforms.windows_api import _error, _function, _kernel, open_file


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
    descriptor = open_file(Path(path), os.O_RDONLY)
    try:
        return descriptor_stamp(descriptor)
    finally:
        os.close(descriptor)


def file_hash(path):
    from inferyard.platforms.engine_fit import bounded_stream_sha256, file_stamp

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
