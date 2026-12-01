"""HTTP transfer entry point with automatic Range probing and single-stream fallback."""

from __future__ import annotations

from collections.abc import Callable, Iterable
from contextlib import AbstractContextManager, contextmanager
import hashlib
import itertools
import time
from typing import BinaryIO

import httpx

from inferyard.provisioning.acquire_errors import classify_http_status, failure_details
from inferyard.provisioning.preparation_io import PreparationError
from inferyard.provisioning.range_window import (
    MAX_CHUNK_RETRIES,
    ProgressContext,
    ensure_identity_encoding,
    header_value,
    iter_response_raw,
    parse_bounded_content_range,
    parse_content_length,
    parse_exact_content_length,
    parse_unsatisfied_range_total,
    run_parallel_window,
)

DEFAULT_CHUNK_BYTES = 4 * 1024 * 1024
DEFAULT_CONCURRENCY = 6

__all__ = [
    "DEFAULT_CHUNK_BYTES",
    "DEFAULT_CONCURRENCY",
    "can_parallelize",
    "execute_transfer",
    "header_value",
    "parse_bounded_content_range",
    "parse_content_length",
    "parse_unsatisfied_range_total",
]


def can_parallelize(client, *, chunk_bytes: int, concurrency: int) -> bool:
    """Enable multi-connection Range probing only for real httpx.Client instances."""
    return isinstance(client, httpx.Client) and chunk_bytes > 0 and concurrency > 1


def _stream_single_body(
    chunks: Iterable[bytes],
    stream: BinaryIO,
    *,
    digest,
    committed_ref: list[int],
    expected_len: int | None,
    incomplete_reason: str,
    progress: ProgressContext,
) -> int:
    progress.emit(committed_ref[0])
    written = 0
    for chunk in chunks:
        if not chunk:
            continue
        written += len(chunk)
        if expected_len is not None and written > expected_len:
            raise PreparationError(
                incomplete_reason,
                details=failure_details("download_body", "transfer_error"),
            )
        stream.write(chunk)
        if digest is not None:
            digest.update(chunk)
        committed_ref[0] += len(chunk)
        progress.emit(committed_ref[0])
    if expected_len is not None and written != expected_len:
        raise httpx.RemoteProtocolError("incomplete range response")
    return committed_ref[0]


@contextmanager
def _guarded_progress_writer(
    open_writer: Callable[[bool, int], AbstractContextManager[BinaryIO]],
    *,
    resuming_append: bool,
    initial_offset: int,
    progress: ProgressContext,
):
    committed_ref = [initial_offset]
    with open_writer(resuming_append, initial_offset) as stream:
        try:
            yield stream, committed_ref
        except Exception:
            if committed_ref[0] > initial_offset:
                progress.emit(committed_ref[0], force=True)
            raise
    progress.emit(committed_ref[0], force=True)


@contextmanager
def _open_stream_with_retry(client: httpx.Client, url: str, headers: dict[str, str]):
    attempt = 0
    while True:
        try:
            cm = client.stream("GET", url, headers=headers)
            opened = cm.__enter__()
        except httpx.HTTPError:
            if attempt < MAX_CHUNK_RETRIES:
                attempt += 1
                time.sleep(min(0.25 * (2 ** (attempt - 1)), 1.0))
                continue
            raise
        try:
            if opened.status_code in (408, 429, 500, 502, 503, 504) and attempt < MAX_CHUNK_RETRIES:
                cm.__exit__(None, None, None)
                attempt += 1
                time.sleep(min(0.25 * (2 ** (attempt - 1)), 1.0))
                continue
            yield opened
            cm.__exit__(None, None, None)
            return
        except BaseException as exc:
            cm.__exit__(type(exc), exc, exc.__traceback__)
            raise


def _prepare_body_chunks(
    opened,
    *,
    require_nonempty_before_open: bool,
    incomplete_reason: str,
) -> Iterable[bytes]:
    raw_chunks = iter_response_raw(opened)
    if not require_nonempty_before_open:
        return raw_chunks
    first_chunk = next((chunk for chunk in raw_chunks if chunk), None)
    if first_chunk is None:
        raise PreparationError(
            incomplete_reason,
            details=failure_details("download_body", "transfer_error"),
        )
    return itertools.chain((first_chunk,), raw_chunks)


def execute_transfer(
    client,
    url: str,
    open_writer: Callable[[bool, int], AbstractContextManager[BinaryIO]],
    *,
    incomplete_reason: str,
    headers: dict[str, str] | None = None,
    offset: int = 0,
    resume: bool = False,
    compute_sha256: bool = False,
    on_invalid_range: Callable[[], None] | None = None,
    emitter=None,
    base_offset: int = 0,
    combined_total: int | None = None,
    use_file_total: bool = True,
    download_stage: str = "downloading",
    step: int | None = None,
    step_total: int | None = None,
    detail: str | None = None,
    chunk_bytes: int | None = None,
    concurrency: int | None = None,
) -> tuple[int, int | None, str | None]:
    """Transfer URL into open_writer, using sliding-window Range concurrency when supported."""
    effective_chunk = DEFAULT_CHUNK_BYTES if chunk_bytes is None else chunk_bytes
    effective_conc = DEFAULT_CONCURRENCY if concurrency is None else concurrency
    base_headers = dict(headers or {"Accept-Encoding": "identity"})

    def resolve_total(file_total: int | None) -> int | None:
        return combined_total if combined_total is not None else (file_total if use_file_total else None)

    def make_progress(reported_total: int | None) -> ProgressContext:
        return ProgressContext(
            emitter=emitter,
            base_offset=base_offset,
            reported_total=reported_total,
            stage=download_stage,
            step=step,
            step_total=step_total,
            detail=detail,
        )

    fallback_disable_range = False
    if can_parallelize(client, chunk_bytes=effective_chunk, concurrency=effective_conc):
        probe_end = offset + effective_chunk - 1
        probe_headers = {**base_headers, "Range": f"bytes={offset}-{probe_end}"}
        fallback_single = False
        with _open_stream_with_retry(client, url, probe_headers) as opened:
            status = opened.status_code
            if status == 206:
                ensure_identity_encoding(opened.headers, incomplete_reason)
                ok, resp_end, range_total = parse_bounded_content_range(
                    opened.headers, offset, probe_end
                )
                if not ok:
                    if on_invalid_range is not None and resume and offset > 0:
                        on_invalid_range()
                    raise PreparationError(
                        incomplete_reason,
                        details=failure_details("download_open", "transfer_error"),
                    )
                if range_total is None:
                    fallback_single = True
                else:
                    resuming_append = bool(resume and offset > 0)
                    reported_total = resolve_total(range_total)
                    progress = make_progress(reported_total)
                    digest = hashlib.sha256() if (compute_sha256 and offset == 0) else None
                    with _guarded_progress_writer(
                        open_writer,
                        resuming_append=resuming_append,
                        initial_offset=offset,
                        progress=progress,
                    ) as (stream, committed_ref):
                        downloaded = run_parallel_window(
                            client,
                            opened,
                            stream,
                            digest=digest,
                            committed_ref=committed_ref,
                            url=url,
                            base_headers=base_headers,
                            offset=offset,
                            first_end=resp_end,
                            total_bytes=range_total,
                            chunk_bytes=effective_chunk,
                            concurrency=effective_conc,
                            incomplete_reason=incomplete_reason,
                            progress=progress,
                        )
                    return downloaded, range_total, (digest.hexdigest() if digest else None)
            elif resume and offset > 0 and status == 416:
                if parse_unsatisfied_range_total(opened.headers) == offset:
                    return offset, offset, None
                if on_invalid_range is not None:
                    on_invalid_range()
                raise PreparationError(
                    incomplete_reason,
                    details=failure_details("download_open", "transfer_error"),
                )
            elif status == 200:
                ensure_identity_encoding(opened.headers, incomplete_reason)
                exact_len = parse_exact_content_length(opened.headers)
                if resume and offset > 0 and exact_len is not None and exact_len < offset:
                    raise PreparationError(
                        incomplete_reason,
                        details=failure_details("download_open", "transfer_error"),
                    )
                file_total = parse_content_length(opened.headers)
                body_chunks = _prepare_body_chunks(
                    opened,
                    require_nonempty_before_open=(resume and offset > 0),
                    incomplete_reason=incomplete_reason,
                )
                progress = make_progress(resolve_total(file_total))
                digest = hashlib.sha256() if compute_sha256 else None
                with _guarded_progress_writer(
                    open_writer,
                    resuming_append=False,
                    initial_offset=0,
                    progress=progress,
                ) as (stream, committed_ref):
                    downloaded = _stream_single_body(
                        body_chunks,
                        stream,
                        digest=digest,
                        committed_ref=committed_ref,
                        expected_len=exact_len,
                        incomplete_reason=incomplete_reason,
                        progress=progress,
                    )
                if resume and offset > 0 and downloaded < offset:
                    raise PreparationError(
                        incomplete_reason,
                        details=failure_details("download_body", "transfer_error"),
                    )
                return downloaded, file_total, (digest.hexdigest() if digest else None)
            elif status in (400, 501) or (offset == 0 and status == 416):
                fallback_single = True
                fallback_disable_range = True
            else:
                raise PreparationError(
                    incomplete_reason,
                    details=failure_details("download_open", classify_http_status(status)),
                )
        if not fallback_single:
            raise AssertionError("unreachable")

    req_headers = dict(base_headers)
    if resume and offset > 0 and not fallback_disable_range:
        req_headers["Range"] = f"bytes={offset}-"
    with client.stream("GET", url, headers=req_headers) as opened:
        status = opened.status_code
        if resume and offset > 0 and status == 206:
            ensure_identity_encoding(opened.headers, incomplete_reason)
            ok, _, range_total = parse_bounded_content_range(opened.headers, offset)
            if not ok:
                if on_invalid_range is not None:
                    on_invalid_range()
                raise PreparationError(
                    incomplete_reason,
                    details=failure_details("download_open", "transfer_error"),
                )
            exact_part_len = parse_exact_content_length(opened.headers)
            part_len = parse_content_length(opened.headers)
            file_total = (
                range_total
                if range_total is not None
                else (offset + part_len if part_len is not None else None)
            )
            expected_body_len = (
                (range_total - offset) if range_total is not None else exact_part_len
            )
            effective_offset = offset
            resuming_append = True
        elif resume and offset > 0 and status == 416:
            if parse_unsatisfied_range_total(opened.headers) == offset:
                return offset, offset, None
            if on_invalid_range is not None:
                on_invalid_range()
            raise PreparationError(
                incomplete_reason,
                details=failure_details("download_open", "transfer_error"),
            )
        elif status == 200:
            ensure_identity_encoding(opened.headers, incomplete_reason)
            expected_body_len = parse_exact_content_length(opened.headers)
            if (
                resume
                and offset > 0
                and expected_body_len is not None
                and expected_body_len < offset
            ):
                raise PreparationError(
                    incomplete_reason,
                    details=failure_details("download_open", "transfer_error"),
                )
            file_total = parse_content_length(opened.headers)
            effective_offset = 0
            resuming_append = False
        else:
            raise PreparationError(
                incomplete_reason,
                details=failure_details("download_open", classify_http_status(status)),
            )

        body_chunks = _prepare_body_chunks(
            opened,
            require_nonempty_before_open=(not resuming_append and resume and offset > 0),
            incomplete_reason=incomplete_reason,
        )
        progress = make_progress(resolve_total(file_total))
        digest = hashlib.sha256() if (compute_sha256 and effective_offset == 0) else None
        with _guarded_progress_writer(
            open_writer,
            resuming_append=resuming_append,
            initial_offset=effective_offset,
            progress=progress,
        ) as (stream, committed_ref):
            downloaded = _stream_single_body(
                body_chunks,
                stream,
                digest=digest,
                committed_ref=committed_ref,
                expected_len=expected_body_len,
                incomplete_reason=incomplete_reason,
                progress=progress,
            )
        if not resuming_append and resume and offset > 0 and downloaded < offset:
            raise PreparationError(
                incomplete_reason,
                details=failure_details("download_body", "transfer_error"),
            )
        return downloaded, file_total, (digest.hexdigest() if digest else None)
