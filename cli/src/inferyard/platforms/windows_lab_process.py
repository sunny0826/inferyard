"""Windows process-object identity for lab binding."""

from __future__ import annotations

from inferyard.contracts.engine_fit_native_sources import WINDOWS_LISTENER_SOURCE, WINDOWS_START_SOURCE
from inferyard.errors import PreflightError
from inferyard.platforms.windows_lab_api import current_windows_lab_api
from inferyard.platforms.windows_lab_checks import (
    MAX_INT,
    argv_digest,
    cwd_digest,
    listener_identity,
    parse_origin,
    positive_int,
    reject_deadline,
    require_pid,
    require_sha256,
    same_account,
    same_windows_path,
    windows_file_ancestors,
)

BINDING_FIELDS = (
    "pid", "creation_filetime", "origin", "executable_path",
    "executable_sha256", "argv_sha256", "cwd_sha256",
)
_WAIT_OBJECT_0 = 0
_WAIT_TIMEOUT = 0x102


class ProcessHandle:
    """Query+synchronize handle. CloseHandle runs once after a successful open."""

    def __init__(self, pid: int):
        self._pid, self._api, self._handle, self._closed = pid, None, None, False

    def __enter__(self):
        require_pid(self._pid)
        self._api = current_windows_lab_api()
        try:
            handle = self._api.open_process(self._pid)
        except OSError as exc:
            code = "lab_windows_process_missing" if getattr(exc, "winerror", None) == 87 else "lab_windows_process_unknown"
            raise PreflightError(code) from exc
        if handle is None:
            raise PreflightError("lab_windows_process_unknown")
        self._handle = handle
        return self

    def __exit__(self, exc_type, exc, tb):
        self.close()
        return False

    def close(self) -> None:
        if self._closed:
            return
        self._closed, handle, self._handle = True, self._handle, None
        if handle is None or self._api is None:
            return
        try:
            self._api.close_handle(handle)
        except OSError as exc:
            raise PreflightError("lab_windows_process_unknown") from exc

    def _call(self, method: str):
        if self._closed or self._handle is None or self._api is None:
            raise PreflightError("lab_windows_process_unknown")
        try:
            return getattr(self._api, method)(self._handle)
        except OSError as exc:
            raise PreflightError("lab_windows_process_unknown") from exc

    def creation_filetime(self) -> int:
        value = self._call("creation_filetime")
        if type(value) is not int or not 0 < value <= MAX_INT:
            raise PreflightError("lab_windows_process_unknown")
        return value

    def is_exited(self) -> bool:
        result = self._call("wait_result")
        if type(result) is not int or result not in (_WAIT_OBJECT_0, _WAIT_TIMEOUT):
            raise PreflightError("lab_windows_process_unknown")
        return result == _WAIT_OBJECT_0


def verify_process_binding(
    expected: dict, *, deadline: float, bound_executable=None, inspect_details=None
) -> dict:
    reject_deadline(deadline)
    fields = _binding(expected)
    with ProcessHandle(fields["pid"]) as primary:
        reject_deadline(deadline)
        created = primary.creation_filetime()
        reject_deadline(deadline)
        if created != fields["creation_filetime"]:
            raise PreflightError("lab_windows_filetime_mismatch")
        if primary.is_exited():
            raise PreflightError("lab_windows_process_exited")
        reject_deadline(deadline)
        with ProcessHandle(fields["pid"]) as confirm:
            _same_object(primary, confirm, created, deadline)
            _details(fields, deadline, bound_executable)
            details = inspect_details() if inspect_details is not None else None
            if bound_executable is not None and not bound_executable.unchanged():
                raise PreflightError("identity_file_changed")
            _same_object(primary, confirm, created, deadline)
        reject_deadline(deadline)
        if primary.creation_filetime() != created:
            raise PreflightError("lab_windows_pid_reused")
        reject_deadline(deadline)
        if primary.is_exited():
            raise PreflightError("lab_windows_process_exited")
        reject_deadline(deadline)
    reject_deadline(deadline)
    result = {
        **{key: expected[key] for key in BINDING_FIELDS},
        **({"details": details} if inspect_details is not None else {}),
        "listener_identity": fields["listener_identity"],
        "listener_source": WINDOWS_LISTENER_SOURCE,
        "process_start_source": WINDOWS_START_SOURCE,
    }
    reject_deadline(deadline)
    return result


def _same_object(primary: ProcessHandle, confirm: ProcessHandle, created: int, deadline: float) -> None:
    if primary.creation_filetime() != created or confirm.creation_filetime() != created:
        raise PreflightError("lab_windows_pid_reused")
    reject_deadline(deadline)
    if primary.is_exited() or confirm.is_exited():
        raise PreflightError("lab_windows_process_exited")
    reject_deadline(deadline)


def _details(fields: dict, deadline: float, bound_executable=None) -> None:
    api, pid = current_windows_lab_api(), fields["pid"]
    try:
        reject_deadline(deadline)
        same_account(api.current_account(), api.process_account(pid))
        if not same_windows_path(api.process_executable(pid), fields["executable_path"]):
            raise PreflightError("lab_windows_binding_mismatch")
        if argv_digest(api.process_argv(pid)) != fields["argv_sha256"] or cwd_digest(api.process_cwd(pid)) != fields["cwd_sha256"]:
            raise PreflightError("lab_windows_hash_mismatch")
        fields["listener_identity"] = listener_identity(fields["address"], fields["port"], pid, api.tcp_listeners())
        reject_deadline(deadline)
        if bound_executable is None:
            digest = api.executable_sha256(fields["executable_path"])
        else:
            if (
                not same_windows_path(bound_executable.path, fields["executable_path"])
                or bound_executable.sha256 != fields["executable_sha256"]
                or not bound_executable.unchanged()
            ):
                raise PreflightError("identity_file_changed")
            digest = bound_executable.sha256
        reject_deadline(deadline)
    except OSError as exc:
        raise PreflightError("lab_windows_identity_incomplete") from exc
    if require_sha256(digest, "lab_windows_executable_unreadable") != fields["executable_sha256"]:
        raise PreflightError("lab_windows_hash_mismatch")


def _binding(expected: dict) -> dict:
    if type(expected) is not dict or set(expected) != set(BINDING_FIELDS):
        raise PreflightError("lab_windows_binding_invalid")
    address, port = parse_origin(expected["origin"])
    try:
        windows_file_ancestors(expected["executable_path"])
    except PreflightError as exc:
        raise PreflightError("lab_windows_binding_invalid") from exc
    return {
        "pid": require_pid(expected["pid"]),
        "creation_filetime": positive_int(expected["creation_filetime"], "lab_windows_invalid_filetime"),
        "address": address,
        "port": port,
        "executable_path": expected["executable_path"],
        **{k: require_sha256(expected[k], "lab_windows_binding_invalid") for k in ("executable_sha256", "argv_sha256", "cwd_sha256")},
    }
