"""Shared stdlib-only leaf helpers for hashing, atomic I/O, timestamps, versions, and processes."""

from __future__ import annotations

import hashlib
import json
import os
import platform
import re
import shutil
import subprocess
import tempfile
from contextlib import suppress
from datetime import UTC, datetime
from pathlib import Path
from typing import Any

_VERSION_PART_RE = re.compile(r"\d+")


def sync_directory(path: Path | str) -> None:
    if os.name == "nt":
        return
    fd = os.open(path, os.O_RDONLY | os.O_DIRECTORY)
    try:
        os.fsync(fd)
    finally:
        os.close(fd)


def sha256_bytes(data: bytes | str) -> str:
    return hashlib.sha256(data.encode("utf-8") if isinstance(data, str) else data).hexdigest()


def sha256_file(path: Path | str) -> str:
    with Path(path).open("rb") as stream:
        return hashlib.file_digest(stream, "sha256").hexdigest()


def now_iso(*, z_suffix: bool = False, timespec: str = "auto") -> str:
    stamp = datetime.now(UTC).isoformat(timespec=timespec)
    return stamp.replace("+00:00", "Z") if z_suffix else stamp


def atomic_write_bytes(
    target: Path, data: bytes, *, prefix: str = ".tmp-", suffix: str = ".tmp",
    mode: int | None = 0o600, sync_parent: bool = True, resolve_result: bool = False,
) -> Path:
    fd, tmp_name = tempfile.mkstemp(dir=target.parent, prefix=prefix, suffix=suffix)
    tmp_path = Path(tmp_name)
    try:
        with os.fdopen(fd, "wb") as stream:
            stream.write(data)
            stream.flush()
            os.fsync(stream.fileno())
        if mode is not None and os.name != "nt":
            os.chmod(tmp_path, mode)
        os.replace(tmp_path, target)
        if mode is not None and os.name != "nt":
            os.chmod(target, mode)
        if sync_parent:
            sync_directory(target.parent)
    finally:
        with suppress(OSError):
            tmp_path.unlink(missing_ok=True)
    return target.resolve(strict=True) if resolve_result else target


def atomic_write_json(
    target: Path, value: Any, *, ensure_ascii: bool = False, indent: int | None = 2,
    allow_nan: bool = False, prefix: str = ".tmp-", mode: int | None = 0o600,
    sync_parent: bool = True,
) -> Path:
    raw = (json.dumps(value, ensure_ascii=ensure_ascii, indent=indent, allow_nan=allow_nan) + "\n").encode("utf-8")
    return atomic_write_bytes(target, raw, prefix=prefix, mode=mode, sync_parent=sync_parent)


def read_json_dict(path: Path | str | None, *, allow_symlink: bool = True) -> dict[str, Any] | None:
    if path is None:
        return None
    p = Path(path)
    if not p.is_file() or (not allow_symlink and p.is_symlink()):
        return None
    try:
        doc = json.loads(p.read_text(encoding="utf-8"))
    except (OSError, ValueError):
        return None
    return doc if isinstance(doc, dict) else None


def parse_version(raw: object, *, limit: int = 3) -> tuple[int, ...] | None:
    if not isinstance(raw, str) or not raw.strip():
        return None
    parts = _VERSION_PART_RE.findall(raw.strip())
    return tuple(int(p) for p in parts[:limit]) if parts else None


def taskkill_tree(pid: int, *, timeout: float = 5) -> None:
    with suppress(OSError, subprocess.SubprocessError):
        subprocess.run(
            ["taskkill", "/T", "/F", "/PID", str(pid)], stdin=subprocess.DEVNULL,
            stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL, timeout=timeout, check=False,
        )


def find_uv_executable(
    *, env: dict[str, str] | None = None, system: str | None = None,
    include_user_bins: bool = True, verify: bool = False,
) -> str | None:
    sys_name = system or platform.system()
    exe = "uv.exe" if sys_name == "Windows" else "uv"
    source_env = os.environ if env is None else env
    search_path = ""
    for k, v in source_env.items():
        if k == "PATH" or (sys_name == "Windows" and k.lower() == "path"):
            search_path = v or ""
            if k == "PATH":
                break
    candidates: list[Path] = []
    if include_user_bins:
        if uv_dir := source_env.get("INFERYARD_UV_DIR"):
            candidates.append(Path(uv_dir) / exe)
        candidates.extend([
            Path.home() / ".local" / "share" / "inferyard" / "bin" / exe,
            Path.home() / ".local" / "bin" / exe,
        ])
    if search_path and (found := shutil.which("uv", path=search_path)):
        candidates.append(Path(found))
    tools_dir = next(
        (v for k, v in source_env.items() if k == "INFERYARD_TOOLS_DIR" or (sys_name == "Windows" and k.lower() == "inferyard_tools_dir")),
        None,
    )
    if tools_dir and (tools_raw := tools_dir.strip()):
        if found_tools := shutil.which("uv", path=tools_raw):
            candidates.append(Path(found_tools))
        candidates.append(Path(tools_raw) / exe)
    seen: set[str] = set()
    for cand in candidates:
        resolved = cand.absolute() if verify else cand
        key = os.path.normcase(str(resolved))
        if key in seen:
            continue
        seen.add(key)
        try:
            if not resolved.is_file() or (sys_name != "Windows" and not os.access(resolved, os.X_OK)):
                continue
        except OSError:
            continue
        if verify:
            try:
                res = subprocess.run([str(resolved), "--version"], stdin=subprocess.DEVNULL, capture_output=True, text=True, timeout=10, check=False)
                if res.returncode != 0:
                    continue
            except (OSError, subprocess.SubprocessError):
                continue
        return str(resolved)
    return None
