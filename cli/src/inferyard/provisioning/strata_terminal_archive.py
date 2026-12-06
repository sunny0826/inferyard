"""Download, verify, unpack, and feed-check helpers for the managed Strata Terminal."""

from __future__ import annotations

import os
from pathlib import Path
import shutil
import subprocess
import tempfile

from inferyard.contracts.redaction import redact_sensitive_text
from inferyard.platforms.local_engines.strata_python import pick_venv_python
from inferyard.platforms.platform_io import sync_directory
from inferyard.provisioning.acquire_errors import failure_details
from inferyard.provisioning.engine_source import EngineSource
from inferyard.provisioning.http_client import proxy_env_dict, validate_proxy_origin
from inferyard.provisioning.polystrata_archive import extract_polystrata_archive, stage_archive_file
from inferyard.provisioning.polystrata_preflight import sanitize_log_line
from inferyard.provisioning.polystrata_preflight_checks import (
    GIB,
    _disk_free_bytes,
    disk_blocker,
    raise_preflight_blockers,
)
from inferyard.provisioning.preparation_io import (
    PreparationError,
    json_bytes,
    linked,
    sha256_file,
    validate_positive_timeout,
)
from inferyard.provisioning.runtime_archive import (
    has_strata_terminal_layout,
    resolve_archive_source,
)
from inferyard.provisioning.strata_terminal_pinned import MIN_DISK_HEADROOM, default_strata_terminal
from inferyard.provisioning.transfer_progress import ProgressEmitter

_SIGN_CHECK_TIMEOUT_SECONDS = 120.0
file_sha256 = sha256_file
proxy_environment = proxy_env_dict

__all__ = [
    "acquire_terminal",
    "preflight",
    "file_sha256",
    "install_shape_engine",
    "proxy_environment",
    "resolve_terminal",
    "terminal_dir",
    "terminal_python",
]


def _err(stage: str, reason: str, output_text: str = "") -> PreparationError:
    details = failure_details(stage, reason)
    if tail := sanitize_log_line(redact_sensitive_text(output_text.strip()))[-300:]:
        details["detail"] = tail
    return PreparationError(reason, code=2, details=details)


def resolve_terminal(
    source: str | None, platform_key: str
) -> tuple[EngineSource | None, Path | None, str]:
    url, _ = default_strata_terminal(platform_key) or (None, {})
    return resolve_archive_source(source, url, strict_kind=False)


def preflight(
    out_path: Path, archive_bytes: int, *, timeout_seconds, proxy_origin, disk_usage_fn
) -> None:
    validate_proxy_origin(proxy_origin)
    validate_positive_timeout(timeout_seconds, reason="invalid_input")
    free, _ = _disk_free_bytes(out_path, disk_usage_fn=disk_usage_fn)
    required = archive_bytes * 4 + MIN_DISK_HEADROOM
    if free is not None and free < required:
        raise_preflight_blockers([
            disk_blocker(
                free, required,
                f"Insufficient disk space: {free / GIB:.1f} GiB free, {required / GIB:.1f} GiB required.",
            )
        ])


def terminal_dir(out_path: Path, terminal_version: str) -> Path:
    return out_path / "terminal" / terminal_version


def _link_current(out_path: Path, terminal_version: str, *, system: str) -> None:
    if os.name == "nt" or system == "Windows":
        return
    link = out_path / "terminal" / "current"
    staged = link.with_name(f".current-{os.getpid()}")
    try:
        os.symlink(terminal_version, staged)
        os.replace(staged, link)
    except OSError:
        try:
            staged.unlink()
        except OSError:
            pass


def check_feed(
    terminal: Path, feed: str, *, timeout_seconds: float, proxy_origin=None, runner=None
) -> None:
    names = ("strata.cmd", "strata.exe", "strata") if os.name == "nt" else ("strata",)
    binary = next((terminal / "bin" / n for n in names if (terminal / "bin" / n).is_file()), None)
    if binary is None:
        raise _err("verifying", "strata_terminal_invalid")
    command = [str(binary), "update", "--check", "--no-engine", "--feed", feed]
    if runner is not None:
        returncode, output = runner(command)
    else:
        try:
            result = subprocess.run(
                command, stdin=subprocess.DEVNULL, capture_output=True, text=True,
                timeout=min(float(timeout_seconds), _SIGN_CHECK_TIMEOUT_SECONDS),
                check=False, env={**os.environ, **proxy_environment(proxy_origin)},
            )
        except OSError, subprocess.TimeoutExpired:
            raise _err("verifying", "strata_feed_check_failed") from None
        returncode, output = result.returncode, (result.stderr or result.stdout or "")
    if returncode != 0:
        raise _err("verifying", "strata_feed_signature_invalid", output)


def publish_terminal(
    archive_path: Path, out_path: Path, *, kind: str, terminal_version: str, system: str,
    feed: str, timeout_seconds: float, proxy_origin: str | None = None, sign_runner=None,
) -> Path:
    """Verify the signed feed with the unpacked Terminal before anything lands in final dir."""
    final = terminal_dir(out_path, terminal_version)
    if os.path.lexists(final):
        raise PreparationError("output_exists")
    (out_path / "terminal").mkdir(parents=True, exist_ok=True)
    staging = Path(tempfile.mkdtemp(prefix=".strata-terminal-", dir=out_path / "terminal"))
    try:
        output = extract_polystrata_archive(
            archive_path, staging / "extracted", kind=kind, has_layout=has_strata_terminal_layout
        )
        check_feed(
            output.path, feed, timeout_seconds=timeout_seconds,
            proxy_origin=proxy_origin, runner=sign_runner,
        )
        sync_directory(output.path)
        try:
            os.rename(output.path, final)
        except OSError:
            raise PreparationError("output_exists") from None
        sync_directory(final.parent)
    finally:
        shutil.rmtree(staging, ignore_errors=True)
    _link_current(out_path, terminal_version, system=system)
    return final


_ENSURE_SHAPE_SCRIPT = (
    "import sys\n"
    "from strata_control import shape_engine\n"
    "exe = shape_engine.ensure(sys.argv[1], sys.argv[2], components=sys.argv[3], "
    "emit=lambda message: None)\n"
    "print(exe or '')\n"
)


def install_shape_engine(
    out_path: Path, *, terminal: Path, python_exec: Path, feed: str,
    timeout_seconds: float, proxy_origin: str | None = None,
) -> Path | None:
    """Install the q4_lite engine component through the Terminal's `shape_engine.ensure`."""
    components = out_path / "components"
    components.mkdir(parents=True, exist_ok=True)
    env = {
        **os.environ,
        **proxy_environment(proxy_origin),
        "STRATA_COMPONENTS_DIR": str(components),
        "PYTHONPATH": str(terminal),
    }
    try:
        result = subprocess.run(
            [str(python_exec), "-c", _ENSURE_SHAPE_SCRIPT, "q4_lite", feed, str(components)],
            cwd=str(terminal), env=env, stdin=subprocess.DEVNULL, capture_output=True,
            text=True, timeout=float(timeout_seconds), check=False,
        )
    except OSError, subprocess.TimeoutExpired:
        raise _err("setup_engine", "strata_engine_install_failed") from None
    lines = result.stdout.strip().splitlines()
    exe = lines[-1].strip() if lines else ""
    if result.returncode != 0 or not exe:
        raise _err("setup_engine", "strata_engine_install_failed", result.stdout or result.stderr or "")
    return Path(exe).resolve(strict=True).parent


def write_strata_receipt(path: Path, receipt: dict, *, overwrite: bool) -> None:
    """Write the runtime receipt; on resume an existing regular receipt is replaced."""
    try:
        if os.path.lexists(path) and (linked(path) or not overwrite):
            raise PreparationError("output_exists")
        path.write_bytes(json_bytes(receipt))
        os.chmod(path, 0o600)
    except OSError:
        raise PreparationError("io_error", 4, details=failure_details("disk_write", "io_error")) from None


def terminal_python(terminal: Path, *, system: str) -> Path:
    found = pick_venv_python(terminal / "python", platform_system=system)
    if found is None:
        raise _err("verifying", "strata_terminal_invalid")
    return found


def acquire_terminal(
    out_path: Path, *, remote: EngineSource | None, local_archive: Path | None, kind: str,
    expected_sha256: str | None, archive_bytes: int, terminal_version: str, system: str,
    feed: str, timeout_seconds: float, proxy_origin: str | None, client,
    emitter: ProgressEmitter, sign_runner=None,
) -> str:
    staging = Path(tempfile.mkdtemp(prefix=".strata-prepare-", dir=out_path.parent))
    try:
        archive_path, _, digest = stage_archive_file(
            staging, remote_source=remote, local_archive=local_archive,
            expected_sha256=expected_sha256, timeout_seconds=timeout_seconds,
            proxy_origin=proxy_origin, client=client, emitter=emitter,
            stage="downloading_runtime", step=2, step_total=4,
            download_detail="downloading Strata Terminal",
            local_detail="extracting local archive", local_reported_bytes=archive_bytes,
        )
        if local_archive is None:
            emitter.update(
                "downloading_runtime", archive_bytes, archive_bytes, step=2, step_total=4,
                percent=100.0, detail="unpacking Strata Terminal", force=True,
            )
        publish_terminal(
            archive_path, out_path, kind=kind, terminal_version=terminal_version,
            system=system, feed=feed, timeout_seconds=timeout_seconds,
            proxy_origin=proxy_origin, sign_runner=sign_runner,
        )
        return digest
    finally:
        shutil.rmtree(staging, ignore_errors=True)
