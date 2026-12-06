"""Versioned Strata Terminal and q4_lite component layout discovery."""

from __future__ import annotations

import re
from pathlib import Path

from inferyard.contracts.engine_profiles import STRATA_SERVER_FAMILIES

from .strata_python import _usable, child_dirs

_VERSION = re.compile(r"^(\d+(?:\.\d+)*)")
_PLATFORM_MARKERS = {
    "Darwin": ("-macos-arm64-",),
    "Linux": ("-linux-x86_64-", "-linux-x64-"),
    "Windows": ("-windows-x86_64-", "-windows-x64-"),
}
_Q4_LITE_ROLES = {
    "component:strata-q4-lite": "strata",
    "component:strata-q4-lite/strata-q4-lite": "strata_q4",
}


def _version_key(path: Path) -> tuple[tuple[int, ...], str]:
    match = _VERSION.match(path.name)
    version = tuple(int(part) for part in match.group(1).split(".")) if match else ()
    return version, path.name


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


def q4_lite_engine_dir(
    root: Path, system: str | None = None, backend: str | None = None
) -> Path | None:
    candidates = q4_lite_engine_dirs(root, system)
    if backend:
        candidates = [
            p for p in candidates if p.name.endswith(f"-{backend}") or f"-{backend}-" in p.name
        ]
    return next(iter(candidates), None)


def with_strata_components_environment(installation: dict) -> dict:
    if installation.get("family") not in STRATA_SERVER_FAMILIES:
        return installation
    root = Path(installation["working_directory"])
    environment = installation.get("environment") or {}
    if "STRATA_COMPONENTS_DIR" in environment or not q4_lite_engine_dirs(root):
        return installation
    return {
        **installation,
        "environment": {**environment, "STRATA_COMPONENTS_DIR": str(root / "components")},
    }


def find_q4_lite_binaries(
    root: Path, system: str, backend: str | None = None
) -> dict[str, Path]:
    if (directory := q4_lite_engine_dir(root, system, backend)) is None:
        return {}
    suffix = ".exe" if system == "Windows" else ""
    return {
        role: (directory / f"{name}{suffix}").resolve(strict=True)
        for role, name in (("strata", "strata"), ("strata_q4", "strata-q4-lite"))
        if not (directory / f"{name}{suffix}").is_symlink()
        and _usable(directory / f"{name}{suffix}", system)
    }


def resolve_q4_lite_reference(
    root: Path, reference: str, system: str, backend: str | None = None
) -> Path | None:
    if (role := _Q4_LITE_ROLES.get(reference)) is None:
        return None
    effective_backend = backend or ("metal" if system == "Darwin" else "cuda")
    return find_q4_lite_binaries(root, system, effective_backend).get(role)
