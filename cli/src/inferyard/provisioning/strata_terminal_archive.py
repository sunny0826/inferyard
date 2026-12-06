"""Download, verify, unpack, and feed-check helpers for the managed Strata Terminal."""

from __future__ import annotations

import hashlib
import math
import os
from pathlib import Path
import platform
import shutil
import stat
import subprocess
import tempfile

from inferyard.contracts.redaction import redact_sensitive_text
from inferyard.errors import PreflightError
from inferyard.platforms.local_engines.strata_python import pick_venv_python
from inferyard.platforms.platform_io import sync_directory
from inferyard.provisioning.acquire_errors import failure_details
from inferyard.provisioning.engine_source import EngineSource, parse_engine_source
from inferyard.provisioning.engine_source_download import (
    download_to_stream,
    run_with_client,
)
from inferyard.provisioning.http_client import validate_proxy_origin
from inferyard.provisioning.polystrata_preflight_checks import GIB, _disk_free_bytes
from inferyard.provisioning.strata_terminal_pinned import MIN_DISK_HEADROOM, default_strata_terminal
from inferyard.provisioning.polystrata_archive import (
    _copy_and_sha256,
    _extract_polystrata_tar,
    _extract_polystrata_zip,
)
from inferyard.provisioning.polystrata_preflight import sanitize_log_line
from inferyard.provisioning.preparation_io import PreparationError, json_bytes, linked
from inferyard.provisioning.runtime_archive import has_strata_terminal_layout
from inferyard.provisioning.transfer_progress import ProgressEmitter

_SIGN_CHECK_TIMEOUT_SECONDS = 120.0

__all__ = [
    "acquire_terminal",
    "preflight",
    "file_sha256",
    "install_shape_engine",
    "resolve_terminal",
    "terminal_dir",
    "terminal_python",
]


def resolve_terminal(
    source: str | None, platform_key: str
) -> tuple[EngineSource | None, Path | None, str]:
    url, spec = default_strata_terminal(platform_key) or (None, {})
    raw = url if source is None else source
    if not isinstance(raw, str) or not raw.strip():
        raise PreparationError("invalid_engine_source")
    if "://" in raw:
        parsed = parse_engine_source(raw)
        kind = "zip" if parsed.filename.lower().endswith(".zip") else "tar_gz"
        return parsed, None, kind
    local = Path(raw).expanduser().absolute()
    try:
        info = local.stat()
    except OSError:
        raise PreparationError("invalid_engine_source") from None
    if not stat.S_ISREG(info.st_mode):
        raise PreparationError("invalid_engine_source")
    kind = "zip" if local.name.lower().endswith(".zip") else "tar_gz"
    return None, local.resolve(strict=True), kind


def preflight(
    out_path: Path, archive_bytes: int, *, timeout_seconds, proxy_origin, disk_usage_fn
) -> None:
    validate_proxy_origin(proxy_origin)
    if (
        isinstance(timeout_seconds, bool)
        or not isinstance(timeout_seconds, (int, float))
        or not math.isfinite(timeout_seconds)
        or timeout_seconds <= 0
    ):
        raise PreparationError("invalid_input")
    free, _ = _disk_free_bytes(out_path, disk_usage_fn=disk_usage_fn)
    required = archive_bytes * 4 + MIN_DISK_HEADROOM
    if free is not None and free < required:
        raise PreparationError(
            "polystrata_disk_insufficient",
            code=2,
            details={
                "stage": "preflight",
                "failure_stage": "preflight",
                "failure_cause": "polystrata_disk_insufficient",
                "blockers": [
                    {
                        "code": "polystrata_disk_insufficient",
                        "message": (
                            f"Insufficient disk space: {free / GIB:.1f} GiB free, "
                            f"{required / GIB:.1f} GiB required."
                        ),
                        "required_bytes": required,
                        "free_bytes": free,
                        "fix_command": None,
                    }
                ],
            },
        )


def file_sha256(path: Path) -> str:
    digest = hashlib.sha256()
    with path.open("rb") as stream:
        while chunk := stream.read(1024 * 1024):
            digest.update(chunk)
    return digest.hexdigest()


def terminal_dir(out_path: Path, terminal_version: str) -> Path:
    return out_path / "terminal" / terminal_version


def _link_current(out_path: Path, terminal_version: str, *, system: str) -> None:
    # Windows hosts cannot create symlinks without privilege, whatever target is being simulated.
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


def proxy_environment(proxy_origin: str | None) -> dict[str, str]:
    """HTTP(S) proxy variables for a child process, from the same explicit origin the CLI downloads use."""
    if not proxy_origin:
        return {}
    validated = validate_proxy_origin(proxy_origin)
    assert validated is not None
    return {key: validated for key in ("HTTP_PROXY", "HTTPS_PROXY", "http_proxy", "https_proxy")}


def check_feed(terminal: Path, feed: str, *, timeout_seconds: float, proxy_origin=None, runner=None) -> None:
    names = ("strata.cmd", "strata.exe", "strata") if os.name == "nt" else ("strata",)
    binary = next((terminal / "bin" / name for name in names if (terminal / "bin" / name).is_file()), None)
    if binary is None:
        raise PreparationError(
            "strata_terminal_invalid",
            code=2,
            details=failure_details("verifying", "strata_terminal_invalid"),
        )
    command = [str(binary), "update", "--check", "--no-engine", "--feed", feed]
    if runner is not None:
        returncode, output = runner(command)
    else:
        try:
            result = subprocess.run(
                command,
                stdin=subprocess.DEVNULL,
                capture_output=True,
                text=True,
                timeout=min(float(timeout_seconds), _SIGN_CHECK_TIMEOUT_SECONDS),
                check=False,
                env={**os.environ, **proxy_environment(proxy_origin)},
            )
        except OSError, subprocess.TimeoutExpired:
            raise PreparationError(
                "strata_feed_check_failed",
                code=2,
                details=failure_details("verifying", "strata_feed_check_failed"),
            ) from None
        returncode, output = result.returncode, (result.stderr or result.stdout or "")
    if returncode != 0:
        tail = sanitize_log_line(redact_sensitive_text(output.strip()))[-300:]
        details = failure_details("verifying", "strata_feed_signature_invalid")
        if tail:
            details["detail"] = tail
        raise PreparationError("strata_feed_signature_invalid", code=2, details=details)


def publish_terminal(
    archive_path: Path,
    out_path: Path,
    *,
    kind: str,
    terminal_version: str,
    system: str,
    feed: str,
    timeout_seconds: float,
    proxy_origin: str | None = None,
    sign_runner=None,
) -> Path:
    """Verify the signed feed with the unpacked Terminal before anything lands in the final directory."""
    final = terminal_dir(out_path, terminal_version)
    if os.path.lexists(final):
        raise PreparationError("output_exists")
    (out_path / "terminal").mkdir(parents=True, exist_ok=True)
    staging = Path(tempfile.mkdtemp(prefix=".strata-terminal-", dir=out_path / "terminal"))
    try:
        extracted = staging / "extracted"
        output = (
            _extract_polystrata_tar(archive_path, extracted, has_layout=has_strata_terminal_layout)
            if kind == "tar_gz"
            else _extract_polystrata_zip(
                archive_path, extracted, has_layout=has_strata_terminal_layout
            )
        )
        check_feed(
            output.path, feed, timeout_seconds=timeout_seconds, proxy_origin=proxy_origin, runner=sign_runner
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
    "exe = shape_engine.ensure(sys.argv[1], sys.argv[2], components=sys.argv[3], emit=lambda message: None)\n"
    "print(exe or '')\n"
)


def install_shape_engine(
    out_path: Path,
    *,
    terminal: Path,
    python_exec: Path,
    feed: str,
    timeout_seconds: float,
    proxy_origin: str | None = None,
) -> Path | None:
    """Install the q4_lite engine component through the Terminal's own `shape_engine.ensure`.

    That is the entry setup and `strata launch` use: it picks the package for this PC's GPU from the
    signed feed, verifies the archive, package signature, and file hashes, and keeps it only after a
    test start. InferYard needs the component before launch because `serve prepare` resolves it.
    Returns the component directory; an installed component is reused and reported the same way.
    """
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
            cwd=str(terminal),
            env=env,
            stdin=subprocess.DEVNULL,
            capture_output=True,
            text=True,
            timeout=float(timeout_seconds),
            check=False,
        )
    except OSError, subprocess.TimeoutExpired:
        raise PreparationError(
            "strata_engine_install_failed", code=2,
            details=failure_details("setup_engine", "strata_engine_install_failed"),
        ) from None
    lines = result.stdout.strip().splitlines()
    exe = lines[-1].strip() if lines else ""
    if result.returncode != 0 or not exe:
        details = failure_details("setup_engine", "strata_engine_install_failed")
        tail = sanitize_log_line(redact_sensitive_text((result.stdout or result.stderr or "").strip()))[-300:]
        if tail:
            details["detail"] = tail
        raise PreparationError("strata_engine_install_failed", code=2, details=details)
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
    python_dir = terminal / "python"
    found = pick_venv_python(python_dir, platform_system=system)
    if found is None:
        raise PreparationError(
            "strata_terminal_invalid",
            code=2,
            details=failure_details("verifying", "strata_terminal_invalid"),
        )
    return found


def acquire_terminal(
    out_path: Path,
    *,
    remote: EngineSource | None,
    local_archive: Path | None,
    kind: str,
    expected_sha256: str | None,
    archive_bytes: int,
    terminal_version: str,
    system: str,
    feed: str,
    timeout_seconds: float,
    proxy_origin: str | None,
    client,
    emitter: ProgressEmitter,
    sign_runner=None,
) -> str:
    publish = dict(kind=kind, terminal_version=terminal_version, system=system, feed=feed,
                   timeout_seconds=timeout_seconds, proxy_origin=proxy_origin, sign_runner=sign_runner)
    if local_archive is not None:
        staging = Path(tempfile.mkdtemp(prefix=".strata-prepare-", dir=out_path.parent))
        try:
            staged = staging / local_archive.name
            _, digest = _copy_and_sha256(local_archive, staged)
            if expected_sha256 is not None and digest != expected_sha256:
                raise PreparationError(
                    "engine_checksum_mismatch",
                    details=failure_details("verify", "engine_checksum_mismatch"),
                )
            emitter.update(
                "downloading_runtime",
                archive_bytes,
                archive_bytes,
                step=2,
                step_total=4,
                percent=100.0,
                detail="extracting local archive",
                force=True,
            )
            publish_terminal(staged, out_path, **publish)
            return digest
        finally:
            shutil.rmtree(staging, ignore_errors=True)

    assert remote is not None

    def _download(active_client):
        staging = Path(tempfile.mkdtemp(prefix=".strata-prepare-", dir=out_path.parent))
        try:
            archive_path = staging / remote.filename
            with archive_path.open("wb") as stream:
                _, digest = download_to_stream(
                    active_client,
                    remote.download_url,
                    stream,
                    expected_sha256=expected_sha256,
                    emitter=emitter,
                    download_stage="downloading_runtime",
                    verify_stage="downloading_runtime",
                    step=2,
                    step_total=4,
                    detail="downloading Strata Terminal",
                )
                stream.flush()
                os.fsync(stream.fileno())
            emitter.update(
                "downloading_runtime",
                archive_bytes,
                archive_bytes,
                step=2,
                step_total=4,
                percent=100.0,
                detail="unpacking Strata Terminal",
                force=True,
            )
            publish_terminal(archive_path, out_path, **publish)
            return digest
        finally:
            shutil.rmtree(staging, ignore_errors=True)

    return run_with_client(timeout_seconds, client, _download, proxy_origin=proxy_origin)
