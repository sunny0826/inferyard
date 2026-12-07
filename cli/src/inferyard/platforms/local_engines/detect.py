"""Read-only local engine detection and validated installation declarations/writes."""

from __future__ import annotations

import errno
import json
import os
import shutil
import tempfile
from contextlib import suppress
from pathlib import Path

from inferyard import SCHEMA_VERSION
from inferyard.contracts.engine_profiles import (
    DIRECTORY_FAMILIES, LOCAL_FAMILIES, STRATA_SERVER_FAMILIES,
)
from inferyard.errors import PreflightError
from inferyard.platforms.local_engines.detect_polystrata import (
    collect_polystrata_targets, infer_polystrata_root, normalize_polystrata_root,
    polystrata_runtime_roots, probe_polystrata_root,
)
from inferyard.platforms.local_engines.installation import description
from inferyard.platforms.local_engines.strata_layout import (
    child_dirs, is_python_binary_name, pick_venv_python, read_pyvenv_cfg, safe_resolve,
)

__all__ = ["DETECT_DEFINITION", "build_installation", "detect_local_engines", "write_installation"]

DETECT_DEFINITION = "local-engine-detect.v1"
_STANDARD_LLAMA_PATHS = (Path("/opt/homebrew/bin/llama-server"), Path("/usr/local/bin/llama-server"))
_PYTHON_PACKAGE_FAMILIES = ("mlx-lm", "vllm")
_TOOL_VENV_ROOTS = (
    (".local", "share", "uv", "tools"), (".local", "pipx", "venvs"),
    ("Library", "Application Support", "pipx", "venvs"), (".venvs",), ("venvs",),
    ("miniconda3", "envs"), ("anaconda3", "envs"), ("miniforge3", "envs"), ("mambaforge", "envs"),
)


def _binary_runtime_roots(executable: Path, resolved: Path) -> list[str]:
    roots = [str(resolved.parent)]
    if executable.is_symlink() and resolved.parent.name == "bin":
        sibling_lib = resolved.parent.parent / "lib"
        if sibling_lib.is_dir() and not sibling_lib.is_symlink():
            if (lib_resolved := safe_resolve(sibling_lib)) is not None and str(lib_resolved) not in roots:
                roots.append(str(lib_resolved))
    return roots


def _require_path(raw: str | Path, *, dir_error: str | None = None) -> Path:
    path = Path(raw)
    if not path.is_absolute():
        raise PreflightError("local_engine_absolute_path_required")
    if not path.exists():
        raise PreflightError("local_engine_locator_missing")
    if dir_error is not None and not path.is_dir():
        raise PreflightError(dir_error)
    return path


def _write_fd_fsync(fd: int, data: bytes) -> None:
    with os.fdopen(fd, "wb") as stream:
        stream.write(data)
        stream.flush()
        os.fsync(stream.fileno())


def build_installation(
    family: str, executable: str | Path, *, working_directory: str | Path | None = None,
    runtime_roots: list[str | Path] | tuple[str | Path, ...] | None = None,
    models_root: str | Path | None = None, data_dir: str | Path | None = None,
) -> dict:
    """Build and validate a local-engine-installation.v1 declaration dict."""
    if family not in LOCAL_FAMILIES:
        raise PreflightError("local_engine_direct_family_invalid")
    if not executable:
        raise PreflightError("local_engine_locator_missing")
    exe_path = _require_path(executable)
    if not exe_path.is_file():
        raise PreflightError("local_engine_executable_invalid")

    if family in DIRECTORY_FAMILIES or family in STRATA_SERVER_FAMILIES:
        if (parent_resolved := safe_resolve(exe_path.parent)) is None:
            raise PreflightError("local_engine_locator_missing")
        declared_executable = os.path.normpath(str(parent_resolved / exe_path.name))
    else:
        declared_executable = os.path.normpath(str(exe_path))

    if working_directory is None:
        inferred = infer_polystrata_root(exe_path) if family in STRATA_SERVER_FAMILIES else None
        cwd_resolved = inferred if inferred is not None else safe_resolve(exe_path.parent)
        if cwd_resolved is None or not cwd_resolved.is_dir():
            raise PreflightError("local_engine_cwd_invalid")
        declared_cwd = str(cwd_resolved)
    else:
        cwd_path = _require_path(working_directory, dir_error="local_engine_cwd_invalid")
        if family in STRATA_SERVER_FAMILIES:
            cwd_path = safe_resolve(normalize_polystrata_root(cwd_path)) or cwd_path
        declared_cwd = os.path.normpath(str(cwd_path))

    if runtime_roots is not None:
        declared_roots = [os.path.normpath(str(item)) for item in runtime_roots]
    elif family in DIRECTORY_FAMILIES:
        is_venv = (exe_path.parent.parent / "pyvenv.cfg").is_file() or exe_path.parent.name in ("bin", "Scripts")
        root_resolved = safe_resolve(exe_path.parent.parent if is_venv else exe_path.parent)
        if root_resolved is None or not root_resolved.is_dir():
            raise PreflightError("local_engine_runtime_root_invalid")
        declared_roots = [str(root_resolved)]
    elif family in STRATA_SERVER_FAMILIES:
        declared_roots = polystrata_runtime_roots(Path(declared_cwd), exe_path)
    else:
        if (resolved_exe := safe_resolve(exe_path)) is None:
            raise PreflightError("local_engine_locator_missing")
        declared_roots = _binary_runtime_roots(exe_path, resolved_exe)

    if (family == "lmstudio") != (models_root is not None):
        raise PreflightError("local_engine_models_root_required_for_lmstudio_only")
    if data_dir is not None and family not in STRATA_SERVER_FAMILIES:
        raise PreflightError("local_engine_data_dir_polystrata_only")

    payload: dict = {
        "schema_version": SCHEMA_VERSION, "definition": "local-engine-installation.v1",
        "family": family, "executable": declared_executable,
        "working_directory": declared_cwd, "runtime_roots": declared_roots, "environment": {},
    }
    if models_root is not None:
        payload["models_root"] = os.path.normpath(str(_require_path(models_root, dir_error="local_engine_runtime_root_invalid")))
    if data_dir is not None:
        payload["data_dir"] = os.path.normpath(str(_require_path(data_dir, dir_error="local_engine_data_dir_invalid")))
    return description(payload)


def write_installation(out_path: str | Path, payload: dict) -> str:
    """Atomically write a validated installation declaration to a new path (no overwrite)."""
    validated = description(payload)
    target = Path(out_path).absolute()
    if os.path.lexists(target):
        raise FileExistsError("output_exists")
    target.parent.mkdir(parents=True, exist_ok=True)
    parent = target.parent.resolve(strict=True)
    if not parent.is_dir():
        raise NotADirectoryError(parent)
    final_target = parent / target.name
    if os.path.lexists(final_target):
        raise FileExistsError("output_exists")
    encoded = (json.dumps(validated, ensure_ascii=False, indent=2, allow_nan=False) + "\n").encode("utf-8")
    fd, tmp_name = tempfile.mkstemp(dir=parent, prefix=".installation-", suffix=".tmp")
    tmp_path = Path(tmp_name)
    try:
        _write_fd_fsync(fd, encoded)
        os.chmod(tmp_path, 0o600)
        try:
            os.link(tmp_path, final_target)
        except OSError as exc:
            if exc.errno == errno.EEXIST:
                raise FileExistsError("output_exists") from exc
            if exc.errno not in (errno.EXDEV, errno.EPERM, errno.ENOTSUP, errno.EOPNOTSUPP):
                raise
            flags = os.O_WRONLY | os.O_CREAT | os.O_EXCL | getattr(os, "O_NOFOLLOW", 0)
            _write_fd_fsync(os.open(final_target, flags, 0o600), encoded)
    finally:
        with suppress(OSError):
            tmp_path.unlink(missing_ok=True)
    return str(final_target)


def _is_standalone_executable(path: Path) -> Path | None:
    return resolved if (resolved := safe_resolve(path)) is not None and resolved.is_file() else None


def _venv_python_dir_name(venv_dir: Path, cfg: dict[str, str] | None) -> str | None:
    if cfg:
        for key in ("version", "version_info"):
            parts = cfg.get(key, "").strip().split(".")
            if len(parts) >= 2 and parts[0].isdigit() and parts[1].isdigit():
                return f"python{parts[0]}.{parts[1]}"
    names = {c.name for lib in ("lib", "lib64") for c in child_dirs(venv_dir / lib, prefix="python")}
    return next(iter(names)) if len(names) == 1 else None


def _env_site_dirs(env_dir: Path, *, python_dir_name: str | None = None) -> list[Path]:
    found = [p for p in (env_dir / "Lib" / "site-packages",) if p.is_dir()]
    for lib in ("lib", "lib64"):
        for child in child_dirs(env_dir / lib, prefix="python"):
            if (python_dir_name is None or child.name == python_dir_name) and (site := child / "site-packages").is_dir():
                found.append(site)
    return sorted(found)


def _site_packages_dirs(venv_dir: Path) -> list[Path]:
    found = _env_site_dirs(venv_dir)
    cfg = read_pyvenv_cfg(venv_dir / "pyvenv.cfg", reject_duplicates=True)
    if cfg and cfg.get("include-system-site-packages", "").lower() == "true":
        if (home_raw := cfg.get("home", "")) and (home_path := Path(home_raw)).is_absolute():
            py_dir_name = _venv_python_dir_name(venv_dir, cfg)
            roots = [home_path.parent, home_path] if home_path.name.lower() in ("bin", "scripts") else [home_path]
            for base_root in roots:
                for extra in _env_site_dirs(base_root, python_dir_name=py_dir_name):
                    if extra not in found:
                        found.append(extra)
    return found


def _has_package_in_site(site: Path, family: str) -> bool:
    if family == "mlx-lm":
        return (site / "mlx_lm" / "__init__.py").is_file() or (site / "mlx_lm.py").is_file()
    if family == "vllm":
        return any(
            p.is_file() for p in (
                site / "vllm" / "entrypoints" / "openai" / "api_server.py",
                site / "vllm" / "entrypoints" / "openai" / "api_server" / "__init__.py",
                site / "vllm" / "__init__.py",
            )
        )
    return False


def _pick_venv_python(venv_dir: Path, preferred: Path | None = None) -> Path | None:
    return pick_venv_python(venv_dir, preferred=preferred, cross_platform=True, require_executable=False)


def _is_python_env_dir(directory: Path) -> bool:
    return (
        (directory / "pyvenv.cfg").is_file()
        or (directory / "conda-meta").is_dir()
        or (((directory / "bin" / "python").is_file() or (directory / "Scripts" / "python.exe").is_file()) and bool(_site_packages_dirs(directory)))
    )


def _env_root_for_python(path: Path) -> Path:
    return path.parent.parent if path.parent.name in ("bin", "Scripts") else path.parent


def vllm_venv_supports_metal(executable: Path | str) -> bool | None:
    """Return True if a vLLM venv has vllm_metal, False if CPU-only vLLM, None if unknown."""
    sites = _site_packages_dirs(_env_root_for_python(Path(executable)))
    if not sites:
        return None
    if any(
        (site / "vllm_metal").is_dir() or any(site.glob("vllm_metal-*.dist-info"))
        for site in sites
    ):
        return True
    return False if any(_has_package_in_site(site, "vllm") for site in sites) else None


def _probe_python_venv(
    venv_dir: Path, seen: set[tuple[str, str]], out: list[dict], *, preferred_python: Path | None = None
) -> None:
    resolved = safe_resolve(venv_dir)
    if resolved is None or not resolved.is_dir():
        return
    python_exec = _pick_venv_python(resolved, preferred=preferred_python)
    sites = _site_packages_dirs(resolved) if python_exec is not None else []
    if python_exec is None or not sites:
        return
    for family in _PYTHON_PACKAGE_FAMILIES:
        if not any(_has_package_in_site(site, family) for site in sites) or (key := (family, str(resolved))) in seen:
            continue
        seen.add(key)
        out.append({
            "family": family, "executable": str(python_exec), "working_directory": str(resolved),
            "runtime_roots": [str(resolved)], "models_root": None, "label": f"{family} · {resolved.name} ({resolved})",
        })


def _shebang_venv(script_path: Path) -> Path | None:
    try:
        if not script_path.is_file():
            return None
        with script_path.open("rb") as stream:
            first_line = stream.readline(256)
        if not first_line.startswith(b"#!"):
            return None
        interp = Path(first_line[2:].decode("utf-8", errors="ignore").strip().split()[0])
        if interp.is_absolute():
            return next((c for c in (interp.parent.parent, interp.parent) if _is_python_env_dir(c)), None)
    except (OSError, IndexError):
        return None
    return None


def _collect_extra_targets(extra_paths: tuple | list) -> tuple[list[Path], list[Path], list[tuple[Path, Path | None]]]:
    llama_paths, lms_paths, venv_targets = [], [], []
    for raw in extra_paths:
        if not raw:
            continue
        path = Path(raw)
        if path.is_file():
            name = path.name.lower()
            if name == "llama-server":
                llama_paths.append(path)
            elif name == "lms":
                lms_paths.append(path)
            elif is_python_binary_name(name):
                venv_targets.append((_env_root_for_python(path), path))
            elif _is_python_env_dir(path.parent.parent):
                venv_targets.append((path.parent.parent, None))
            elif _is_python_env_dir(path.parent):
                venv_targets.append((path.parent, None))
        elif path.is_dir():
            if _is_python_env_dir(path):
                venv_targets.append((path, None))
                continue
            for rel, dest in (("llama-server", llama_paths), ("lms", lms_paths)):
                dest.extend(p for p in (path / rel, path / "bin" / rel) if p.is_file())
            for py_cand in (path / "python", path / "bin" / "python", path / "Scripts" / "python.exe", path / "python.exe"):
                if py_cand.is_file() and _is_python_env_dir(env_root := _env_root_for_python(py_cand)):
                    venv_targets.append((env_root, py_cand))
            venv_targets.extend((child, None) for child in child_dirs(path) if _is_python_env_dir(child))
    return llama_paths, lms_paths, venv_targets


def _scan_standalone_family(
    family: str, paths: list[Path], which_name: str, seen: set[tuple[str, str]], out: list[dict], *,
    models_root: str | None = None,
) -> None:
    if which_path := shutil.which(which_name):
        paths = [*paths, Path(which_path)]
    for path in paths:
        if (resolved := _is_standalone_executable(path)) is None or (key := (family, str(resolved))) in seen:
            continue
        seen.add(key)
        out.append({
            "family": family, "executable": str(resolved), "working_directory": str(resolved.parent),
            "runtime_roots": _binary_runtime_roots(path, resolved), "models_root": models_root,
            "label": f"{family} · {resolved}",
        })


def detect_local_engines(extra_paths=()) -> dict:
    """Probe common macOS/Unix local engine installations read-only."""
    home, cwd, extra_tuple = Path.home(), Path.cwd(), tuple(extra_paths or ())
    extra_llama, extra_lms, extra_venvs = _collect_extra_targets(extra_tuple)
    candidates: list[dict] = []
    seen_binaries: set[tuple[str, str]] = set()
    _scan_standalone_family("llama-cpp", [*_STANDARD_LLAMA_PATHS, *extra_llama], "llama-server", seen_binaries, candidates)
    lmstudio_models_dir = home / ".lmstudio" / "models"
    _scan_standalone_family(
        "lmstudio", [home / ".lmstudio" / "bin" / "lms", *extra_lms], "lms", seen_binaries, candidates,
        models_root=str(lmstudio_models_dir.resolve()) if lmstudio_models_dir.is_dir() else None,
    )
    venv_targets: list[tuple[Path, Path | None]] = [
        *extra_venvs,
        *((Path(v), None) for k in ("VIRTUAL_ENV", "CONDA_PREFIX") if (v := os.environ.get(k))),
        (cwd / ".venv", None), (cwd / "venv", None),
        *((child, None) for parts in _TOOL_VENV_ROOTS for child in child_dirs(home.joinpath(*parts))),
    ]
    for tool_cmd in ("mlx_lm.server", "vllm"):
        if cmd_path := shutil.which(tool_cmd):
            cmd = Path(cmd_path)
            if (cmd.parent.parent / "pyvenv.cfg").is_file():
                venv_targets.append((cmd.parent.parent, None))
            elif shebang_root := _shebang_venv(cmd):
                venv_targets.append((shebang_root, None))
    seen_venvs: set[tuple[str, str]] = set()
    for venv_dir, preferred in venv_targets:
        _probe_python_venv(venv_dir, seen_venvs, candidates, preferred_python=preferred)
    seen_polystrata: set[tuple[str, str]] = set()
    for ps_root, preferred in collect_polystrata_targets(extra_tuple, home, cwd):
        probe_polystrata_root(ps_root, seen_polystrata, candidates, preferred_python=preferred)
    candidates.sort(key=lambda item: (item["family"], item["executable"]))
    return {"definition": DETECT_DEFINITION, "candidates": candidates, "model_requests_sent": 0}
