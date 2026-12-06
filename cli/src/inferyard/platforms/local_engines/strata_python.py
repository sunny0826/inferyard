"""Shared Python venv/path discovery helpers for local engines and Strata runtimes."""

from __future__ import annotations

import os
import platform
from pathlib import Path


def safe_resolve(path: Path) -> Path | None:
    try:
        return path.resolve(strict=True)
    except OSError:
        return None


def is_python_binary_name(name: str) -> bool:
    low = name.lower()
    return low.startswith("python") and "config" not in low


def _usable(path: Path, system: str) -> bool:
    return path.is_file() and (system == "Windows" or os.access(path, os.X_OK))


def child_dirs(
    parent: Path,
    *,
    prefix: str | None = None,
    follow_symlinks: bool = True,
    key=None,
    reverse: bool = False,
) -> list[Path]:
    if not parent.is_dir() or (not follow_symlinks and parent.is_symlink()):
        return []
    try:
        with os.scandir(parent) as entries:
            items = [
                Path(entry.path)
                for entry in entries
                if entry.is_dir(follow_symlinks=follow_symlinks)
                and (prefix is None or entry.name.lower().startswith(prefix))
            ]
    except OSError:
        return []
    return sorted(items, key=key or (lambda p: p.name), reverse=reverse)


def read_pyvenv_cfg(cfg_path: Path, *, reject_duplicates: bool = False) -> dict[str, str] | None:
    try:
        if not cfg_path.is_file():
            return None
        values: dict[str, str] = {}
        for line in cfg_path.read_text(encoding="utf-8").splitlines():
            key, sep, value = line.partition("=")
            if sep:
                norm_key = key.strip().lower()
                if reject_duplicates and norm_key in values:
                    return None
                values.setdefault(norm_key, value.strip())
        return values
    except (OSError, UnicodeError):
        return None


def pick_venv_python(
    venv_dir: Path,
    preferred: Path | None = None,
    *,
    platform_system: str | None = None,
    cross_platform: bool = False,
    require_executable: bool = True,
) -> Path | None:
    system = platform_system or platform.system()
    if cross_platform:
        search = (
            (venv_dir / "bin", ("python", "python3")),
            (venv_dir / "Scripts", ("python.exe", "python")),
            (venv_dir, ("python.exe",)),
        )
    elif system == "Windows":
        search = (
            (venv_dir / "Scripts", ("python.exe", "python")),
            (venv_dir, ("python.exe", "python")),
        )
    else:
        search = ((venv_dir / "bin", ("python", "python3")),)
    allowed_parents = {directory for directory, _ in search}
    candidates: list[Path] = []
    if (
        preferred is not None
        and preferred.parent in allowed_parents
        and (not cross_platform or is_python_binary_name(preferred.name))
    ):
        candidates.append(preferred)
    for directory, names in search:
        for name in names:
            if (candidate := directory / name) not in candidates:
                candidates.append(candidate)
    existing = [p for p in candidates if p.is_file()]
    if not existing:
        return None
    for path in existing:
        if _usable(path, system):
            return path
    return None if require_executable else existing[0]


def venv_base_python(executable: Path, *, platform_system: str | None = None) -> Path | None:
    system = platform_system or platform.system()
    cfg = read_pyvenv_cfg(executable.parent.parent / "pyvenv.cfg")
    home_value = (cfg or {}).get("home")
    if not home_value:
        return None
    home_dir = Path(home_value)
    if not home_dir.is_dir():
        return None
    names = ("python.exe", "python") if system == "Windows" else ("python3", "python")
    for name in names:
        candidate = home_dir / name
        if candidate.is_file():
            return safe_resolve(candidate)
    return None
