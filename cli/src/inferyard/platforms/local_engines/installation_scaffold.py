"""Validated local-engine installation declarations and atomic writes."""

from __future__ import annotations

import errno
import json
import os
import tempfile
from pathlib import Path

from inferyard import SCHEMA_VERSION
from inferyard.contracts.engine_profiles import (
    DIRECTORY_FAMILIES,
    LOCAL_FAMILIES,
    STRATA_SERVER_FAMILIES,
)
from inferyard.errors import PreflightError
from inferyard.platforms.local_engines.detect_polystrata import (
    infer_polystrata_root,
    normalize_polystrata_root,
    polystrata_runtime_roots,
)
from inferyard.platforms.local_engines.installation import description


def _safe_resolve(path: Path) -> Path | None:
    try:
        return path.resolve(strict=True)
    except OSError:
        return None


def _binary_runtime_roots(executable: Path, resolved: Path) -> list[str]:
    roots = [str(resolved.parent)]
    if executable.is_symlink() and resolved.parent.name == "bin":
        sibling_lib = resolved.parent.parent / "lib"
        if sibling_lib.is_dir() and not sibling_lib.is_symlink():
            lib_resolved = _safe_resolve(sibling_lib)
            if lib_resolved is not None and str(lib_resolved) not in roots:
                roots.append(str(lib_resolved))
    return roots


def _require_existing_path(raw: str | Path, missing_reason: str) -> Path:
    path = Path(raw)
    if not path.is_absolute():
        raise PreflightError("local_engine_absolute_path_required")
    if not path.exists():
        raise PreflightError(missing_reason)
    return path


def build_installation(
    family: str,
    executable: str | Path,
    *,
    working_directory: str | Path | None = None,
    runtime_roots: list[str | Path] | tuple[str | Path, ...] | None = None,
    models_root: str | Path | None = None,
    data_dir: str | Path | None = None,
) -> dict:
    """Build and validate a local-engine-installation.v1 declaration dict."""
    if family not in LOCAL_FAMILIES:
        raise PreflightError("local_engine_direct_family_invalid")
    if not executable:
        raise PreflightError("local_engine_locator_missing")
    exe_path = _require_existing_path(executable, "local_engine_locator_missing")
    if not exe_path.is_file():
        raise PreflightError("local_engine_executable_invalid")

    if family in DIRECTORY_FAMILIES or family in STRATA_SERVER_FAMILIES:
        parent_resolved = _safe_resolve(exe_path.parent)
        if parent_resolved is None:
            raise PreflightError("local_engine_locator_missing")
        declared_executable = os.path.normpath(str(parent_resolved / exe_path.name))
    else:
        declared_executable = os.path.normpath(str(exe_path))

    if working_directory is None:
        inferred = infer_polystrata_root(exe_path) if family in STRATA_SERVER_FAMILIES else None
        cwd_resolved = inferred if inferred is not None else _safe_resolve(exe_path.parent)
        if cwd_resolved is None or not cwd_resolved.is_dir():
            raise PreflightError("local_engine_cwd_invalid")
        declared_cwd = str(cwd_resolved)
    else:
        cwd_path = _require_existing_path(working_directory, "local_engine_locator_missing")
        if not cwd_path.is_dir():
            raise PreflightError("local_engine_cwd_invalid")
        if family in STRATA_SERVER_FAMILIES:
            cwd_path = _safe_resolve(normalize_polystrata_root(cwd_path)) or cwd_path
        declared_cwd = os.path.normpath(str(cwd_path))

    if runtime_roots is None:
        if family in DIRECTORY_FAMILIES:
            venv_candidate = (
                exe_path.parent.parent
                if (exe_path.parent.parent / "pyvenv.cfg").is_file()
                or exe_path.parent.name in ("bin", "Scripts")
                else exe_path.parent
            )
            root_resolved = _safe_resolve(venv_candidate)
            if root_resolved is None or not root_resolved.is_dir():
                raise PreflightError("local_engine_runtime_root_invalid")
            declared_roots = [str(root_resolved)]
        elif family in STRATA_SERVER_FAMILIES:
            declared_roots = polystrata_runtime_roots(Path(declared_cwd), exe_path)
        else:
            resolved_exe = _safe_resolve(exe_path)
            if resolved_exe is None:
                raise PreflightError("local_engine_locator_missing")
            declared_roots = _binary_runtime_roots(exe_path, resolved_exe)
    else:
        declared_roots = [os.path.normpath(str(item)) for item in runtime_roots]

    if (family == "lmstudio") != (models_root is not None):
        raise PreflightError("local_engine_models_root_required_for_lmstudio_only")
    if data_dir is not None and family not in STRATA_SERVER_FAMILIES:
        raise PreflightError("local_engine_data_dir_polystrata_only")

    payload: dict = {
        "schema_version": SCHEMA_VERSION,
        "definition": "local-engine-installation.v1",
        "family": family,
        "executable": declared_executable,
        "working_directory": declared_cwd,
        "runtime_roots": declared_roots,
        "environment": {},
    }
    if models_root is not None:
        models_path = _require_existing_path(models_root, "local_engine_locator_missing")
        if not models_path.is_dir():
            raise PreflightError("local_engine_runtime_root_invalid")
        payload["models_root"] = os.path.normpath(str(models_path))
    if data_dir is not None:
        data_path = _require_existing_path(data_dir, "local_engine_locator_missing")
        if not data_path.is_dir():
            raise PreflightError("local_engine_data_dir_invalid")
        payload["data_dir"] = os.path.normpath(str(data_path))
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

    encoded = (json.dumps(validated, ensure_ascii=False, indent=2, allow_nan=False) + "\n").encode(
        "utf-8"
    )
    fd, tmp_name = tempfile.mkstemp(dir=parent, prefix=".installation-", suffix=".tmp")
    tmp_path = Path(tmp_name)
    try:
        with os.fdopen(fd, "wb") as stream:
            stream.write(encoded)
            stream.flush()
            os.fsync(stream.fileno())
        os.chmod(tmp_path, 0o600)
        try:
            os.link(tmp_path, final_target)
        except OSError as exc:
            if exc.errno == errno.EEXIST:
                raise FileExistsError("output_exists") from exc
            if exc.errno in (errno.EXDEV, errno.EPERM, errno.ENOTSUP, errno.EOPNOTSUPP):
                flags = os.O_WRONLY | os.O_CREAT | os.O_EXCL
                if hasattr(os, "O_NOFOLLOW"):
                    flags |= os.O_NOFOLLOW
                out_fd = os.open(final_target, flags, 0o600)
                with os.fdopen(out_fd, "wb") as out_stream:
                    out_stream.write(encoded)
                    out_stream.flush()
                    os.fsync(out_stream.fileno())
            else:
                raise
    finally:
        try:
            tmp_path.unlink(missing_ok=True)
        except OSError:
            pass
    return str(final_target)
