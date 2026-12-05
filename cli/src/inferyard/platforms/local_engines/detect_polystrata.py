"""Read-only PolyStrata installation detection and layout verification across platforms."""

from __future__ import annotations

import json
import os
import platform
import re
from pathlib import Path

from inferyard.errors import PreflightError

from .strata_layout import (
    find_q4_lite_binaries,
    q4_lite_engine_dir,
    q4_lite_engine_dirs,
    versioned_terminal,
)
from .strata_python import pick_venv_python, venv_base_python

POLYSTRATA_ENGINE_DIRS = ("engine", "engine-poly", "build-metal")
POLYSTRATA_BUILD_JSON_NAMES = ("BUILD.json", "BUILD-poly.json", "BUILD-q36.json")
_MAX_BUILD_JSON_BYTES = 64 * 1024


def resolve_polystrata_setup_script(root: Path) -> Path | None:
    """Return the setup.py entrypoint across versioned Terminal and legacy layouts."""
    candidates = [root / "terminal" / "setup.py", root / "setup.py"]
    if terminal := versioned_terminal(root):
        candidates.insert(0, terminal / "setup.py")
    for cand in candidates:
        if cand.is_file() and not cand.is_symlink() and not cand.parent.is_symlink():
            return cand
    return None


def resolve_polystrata_server_script(root: Path) -> Path | None:
    """Return the serve/server.py entrypoint across versioned Terminal and legacy layouts."""
    candidates = [root / "terminal" / "serve" / "server.py", root / "serve" / "server.py"]
    if terminal := versioned_terminal(root):
        candidates.insert(0, terminal / "serve" / "server.py")
    for cand in candidates:
        if cand.is_file() and not cand.is_symlink() and not cand.parent.is_symlink():
            return cand
    return None


def _safe_resolve(path: Path) -> Path | None:
    try:
        return path.resolve(strict=True)
    except OSError:
        return None


def _is_usable_binary(path: Path, system: str) -> bool:
    if not path.is_file():
        return False
    if system == "Windows":
        return True
    return os.access(path, os.X_OK)


def find_polystrata_engine_binaries(
    root: Path, *, platform_system: str | None = None, backend: str | None = None
) -> dict[str, Path]:
    """Return discovered native engine executables keyed by their runtime roles."""
    system = platform_system or platform.system()
    found: dict[str, Path] = {}
    if system == "Windows":
        poly_candidates = (
            root / "terminal" / "engine-poly" / "strata-poly.exe",
            root / "engine" / "build-metal" / "strata-poly.exe",
            root / "engine-poly" / "strata-poly.exe",
            root / "build-metal" / "strata-poly.exe",
        )
        strata_candidates = (
            root / "terminal" / "engine" / "strata.exe",
            root / "terminal" / "engine-cuda12" / "strata.exe",
            root / "engine" / "build-metal" / "strata.exe",
            root / "engine" / "strata.exe",
            root / "build-metal" / "strata.exe",
        )
    else:
        poly_candidates = (
            root / "terminal" / "engine-poly" / "strata-poly",
            root / "engine" / "build-metal" / "strata-poly",
            root / "engine-poly" / "strata-poly",
            root / "build-metal" / "strata-poly",
        )
        strata_candidates = (
            root / "terminal" / "engine" / "strata",
            root / "terminal" / "engine-cuda12" / "strata",
            root / "engine" / "build-metal" / "strata",
            root / "engine" / "build-metal" / "strata-metal",
            root / "engine" / "build-metal" / "strata-q36",
            root / "engine" / "strata",
            root / "build-metal" / "strata",
            root / "build-metal" / "strata-metal",
            root / "build-metal" / "strata-q36",
        )
    for role, candidates in (("poly", poly_candidates), ("strata", strata_candidates)):
        for candidate in candidates:
            if candidate.parent.is_symlink() or candidate.parent.parent.is_symlink():
                continue
            if _is_usable_binary(candidate, system):
                resolved = _safe_resolve(candidate)
                if resolved is not None:
                    found[role] = resolved
                    break
    for role, candidate in find_q4_lite_binaries(root, system, backend).items():
        found.setdefault(role, candidate)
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
    binaries = find_polystrata_engine_binaries(root, platform_system=system)
    if not binaries:
        raise PreflightError("local_engine_polystrata_engine_missing")
    return binaries


def polystrata_runtime_roots(root: Path, executable: Path | None = None) -> list[str]:
    """Return runtime directories to freeze (excluding model weight and C++ source dirs)."""
    dirs: list[Path] = [
        root / "serve",
        root / "terminal" / "serve",
        root / "terminal" / "tools",
        root / "terminal" / "strata_control",
        root / "terminal" / "strata_cli",
    ]
    if executable is not None and (executable.parent.parent / "pyvenv.cfg").is_file():
        dirs.append(executable.parent.parent)
    elif (root / ".venv" / "pyvenv.cfg").is_file():
        dirs.append(root / ".venv")
    elif (root / "terminal" / ".venv" / "pyvenv.cfg").is_file():
        dirs.append(root / "terminal" / ".venv")
    if terminal := versioned_terminal(root):
        dirs.extend(
            terminal / name
            for name in ("serve", "tools", "strata_control", "strata_cli", "python")
        )
    dirs.extend(q4_lite_engine_dirs(root, platform.system()))
    dirs.extend(
        (
            root / "terminal" / "engine",
            root / "terminal" / "engine-cuda12",
            root / "terminal" / "engine-poly",
            root / "engine" / "build-metal",
            root / "engine" / "build-vision",
            root / "engine-poly",
            root / "build-metal",
            root / "build-vision",
        )
    )
    if not (root / "engine" / "CMakeLists.txt").is_file():
        dirs.append(root / "engine")
    resolved: list[str] = []
    for item in dirs:
        if item.is_dir() and not item.is_symlink() and not item.parent.is_symlink():
            target = _safe_resolve(item)
            if target is not None and str(target) not in resolved:
                resolved.append(str(target))
    if not resolved:
        target = _safe_resolve(root)
        if target is not None:
            resolved.append(str(target))
    return sorted(resolved)


def _read_build_json(root: Path, *, engine_dir: Path | None = None) -> dict | None:
    search_dirs: list[Path] = []
    if engine_dir is not None:
        search_dirs.append(engine_dir)
    if q4_engine := q4_lite_engine_dir(root, platform.system()):
        search_dirs.append(q4_engine)
    search_dirs.extend(
        (
            root / "terminal" / "engine-poly",
            root / "terminal" / "engine",
            root / "terminal" / "engine-cuda12",
            root / "engine" / "build-metal",
            root / "engine-poly",
            root / "engine",
            root / "build-metal",
            root,
        )
    )
    for directory in search_dirs:
        for fname in POLYSTRATA_BUILD_JSON_NAMES:
            build_path = directory / fname
            try:
                if not build_path.is_file() or build_path.stat().st_size > _MAX_BUILD_JSON_BYTES:
                    continue
                data = json.loads(build_path.read_text(encoding="utf-8"))
                if isinstance(data, dict):
                    return data
            except (OSError, ValueError, UnicodeError):
                continue
    return None


def read_build_version(root: Path, *, engine_dir: Path | None = None) -> str | None:
    data = _read_build_json(root, engine_dir=engine_dir)
    if not data:
        return None
    for key in ("version", "release", "tag", "commit"):
        value = data.get(key)
        if isinstance(value, str) and value.strip():
            return value.strip()
    return None


def read_build_backend(root: Path, *, engine_dir: Path | None = None) -> str | None:
    data = _read_build_json(root, engine_dir=engine_dir)
    if not data:
        return None
    value = data.get("backend")
    if isinstance(value, str):
        norm = value.strip().lower()
        if norm in ("metal", "cuda", "hip", "cpu"):
            return norm
        if norm == "rocm":
            return "hip"
    return None


def _default_data_dir(root: Path) -> Path | None:
    for candidate in (
        root / "Strata-data",
        root / "data",
        root.parent / "Strata-data",
        root.parent / "PolyStrata-data",
    ):
        if candidate.is_dir() and not candidate.is_symlink():
            resolved = _safe_resolve(candidate)
            if resolved is not None:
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
        models_sub = data_dir / "models"
        if models_sub.is_dir():
            search_dirs.append(models_sub)
            try:
                with os.scandir(models_sub) as entries:
                    for entry in entries:
                        if entry.is_dir(follow_symlinks=False):
                            search_dirs.append(Path(entry.path))
            except OSError:
                pass
    found: set[str] = set()
    for directory in search_dirs:
        try:
            with os.scandir(directory) as entries:
                for entry in entries:
                    if (
                        entry.is_file()
                        and entry.name.startswith("strata-")
                        and entry.name.endswith(".json")
                    ):
                        resolved = _safe_resolve(Path(entry.path))
                        if resolved is not None:
                            found.add(str(resolved))
        except OSError:
            continue
    return sorted(found)


def is_polystrata_root(directory: Path) -> bool:
    return (
        directory.is_dir()
        and resolve_polystrata_server_script(directory) is not None
        and (
            resolve_polystrata_setup_script(directory) is not None
            or (directory / "polystrata.py").is_file()
        )
    )


def normalize_polystrata_root(directory: Path) -> Path:
    """Collapse Terminal directories to the distribution root."""
    if directory.parent.name == "terminal" and is_polystrata_root(directory.parent.parent):
        return directory.parent.parent
    if directory.name == "terminal" and is_polystrata_root(directory.parent):
        return directory.parent
    return directory


def _is_polystrata_python_env(directory: Path) -> bool:
    return (
        (directory / "pyvenv.cfg").is_file()
        or (directory / "conda-meta").is_dir()
        or pick_venv_python(directory) is not None
    )


def infer_polystrata_root(executable: Path) -> Path | None:
    """Infer the distribution root from a venv or bundled Terminal Python."""
    if executable.parent.name == "python" and executable.name.lower() == "python.exe":
        candidate = normalize_polystrata_root(executable.parent.parent)
        if is_polystrata_root(candidate):
            return _safe_resolve(candidate)
    venv_dir = executable.parent.parent
    if executable.parent.name in ("bin", "Scripts") and _is_polystrata_python_env(venv_dir):
        candidate = normalize_polystrata_root(venv_dir.parent)
        if is_polystrata_root(candidate):
            return _safe_resolve(candidate)
    return None


_STRATA_RELEASE_DIR = re.compile(r"^strata-v(\d+(?:\.\d+)+)$", re.IGNORECASE)


def strata_release_from_dir(root: Path) -> str | None:
    """The Strata release tag a versioned install directory name carries; None when it cannot be confirmed."""
    match = _STRATA_RELEASE_DIR.fullmatch(root.name)
    return f"v{match.group(1)}" if match else None


def polystrata_installation_family(root: Path) -> str:
    if (
        versioned_terminal(root) is not None
        or q4_lite_engine_dirs(root)
        or (root / "Strata-data").is_dir()
        or (root / "strata.py").is_file()
    ):
        return "strata"
    return "polystrata"


def probe_polystrata_root(
    root_dir: Path,
    seen: set[tuple[str, str]],
    out: list[dict],
    *,
    preferred_python: Path | None = None,
) -> bool:
    resolved = _safe_resolve(normalize_polystrata_root(root_dir))
    if resolved is not None:
        resolved = _safe_resolve(normalize_polystrata_root(resolved))
    if resolved is None or not is_polystrata_root(resolved):
        return False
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
    if venv_dir is None:
        return False
    python_exec = pick_venv_python(venv_dir, preferred=preferred_python)
    if python_exec is None:
        return False
    try:
        validate_polystrata_layout(resolved, python_exec)
    except PreflightError:
        return False
    family = polystrata_installation_family(resolved)
    dedupe_key = (family, str(resolved))
    if dedupe_key in seen:
        return True
    seen.add(dedupe_key)
    version = read_build_version(resolved) if family == "polystrata" else strata_release_from_dir(resolved)
    data_dir = _default_data_dir(resolved)
    configs = polystrata_model_configs(resolved, data_dir)
    label = (
        f"{family} · {version} ({resolved})"
        if version
        else f"{family} · {resolved.name} ({resolved})"
    )
    out.append(
        {
            "family": family,
            "executable": str(python_exec),
            "working_directory": str(resolved),
            "runtime_roots": polystrata_runtime_roots(resolved, python_exec),
            "models_root": None,
            "data_dir": str(data_dir) if data_dir is not None else None,
            "version": version,
            "model_configs": configs,
            "label": label,
        }
    )
    return True


def _matching_children(parent: Path, prefix: str) -> list[Path]:
    if not parent.is_dir():
        return []
    found: list[Path] = []
    try:
        with os.scandir(parent) as entries:
            for entry in sorted(entries, key=lambda item: item.name):
                if entry.is_dir() and entry.name.lower().startswith(prefix):
                    found.append(Path(entry.path))
    except OSError:
        return []
    return found


def collect_polystrata_targets(
    extra_paths: tuple | list, home: Path, cwd: Path
) -> list[tuple[Path, Path | None]]:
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
            elif name.startswith("python"):
                inferred = infer_polystrata_root(path)
                if inferred is not None:
                    targets.append((inferred, path))
        elif path.is_dir():
            norm_dir = normalize_polystrata_root(path)
            if is_polystrata_root(norm_dir):
                targets.append((norm_dir, None))
            else:
                try:
                    with os.scandir(path) as entries:
                        for entry in sorted(entries, key=lambda item: item.name):
                            if entry.is_dir():
                                child = normalize_polystrata_root(Path(entry.path))
                                if is_polystrata_root(child):
                                    targets.append((child, None))
                except OSError:
                    pass
    if env_root := os.environ.get("POLYSTRATA_ROOT"):
        targets.append((Path(env_root), None))
    for child in _matching_children(cwd / "engines", "polystrata"):
        targets.append((child, None))
    for child in _matching_children(home / ".inferyard" / "engine", "polystrata"):
        targets.append((child, None))
    targets.extend([(home / "PolyStrata", None), (home / "polystrata", None)])
    for child in _matching_children(home / ".local" / "share", "strata"):
        targets.append((child, None))
    return targets
