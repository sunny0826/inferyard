"""Shared Python venv/path helpers and versioned Strata Terminal / q4_lite layout discovery."""

from __future__ import annotations

import os
import platform
import re
from pathlib import Path

from inferyard.contracts.engine_profiles import STRATA_SERVER_FAMILIES

_VERSION = re.compile(r"^(\d+(?:\.\d+)*)")
_PLATFORM_MARKERS = {
    "Darwin": ("-macos-arm64-",), "Linux": ("-linux-x86_64-", "-linux-x64-"),
    "Windows": ("-windows-x86_64-", "-windows-x64-"),
}
_Q4_LITE_ROLES = {
    "component:strata-q4-lite": "strata", "component:strata-q4-lite/strata-q4-lite": "strata_q4",
}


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
    parent: Path, *, prefix: str | None = None, follow_symlinks: bool = True, key=None, reverse: bool = False
) -> list[Path]:
    if not parent.is_dir() or (not follow_symlinks and parent.is_symlink()):
        return []
    try:
        with os.scandir(parent) as entries:
            items = [
                Path(entry.path) for entry in entries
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
    venv_dir: Path, preferred: Path | None = None, *,
    platform_system: str | None = None, cross_platform: bool = False, require_executable: bool = True,
) -> Path | None:
    system = platform_system or platform.system()
    if cross_platform:
        search = ((venv_dir / "bin", ("python", "python3")), (venv_dir / "Scripts", ("python.exe", "python")), (venv_dir, ("python.exe",)))
    elif system == "Windows":
        search = ((venv_dir / "Scripts", ("python.exe", "python")), (venv_dir, ("python.exe", "python")))
    else:
        search = ((venv_dir / "bin", ("python", "python3")),)
    allowed_parents = {directory for directory, _ in search}
    candidates: list[Path] = []
    if preferred is not None and preferred.parent in allowed_parents and (not cross_platform or is_python_binary_name(preferred.name)):
        candidates.append(preferred)
    for directory, names in search:
        for name in names:
            if (candidate := directory / name) not in candidates:
                candidates.append(candidate)
    if not (existing := [p for p in candidates if p.is_file()]):
        return None
    for path in existing:
        if _usable(path, system):
            return path
    return None if require_executable else existing[0]


def venv_base_python(executable: Path, *, platform_system: str | None = None) -> Path | None:
    system = platform_system or platform.system()
    home_value = (read_pyvenv_cfg(executable.parent.parent / "pyvenv.cfg") or {}).get("home")
    if not home_value or not (home_dir := Path(home_value)).is_dir():
        return None
    for name in (("python.exe", "python") if system == "Windows" else ("python3", "python")):
        if (candidate := home_dir / name).is_file():
            return safe_resolve(candidate)
    return None


def _version_key(path: Path) -> tuple[tuple[int, ...], str]:
    match = _VERSION.match(path.name)
    return (tuple(int(part) for part in match.group(1).split(".")) if match else ()), path.name


def _versioned_dirs(parent: Path) -> list[Path]:
    return child_dirs(parent, follow_symlinks=False, key=_version_key, reverse=True)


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
    return next((cand for cand in _versioned_dirs(base) if _valid_terminal(cand)), None)


def q4_lite_engine_dirs(root: Path, system: str | None = None) -> list[Path]:
    candidates = _versioned_dirs(root / "components" / "shapes" / "q4_lite" / "engine")
    if system is None:
        return candidates
    markers = _PLATFORM_MARKERS.get(system, ())
    return [path for path in candidates if any(marker in path.name for marker in markers)]


def q4_lite_engine_dir(root: Path, system: str | None = None, backend: str | None = None) -> Path | None:
    candidates = q4_lite_engine_dirs(root, system)
    if backend:
        candidates = [p for p in candidates if p.name.endswith(f"-{backend}") or f"-{backend}-" in p.name]
    return next(iter(candidates), None)


def with_strata_components_environment(installation: dict) -> dict:
    if installation.get("family") not in STRATA_SERVER_FAMILIES:
        return installation
    root, environment = Path(installation["working_directory"]), installation.get("environment") or {}
    if "STRATA_COMPONENTS_DIR" in environment or not q4_lite_engine_dirs(root):
        return installation
    return {**installation, "environment": {**environment, "STRATA_COMPONENTS_DIR": str(root / "components")}}


def find_q4_lite_binaries(root: Path, system: str, backend: str | None = None) -> dict[str, Path]:
    if (directory := q4_lite_engine_dir(root, system, backend)) is None:
        return {}
    suffix = ".exe" if system == "Windows" else ""
    return {
        role: (directory / f"{name}{suffix}").resolve(strict=True)
        for role, name in (("strata", "strata"), ("strata_q4", "strata-q4-lite"))
        if not (directory / f"{name}{suffix}").is_symlink() and _usable(directory / f"{name}{suffix}", system)
    }


def resolve_q4_lite_reference(root: Path, reference: str, system: str, backend: str | None = None) -> Path | None:
    if (role := _Q4_LITE_ROLES.get(reference)) is None:
        return None
    return find_q4_lite_binaries(root, system, backend or ("metal" if system == "Darwin" else "cuda")).get(role)
