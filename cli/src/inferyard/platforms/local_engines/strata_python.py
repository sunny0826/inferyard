"""Python executable discovery for legacy venvs and bundled Strata runtimes."""

from __future__ import annotations

import os
import platform
from pathlib import Path


def _usable(path: Path, system: str) -> bool:
    return path.is_file() and (system == "Windows" or os.access(path, os.X_OK))


def pick_venv_python(
    venv_dir: Path,
    preferred: Path | None = None,
    *,
    platform_system: str | None = None,
) -> Path | None:
    system = platform_system or platform.system()
    if system == "Windows":
        search = (
            (venv_dir / "Scripts", ("python.exe", "python")),
            (venv_dir, ("python.exe", "python")),
        )
    else:
        search = ((venv_dir / "bin", ("python", "python3")),)
    allowed_parents = {directory for directory, _ in search}
    candidates: list[Path] = []
    if preferred is not None and preferred.parent in allowed_parents:
        candidates.append(preferred)
    for directory, names in search:
        for name in names:
            candidate = directory / name
            if candidate not in candidates:
                candidates.append(candidate)
    for path in candidates:
        if _usable(path, system):
            return path
    return None


def venv_base_python(executable: Path, *, platform_system: str | None = None) -> Path | None:
    system = platform_system or platform.system()
    cfg_path = executable.parent.parent / "pyvenv.cfg"
    try:
        if not cfg_path.is_file():
            return None
        home_value = None
        for line in cfg_path.read_text(encoding="utf-8").splitlines():
            key, sep, value = line.partition("=")
            if sep and key.strip().lower() == "home":
                home_value = value.strip()
                break
        if not home_value:
            return None
        home_dir = Path(home_value)
        if not home_dir.is_dir():
            return None
        names = ("python.exe", "python") if system == "Windows" else ("python3", "python")
        for name in names:
            candidate = home_dir / name
            if candidate.is_file():
                return candidate.resolve(strict=True)
    except (OSError, UnicodeError):
        return None
    return None
