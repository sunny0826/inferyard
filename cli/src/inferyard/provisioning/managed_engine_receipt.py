"""Unified `.inferyard-managed-engine.json` receipt read/write helpers shared by CLI and node agent."""

from __future__ import annotations

import json
import os
import re
from datetime import UTC, datetime
from pathlib import Path
from typing import Any

from inferyard.provisioning.preparation_io import PreparationError, linked

MANAGED_ENGINE_RECEIPT_NAME = ".inferyard-managed-engine.json"
MANAGED_ENGINE_DEFINITION = "inferyard-managed-engine.v1"
MANAGED_VENV_INSTALL_MODE = "managed_venv"
MANAGED_BINARY_INSTALL_MODE = "binary"

_RELEASE_TAG_RE = re.compile(r"/releases/download/([^/?#]+)/", re.IGNORECASE)
_PRISM_VER_RE = re.compile(
    r"(?:^|[^a-z0-9])(prism-b\d{3,6}(?:-[0-9a-f]{6,40})?)(?:$|[^a-z0-9])", re.IGNORECASE
)
_BUILD_VER_RE = re.compile(r"(?:^|[^a-z0-9])(b\d{3,6})(?:$|[^a-z0-9])", re.IGNORECASE)
_SEMVER_RE = re.compile(
    r"(?:^|[^a-z0-9])v?(\d+\.\d+\.\d+(?:[.+_-][0-9A-Za-z]+)*)(?:$|[^a-z0-9])"
)
_PACKAGE_PIN_RE = re.compile(r"==\s*([0-9A-Za-z._+-]+)")
_WHEEL_VER_RE = re.compile(r"/[A-Za-z0-9_]+-([0-9][0-9A-Za-z._+-]*?)-")


def infer_managed_version(
    *,
    explicit: str | None = None,
    source_url: str | None = None,
    packages: list[str] | tuple[str, ...] = (),
    wheel_urls: list[str] | tuple[str, ...] = (),
    fallback_name: str | None = None,
) -> str:
    """Best-effort non-fabricating version extraction from explicit/source/package/dir hints."""
    if isinstance(explicit, str) and explicit.strip():
        return explicit.strip()
    if isinstance(source_url, str) and source_url.strip():
        url = source_url.strip()
        if tag_match := _RELEASE_TAG_RE.search(url):
            tag = tag_match.group(1).strip()
            if tag:
                return tag
        for pattern in (_PRISM_VER_RE, _BUILD_VER_RE, _SEMVER_RE):
            if match := pattern.search(url):
                return match.group(1)
    for wheel in wheel_urls:
        if isinstance(wheel, str) and (match := _WHEEL_VER_RE.search(wheel)):
            return match.group(1)
    for pkg in packages:
        if isinstance(pkg, str) and (match := _PACKAGE_PIN_RE.search(pkg)):
            return match.group(1)
    if isinstance(fallback_name, str) and fallback_name.strip():
        text = fallback_name.strip()
        for pattern in (_PRISM_VER_RE, _BUILD_VER_RE, _SEMVER_RE):
            if match := pattern.search(text):
                return match.group(1)
    return ""


def read_managed_engine_receipt(install_dir: Path) -> dict[str, Any] | None:
    """Read and validate `.inferyard-managed-engine.json` inside install_dir."""
    path = install_dir / MANAGED_ENGINE_RECEIPT_NAME
    try:
        info = path.lstat()
        if not path.is_file() or linked(path) or info.st_size > 1 << 20:
            return None
        doc = json.loads(path.read_text(encoding="utf-8"))
    except (OSError, ValueError, UnicodeError):
        return None
    if not isinstance(doc, dict) or doc.get("definition") != MANAGED_ENGINE_DEFINITION:
        return None
    family = str(doc.get("family") or "").strip()
    install_mode = str(doc.get("install_mode") or "").strip()
    if not family or not install_mode:
        return None
    return doc


def write_managed_engine_receipt(
    install_dir: Path,
    *,
    family: str,
    install_mode: str,
    version: str = "",
    release_id: str = "",
    build_id: str = "",
    source_url: str = "",
    installed_at: str | None = None,
) -> Path:
    """Atomically write `.inferyard-managed-engine.json` matching Studio's schema."""
    family = family.strip()
    install_mode = install_mode.strip()
    if not family or not install_mode:
        raise PreparationError("invalid_input")
    if os.path.lexists(install_dir) and linked(install_dir):
        raise PreparationError("unsafe_output_path")
    install_dir.mkdir(parents=True, exist_ok=True)
    target = install_dir / MANAGED_ENGINE_RECEIPT_NAME
    if os.path.lexists(target) and linked(target):
        raise PreparationError("unsafe_output_path")
    timestamp = installed_at or datetime.now(UTC).isoformat().replace("+00:00", "Z")
    payload = {
        "definition": MANAGED_ENGINE_DEFINITION,
        "family": family,
        "version": version.strip(),
        "release_id": release_id.strip(),
        "build_id": build_id.strip(),
        "install_mode": install_mode,
        "source_url": source_url.strip(),
        "installed_at": timestamp,
    }
    raw = (json.dumps(payload, ensure_ascii=False, indent=2) + "\n").encode("utf-8")
    tmp = install_dir / f"{MANAGED_ENGINE_RECEIPT_NAME}.tmp"
    if os.path.lexists(tmp) and linked(tmp):
        raise PreparationError("unsafe_output_path")
    flags = os.O_WRONLY | os.O_CREAT | os.O_TRUNC
    if hasattr(os, "O_NOFOLLOW"):
        flags |= os.O_NOFOLLOW
    fd = os.open(tmp, flags, 0o600)
    try:
        with os.fdopen(fd, "wb") as handle:
            handle.write(raw)
            handle.flush()
            os.fsync(handle.fileno())
        if os.name != "nt":
            os.chmod(tmp, 0o600)
        os.replace(tmp, target)
    except BaseException:
        try:
            tmp.unlink(missing_ok=True)
        except OSError:
            pass
        raise
    return target
