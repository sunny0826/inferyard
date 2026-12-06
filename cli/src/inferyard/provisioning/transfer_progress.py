"""Resumable transfer helpers and NDJSON stderr progress emission."""

from __future__ import annotations

from collections.abc import Iterable
from contextlib import contextmanager
import hashlib
import json
import math
import os
from pathlib import Path
import stat
import sys
import time
from typing import TextIO

from inferyard.platforms.output_tree import anchored
from inferyard.platforms.platform_io import open_nofollow, sync_directory
from inferyard.provisioning.acquire_errors import failure_details
from inferyard.provisioning.parallel_range import execute_transfer, parse_content_length
from inferyard.provisioning.preparation_io import NewDirectory, PreparationError, json_bytes, linked


def publish_file(directory: Path, temporary: str, final: str, *, sync: bool = True) -> None:
    os.rename(directory / temporary, directory / final)
    if sync:
        sync_directory(directory)


def cleanup_parts(directory: Path, names: Iterable[str]) -> None:
    for part in names:
        try:
            (directory / part).unlink()
        except OSError:
            pass


def _open_regular_nofollow_fd(directory: Path, handle, name: str, flags: int) -> int:
    fd = (
        open_nofollow(directory / name, flags)
        if os.name == "nt"
        else os.open(name, flags | os.O_NOFOLLOW, 0o600, dir_fd=handle)
    )
    try:
        if not stat.S_ISREG(os.fstat(fd).st_mode):
            raise PreparationError("output_exists")
    except BaseException:
        os.close(fd)
        raise
    return fd


class ProgressEmitter:
    """Emit throttled NDJSON transfer.progress events to stderr without URLs or secrets."""

    def __init__(
        self, enabled: bool = False, stream: TextIO | None = None, min_interval_seconds: float = 0.25
    ) -> None:
        self.enabled = bool(enabled)
        self._stream = stream
        self.min_interval_seconds = max(0.0, float(min_interval_seconds))
        self._last_stage: str | None = None
        self._last_step: int | None = None
        self._last_emit_at: float | None = None
        self._window: list[tuple[float, int]] = []

    def _compute_rate(self, stage: str, downloaded: int, now: float, transition: bool) -> float | None:
        if stage not in ("downloading", "downloading_runtime", "downloading_model"):
            self._window.clear()
            return None
        if transition or not self._window or downloaded < self._window[-1][1]:
            self._window = [(now, downloaded)]
            return None
        self._window.append((now, downloaded))
        cutoff = now - 5.0
        while len(self._window) > 2 and self._window[1][0] <= cutoff:
            self._window.pop(0)
        if len(self._window) > 16:
            self._window = [self._window[0], *self._window[-15:]]
        base_t, base_bytes = self._window[0]
        dt = now - base_t
        if dt <= 0 or downloaded <= base_bytes:
            return None
        rate = (downloaded - base_bytes) / dt
        return round(rate, 2) if math.isfinite(rate) and rate >= 0 else None

    def update(
        self, stage: str, downloaded_bytes: int, total_bytes: int | None = None, *,
        force: bool = False, step: int | None = None, step_total: int | None = None,
        percent: float | None = None, detail: str | None = None,
    ) -> None:
        """Emit a progress line on stage transition, interval elapsed, or forced final update."""
        if not self.enabled:
            return
        now = time.monotonic()
        stage_changed = stage != self._last_stage
        step_changed = step is not None and step != self._last_step
        if not force and not (stage_changed or step_changed) and self._last_emit_at is not None:
            if (now - self._last_emit_at) < self.min_interval_seconds:
                return
        downloaded = max(0, int(downloaded_bytes))
        payload: dict[str, object] = {
            "event": "transfer.progress",
            "stage": stage,
            "downloaded_bytes": downloaded,
            "total_bytes": int(total_bytes) if total_bytes is not None and total_bytes > 0 else None,
            "bytes_per_second": self._compute_rate(stage, downloaded, now, stage_changed),
        }
        if step is not None:
            payload["step"] = max(0, int(step))
        if step_total is not None and int(step_total) > 0:
            payload["step_total"] = int(step_total)
        if percent is not None and math.isfinite(float(percent)):
            payload["percent"] = round(max(0.0, min(100.0, float(percent))), 2)
        if detail is not None and (clean := " ".join(str(detail).replace("\r", " ").replace("\n", " ").split())):
            payload["detail"] = clean[:200]
        target = self._stream if self._stream is not None else sys.stderr
        target.write(json.dumps(payload, separators=(",", ":"), allow_nan=False) + "\n")
        target.flush()
        self._last_stage = stage
        if step is not None:
            self._last_step = max(0, int(step))
        self._last_emit_at = now


class ResumeDirectory:
    """Safely anchored existing partial output directory for --resume transfers."""

    def __init__(self, path: Path, identity: tuple[int, int]) -> None:
        self.path, self.identity = path, identity

    def check(self) -> None:
        with NewDirectory.errors(), anchored(self.path, self.identity):
            pass

    def part_size(self, name: str) -> int:
        target = self.path / name
        if not os.path.lexists(target):
            return 0
        if linked(target) or not stat.S_ISREG(target.lstat().st_mode):
            raise PreparationError("output_exists")
        return target.lstat().st_size

    @contextmanager
    def open_part(self, name: str, *, append: bool):
        with NewDirectory.errors(), anchored(self.path, self.identity) as (tree, handle):
            target = self.path / name
            if os.path.lexists(target):
                if linked(target):
                    raise PreparationError("output_exists")
                fd, mode = _open_regular_nofollow_fd(self.path, handle, name, os.O_RDWR), "r+b"
            else:
                fd, mode = tree.file(handle, name), "wb"
            with os.fdopen(fd, mode) as stream:
                if mode == "r+b":
                    if append:
                        stream.seek(0, os.SEEK_END)
                    else:
                        stream.seek(0)
                        stream.truncate(0)
                yield stream
                stream.flush()
                os.fsync(stream.fileno())

    @contextmanager
    def read_part(self, name: str):
        with NewDirectory.errors(), anchored(self.path, self.identity) as (_tree, handle):
            with os.fdopen(_open_regular_nofollow_fd(self.path, handle, name, os.O_RDONLY), "rb") as stream:
                yield stream

    def json(self, relative: str, value) -> Path:
        target = self.path / relative
        if os.path.lexists(target):
            if linked(target) or not stat.S_ISREG(target.lstat().st_mode):
                raise PreparationError("output_exists")
            target.unlink()
        with NewDirectory.errors(), anchored(self.path, self.identity) as (tree, handle):
            with os.fdopen(tree.file(handle, relative), "wb") as stream:
                stream.write(json_bytes(value))
                stream.flush()
                os.fsync(stream.fileno())
        return target


def open_output_directory(
    out: Path, *, resume: bool, allowed_parts: set[str], final_names: set[str]
) -> NewDirectory | ResumeDirectory:
    """Create a fresh NewDirectory, or validate and anchor an existing partial directory."""
    if not resume or not os.path.lexists(out):
        return NewDirectory(out)
    if linked(out):
        raise PreparationError("output_exists")
    parent = out.parent.resolve(strict=True)
    if not parent.is_dir():
        raise NotADirectoryError(parent)
    resolved = parent / out.name
    with NewDirectory.errors(), anchored(resolved, create=False) as (tree, handle):
        identity = tree.identity(handle)
    with os.scandir(resolved) as entries:
        for entry in entries:
            entry_path = resolved / entry.name
            if (
                entry.name in final_names
                or entry.name not in allowed_parts
                or linked(entry_path)
                or not stat.S_ISREG(entry_path.lstat().st_mode)
            ):
                raise PreparationError("output_exists")
    return ResumeDirectory(resolved, identity)


@contextmanager
def _read_new_directory_part(output: NewDirectory, part_name: str):
    with output.parent(Path()) as (_tree, handle):
        with os.fdopen(_open_regular_nofollow_fd(output.path, handle, part_name, os.O_RDONLY), "rb") as stream:
            yield stream


def hash_part_file(output: NewDirectory | ResumeDirectory, part_name: str) -> tuple[int, str]:
    """Compute size and SHA-256 over a complete .part file from byte 0."""
    digest, size = hashlib.sha256(), 0
    ctx = output.read_part(part_name) if isinstance(output, ResumeDirectory) else _read_new_directory_part(output, part_name)
    with ctx as stream:
        while chunk := stream.read(1024 * 1024):
            digest.update(chunk)
            size += len(chunk)
    return size, digest.hexdigest()


@contextmanager
def _open_part_stream(output: NewDirectory | ResumeDirectory, part_name: str, *, append: bool):
    with (output.open_part(part_name, append=append) if isinstance(output, ResumeDirectory) else output.stream(part_name)) as stream:
        yield stream


def _emit_verify(
    emitter: ProgressEmitter | None, stage: str, final_bytes: int, *,
    combined_total: int | None, fallback_total: int | None, use_file_total: bool,
    step: int | None, step_total: int | None, detail: str | None,
) -> None:
    if emitter is not None:
        total = combined_total if combined_total is not None else (fallback_total if use_file_total else None)
        emitter.update(stage, final_bytes, total, step=step, step_total=step_total, detail=detail)


def download_resumable_part(
    client, url: str, output: NewDirectory | ResumeDirectory, part_name: str, *,
    incomplete_reason: str, headers: dict[str, str] | None = None, resume: bool = False,
    expected_size: int | None = None, expected_sha256: str | None = None,
    require_nonempty: bool = False, checksum_mismatch_reason: str = "engine_checksum_mismatch",
    emitter: ProgressEmitter | None = None, base_offset: int = 0,
    combined_total: int | None = None, use_file_total: bool = True,
    download_stage: str = "downloading", verify_stage: str = "verifying",
    step: int | None = None, step_total: int | None = None, detail: str | None = None,
) -> tuple[int, str]:
    """Stream one file into part_name with optional HTTP Range resume and full SHA-256."""
    offset = output.part_size(part_name) if (resume and isinstance(output, ResumeDirectory)) else 0
    if resume and offset > 0 and expected_size is not None and offset > expected_size:
        cleanup_parts(output.path, (part_name,))
        offset = 0
    if resume and offset > 0 and (
        (expected_sha256 is not None and (expected_size is None or offset == expected_size))
        or (expected_sha256 is None and expected_size is not None and offset == expected_size)
    ):
        existing_size, existing_digest = hash_part_file(output, part_name)
        if expected_sha256 is None or existing_digest == expected_sha256:
            _emit_verify(
                emitter, verify_stage, base_offset + existing_size,
                combined_total=combined_total, fallback_total=existing_size,
                use_file_total=use_file_total, step=step, step_total=step_total, detail=detail,
            )
            return existing_size, existing_digest
        if expected_size is not None and offset == expected_size:
            cleanup_parts(output.path, (part_name,))
            offset = 0

    downloaded, file_total, _ = execute_transfer(
        client, url, lambda append, _off: _open_part_stream(output, part_name, append=append),
        incomplete_reason=incomplete_reason, headers=dict(headers or {"Accept-Encoding": "identity"}),
        offset=offset, resume=resume, compute_sha256=False,
        on_invalid_range=lambda: cleanup_parts(output.path, (part_name,)),
        emitter=emitter, base_offset=base_offset, combined_total=combined_total,
        use_file_total=use_file_total, download_stage=download_stage,
        step=step, step_total=step_total, detail=detail,
    )

    final_bytes = base_offset + downloaded
    _emit_verify(
        emitter, verify_stage, final_bytes, combined_total=combined_total,
        fallback_total=file_total or final_bytes, use_file_total=use_file_total,
        step=step, step_total=step_total, detail=detail,
    )

    size, actual = hash_part_file(output, part_name)
    if (expected_size is not None and size != expected_size) or (require_nonempty and size == 0):
        cleanup_parts(output.path, (part_name,))
        raise PreparationError(incomplete_reason, details=failure_details("download_body", "transfer_error"))
    if expected_sha256 is not None and actual != expected_sha256:
        cleanup_parts(output.path, (part_name,))
        raise PreparationError(checksum_mismatch_reason, details=failure_details("verify", checksum_mismatch_reason))
    sync_directory(output.path)
    return size, actual


__all__ = [
    "ProgressEmitter",
    "ResumeDirectory",
    "cleanup_parts",
    "download_resumable_part",
    "hash_part_file",
    "open_output_directory",
    "parse_content_length",
    "publish_file",
]
