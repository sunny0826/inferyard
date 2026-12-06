"""Managed Strata Terminal install: pinned archives, download, verify, unpack, and register."""

from __future__ import annotations

import os
import platform
import re
import shutil
from pathlib import Path

from inferyard.contracts.validation import strict_json_loads
from inferyard.errors import PreflightError
from inferyard.platforms.local_engines.detect import build_installation
from inferyard.provisioning.engine_source import validate_sha256
from inferyard.provisioning.polystrata_archive import INSTALLATION_FILE_NAME, RUNTIME_RECEIPT_NAME
from inferyard.provisioning.polystrata_preflight_checks import GIB
from inferyard.provisioning.preparation_io import (
    PreparationError, failure_details, linked, resolve_output_path, write_installation_file,
)
from inferyard.provisioning.transfer_progress import ProgressEmitter

STRATA_PINNED_RELEASE = "v0.2.26"
STRATA_PINNED_FEED = f"https://github.com/Niko1221/Strata/releases/download/{STRATA_PINNED_RELEASE}"
STRATA_RUNTIME_RECEIPT_DEFINITION = "strata-runtime.v1"
MIN_DISK_HEADROOM = 2 * GIB
STRATA_TERMINAL_ARCHIVES: dict[str, dict] = {
    "darwin/arm64": {"filename": "strata-control-0.1.74-macos-arm64.tar.gz", "sha256": "2af3bf02d75b07cbc6f9ec0cea8fac41ffafb486ee0f50b91d7567affb8b1bc9", "bytes": 43619808},
    "linux/amd64": {"filename": "strata-control-0.1.74.1-linux-x86_64.tar.gz", "sha256": "62de4006570bc270df2aae22432e78506812d99f9cfd2062d8d7d6798b12f7bd", "bytes": 96458643},
    "windows/amd64": {"filename": "strata-control-0.1.74.1-windows-x86_64.zip", "sha256": "ffc4848e65bacccc64487c9a1e0db330e5406edf2dfc8371828b916585f8cc68", "bytes": 63424306},
}

__all__ = [
    "MIN_DISK_HEADROOM", "STRATA_PINNED_FEED", "STRATA_PINNED_RELEASE",
    "STRATA_RUNTIME_RECEIPT_DEFINITION", "STRATA_TERMINAL_ARCHIVES",
    "default_strata_terminal", "parse_terminal_version", "prepare_strata",
]


def default_strata_terminal(platform_key: str) -> tuple[str, dict] | None:
    spec = STRATA_TERMINAL_ARCHIVES.get(platform_key)
    return (f"{STRATA_PINNED_FEED}/{spec['filename']}", dict(spec)) if spec is not None else None


def parse_terminal_version(filename: str) -> str | None:
    match = re.match(r"^strata-control-(\d+(?:\.\d+)+)-[a-z0-9_-]+\.(?:tar\.gz|zip)$", filename.lower())
    return match.group(1) if match else None


def _platform_key(platform_info: tuple[str, str] | None) -> str:
    system, machine = platform_info if platform_info is not None else (platform.system(), platform.machine())
    arch = {"x86_64": "amd64", "aarch64": "arm64"}.get(machine.lower(), machine.lower())
    return f"{system.lower()}/{arch}"


def _system_name(platform_key: str) -> str:
    return {"darwin": "Darwin", "linux": "Linux", "windows": "Windows"}.get(platform_key.split("/", 1)[0], "")


def _read_receipt(out_path: Path) -> dict | None:
    path = out_path / RUNTIME_RECEIPT_NAME
    try:
        if not path.is_file() or linked(path):
            return None
        data = strict_json_loads(path.read_text(encoding="utf-8"))
    except OSError, ValueError, UnicodeError:
        return None
    return data if isinstance(data, dict) and data.get("definition") == STRATA_RUNTIME_RECEIPT_DEFINITION else None


def prepare_strata(
    out: str | Path, *, data_dir: str | Path | None = None, terminal: str | None = None,
    expected_sha256: str | None = None, feed: str | None = None, release_version: str | None = None,
    terminal_version: str | None = None, proxy_origin: str | None = None, resume: bool = False,
    progress_stream: bool = False, timeout_seconds: float = 1800.0, client=None,
    emitter: ProgressEmitter | None = None, platform_info: tuple[str, str] | None = None,
    disk_usage_fn=shutil.disk_usage, sign_runner=None, engine: bool = True,
) -> dict:
    """Install the official Strata Terminal into `out/terminal/<version>` and register it."""
    from inferyard.provisioning.strata_terminal_archive import (
        acquire_terminal, file_sha256, install_shape_engine, preflight,
        resolve_terminal, terminal_dir, terminal_python, write_strata_receipt,
    )

    expected_sha256 = validate_sha256(expected_sha256)
    platform_key = _platform_key(platform_info)
    system = _system_name(platform_key)
    if platform_key not in STRATA_TERMINAL_ARCHIVES:
        raise PreparationError("local_engine_platform_unsupported", code=2, details=failure_details("preflight", "local_engine_platform_unsupported"))
    remote, local_archive, kind = resolve_terminal(terminal, platform_key)
    feed_url = (feed or STRATA_PINNED_FEED).rstrip("/")
    if not isinstance(feed_url, str) or not feed_url.startswith("https://"):
        raise PreparationError("invalid_input")
    pinned = default_strata_terminal(platform_key)
    if remote is not None and pinned is not None and remote.url == pinned[0]:
        if expected_sha256 is not None and expected_sha256 != pinned[1]["sha256"]:
            raise PreparationError("engine_checksum_mismatch", details=failure_details("verify", "engine_checksum_mismatch"))
        expected_sha256, release_version = pinned[1]["sha256"], release_version or STRATA_PINNED_RELEASE
    elif remote is not None and expected_sha256 is None:
        raise PreparationError("invalid_input")
    source_name = remote.filename if remote is not None else local_archive.name
    terminal_version = terminal_version or parse_terminal_version(source_name)
    if not terminal_version or (release_version is not None and not re.fullmatch(r"v?\d+(?:\.\d+)+", release_version)):
        raise PreparationError("invalid_input")

    out_path = resolve_output_path(out, resume=resume, stage="preflight", mkdir_parent=True, require_dir_on_resume=True, classify_cause=False)
    data_path = Path(data_dir).expanduser().absolute() if data_dir is not None else out_path.parent / "Strata-data"
    progress = emitter if emitter is not None else ProgressEmitter(enabled=progress_stream)
    archive_bytes = local_archive.stat().st_size if local_archive else (pinned[1]["bytes"] if pinned else 0)

    progress.update("preflight", 0, None, step=1, step_total=4, detail="checking prerequisites", force=True)
    preflight(out_path, archive_bytes, timeout_seconds=timeout_seconds, proxy_origin=proxy_origin, disk_usage_fn=disk_usage_fn)

    source_id = remote.url if remote is not None else f"local:{local_archive}"
    receipt = _read_receipt(out_path) if (resume and os.path.lexists(out_path)) else None
    local_digest = file_sha256(local_archive) if (receipt and local_archive is not None) else None
    terminal_path = terminal_dir(out_path, terminal_version)
    reused = bool(
        receipt is not None and receipt.get("source") == source_id
        and receipt.get("terminal_version") == terminal_version
        and receipt.get("archive_sha256") == (expected_sha256 if expected_sha256 is not None else local_digest)
        and terminal_path.is_dir() and (terminal_path / "serve" / "server.py").is_file()
    )
    if reused:
        progress.update("downloading_runtime", 0, None, step=2, step_total=4, percent=100.0, detail="reusing extracted runtime", force=True)
        archive_digest = str(receipt["archive_sha256"])
    else:
        progress.update("downloading_runtime", 0, None, step=2, step_total=4, detail="downloading Strata Terminal", force=True)
        archive_digest = acquire_terminal(
            out_path, remote=remote, local_archive=local_archive, kind=kind,
            expected_sha256=expected_sha256, archive_bytes=archive_bytes,
            terminal_version=terminal_version, system=system, timeout_seconds=timeout_seconds,
            proxy_origin=proxy_origin, client=client, emitter=progress, feed=feed_url, sign_runner=sign_runner,
        )

    effective_release = release_version or (str(receipt.get("release_version") or "") if reused and receipt else "")
    write_strata_receipt(
        out_path / RUNTIME_RECEIPT_NAME,
        {
            "definition": STRATA_RUNTIME_RECEIPT_DEFINITION, "source": source_id,
            "archive_sha256": archive_digest, "feed": feed_url,
            "release_version": effective_release, "terminal_version": terminal_version,
        },
        overwrite=resume,
    )

    engine_component = None
    if engine:
        progress.update("setup_engine", 0, None, step=3, step_total=4, detail="installing Strata engine component", force=True)
        engine_component = install_shape_engine(
            out_path, terminal=terminal_path, python_exec=terminal_python(terminal_path, system=system),
            feed=feed_url, timeout_seconds=timeout_seconds, proxy_origin=proxy_origin,
        )

    if os.path.lexists(data_path) and (linked(data_path) or not data_path.is_dir()):
        raise PreparationError("invalid_input")
    data_path.mkdir(parents=True, exist_ok=True)
    progress.update("verifying", 0, None, step=4, step_total=4, detail="verifying Strata Terminal", force=True)
    try:
        installation = build_installation("strata", terminal_python(terminal_path, system=system), working_directory=out_path, data_dir=data_path)
    except PreflightError as exc:
        raise PreparationError(str(exc), code=2, details=failure_details("verifying", str(exc))) from None

    installation_path = write_installation_file(out_path / INSTALLATION_FILE_NAME, installation, resume=resume)
    progress.update("verifying", 0, None, step=4, step_total=4, percent=100.0, detail="Strata Terminal verified", force=True)
    return {
        "out": str(out_path), "data_dir": str(data_path), "installation_path": installation_path,
        "installation": installation, "version": effective_release or None,
        "terminal_version": terminal_version, "engine_only": True, "resumed": reused,
        "engine_component": str(engine_component) if engine_component else None,
        "ready_to_run": engine_component is not None, "model_requests_sent": 0,
    }
