"""Managed Strata Terminal install: download, verify, unpack, feed-check, and register."""

from __future__ import annotations

import math
import os
from pathlib import Path
import platform
import re
import shutil

from inferyard.contracts.validation import strict_json_loads
from inferyard.errors import PreflightError
from inferyard.platforms.local_engines.detect import build_installation
from inferyard.platforms.local_engines.strata_python import pick_venv_python
from inferyard.provisioning.acquire_errors import failure_details
from inferyard.provisioning.engine_source_download import validate_sha256
from inferyard.provisioning.strata_terminal_pinned import (
    STRATA_PINNED_FEED,
    STRATA_PINNED_RELEASE,
    STRATA_RUNTIME_RECEIPT_DEFINITION,
    STRATA_TERMINAL_ARCHIVES,
    default_strata_terminal,
    parse_terminal_version,
)
from inferyard.provisioning.strata_terminal_archive import (
    acquire_terminal,
    file_sha256,
    install_shape_engine,
    preflight,
    resolve_terminal,
    terminal_dir,
    terminal_python,
    write_strata_receipt,
)
from inferyard.provisioning.http_client import validate_proxy_origin
from inferyard.provisioning.polystrata_archive import INSTALLATION_FILE_NAME, RUNTIME_RECEIPT_NAME
from inferyard.provisioning.polystrata_prepare import _write_installation_file
from inferyard.provisioning.preparation_io import (
    NewDirectory,
    PreparationError,
    json_bytes,
    linked,
    new_path,
)
from inferyard.platforms.platform_io import sync_directory
from inferyard.provisioning.transfer_progress import ProgressEmitter

__all__ = [
    "STRATA_PINNED_FEED",
    "STRATA_PINNED_RELEASE",
    "STRATA_TERMINAL_ARCHIVES",
    "STRATA_RUNTIME_RECEIPT_DEFINITION",
    "default_strata_terminal",
    "parse_terminal_version",
    "prepare_strata",
]



def _platform_key(platform_info: tuple[str, str] | None) -> str:
    system, machine = (
        platform_info if platform_info is not None else (platform.system(), platform.machine())
    )
    arch = {"x86_64": "amd64", "aarch64": "arm64"}.get(machine.lower(), machine.lower())
    return f"{system.lower()}/{arch}"


def _system_name(platform_key: str) -> str:
    return {"darwin": "Darwin", "linux": "Linux", "windows": "Windows"}.get(
        platform_key.split("/", 1)[0], ""
    )


def _read_receipt(out_path: Path) -> dict | None:
    path = out_path / RUNTIME_RECEIPT_NAME
    try:
        if not path.is_file() or linked(path):
            return None
        data = strict_json_loads(path.read_text(encoding="utf-8"))
    except OSError, ValueError, UnicodeError:
        return None
    if not isinstance(data, dict) or data.get("definition") != STRATA_RUNTIME_RECEIPT_DEFINITION:
        return None
    return data


def prepare_strata(
    out: str | Path,
    *,
    data_dir: str | Path | None = None,
    terminal: str | None = None,
    expected_sha256: str | None = None,
    feed: str | None = None,
    release_version: str | None = None,
    terminal_version: str | None = None,
    proxy_origin: str | None = None,
    resume: bool = False,
    progress_stream: bool = False,
    timeout_seconds: float = 1800.0,
    client=None,
    emitter: ProgressEmitter | None = None,
    platform_info: tuple[str, str] | None = None,
    disk_usage_fn=shutil.disk_usage,
    sign_runner=None,
    engine: bool = True,
) -> dict:
    """Install the official Strata Terminal into `out/terminal/<version>` and register it."""
    expected_sha256 = validate_sha256(expected_sha256)
    platform_key = _platform_key(platform_info)
    system = _system_name(platform_key)
    if platform_key not in STRATA_TERMINAL_ARCHIVES:
        raise PreparationError(
            "local_engine_platform_unsupported",
            code=2,
            details=failure_details("preflight", "local_engine_platform_unsupported"),
        )
    remote, local_archive, kind = resolve_terminal(terminal, platform_key)
    feed_url = (feed or STRATA_PINNED_FEED).rstrip("/")
    if not isinstance(feed_url, str) or not feed_url.startswith("https://"):
        raise PreparationError("invalid_input")
    pinned = default_strata_terminal(platform_key)
    if remote is not None and pinned is not None and remote.url == pinned[0]:
        if expected_sha256 is not None and expected_sha256 != pinned[1]["sha256"]:
            raise PreparationError(
                "engine_checksum_mismatch",
                details=failure_details("verify", "engine_checksum_mismatch"),
            )
        expected_sha256 = pinned[1]["sha256"]
        if release_version is None:
            release_version = STRATA_PINNED_RELEASE
    elif remote is not None and expected_sha256 is None:
        # A custom remote archive is unpacked and its launcher is executed for the feed check.
        raise PreparationError("invalid_input")
    source_name = remote.filename if remote is not None else local_archive.name
    if terminal_version is None:
        terminal_version = parse_terminal_version(source_name)
    if not terminal_version:
        raise PreparationError("invalid_input")
    if release_version is not None and not re.fullmatch(r"v?\d+(?:\.\d+)+", release_version):
        raise PreparationError("invalid_input")

    try:
        Path(out).absolute().parent.mkdir(parents=True, exist_ok=True)
        if resume:
            candidate = Path(out).absolute()
            parent = candidate.parent.resolve(strict=True)
            if not parent.is_dir():
                raise NotADirectoryError(parent)
            out_path = parent / candidate.name
            if os.path.lexists(out_path) and (linked(out_path) or not out_path.is_dir()):
                raise PreparationError("output_exists")
        else:
            out_path = new_path(out)
    except OSError:
        raise PreparationError(
            "io_error", 4, details=failure_details("preflight", "io_error")
        ) from None
    data_path = (
        Path(data_dir).expanduser().absolute()
        if data_dir is not None
        else out_path.parent / "Strata-data"
    )
    progress = emitter if emitter is not None else ProgressEmitter(enabled=progress_stream)
    archive_bytes = (
        local_archive.stat().st_size if local_archive else pinned[1]["bytes"] if pinned else 0
    )

    progress.update(
        "preflight", 0, None, step=1, step_total=4, detail="checking prerequisites", force=True
    )
    preflight(
        out_path,
        archive_bytes,
        timeout_seconds=timeout_seconds,
        proxy_origin=proxy_origin,
        disk_usage_fn=disk_usage_fn,
    )

    source_id = remote.url if remote is not None else f"local:{local_archive}"
    receipt = None
    reused = False
    if resume and os.path.lexists(out_path):
        receipt = _read_receipt(out_path)
        local_digest = file_sha256(local_archive) if local_archive is not None else None
        if (
            receipt is not None
            and receipt.get("source") == source_id
            and receipt.get("terminal_version") == terminal_version
            and receipt.get("archive_sha256")
            == (expected_sha256 if expected_sha256 is not None else local_digest)
        ):
            terminal_path = terminal_dir(out_path, terminal_version)
            if terminal_path.is_dir() and (terminal_path / "serve" / "server.py").is_file():
                reused = True
    if reused:
        progress.update(
            "downloading_runtime",
            0,
            None,
            step=2,
            step_total=4,
            percent=100.0,
            detail="reusing extracted runtime",
            force=True,
        )
        archive_digest = str(receipt.get("archive_sha256"))
    else:
        progress.update(
            "downloading_runtime",
            0,
            None,
            step=2,
            step_total=4,
            detail="downloading Strata Terminal",
            force=True,
        )
        archive_digest = acquire_terminal(
            out_path,
            remote=remote,
            local_archive=local_archive,
            kind=kind,
            expected_sha256=expected_sha256,
            archive_bytes=archive_bytes,
            terminal_version=terminal_version,
            system=system,
            timeout_seconds=timeout_seconds,
            proxy_origin=proxy_origin,
            client=client,
            emitter=progress,
            feed=feed_url,
            sign_runner=sign_runner,
        )

    # Only a reused Terminal may inherit the release its receipt recorded; a different archive is a new install.
    effective_release = release_version or (str(receipt.get("release_version") or "") if reused and receipt else "")
    terminal_path = terminal_dir(out_path, terminal_version)
    receipt_path = out_path / RUNTIME_RECEIPT_NAME
    write_strata_receipt(
        receipt_path,
        {
            "definition": STRATA_RUNTIME_RECEIPT_DEFINITION,
            "source": source_id,
            "archive_sha256": archive_digest,
            "feed": feed_url,
            "release_version": effective_release,
            "terminal_version": terminal_version,
        },
        overwrite=resume,
    )

    engine_component = None
    if engine:
        progress.update(
            "setup_engine", 0, None, step=3, step_total=4,
            detail="installing Strata engine component", force=True,
        )
        engine_component = install_shape_engine(
            out_path, terminal=terminal_path,
            python_exec=terminal_python(terminal_path, system=system),
            feed=feed_url, timeout_seconds=timeout_seconds, proxy_origin=proxy_origin,
        )

    if os.path.lexists(data_path) and (linked(data_path) or not data_path.is_dir()):
        raise PreparationError("invalid_input")
    data_path.mkdir(parents=True, exist_ok=True)
    progress.update(
        "verifying", 0, None, step=4, step_total=4, detail="verifying Strata Terminal", force=True
    )
    try:
        python_exec = terminal_python(terminal_path, system=system)
        installation = build_installation(
            "strata",
            python_exec,
            working_directory=out_path,
            data_dir=data_path,
        )
    except PreflightError as exc:
        reason = str(exc)
        raise PreparationError(
            reason, code=2, details=failure_details("verifying", reason)
        ) from None

    installation_path = _write_installation_file(
        out_path / INSTALLATION_FILE_NAME, installation, resume=resume
    )
    progress.update(
        "verifying",
        0,
        None,
        step=4,
        step_total=4,
        percent=100.0,
        detail="Strata Terminal verified",
        force=True,
    )
    return {
        "out": str(out_path),
        "data_dir": str(data_path),
        "installation_path": installation_path,
        "installation": installation,
        "version": effective_release or None,
        "terminal_version": terminal_version,
        "engine_only": True,
        "resumed": bool(reused),
        "engine_component": str(engine_component) if engine_component else None,
        "ready_to_run": engine_component is not None,
        "model_requests_sent": 0,
    }


