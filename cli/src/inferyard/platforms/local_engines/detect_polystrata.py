"""Read-only PolyStrata installation detection and layout verification across platforms."""

from __future__ import annotations

import json
import os
import platform
import re
from pathlib import Path
from typing import TYPE_CHECKING

from inferyard.errors import PreflightError

if TYPE_CHECKING:
    from inferyard.contracts.json_digest import JSONRecord

from .strata_layout import (
    _usable as _is_usable_binary, child_dirs, find_q4_lite_binaries, pick_venv_python,
    q4_lite_engine_dir, q4_lite_engine_dirs, safe_resolve, venv_base_python, versioned_terminal,
)

__all__ = [
    "POLYSTRATA_BUILD_JSON_NAMES", "POLYSTRATA_ENGINE_DIRS", "collect_polystrata_targets",
    "find_polystrata_engine_binaries", "infer_polystrata_root", "is_polystrata_root",
    "normalize_polystrata_root", "pick_venv_python", "polystrata_installation_family",
    "polystrata_model_configs", "polystrata_runtime_roots", "probe_polystrata_root",
    "read_build_backend", "read_build_version", "resolve_polystrata_server_script",
    "resolve_polystrata_setup_script", "strata_release_from_dir", "validate_polystrata_layout",
    "venv_base_python",
]

POLYSTRATA_ENGINE_DIRS = ("engine", "engine-poly", "build-metal")
POLYSTRATA_BUILD_JSON_NAMES = ("BUILD.json", "BUILD-poly.json", "BUILD-q36.json")
_MAX_BUILD_JSON_BYTES = 64 * 1024
_STRATA_RELEASE_DIR = re.compile(r"^strata-v(\d+(?:\.\d+)+)$", re.IGNORECASE)
_POLY_REL_DIRS = (("terminal", "engine-poly"), ("engine", "build-metal"), ("engine-poly",), ("build-metal",))
_ENGINE_REL_DIRS = (
    ("terminal", "engine-poly"), ("terminal", "engine"), ("terminal", "engine-cuda12"),
    ("engine", "build-metal"), ("engine-poly",), ("build-metal",),
)
_STRATA_REL_PATHS = (
    ("terminal", "engine", "strata"), ("terminal", "engine-cuda12", "strata"),
    ("engine", "build-metal", "strata"), ("engine", "build-metal", "strata-metal"),
    ("engine", "build-metal", "strata-q36"), ("engine", "strata"),
    ("build-metal", "strata"), ("build-metal", "strata-metal"), ("build-metal", "strata-q36"),
)


def _resolve_polystrata_script(root: Path, *parts: str) -> Path | None:
    candidates = [root.joinpath("terminal", *parts), root.joinpath(*parts)]
    if terminal := versioned_terminal(root):
        candidates.insert(0, terminal.joinpath(*parts))
    return next((c for c in candidates if c.is_file() and not c.is_symlink() and not c.parent.is_symlink()), None)


def resolve_polystrata_setup_script(root: Path) -> Path | None:
    """Return the setup.py entrypoint across versioned Terminal and legacy layouts."""
    return _resolve_polystrata_script(root, "setup.py")


def resolve_polystrata_server_script(root: Path) -> Path | None:
    """Return the serve/server.py entrypoint across versioned Terminal and legacy layouts."""
    return _resolve_polystrata_script(root, "serve", "server.py")


def find_polystrata_engine_binaries(
    root: Path, *, platform_system: str | None = None, backend: str | None = None
) -> dict[str, Path]:
    """Return discovered native engine executables keyed by their runtime roles."""
    system = platform_system or platform.system()
    suffix = ".exe" if system == "Windows" else ""
    poly_candidates = tuple(root.joinpath(*parts, f"strata-poly{suffix}") for parts in _POLY_REL_DIRS)
    strata_candidates = tuple(
        root.joinpath(*parts[:-1], f"{parts[-1]}{suffix}")
        for parts in _STRATA_REL_PATHS
        if system != "Windows" or parts[-1] == "strata"
    )
    found: dict[str, Path] = {}
    for role, candidates in (("poly", poly_candidates), ("strata", strata_candidates)):
        for cand in candidates:
            if not cand.parent.is_symlink() and not cand.parent.parent.is_symlink() and _is_usable_binary(cand, system):
                if (resolved := safe_resolve(cand)) is not None:
                    found[role] = resolved
                    break
    for role, cand in find_q4_lite_binaries(root, system, backend).items():
        found.setdefault(role, cand)
    return found


def validate_polystrata_layout(
    root: Path, executable: Path, *, platform_system: str | None = None
) -> dict[str, Path]:
    """Validate PolyStrata root, venv Python, and at least one usable engine binary."""
    system = platform_system or platform.system()
    if resolve_polystrata_server_script(root) is None:
        raise PreflightError("local_engine_polystrata_server_missing")
    if resolve_polystrata_setup_script(root) is None and not (root / "polystrata.py").is_file():
        raise PreflightError("local_engine_polystrata_layout_invalid")
    if not _is_usable_binary(executable, system):
        raise PreflightError("local_engine_executable_invalid")
    if not (binaries := find_polystrata_engine_binaries(root, platform_system=system)):
        raise PreflightError("local_engine_polystrata_engine_missing")
    return binaries


def polystrata_runtime_roots(root: Path, executable: Path | None = None) -> list[str]:
    """Return runtime directories to freeze (excluding model weight and C++ source dirs)."""
    dirs: list[Path] = [
        root / "serve",
        *(root / "terminal" / n for n in ("serve", "tools", "strata_control", "strata_cli")),
    ]
    for venv_cand in (executable.parent.parent if executable is not None else None, root / ".venv", root / "terminal" / ".venv"):
        if venv_cand is not None and (venv_cand / "pyvenv.cfg").is_file():
            dirs.append(venv_cand)
            break
    if terminal := versioned_terminal(root):
        dirs.extend(terminal / n for n in ("serve", "tools", "strata_control", "strata_cli", "python"))
    dirs.extend(q4_lite_engine_dirs(root, platform.system()))
    dirs.extend(root.joinpath(*p) for p in (*_ENGINE_REL_DIRS, ("engine", "build-vision"), ("build-vision",)))
    if not (root / "engine" / "CMakeLists.txt").is_file():
        dirs.append(root / "engine")
    resolved = {
        str(target)
        for item in dirs
        if item.is_dir() and not item.is_symlink() and not item.parent.is_symlink()
        and (target := safe_resolve(item)) is not None
    }
    if not resolved and (target := safe_resolve(root)) is not None:
        resolved.add(str(target))
    return sorted(resolved)


def _read_build_json(root: Path, *, engine_dir: Path | None = None) -> dict | None:
    search_dirs = [d for d in (engine_dir, q4_lite_engine_dir(root, platform.system())) if d is not None]
    search_dirs.extend(root.joinpath(*p) for p in (*_ENGINE_REL_DIRS, ("engine",), ()))
    for directory in search_dirs:
        for fname in POLYSTRATA_BUILD_JSON_NAMES:
            build_path = directory / fname
            try:
                if build_path.is_file() and build_path.stat().st_size <= _MAX_BUILD_JSON_BYTES:
                    if isinstance(data := json.loads(build_path.read_text(encoding="utf-8")), dict):
                        return data
            except (OSError, ValueError, UnicodeError):
                continue
    return None


def read_build_version(root: Path, *, engine_dir: Path | None = None) -> str | None:
    if not (data := _read_build_json(root, engine_dir=engine_dir)):
        return None
    return next((v.strip() for k in ("version", "release", "tag", "commit") if isinstance(v := data.get(k), str) and v.strip()), None)


def read_build_backend(root: Path, *, engine_dir: Path | None = None) -> str | None:
    data = _read_build_json(root, engine_dir=engine_dir)
    if not data or not isinstance(value := data.get("backend"), str):
        return None
    norm = value.strip().lower()
    return "hip" if norm == "rocm" else norm if norm in ("metal", "cuda", "hip", "cpu") else None


def _default_data_dir(root: Path) -> Path | None:
    for cand in (root / "Strata-data", root / "data", root.parent / "Strata-data", root.parent / "PolyStrata-data"):
        if cand.is_dir() and not cand.is_symlink() and (resolved := safe_resolve(cand)) is not None:
            return resolved
    return None


def polystrata_model_configs(root: Path, data_dir: Path | None = None) -> list[str]:
    """List strata-*.json files inside a PolyStrata root and optional data directory."""
    search_dirs: list[Path] = [root, root / "install"]
    term_dir = versioned_terminal(root) or root / "terminal"
    if term_dir.is_dir() and not term_dir.is_symlink():
        search_dirs.append(term_dir)
    if data_dir is not None and data_dir.is_dir():
        search_dirs.append(data_dir)
        if (models_sub := data_dir / "models").is_dir():
            search_dirs.extend([models_sub, *child_dirs(models_sub, follow_symlinks=False)])
    found: set[str] = set()
    for directory in search_dirs:
        try:
            with os.scandir(directory) as entries:
                for entry in entries:
                    if entry.is_file() and entry.name.startswith("strata-") and entry.name.endswith(".json"):
                        if (resolved := safe_resolve(Path(entry.path))) is not None:
                            found.add(str(resolved))
        except OSError:
            continue
    return sorted(found)


def is_polystrata_root(directory: Path) -> bool:
    return (
        directory.is_dir()
        and resolve_polystrata_server_script(directory) is not None
        and (resolve_polystrata_setup_script(directory) is not None or (directory / "polystrata.py").is_file())
    )


def normalize_polystrata_root(directory: Path) -> Path:
    """Collapse Terminal directories to the distribution root."""
    if directory.parent.name == "terminal" and is_polystrata_root(directory.parent.parent):
        return directory.parent.parent
    if directory.name == "terminal" and is_polystrata_root(directory.parent):
        return directory.parent
    return directory


def _is_polystrata_python_env(directory: Path) -> bool:
    return (directory / "pyvenv.cfg").is_file() or (directory / "conda-meta").is_dir() or pick_venv_python(directory) is not None


def infer_polystrata_root(executable: Path) -> Path | None:
    """Infer the distribution root from a venv or bundled Terminal Python."""
    if executable.parent.name == "python" and executable.name.lower() == "python.exe":
        candidate = normalize_polystrata_root(executable.parent.parent)
        return safe_resolve(candidate) if is_polystrata_root(candidate) else None
    venv_dir = executable.parent.parent
    if executable.parent.name in ("bin", "Scripts") and _is_polystrata_python_env(venv_dir):
        candidate = normalize_polystrata_root(venv_dir.parent)
        return safe_resolve(candidate) if is_polystrata_root(candidate) else None
    return None


def strata_release_from_dir(root: Path) -> str | None:
    """The Strata release tag a versioned install directory name carries; None when it cannot be confirmed."""
    match = _STRATA_RELEASE_DIR.fullmatch(root.name)
    return f"v{match.group(1)}" if match else None


def polystrata_installation_family(root: Path) -> str:
    return (
        "strata"
        if versioned_terminal(root) is not None or q4_lite_engine_dirs(root) or (root / "Strata-data").is_dir() or (root / "strata.py").is_file()
        else "polystrata"
    )


def _resolve_polystrata_python(resolved: Path, preferred_python: Path | None) -> Path | None:
    env_candidates = [
        resolved / ".venv",
        resolved / "venv",
        resolved / "terminal" / ".venv",
        resolved / "terminal" / "venv",
    ]
    if terminal := versioned_terminal(resolved):
        env_candidates.insert(0, terminal / "python")
        env_candidates.append(terminal / ".venv")
    if conda_prefix := os.environ.get("CONDA_PREFIX"):
        env_candidates.append(Path(conda_prefix))
    venv_dir = next((d for d in env_candidates if _is_polystrata_python_env(d)), None)
    return pick_venv_python(venv_dir, preferred=preferred_python) if venv_dir is not None else None


def probe_polystrata_root(
    root_dir: Path, seen: set[tuple[str, str]], out: list[JSONRecord], *, preferred_python: Path | None = None
) -> bool:
    resolved = safe_resolve(normalize_polystrata_root(root_dir))
    if resolved is not None:
        resolved = safe_resolve(normalize_polystrata_root(resolved))
    if resolved is None or not is_polystrata_root(resolved):
        return False
    python_exec = _resolve_polystrata_python(resolved, preferred_python)
    if python_exec is None:
        return False
    try:
        validate_polystrata_layout(resolved, python_exec)
    except PreflightError:
        return False
    family = polystrata_installation_family(resolved)
    if (dedupe_key := (family, str(resolved))) in seen:
        return True
    seen.add(dedupe_key)
    version = read_build_version(resolved) if family == "polystrata" else strata_release_from_dir(resolved)
    data_dir = _default_data_dir(resolved)
    out.append(
        {
            "family": family, "executable": str(python_exec), "working_directory": str(resolved),
            "runtime_roots": polystrata_runtime_roots(resolved, python_exec),
            "data_dir": str(data_dir) if data_dir is not None else None, "version": version,
            "model_configs": polystrata_model_configs(resolved, data_dir),
            "label": f"{family} · {version or resolved.name} ({resolved})",
        }
    )
    return True


def collect_polystrata_targets(extra_paths: tuple | list, home: Path, cwd: Path) -> list[tuple[Path, Path | None]]:
    """Collect candidate PolyStrata root directories from explicit and standard locations."""
    targets: list[tuple[Path, Path | None]] = []
    for raw in extra_paths:
        if not raw:
            continue
        path = Path(raw)
        if path.is_file():
            name = path.name.lower()
            if name == "server.py" and path.parent.name == "serve":
                targets.append((normalize_polystrata_root(path.parent.parent), None))
            elif name in ("setup.py", "polystrata.py", "build.json"):
                targets.append((normalize_polystrata_root(path.parent), None))
            elif name.startswith("python") and (inferred := infer_polystrata_root(path)) is not None:
                targets.append((inferred, path))
        elif path.is_dir():
            if is_polystrata_root(norm_dir := normalize_polystrata_root(path)):
                targets.append((norm_dir, None))
            else:
                targets.extend(
                    (child, None)
                    for raw_child in child_dirs(path)
                    if is_polystrata_root(child := normalize_polystrata_root(raw_child))
                )
    if env_root := os.environ.get("POLYSTRATA_ROOT"):
        targets.append((Path(env_root), None))
    for parent, prefix in (
        (cwd / "engines", "polystrata"), (home / ".inferyard" / "engine", "polystrata"),
        (home / ".local" / "share", "strata"),
    ):
        targets.extend((child, None) for child in child_dirs(parent, prefix=prefix))
    targets.extend([(home / "PolyStrata", None), (home / "polystrata", None)])
    return targets
