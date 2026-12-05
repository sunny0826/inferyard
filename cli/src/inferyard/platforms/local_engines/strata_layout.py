"""Versioned Strata Terminal and q4_lite component layout discovery."""

from __future__ import annotations

import json
import os
import re
from pathlib import Path

_VERSION = re.compile(r"^(\d+(?:\.\d+)*)")
_PLATFORM_MARKERS = {
    "Darwin": ("-macos-arm64-",),
    "Linux": ("-linux-x86_64-", "-linux-x64-"),
    "Windows": ("-windows-x86_64-", "-windows-x64-"),
}


def _version_key(path: Path) -> tuple[tuple[int, ...], str]:
    match = _VERSION.match(path.name)
    version = tuple(int(part) for part in match.group(1).split(".")) if match else ()
    return version, path.name


def _child_dirs(parent: Path) -> list[Path]:
    if not parent.is_dir() or parent.is_symlink():
        return []
    try:
        return sorted(
            (
                Path(entry.path)
                for entry in os.scandir(parent)
                if entry.is_dir(follow_symlinks=False)
            ),
            key=_version_key,
            reverse=True,
        )
    except OSError:
        return []


def safe_directory(root: Path, path: Path) -> bool:
    try:
        relative = path.relative_to(root)
        if root.is_symlink() or not root.is_dir():
            return False
        current = root
        for part in relative.parts:
            current = current / part
            if current.is_symlink():
                return False
        return path.is_dir()
    except (OSError, ValueError):
        return False


def _valid_terminal(path: Path) -> bool:
    return (path / "serve").is_dir() and (path / "setup.py").is_file()


def versioned_terminal(root: Path) -> Path | None:
    base = root / "terminal"
    current = base / "current"
    if current.is_symlink():
        try:
            resolved = current.resolve(strict=True)
            if resolved.parent == base.resolve(strict=True) and _valid_terminal(resolved):
                return resolved
        except OSError:
            pass
    for candidate in _child_dirs(base):
        if _valid_terminal(candidate):
            return candidate
    return None


def q4_lite_engine_dirs(root: Path, system: str | None = None) -> list[Path]:
    base = root / "components" / "shapes" / "q4_lite" / "engine"
    if not safe_directory(root, base):
        return []
    candidates = _child_dirs(base)
    markers = _PLATFORM_MARKERS.get(system or "", ())
    if system is not None:
        candidates = [
            path for path in candidates if any(marker in path.name for marker in markers)
        ]
    return candidates


def _pinned_folder(root: Path) -> str | None:
    base = root / "components" / "shapes" / "q4_lite"
    updates = base / ".updates"
    if not safe_directory(root, updates):
        return None
    try:
        state = updates / "state.json"
        if state.is_symlink() or state.stat().st_size > 64 * 1024:
            return None
        value = json.loads(state.read_text(encoding="utf-8-sig"))["engine"]["pinned"]
        if isinstance(value, str) and value and "/" not in value and "\\" not in value:
            return value
    except (OSError, ValueError, KeyError, TypeError):
        pass
    return None


def q4_lite_engine_dir(
    root: Path, system: str | None = None, backend: str | None = None
) -> Path | None:
    candidates = q4_lite_engine_dirs(root, system)
    if backend:
        candidates = [
            path
            for path in candidates
            if path.name.endswith(f"-{backend}") or f"-{backend}-" in path.name
        ]
    pin = _pinned_folder(root)
    if pin:
        pinned = next((path for path in candidates if path.name == pin), None)
        if pinned is not None:
            return pinned
    return next(iter(candidates), None)


def with_strata_components_environment(installation: dict) -> dict:
    if installation.get("family") != "polystrata":
        return installation
    root = Path(installation["working_directory"])
    environment = installation.get("environment") or {}
    if "STRATA_COMPONENTS_DIR" in environment or not q4_lite_engine_dirs(root):
        return installation
    return {
        **installation,
        "environment": {
            **environment,
            "STRATA_COMPONENTS_DIR": str(root / "components"),
        },
    }


def _usable(path: Path, system: str) -> bool:
    return path.is_file() and not path.is_symlink() and (
        system == "Windows" or os.access(path, os.X_OK)
    )


def find_q4_lite_binaries(
    root: Path, system: str, backend: str | None = None
) -> dict[str, Path]:
    directory = q4_lite_engine_dir(root, system, backend)
    if directory is None:
        return {}
    suffix = ".exe" if system == "Windows" else ""
    found: dict[str, Path] = {}
    for role, name in (("strata", "strata"), ("strata_q4", "strata-q4-lite")):
        candidate = directory / f"{name}{suffix}"
        if _usable(candidate, system):
            found[role] = candidate.resolve(strict=True)
    return found


def resolve_q4_lite_reference(
    root: Path, reference: str, system: str, backend: str | None = None
) -> Path | None:
    if reference == "component:strata-q4-lite":
        role = "strata"
    elif reference == "component:strata-q4-lite/strata-q4-lite":
        role = "strata_q4"
    else:
        return None
    effective_backend = backend or ("metal" if system == "Darwin" else "cuda")
    return find_q4_lite_binaries(root, system, effective_backend).get(role)
