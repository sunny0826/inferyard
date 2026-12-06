"""Injectable Windows lab API and deadline-aware file manifest verification."""

from __future__ import annotations

import hashlib
import os
import sys
from pathlib import Path

from inferyard.errors import PreflightError

PROCESS_QUERY_LIMITED_INFORMATION = 0x1000
SYNCHRONIZE = 0x00100000
PROCESS_ACCESS = PROCESS_QUERY_LIMITED_INFORMATION | SYNCHRONIZE
WAIT_FAILED = 0xFFFFFFFF
ROLES = frozenset({"model", "engine", "library", "component_ledger", "template"})
_FIELDS = frozenset({"path", "role", "bytes", "sha256"})
READ_CHUNK_BYTES = 1024 * 1024
HASH_BASE_SECONDS = 180
HASH_BYTES_PER_SECOND = 32 * 1024**2
_REAL = None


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
        from inferyard.platforms.windows_lab_process import require_pid

        require_pid(pid)
        return open_process_handle(pid, PROCESS_ACCESS, inherit=False)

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
        self._windows_only()
        from inferyard.platforms.engine_fit_windows import file_hash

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
        from inferyard.platforms.engine_fit_windows import path_stamp

        return path_stamp(path)

    def open_read(self, path: str):
        self._windows_only()
        from inferyard.platforms.windows_api import open_file

        return open_file(Path(path), os.O_RDONLY)

    def descriptor_stamp(self, handle):
        self._windows_only()
        from inferyard.platforms.engine_fit_windows import descriptor_stamp

        return descriptor_stamp(handle)

    def read_file(self, handle, size: int) -> bytes:
        self._windows_only()
        return os.read(handle, size)

    def close_file(self, handle) -> None:
        self._windows_only()
        os.close(handle)


def manifest_hash_seconds(entries: list[dict]) -> int:
    total = sum(item["bytes"] for item in _parse_entries(entries))
    return HASH_BASE_SECONDS + (total + HASH_BYTES_PER_SECOND - 1) // HASH_BYTES_PER_SECOND


def verify_file_manifest(entries: list[dict], *, deadline: float) -> list[dict]:
    from inferyard.platforms.windows_lab_process import reject_deadline

    reject_deadline(deadline)
    items, api = _parse_entries(entries), current_windows_lab_api()
    verified = [_verify_one(api, item, deadline) for item in items]
    reject_deadline(deadline)
    return verified


def _parse_entries(entries: object) -> list[dict]:
    from inferyard.platforms.windows_lab_process import (
        MAX_MANIFEST_BYTES, MAX_MANIFEST_ENTRIES, path_key, positive_int, require_sha256,
        windows_file_ancestors,
    )

    if type(entries) is not list or not 1 <= len(entries) <= MAX_MANIFEST_ENTRIES:
        raise PreflightError("lab_windows_manifest_invalid")
    parsed, seen, total = [], set(), 0
    for entry in entries:
        if type(entry) is not dict or set(entry) != _FIELDS or type(entry["role"]) is not str or entry["role"] not in ROLES:
            raise PreflightError("lab_windows_manifest_invalid")
        size = positive_int(entry["bytes"], "lab_windows_manifest_invalid")
        if (total := total + size) > MAX_MANIFEST_BYTES:
            raise PreflightError("lab_windows_manifest_invalid")
        ancestors = windows_file_ancestors(entry["path"])
        if (key := path_key(ancestors[-1])) in seen:
            raise PreflightError("lab_windows_manifest_duplicate")
        seen.add(key)
        parsed.append({
            "path": entry["path"], "role": entry["role"], "bytes": size,
            "sha256": require_sha256(entry["sha256"], "lab_windows_manifest_invalid"),
            "ancestors": ancestors,
        })
    return parsed


def _verify_one(api, item: dict, deadline: float) -> dict:
    from inferyard.platforms.windows_lab_process import reject_deadline

    try:
        for ancestor in item["ancestors"]:
            reject_deadline(deadline)
            try:
                api.reject_reparse(ancestor)
            except OSError as exc:
                if str(exc) == "reparse_point_rejected":
                    raise PreflightError("lab_windows_reparse_rejected") from exc
                raise
            reject_deadline(deadline)
        leaf = item["ancestors"][-1]
        before = _require_stamp(api.path_stamp(leaf))
        reject_deadline(deadline)
        if type(before[3]) is not int or before[3] != item["bytes"]:
            raise PreflightError("lab_windows_file_identity_mismatch")
        handle = api.open_read(leaf)
        try:
            if _require_stamp(api.descriptor_stamp(handle)) != before:
                raise PreflightError("lab_windows_file_changed")
            reject_deadline(deadline)
            digest = _digest(api, handle, item["bytes"], deadline)
            if _require_stamp(api.descriptor_stamp(handle)) != before:
                raise PreflightError("lab_windows_file_changed")
            reject_deadline(deadline)
        finally:
            api.close_file(handle)
        reject_deadline(deadline)
        if _require_stamp(api.path_stamp(leaf)) != before:
            raise PreflightError("lab_windows_file_changed")
        reject_deadline(deadline)
    except OSError as exc:
        raise PreflightError("lab_windows_file_unreadable") from exc
    if digest != item["sha256"]:
        raise PreflightError("lab_windows_hash_mismatch")
    reject_deadline(deadline)
    return {
        "path": item["path"], "role": item["role"], "bytes": item["bytes"],
        "sha256": item["sha256"], "native_stamp": _native_stamp(before),
    }


def _digest(api, handle, size: int, deadline: float) -> str:
    from inferyard.platforms.windows_lab_process import reject_deadline

    hasher, remaining = hashlib.sha256(), size
    while remaining:
        reject_deadline(deadline)
        chunk = api.read_file(handle, min(READ_CHUNK_BYTES, remaining))
        reject_deadline(deadline)
        if type(chunk) is not bytes or not chunk or len(chunk) > remaining:
            raise PreflightError("lab_windows_file_changed")
        hasher.update(chunk)
        remaining -= len(chunk)
    extra = api.read_file(handle, 1)
    reject_deadline(deadline)
    if type(extra) is not bytes or extra:
        raise PreflightError("lab_windows_file_changed")
    return hasher.hexdigest()


def _require_stamp(value):
    if type(value) is not tuple or len(value) != 7:
        raise PreflightError("lab_windows_file_unreadable")
    return value


def _native_stamp(stamp) -> list:
    from inferyard.platforms.windows_lab_process import MAX_INT

    volume, identifier, attributes, size, creation, write, change = stamp
    bounds = (
        (volume, 0, 2**64 - 1), (attributes, 0, 0xFFFFFFFF), (size, 1, MAX_INT),
        (creation, -(2**63), MAX_INT), (write, -(2**63), MAX_INT), (change, -(2**63), MAX_INT),
    )
    if (
        type(identifier) is not bytes or len(identifier) != 16
        or any(type(val) is not int or not lo <= val <= hi for val, lo, hi in bounds)
    ):
        raise PreflightError("lab_windows_file_unreadable")
    return [volume, identifier.hex(), attributes, size, creation, write, change]
