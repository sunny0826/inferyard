"""Exclusive preparation outputs and fixed, credential-safe failure categories."""

import errno
import hashlib
import json
import math
import os
import platform
import stat
from contextlib import contextmanager
from pathlib import Path

from inferyard._io import (
    atomic_write_bytes as _atomic_write_bytes, now_iso as _now_iso, sha256_bytes as sha256,
    sha256_file as sha256_file,
)
from inferyard.contracts.validation import strict_json_loads
from inferyard.errors import ContractError, PreflightError
from inferyard.platforms.output_tree import anchored
from inferyard.platforms.platform_io import is_reparse


class PreparationError(RuntimeError):
    def __init__(self, reason, code=2, *, details=None):
        self.reason = reason
        self.code = code
        self.details = details
        super().__init__(reason)


class StreamOpenError(RuntimeError):
    """Raised when opening the initial HTTP download stream fails before body transfer."""

    def __init__(self, cause: str) -> None:
        self.cause = cause
        super().__init__(cause)


def failure_details(stage: str, cause: str) -> dict[str, str]:
    return {"failure_stage": stage, "failure_cause": cause}


def classify_http_status(status_code: int) -> str:
    if status_code in (401, 403):
        return "auth_required"
    return {404: "not_found", 429: "rate_limited"}.get(status_code, "upstream_http_error")


def classify_httpx_error(exc: Exception) -> str:
    import httpx

    if isinstance(exc, httpx.TimeoutException):
        return "network_timeout"
    if isinstance(exc, (httpx.ConnectError, httpx.ProxyError, httpx.NetworkError, httpx.RemoteProtocolError)):
        return "connection_error"
    return "transfer_error"


def classify_os_error(exc: OSError) -> str:
    if exc.errno == errno.ENOSPC:
        return "disk_full"
    if isinstance(exc, PermissionError) or exc.errno in (errno.EACCES, errno.EPERM):
        return "permission_denied"
    return "io_error"


def native_platform():
    system, machine = platform.system(), platform.machine().lower()
    architecture = {"amd64": "x64", "x86_64": "x64", "arm64": "arm64", "aarch64": "arm64"}.get(
        machine, machine
    )
    return system, architecture


def require_platform(*allowed):
    current = native_platform()
    if current not in allowed:
        raise PreparationError("unsupported_platform")
    return current


def json_bytes(value):
    return (json.dumps(value, ensure_ascii=False, indent=2, allow_nan=False) + "\n").encode()


def read_json(path, reason="invalid_input"):
    with Path(path).open("rb") as stream:
        raw = stream.read(16 * 1024 * 1024 + 1)
    if len(raw) > 16 * 1024 * 1024:
        raise PreparationError(reason)
    try:
        return strict_json_loads(raw.decode("utf-8"))
    except ContractError, ValueError, UnicodeError:
        raise PreparationError(reason) from None


def utc_now_iso() -> str:
    return _now_iso(z_suffix=True, timespec="seconds")


def validate_positive_timeout(seconds, *, reason: str = "invalid_input") -> float:
    try:
        valid = type(seconds) in (int, float) and math.isfinite(seconds) and seconds > 0
    except OverflowError:
        valid = False
    if not valid:
        raise PreparationError(reason)
    return float(seconds)


def resolve_output_path(
    out, *, resume: bool, inputs=(), stage: str = "preflight",
    mkdir_parent: bool = False, require_dir_on_resume: bool = False, classify_cause: bool = True,
) -> Path:
    try:
        if mkdir_parent:
            Path(out).absolute().parent.mkdir(parents=True, exist_ok=True)
        if resume:
            candidate = Path(out).absolute()
            parent = candidate.parent.resolve(strict=True)
            if not parent.is_dir():
                raise NotADirectoryError(parent)
            out_path = parent / candidate.name
            if require_dir_on_resume and os.path.lexists(out_path) and (linked(out_path) or not out_path.is_dir()):
                raise PreparationError("output_exists")
            return out_path
        return new_path(out, inputs=inputs)
    except OSError as exc:
        cause = classify_os_error(exc) if classify_cause else "io_error"
        raise PreparationError("io_error", 4, details=failure_details(stage, cause)) from None


def atomic_write_bytes(
    target: Path, data: bytes, *, prefix: str = ".tmp-", mode: int = 0o600, sync_parent: bool = True
) -> Path:
    return _atomic_write_bytes(
        target, data, prefix=prefix, mode=mode, sync_parent=sync_parent, resolve_result=True
    )


def write_installation_file(target: Path, payload: dict, *, resume: bool) -> str:
    from inferyard.platforms.local_engines.detect import write_installation

    if not resume or not os.path.lexists(target):
        try:
            return write_installation(target, payload)
        except FileExistsError:
            raise PreparationError("output_exists") from None
    if linked(target) or not target.is_file():
        raise PreparationError("output_exists")
    return str(atomic_write_bytes(target, json_bytes(payload), prefix=".installation-"))


def linked(path):
    info = Path(path).lstat()
    return stat.S_ISLNK(info.st_mode) or is_reparse(info)


def stat_identity(path):
    from inferyard.platforms.identity import stat_file

    try:
        return stat_file(Path(path))
    except PreflightError as exc:
        if isinstance(exc.__cause__, OSError):
            raise exc.__cause__ from None
        raise


def stat_record(path):
    identity = stat_identity(path)
    return {"path": identity.path, "bytes": identity.size}


def asset_identity(path):
    from inferyard.platforms.identity import cached_hash_file

    try:
        return cached_hash_file(Path(path))
    except PreflightError as exc:
        if isinstance(exc.__cause__, OSError):
            raise exc.__cause__ from None
        raise


def file_record(path):

    identity = asset_identity(path)
    return {"path": identity.path, "bytes": identity.size, "sha256": identity.sha256}


def new_path(out, inputs=()):
    """Check the lexical final component before resolving its parent (including dangling links)."""
    out = Path(out).absolute()
    if os.path.lexists(out):
        raise PreparationError("output_exists")
    parent = out.parent.resolve(strict=True)
    if not parent.is_dir():
        raise NotADirectoryError(parent)
    out = parent / out.name
    for source in inputs:
        if source is not None and Path(source).resolve().is_relative_to(out):
            raise PreparationError("invalid_input")
    return out


class NewDirectory:
    """Own one new output tree; never delete or reuse a failed preparation."""

    def __init__(self, path, inputs=()):
        self.path = new_path(path, inputs)
        with self.errors(), anchored(self.path, create=True) as (tree, handle):
            self.identity = tree.identity(handle)

    @staticmethod
    @contextmanager
    def errors():
        try:
            yield
        except OSError as exc:
            if isinstance(exc, FileExistsError) or exc.errno in (errno.ELOOP, errno.ENOTDIR):
                raise PreparationError("output_exists") from None
            raise

    @contextmanager
    def parent(self, relative):
        relative = Path(relative)
        if relative.is_absolute() or ".." in relative.parts:
            raise PreparationError("invalid_input")
        with self.errors(), anchored(self.path, self.identity) as (tree, handle):
            for part in relative.parts:
                handle = tree.descend(handle, part, create=True)
            yield tree, handle

    def check(self):
        with self.parent(Path()):
            pass

    def directory(self, relative):
        with self.parent(relative):
            pass
        return self.path / relative

    @contextmanager
    def stream(self, relative):
        relative = Path(relative)
        if not relative.name or relative.name == "..":
            raise PreparationError("invalid_input")
        with self.parent(relative.parent) as (tree, handle):
            fd = tree.file(handle, relative.name)
            with os.fdopen(fd, "wb") as stream:
                yield stream
                stream.flush()
                os.fsync(stream.fileno())

    def write(self, relative, content):
        with self.stream(relative) as stream:
            stream.write(content)
        return self.path / relative

    def json(self, relative, value):
        return self.write(relative, json_bytes(value))

    def copy(self, relative, source, expected):
        digest, size = hashlib.sha256(), 0
        with self.stream(relative) as stream:
            while chunk := source.read(1024 * 1024):
                size += len(chunk)
                if size > expected["bytes"]:
                    raise PreparationError("runtime_asset_mismatch")
                digest.update(chunk)
                stream.write(chunk)
            if size != expected["bytes"] or digest.hexdigest() != expected["sha256"]:
                raise PreparationError("runtime_asset_mismatch")
        return self.path / relative


def base_details(out):
    return {"out": str(out), "model_requests_sent": 0, "ready_to_run": False}


def finish(output, name, kind, details):
    output.json(name, {"kind": kind, "schema_version": 3, **details})
    return details
