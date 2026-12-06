"""Safe PolyStrata runtime archive acquisition and extraction (tar.gz / zip)."""

from __future__ import annotations

import os
from pathlib import Path
import shutil
import stat
import tempfile
import zipfile

from inferyard.contracts.validation import strict_json_loads
from inferyard.platforms.platform_io import sync_directory
from inferyard.provisioning.acquire_errors import failure_details
from inferyard.provisioning.engine_source import EngineSource
from inferyard.provisioning.engine_source_download import download_to_stream, run_with_client
from inferyard.provisioning.preparation_io import NewDirectory, PreparationError, linked
from inferyard.provisioning.runtime_archive import (
    LayoutCheck,
    copy_and_sha256,
    extract_safe_tar,
    extract_safe_zip,
    resolve_archive_source,
    strip_single_root,
)
from inferyard.provisioning.transfer_progress import (
    ProgressEmitter,
    download_resumable_part,
    open_output_directory,
)

POLYSTRATA_PINNED_TAG = "v0.2.20-poly.5"
POLYSTRATA_PINNED_COMMIT = "d62dfacbe185dfbb447e79c5fb1091ae189afc64"
DEFAULT_POLYSTRATA_SOURCE_URL = (
    f"https://github.com/simplexai-labs/PolyStrata/archive/{POLYSTRATA_PINNED_COMMIT}.tar.gz"
)
DEFAULT_POLYSTRATA_SOURCE_BYTES = 50443059
DEFAULT_POLYSTRATA_SOURCE_SHA256 = (
    "7618eb62d56daec9b3d4d41155d5e5c1f90f0b3278616e3cc18a38d87c753dbf"
)
SETUP_LOG_NAME = ".inferyard-setup.log"
INSTALLATION_FILE_NAME = "installation.json"
RUNTIME_RECEIPT_NAME = ".inferyard-runtime.json"
CONFIG_DIR_NAME = ".inferyard-config"
_RUNTIME_RECEIPT_DEFINITION = "polystrata-runtime.v1"
_RESERVED_ARCHIVE_NAMES = frozenset(
    n.casefold()
    for n in (SETUP_LOG_NAME, INSTALLATION_FILE_NAME, RUNTIME_RECEIPT_NAME, CONFIG_DIR_NAME)
)
_copy_and_sha256 = copy_and_sha256


def resolve_polystrata_source(source: str | None) -> tuple[EngineSource | None, Path | None, str]:
    return resolve_archive_source(source, DEFAULT_POLYSTRATA_SOURCE_URL, strict_kind=True)


def check_default_polystrata_sha256(
    remote_source: EngineSource | None, expected_sha256: str | None
) -> str | None:
    if remote_source is not None and remote_source.url == DEFAULT_POLYSTRATA_SOURCE_URL:
        if expected_sha256 is not None and expected_sha256 != DEFAULT_POLYSTRATA_SOURCE_SHA256:
            raise PreparationError(
                "engine_checksum_mismatch",
                details=failure_details("verify", "engine_checksum_mismatch"),
            )
        return DEFAULT_POLYSTRATA_SOURCE_SHA256
    return expected_sha256


def _has_archive_layout(entries: set[str] | dict[str, zipfile.ZipInfo]) -> bool:
    return ("setup.py" in entries and "serve/server.py" in entries) or (
        "terminal/setup.py" in entries and "terminal/serve/server.py" in entries
    )


def extract_polystrata_archive(
    archive_path: Path, out: Path, *, kind: str, has_layout: LayoutCheck = _has_archive_layout
) -> NewDirectory:
    strip_fn = lambda names: strip_single_root(names, require_any=("setup.py", "terminal/setup.py"))
    is_reserved = lambda name: name.casefold() in _RESERVED_ARCHIVE_NAMES

    def _validate(entries):
        if not has_layout(entries):
            raise PreparationError("polystrata_runtime_invalid")

    if kind == "tar_gz":
        output, _ = extract_safe_tar(
            archive_path, out, strip_prefix_fn=strip_fn, is_reserved=is_reserved,
            validate_files=_validate,
        )
    else:
        output, _ = extract_safe_zip(
            archive_path, out, strip_prefix_fn=strip_fn, is_reserved=is_reserved,
            validate_entries=_validate,
        )
    return output


def _is_regular_non_symlink(path: Path) -> bool:
    try:
        return not linked(path) and stat.S_ISREG(path.lstat().st_mode)
    except OSError:
        return False


def has_extracted_polystrata_files(out: Path) -> bool:
    if _is_regular_non_symlink(out / "setup.py") and _is_regular_non_symlink(out / "serve" / "server.py"):
        return True
    term = out / "terminal"
    try:
        return (
            not linked(term)
            and stat.S_ISDIR(term.lstat().st_mode)
            and _is_regular_non_symlink(term / "setup.py")
            and _is_regular_non_symlink(term / "serve" / "server.py")
        )
    except OSError:
        return False


def _read_runtime_receipt(out: Path) -> dict | None:
    receipt_path = out / RUNTIME_RECEIPT_NAME
    if not _is_regular_non_symlink(receipt_path):
        return None
    try:
        data = strict_json_loads(receipt_path.read_text(encoding="utf-8"))
    except (OSError, ValueError, UnicodeError):
        return None
    if (
        isinstance(data, dict)
        and data.get("definition") == _RUNTIME_RECEIPT_DEFINITION
        and isinstance(data.get("source"), str)
        and isinstance(data.get("archive_sha256"), str)
    ):
        return data
    return None


def _stream_to_file(
    active_client, url: str, archive_path: Path, *, expected_sha256: str | None,
    emitter: ProgressEmitter, stage: str, step: int, step_total: int, detail: str,
) -> tuple[int, str]:
    with archive_path.open("wb") as stream:
        size, digest = download_to_stream(
            active_client, url, stream, expected_sha256=expected_sha256, emitter=emitter,
            download_stage=stage, verify_stage=stage, step=step, step_total=step_total,
            detail=detail,
        )
        stream.flush()
        os.fsync(stream.fileno())
    return size, digest


def stage_archive_file(
    staging: Path, *, remote_source: EngineSource | None, local_archive: Path | None,
    expected_sha256: str | None, timeout_seconds: float, proxy_origin: str | None, client,
    emitter: ProgressEmitter, stage: str, step: int, step_total: int, download_detail: str,
    local_detail: str | None = None, local_reported_bytes: int | None = None,
) -> tuple[Path, int, str]:
    """Copy a local archive or download a remote archive into `staging`, verifying SHA-256."""
    if local_archive is not None:
        archive_path = staging / local_archive.name
        size, digest = copy_and_sha256(local_archive, archive_path)
        if expected_sha256 is not None and digest != expected_sha256:
            raise PreparationError(
                "engine_checksum_mismatch",
                details=failure_details("verify", "engine_checksum_mismatch"),
            )
        if local_detail is not None:
            reported = size if local_reported_bytes is None else local_reported_bytes
            emitter.update(
                stage, reported, reported, step=step, step_total=step_total,
                percent=100.0, detail=local_detail, force=True,
            )
        return archive_path, size, digest

    assert remote_source is not None
    archive_path = staging / remote_source.filename
    size, digest = run_with_client(
        timeout_seconds,
        client,
        lambda active: _stream_to_file(
            active, remote_source.download_url, archive_path, expected_sha256=expected_sha256,
            emitter=emitter, stage=stage, step=step, step_total=step_total, detail=download_detail,
        ),
        proxy_origin=proxy_origin,
    )
    return archive_path, size, digest


def _extract_and_publish(
    archive_path: Path, out: Path, *, kind: str, source_id: str,
    archive_sha256: str, staging_dir: Path,
) -> None:
    if os.path.lexists(out):
        raise PreparationError("output_exists")
    output = extract_polystrata_archive(archive_path, staging_dir / "extracted", kind=kind)
    output.json(
        RUNTIME_RECEIPT_NAME,
        {"definition": _RUNTIME_RECEIPT_DEFINITION, "source": source_id, "archive_sha256": archive_sha256},
    )
    sync_directory(output.path)
    try:
        os.rename(output.path, out)
    except OSError:
        raise PreparationError("output_exists") from None
    sync_directory(out.parent)


def _try_reuse_runtime(
    out: Path, *, source_id: str, expected_digest: str | None,
    require_receipt: bool, emitter: ProgressEmitter,
) -> bool:
    if not os.path.lexists(out):
        return False
    if linked(out) or not out.is_dir():
        raise PreparationError("output_exists")
    receipt = _read_runtime_receipt(out)
    if receipt is None:
        if require_receipt:
            raise PreparationError("output_exists")
        return False
    if not has_extracted_polystrata_files(out):
        raise PreparationError("output_exists")
    if expected_digest is not None and receipt["archive_sha256"] != expected_digest:
        raise PreparationError(
            "engine_checksum_mismatch",
            details=failure_details("verify", "engine_checksum_mismatch"),
        )
    if receipt["source"] != source_id:
        raise PreparationError("output_exists")
    emitter.update(
        "downloading_runtime", 0, None, step=2, step_total=4,
        percent=100.0, detail="reusing extracted runtime", force=True,
    )
    return True


def acquire_runtime_tree(
    out: Path, *, remote_source: EngineSource | None, local_archive: Path | None,
    kind: str, expected_sha256: str | None, resume: bool, timeout_seconds: float,
    proxy_origin: str | None, client, emitter: ProgressEmitter,
) -> bool:
    """Ensure PolyStrata source files exist in `out`; return True if reused on resume."""
    source_id = remote_source.url if remote_source is not None else f"local:{local_archive}"
    if local_archive is not None:
        staging = Path(tempfile.mkdtemp(prefix=".polystrata-prepare-", dir=out.parent))
        try:
            staged_archive, local_size, local_digest = stage_archive_file(
                staging, remote_source=None, local_archive=local_archive,
                expected_sha256=expected_sha256, timeout_seconds=timeout_seconds,
                proxy_origin=proxy_origin, client=client, emitter=emitter,
                stage="downloading_runtime", step=2, step_total=4, download_detail="",
            )
            if resume and _try_reuse_runtime(
                out, source_id=source_id, expected_digest=local_digest,
                require_receipt=True, emitter=emitter,
            ):
                return True
            emitter.update(
                "downloading_runtime", local_size, local_size, step=2, step_total=4,
                percent=100.0, detail="extracting local archive", force=True,
            )
            _extract_and_publish(
                staged_archive, out, kind=kind, source_id=source_id,
                archive_sha256=local_digest, staging_dir=staging,
            )
            return False
        finally:
            shutil.rmtree(staging, ignore_errors=True)

    if resume and _try_reuse_runtime(
        out, source_id=source_id, expected_digest=expected_sha256,
        require_receipt=False, emitter=emitter,
    ):
        return True

    assert remote_source is not None

    def _download_and_extract(active_client):
        staging = Path(tempfile.mkdtemp(prefix=".polystrata-prepare-", dir=out.parent))
        try:
            archive_path = staging / remote_source.filename
            if resume:
                part_name = remote_source.filename + ".part"
                output = open_output_directory(
                    out, resume=True, allowed_parts={part_name},
                    final_names={
                        "setup.py", "polystrata.py", INSTALLATION_FILE_NAME, RUNTIME_RECEIPT_NAME,
                    },
                )
                try:
                    _, archive_digest = download_resumable_part(
                        active_client, remote_source.download_url, output, part_name,
                        incomplete_reason="engine_acquire_incomplete", resume=True,
                        expected_sha256=expected_sha256, emitter=emitter,
                        download_stage="downloading_runtime", verify_stage="downloading_runtime",
                        step=2, step_total=4, detail="downloading PolyStrata runtime",
                    )
                except PreparationError as exc:
                    if exc.reason == "engine_checksum_mismatch":
                        try:
                            os.rmdir(output.path)
                        except OSError:
                            pass
                    raise
                os.rename(output.path / part_name, archive_path)
                os.rmdir(output.path)
            else:
                _, archive_digest = _stream_to_file(
                    active_client, remote_source.download_url, archive_path,
                    expected_sha256=expected_sha256, emitter=emitter,
                    stage="downloading_runtime", step=2, step_total=4,
                    detail="downloading PolyStrata runtime",
                )
            size = archive_path.stat().st_size
            emitter.update(
                "downloading_runtime", size, size, step=2, step_total=4,
                percent=100.0, detail="extracting PolyStrata runtime", force=True,
            )
            _extract_and_publish(
                archive_path, out, kind=kind, source_id=source_id,
                archive_sha256=archive_digest, staging_dir=staging,
            )
        finally:
            shutil.rmtree(staging, ignore_errors=True)

    emitter.update(
        "downloading_runtime", 0, None, step=2, step_total=4,
        detail="downloading PolyStrata runtime", force=True,
    )
    run_with_client(timeout_seconds, client, _download_and_extract, proxy_origin=proxy_origin)
    return False
