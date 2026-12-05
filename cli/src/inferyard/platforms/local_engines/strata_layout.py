"""Versioned Strata Terminal and q4_lite component layout discovery."""

from __future__ import annotations

import os
import re
from pathlib import Path

_VERSION = re.compile(r"^(\d+(?:\.\d+)*)")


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


def versioned_terminal(root: Path) -> Path | None:
    for candidate in _child_dirs(root / "terminal"):
        if (candidate / "serve").is_dir() and (candidate / "setup.py").is_file():
            return candidate
    return None


def q4_lite_engine_dir(root: Path, system: str | None = None) -> Path | None:
    candidates = _child_dirs(root / "components" / "shapes" / "q4_lite" / "engine")
    if system is not None:
        marker = {
            "Darwin": "-macos-arm64-",
            "Linux": "-linux-x64-",
            "Windows": "-windows-x64-",
        }.get(system)
        candidates = [path for path in candidates if marker and marker in path.name]
    return next(iter(candidates), None)


def _usable(path: Path, system: str) -> bool:
    return path.is_file() and not path.is_symlink() and (
        system == "Windows" or os.access(path, os.X_OK)
    )


def find_q4_lite_binaries(root: Path, system: str) -> dict[str, Path]:
    directory = q4_lite_engine_dir(root, system)
    if directory is None:
        return {}
    suffix = ".exe" if system == "Windows" else ""
    found: dict[str, Path] = {}
    for role, name in (("strata", "strata"), ("strata_q4", "strata-q4-lite")):
        candidate = directory / f"{name}{suffix}"
        if _usable(candidate, system):
            found[role] = candidate.resolve(strict=True)
    return found
