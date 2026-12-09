"""Unified `.inferyard-managed-engine.json` receipt read/write helpers shared by CLI and node agent."""

from __future__ import annotations

import os
import re
from pathlib import Path, PurePosixPath
from typing import Any
from urllib.parse import urlsplit, urlunsplit

from inferyard._io import atomic_write_json, now_iso, read_json_dict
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
_SEMVER_RE = re.compile(r"(?:^|[^a-z0-9])v?(\d+\.\d+\.\d+(?:[.+_-][0-9A-Za-z]+)*)(?:$|[^a-z0-9])")
_PACKAGE_PIN_RE = re.compile(r"^\s*([A-Za-z0-9_.-]+)(?:\[[^\]]*\])?\s*==\s*([0-9A-Za-z._+-]+)")
_WHEEL_NAME_RE = re.compile(r"^([A-Za-z0-9_]+)-([0-9][0-9A-Za-z._+-]*?)-")
_FAMILY_DIST_NAMES = {
    "mlx-lm": frozenset({"mlx_lm"}),
    "vllm": frozenset({"vllm"}),
    "omlx": frozenset({"omlx"}),
}


def sanitize_receipt_source_url(raw: str | None) -> str:
    """Strip credentials, query string, and fragment from HTTP(S) URLs before persisting receipts."""
    text = (raw or "").strip()
    if not text:
        return ""
    parsed = urlsplit(text)
    if parsed.scheme.lower() not in ("http", "https"):
        return text
    host = parsed.hostname or ""
    if ":" in host:
        host = f"[{host}]"
    try:
        port = parsed.port
    except ValueError:
        port = None
    netloc = f"{host}:{port}" if port is not None else host
    return urlunsplit((parsed.scheme, netloc, parsed.path, "", ""))


def _matches_family_dist(dist_name: str, family: str | None) -> bool:
    if not family:
        return True
    allowed = _FAMILY_DIST_NAMES.get(family.strip().lower())
    if allowed is None:
        return True
    return dist_name.strip().lower().replace("-", "_") in allowed


def infer_managed_version(
    *, family: str | None = None, explicit: str | None = None, source_url: str | None = None,
    packages: list[str] | tuple[str, ...] = (), wheel_urls: list[str] | tuple[str, ...] = (),
    fallback_name: str | None = None,
) -> str:
    """Best-effort non-fabricating version extraction from explicit/source/package/dir hints."""
    if isinstance(explicit, str) and explicit.strip():
        return explicit.strip()
    if isinstance(source_url, str) and source_url.strip():
        url = sanitize_receipt_source_url(source_url)
        if tag_match := _RELEASE_TAG_RE.search(url):
            tag = tag_match.group(1).strip()
            if tag:
                return tag
        for pattern in (_PRISM_VER_RE, _BUILD_VER_RE, _SEMVER_RE):
            if match := pattern.search(url):
                return match.group(1)
    for wheel in wheel_urls:
        if not isinstance(wheel, str) or not wheel.strip():
            continue
        parsed = urlsplit(wheel.strip())
        wheel_name = (
            PurePosixPath(parsed.path).name
            if parsed.scheme.lower() in ("http", "https")
            else Path(wheel.strip()).name
        )
        if (match := _WHEEL_NAME_RE.match(wheel_name)) and _matches_family_dist(
            match.group(1), family
        ):
            return match.group(2)
    for pkg in packages:
        if (
            isinstance(pkg, str)
            and (match := _PACKAGE_PIN_RE.match(pkg))
            and _matches_family_dist(match.group(1), family)
        ):
            return match.group(2)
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
        if not path.is_file() or linked(path) or path.lstat().st_size > 1 << 20:
            return None
    except OSError:
        return None
    doc = read_json_dict(path, allow_symlink=False)
    if not doc or doc.get("definition") != MANAGED_ENGINE_DEFINITION:
        return None
    if not str(doc.get("family") or "").strip() or not str(doc.get("install_mode") or "").strip():
        return None
    return doc


def write_managed_engine_receipt(
    install_dir: Path, *, family: str, install_mode: str, version: str = "", release_id: str = "",
    build_id: str = "", source_url: str = "", installed_at: str | None = None,
) -> Path:
    """Atomically write `.inferyard-managed-engine.json` matching Studio's schema."""
    family, install_mode = family.strip(), install_mode.strip()
    if not family or not install_mode:
        raise PreparationError("invalid_input")
    if os.path.lexists(install_dir) and linked(install_dir):
        raise PreparationError("unsafe_output_path")
    install_dir.mkdir(parents=True, exist_ok=True)
    target = install_dir / MANAGED_ENGINE_RECEIPT_NAME
    if os.path.lexists(target) and linked(target):
        raise PreparationError("unsafe_output_path")
    payload = {
        "definition": MANAGED_ENGINE_DEFINITION, "family": family, "version": version.strip(),
        "release_id": release_id.strip(), "build_id": build_id.strip(),
        "install_mode": install_mode, "source_url": sanitize_receipt_source_url(source_url),
        "installed_at": installed_at or now_iso(z_suffix=True),
    }
    return atomic_write_json(target, payload, prefix=f".{MANAGED_ENGINE_RECEIPT_NAME}.", mode=0o600, sync_parent=False)
