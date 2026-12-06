"""Pure checks for Windows lab identity. This module does not load native APIs."""

from __future__ import annotations

import hashlib
import ipaddress
import math
import time
from urllib.parse import urlsplit

from inferyard.errors import PreflightError

MAX_INT = 2**63 - 1
MAX_DWORD = 0xFFFFFFFF
MAX_PATH_CHARS = 32767
MAX_ARGV = 1024
MAX_ARGV_BYTES = 128 * 1024
MAX_MANIFEST_ENTRIES = 256
MAX_MANIFEST_BYTES = 64 * 1024**3
_SHA = "0123456789abcdef"


def reject_deadline(deadline: float) -> None:
    if type(deadline) is not float or not math.isfinite(deadline):
        raise PreflightError("lab_windows_deadline_invalid")
    if time.monotonic() >= deadline:
        raise PreflightError("lab_windows_deadline_exceeded")


def positive_int(value: object, code: str, *, limit: int = MAX_INT) -> int:
    if type(value) is not int or not 0 < value <= limit:
        raise PreflightError(code)
    return value


def require_pid(value: object) -> int:
    return positive_int(value, "lab_windows_invalid_pid", limit=MAX_DWORD)


def require_sha256(value: object, code: str) -> str:
    if type(value) is not str or len(value) != 64 or any(c not in _SHA for c in value):
        raise PreflightError(code)
    return value


def parse_origin(origin: object) -> tuple[str, int]:
    if (
        type(origin) is not str or not origin or any(c.isspace() for c in origin)
        or not origin.startswith(("http://", "https://")) or any(mark in origin for mark in "@?#")
    ):
        raise PreflightError("lab_windows_origin_invalid")
    try:
        parts = urlsplit(origin)
        port, host = parts.port, parts.hostname
        if (
            parts.scheme not in {"http", "https"} or parts.path != ""
            or parts.username is not None or parts.password is not None
            or parts.query or parts.fragment or host is None or "%" in host
            or type(port) is not int or not 1 <= port <= 65535
        ):
            raise ValueError
        address = ipaddress.ip_address(host)
    except ValueError as exc:
        raise PreflightError("lab_windows_origin_invalid") from exc
    if (
        not address.is_loopback or address.is_unspecified
        or getattr(address, "ipv4_mapped", None) is not None or str(address) != host
    ):
        raise PreflightError("lab_windows_origin_invalid")
    return str(address), port


def same_account(current: object, owner: object) -> None:
    if any(type(v) is not str or not v or "\0" in v for v in (current, owner)):
        raise PreflightError("lab_windows_identity_incomplete")
    if current.casefold() != owner.casefold():
        raise PreflightError("lab_windows_account_mismatch")


def argv_digest(arguments: object) -> str:
    if type(arguments) is not list or not arguments or len(arguments) > MAX_ARGV:
        raise PreflightError("lab_windows_identity_incomplete")
    try:
        encoded = []
        for argument in arguments:
            if type(argument) is not str or "\0" in argument:
                raise PreflightError("lab_windows_identity_incomplete")
            encoded.append(argument.encode("utf-8"))
    except UnicodeEncodeError as exc:
        raise PreflightError("lab_windows_identity_incomplete") from exc
    raw = b"\0".join(encoded) + b"\0"
    if len(raw) > MAX_ARGV_BYTES:
        raise PreflightError("lab_windows_identity_incomplete")
    return hashlib.sha256(raw).hexdigest()


def cwd_digest(path: object) -> str:
    if type(path) is not str or "/" in path or _split_windows_path(path, allow_slash=False, allow_drive_root=True) is None:
        raise PreflightError("lab_windows_identity_incomplete")
    try:
        return hashlib.sha256(path.encode("utf-8")).hexdigest()
    except UnicodeEncodeError as exc:
        raise PreflightError("lab_windows_identity_incomplete") from exc


def path_key(path: str) -> str:
    return path.replace("/", "\\").casefold()


def same_windows_path(left: object, right: object) -> bool:
    return type(left) is str and type(right) is str and path_key(left) == path_key(right)


def _component_ok(part: str) -> bool:
    return bool(part and part not in {".", ".."} and not part.endswith((".", " ")) and not any(c in part for c in '<>:"|?*'))


def _split_windows_path(path: object, *, allow_slash: bool, allow_drive_root: bool):
    if type(path) is not str or not path or "\0" in path or len(path) > MAX_PATH_CHARS:
        return None
    text = path.replace("/", "\\") if allow_slash else path
    if text.startswith(("\\\\?\\", "\\\\.\\")):
        return None
    if text.startswith("\\\\"):
        if text.endswith("\\"):
            return None
        parts = text[2:].split("\\")
        if len(parts) < (2 if allow_drive_root else 3) or not all(_component_ok(p) for p in parts):
            return None
        return ("unc", "\\\\" + parts[0] + "\\" + parts[1], parts[2:])
    if len(text) >= 3 and text[0].isascii() and text[0].isalpha() and text[1:3] == ":\\":
        tail = text[3:]
        if tail == "":
            return ("drive", text[:3], []) if allow_drive_root else None
        if tail.endswith("\\") or not all(_component_ok(p) for p in tail.split("\\")):
            return None
        return ("drive", text[:3], tail.split("\\"))
    return None


def windows_file_ancestors(path: object) -> list[str]:
    if (parsed := _split_windows_path(path, allow_slash=True, allow_drive_root=False)) is None:
        raise PreflightError("lab_windows_manifest_invalid")
    kind, root, parts = parsed
    ancestors, current = [root], root[:-1] if kind == "drive" else root
    for part in parts:
        current += "\\" + part
        ancestors.append(current)
    return ancestors


def listener_identity(address: str, port: int, pid: int, rows: object) -> str:
    if type(rows) is not list:
        raise PreflightError("lab_windows_identity_incomplete")
    origin = ipaddress.ip_address(address)
    candidates = [p for row in rows if (p := _listener_row(row, port)) is not None and _could_accept(p[0], origin)]
    if not candidates:
        raise PreflightError("lab_windows_listener_mismatch")
    listener, row_pid = candidates[0]
    if len(candidates) != 1 or listener != origin or listener.is_unspecified or listener.version != origin.version:
        raise PreflightError("lab_windows_listener_ambiguous")
    if type(row_pid) is not int:
        raise PreflightError("lab_windows_identity_incomplete")
    if row_pid != pid:
        raise PreflightError("lab_windows_listener_mismatch")
    return f"windows:tcp:{address}:{port}:pid:{pid}"


def _listener_row(row: object, port: int):
    if type(row) is not tuple or len(row) != 3:
        raise PreflightError("lab_windows_identity_incomplete")
    ip_text, row_port, row_pid = row
    if type(row_port) is not int or not 1 <= row_port <= 65535:
        raise PreflightError("lab_windows_identity_incomplete")
    if row_port != port:
        return None
    if type(ip_text) is not str:
        raise PreflightError("lab_windows_identity_incomplete")
    try:
        return ipaddress.ip_address(ip_text), row_pid
    except ValueError as exc:
        raise PreflightError("lab_windows_identity_incomplete") from exc


def _could_accept(listener, origin) -> bool:
    if listener.is_unspecified:
        return origin.version == 4 or listener.version == 6
    return (getattr(listener, "ipv4_mapped", None) is not None and origin.version == 4) or listener == origin
