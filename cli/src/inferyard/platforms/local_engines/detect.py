"""Read-only local engine detection and validated installation scaffolding."""

from __future__ import annotations

import os
import shutil
from pathlib import Path

from inferyard.platforms.local_engines.detect_polystrata import (
    collect_polystrata_targets,
    probe_polystrata_root,
)
from inferyard.platforms.local_engines.installation_scaffold import (
    _binary_runtime_roots,
    build_installation,
    write_installation,
)
from inferyard.platforms.local_engines.strata_python import (
    child_dirs,
    is_python_binary_name,
    pick_venv_python,
    read_pyvenv_cfg,
    safe_resolve,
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
            p.is_file()
            for p in (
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
        out.append(
            {
                "family": family, "executable": str(python_exec), "working_directory": str(resolved),
                "runtime_roots": [str(resolved)], "models_root": None,
                "label": f"{family} · {resolved.name} ({resolved})",
            }
        )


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
        out.append(
            {
                "family": family, "executable": str(resolved), "working_directory": str(resolved.parent),
                "runtime_roots": _binary_runtime_roots(path, resolved), "models_root": models_root,
                "label": f"{family} · {resolved}",
            }
        )


def detect_local_engines(extra_paths=()) -> dict:
    """Probe common macOS/Unix local engine installations read-only."""
    home, cwd, extra_tuple = Path.home(), Path.cwd(), tuple(extra_paths or ())
    extra_llama, extra_lms, extra_venvs = _collect_extra_targets(extra_tuple)

    candidates: list[dict] = []
    seen_binaries: set[tuple[str, str]] = set()
    _scan_standalone_family("llama-cpp", [*_STANDARD_LLAMA_PATHS, *extra_llama], "llama-server", seen_binaries, candidates)

    lmstudio_models_dir = home / ".lmstudio" / "models"
    lmstudio_models = str(lmstudio_models_dir.resolve()) if lmstudio_models_dir.is_dir() else None
    _scan_standalone_family(
        "lmstudio", [home / ".lmstudio" / "bin" / "lms", *extra_lms], "lms",
        seen_binaries, candidates, models_root=lmstudio_models,
    )

    venv_targets: list[tuple[Path, Path | None]] = [
        *extra_venvs,
        *((Path(v), None) for k in ("VIRTUAL_ENV", "CONDA_PREFIX") if (v := os.environ.get(k))),
        (cwd / ".venv", None), (cwd / "venv", None),
    ]
    for parts in _TOOL_VENV_ROOTS:
        venv_targets.extend((child, None) for child in child_dirs(home.joinpath(*parts)))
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
