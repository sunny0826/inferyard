"""Shared Python and venv creator resolution for managed PolyStrata setup."""

from __future__ import annotations

from collections.abc import Callable
from dataclasses import dataclass
import os
from pathlib import Path
import platform
import re
import shutil
import subprocess
from typing import Literal

from inferyard.provisioning.polystrata_preflight_checks import make_blocker

POLYSTRATA_MIN_PYTHON = (3, 10)
POLYSTRATA_MAX_PYTHON = (3, 13)
POLYSTRATA_PREFERRED_VERSIONS = ((3, 12), (3, 11), (3, 13), (3, 10))
POLYSTRATA_UV_PYTHON = "3.12"
_PYTHON_CANDIDATE_NAMES = ("python3.12", "python3.11", "python3.13", "python3.10", "python3", "python")
_VERSION_RE = re.compile(r"^\s*(\d+)\.(\d+)\s*$")
_NON_LINUX_PYTHON_FIX = {
    "Darwin": "brew install python@3.12",
    "Windows": "winget install --id Python.Python.3.12",
}


@dataclass(frozen=True, slots=True)
class VenvCreator:
    """Resolved creator (`uv` or Python 3.10-3.13 executable) for PolyStrata's `.venv`."""

    kind: Literal["uv", "python"]
    executable: str
    python_version: tuple[int, int] | None = None
    explicit: bool = False

    def to_dict(self) -> dict:
        return {
            "kind": self.kind,
            "executable": self.executable,
            "python_version": list(self.python_version) if self.python_version else None,
            "explicit": self.explicit,
        }

    @classmethod
    def from_dict(cls, data: dict) -> VenvCreator:
        ver_raw = data.get("python_version")
        version = (
            (ver_raw[0], ver_raw[1])
            if isinstance(ver_raw, (list, tuple)) and len(ver_raw) == 2 and all(type(i) is int for i in ver_raw)
            else None
        )
        return cls(
            kind="uv" if data.get("kind") == "uv" else "python",
            executable=str(data.get("executable") or ""),
            python_version=version,
            explicit=bool(data.get("explicit", False)),
        )


def _run_probe(cmd: list[str], *, timeout: int = 10) -> subprocess.CompletedProcess[str] | None:
    try:
        return subprocess.run(
            cmd, stdin=subprocess.DEVNULL, capture_output=True, text=True, timeout=timeout, check=False
        )
    except (OSError, subprocess.SubprocessError):
        return None


def _lookup_env(env: dict[str, str], key: str, *, system: str) -> tuple[bool, str | None]:
    if key in env:
        return True, env[key]
    if system == "Windows":
        target = key.lower()
        for existing_key, value in env.items():
            if existing_key.lower() == target:
                return True, value
    return False, None


def _search_path(env: dict[str, str] | None, *, system: str) -> str:
    if env is not None:
        found, value = _lookup_env(env, "PATH", system=system)
        if found:
            return value or ""
    return os.environ.get("PATH", "")


def _is_executable_file(path: Path, *, system: str) -> bool:
    try:
        return path.is_file() and (system == "Windows" or os.access(path, os.X_OK))
    except OSError:
        return False


def _resolve_explicit_python(raw: str, *, search_path: str, system: str) -> str | None:
    if any(ch in raw for ch in "\x00\r\n") or not (text := raw.strip()):
        return None
    if os.sep in text or "/" in text or (system == "Windows" and "\\" in text) or text.startswith("~") or Path(text).is_absolute():
        cand = Path(text).expanduser()
        return str(cand.absolute()) if _is_executable_file(cand, system=system) else None
    found = shutil.which(text, path=search_path) if search_path else None
    return str(Path(found).absolute()) if found else None


def probe_python_interpreter(
    executable: str, *, system: str | None = None
) -> tuple[tuple[int, int], str] | None:
    """Return `((major, minor), concrete_executable)` for a Python executable."""
    target_system = system or platform.system()
    res = _run_probe(
        [executable, "-c", "import sys; print(f'{sys.version_info[0]}.{sys.version_info[1]}\\n{sys.executable}')"]
    )
    if res is None or res.returncode != 0:
        return None
    lines = [line.strip() for line in res.stdout.splitlines() if line.strip()]
    if not lines or (match := _VERSION_RE.match(lines[0])) is None:
        return None
    version = (int(match.group(1)), int(match.group(2)))
    resolved_exe = str(Path(executable).absolute())
    if len(lines) >= 2 and _is_executable_file(Path(lines[1]), system=target_system):
        resolved_exe = str(Path(lines[1]).absolute())
    return version, resolved_exe


def probe_python_version(executable: str) -> tuple[int, int] | None:
    """Return `(major, minor)` for a Python executable, or None if unavailable."""
    probed = probe_python_interpreter(executable, system=platform.system())
    return probed[0] if probed is not None else None


def check_python_venv(python_executable: str) -> bool:
    """Return True if the Python executable supports `python -m venv` with `ensurepip`."""
    help_res = _run_probe([python_executable, "-m", "venv", "--help"])
    if help_res is None or help_res.returncode != 0:
        return False
    ensure_res = _run_probe([python_executable, "-c", "import venv, ensurepip"])
    return ensure_res is not None and ensure_res.returncode == 0


def _find_uv(env: dict[str, str] | None, *, search_path: str, system: str) -> str | None:
    candidates: list[str] = []
    if search_path and (found := shutil.which("uv", path=search_path)):
        candidates.append(found)
    has_tools, tools_dir = _lookup_env(dict(os.environ if env is None else env), "INFERYARD_TOOLS_DIR", system=system)
    if has_tools and tools_dir and (tools_raw := tools_dir.strip()):
        if found_tools := shutil.which("uv", path=tools_raw):
            candidates.append(found_tools)
        candidates.append(str(Path(tools_raw) / ("uv.exe" if system == "Windows" else "uv")))

    seen: set[str] = set()
    for raw_cand in candidates:
        cand_path = Path(raw_cand).absolute()
        key = os.path.normcase(str(cand_path))
        if key in seen or not _is_executable_file(cand_path, system=system):
            continue
        seen.add(key)
        res = _run_probe([str(cand_path), "--version"])
        if res is not None and res.returncode == 0:
            return str(cand_path)
    return None


def _discover_local_pythons(*, search_path: str, system: str) -> list[str]:
    if not search_path:
        return []
    raw_candidates = [found for name in _PYTHON_CANDIDATE_NAMES if (found := shutil.which(name, path=search_path))]
    if system == "Windows" and (py_launcher := shutil.which("py", path=search_path)):
        for maj, min_ver in POLYSTRATA_PREFERRED_VERSIONS:
            res = _run_probe([py_launcher, f"-{maj}.{min_ver}", "-c", "import sys; print(sys.executable)"], timeout=5)
            if res is not None and res.returncode == 0 and (exe := res.stdout.strip()):
                raw_candidates.append(exe)

    unique, seen_paths = [], set()
    for path in raw_candidates:
        abs_path = os.path.abspath(path)
        if (key := os.path.normcase(abs_path)) not in seen_paths:
            seen_paths.add(key)
            unique.append(abs_path)
    return unique


def _install_python_fix_command(system: str) -> str:
    if system == "Linux":
        return "sudo apt install python3.12 python3.12-venv"
    return _NON_LINUX_PYTHON_FIX.get(system, "uv venv --seed --python 3.12")


def _venv_missing_fix_command(system: str, version: tuple[int, int] | None = None) -> str:
    if system == "Linux":
        return f"sudo apt install python{version[0]}.{version[1]}-venv" if version is not None else "sudo apt install python3-venv"
    return _NON_LINUX_PYTHON_FIX.get(system, "sudo apt install python3-venv")


def is_supported_python_version(version: tuple[int, int] | None) -> bool:
    return version is not None and POLYSTRATA_MIN_PYTHON <= version <= POLYSTRATA_MAX_PYTHON


def _blocked(code: str, msg: str, fix: str) -> tuple[None, list[dict]]:
    return None, [make_blocker(code, msg, fix_command=fix)]


def resolve_polystrata_venv_creator(
    *, system: str, venv_python: str | None = None, env: dict[str, str] | None = None,
    venv_check: Callable[[str], bool] | None = None,
    version_probe: Callable[[str], tuple[int, int] | None] | None = None,
) -> tuple[VenvCreator | None, list[dict]]:
    """Resolve explicit `--python`, `uv`, or Python 3.10-3.13; never silently accept 3.15."""
    search_path = _search_path(env, system=system)
    check_venv = venv_check if venv_check is not None else check_python_venv

    def _probe(executable: str) -> tuple[tuple[int, int] | None, str]:
        if version_probe is not None:
            return version_probe(executable), str(Path(executable).absolute())
        probed = probe_python_interpreter(executable, system=system)
        return probed if probed is not None else (None, str(Path(executable).absolute()))

    if venv_python is not None:
        resolved = _resolve_explicit_python(venv_python, search_path=search_path, system=system)
        if resolved is None:
            return _blocked(
                "polystrata_python_unsupported",
                f"Explicit --python '{venv_python}' was not found or is not executable; PolyStrata requires Python 3.10-3.13.",
                _install_python_fix_command(system),
            )
        version, concrete_exe = _probe(resolved)
        if not is_supported_python_version(version):
            ver_label = f"{version[0]}.{version[1]}" if version is not None else "unknown"
            return _blocked(
                "polystrata_python_unsupported",
                f"Explicit --python '{resolved}' is Python {ver_label}; PolyStrata requires Python 3.10-3.13.",
                _install_python_fix_command(system),
            )
        assert version is not None
        if not check_venv(concrete_exe):
            return _blocked(
                "polystrata_python_venv_missing",
                f"Python {version[0]}.{version[1]} at '{concrete_exe}' lacks venv/ensurepip support.",
                _venv_missing_fix_command(system, version=version),
            )
        return VenvCreator(kind="python", executable=concrete_exe, python_version=version, explicit=True), []

    if (uv_path := _find_uv(env, search_path=search_path, system=system)) is not None:
        return VenvCreator(kind="uv", executable=uv_path, python_version=(3, 12), explicit=False), []

    compatible: list[tuple[int, int, str, tuple[int, int]]] = []
    incompatible_versions: list[str] = []
    for order_idx, cand in enumerate(_discover_local_pythons(search_path=search_path, system=system)):
        ver, concrete_exe = _probe(cand)
        if is_supported_python_version(ver):
            assert ver is not None
            compatible.append((POLYSTRATA_PREFERRED_VERSIONS.index(ver), order_idx, concrete_exe, ver))
        elif ver is not None and (ver_text := f"{ver[0]}.{ver[1]}") not in incompatible_versions:
            incompatible_versions.append(ver_text)

    compatible.sort(key=lambda item: (item[0], item[1]))
    deduped, seen_concrete = [], set()
    for item in compatible:
        if (key := os.path.normcase(item[2])) not in seen_concrete:
            seen_concrete.add(key)
            deduped.append(item)

    for _, _, concrete_exe, ver in deduped:
        if check_venv(concrete_exe):
            return VenvCreator(kind="python", executable=concrete_exe, python_version=ver, explicit=False), []

    if deduped:
        return _blocked(
            "polystrata_python_venv_missing",
            "Python venv support (with ensurepip) is required for PolyStrata.",
            _venv_missing_fix_command(system, version=deduped[0][3]),
        )
    detail = f" (found unsupported Python {', '.join(incompatible_versions)})" if incompatible_versions else ""
    return _blocked(
        "polystrata_python_unsupported",
        f"No compatible Python 3.10-3.13 or uv was found{detail}; PolyStrata does not use Python 3.15.",
        _install_python_fix_command(system),
    )


def build_venv_command(creator: VenvCreator, venv_dir: Path) -> list[str]:
    """Build the subprocess command used to create PolyStrata's `.venv`."""
    if creator.kind == "uv":
        return [creator.executable, "venv", "--no-project", "--seed", "--python", POLYSTRATA_UV_PYTHON, str(venv_dir)]
    return [creator.executable, "-m", "venv", str(venv_dir)]
