"""Sliding-window HTTP Range worker pool and Content-Range header parsers."""

from __future__ import annotations

from collections.abc import Callable
from concurrent.futures import ThreadPoolExecutor
from dataclasses import dataclass
import re
import threading
from typing import BinaryIO

import httpx

from inferyard.provisioning.acquire_errors import classify_http_status, failure_details
from inferyard.provisioning.http_client import origin_of
from inferyard.provisioning.preparation_io import PreparationError

MAX_CHUNK_RETRIES = 2
IO_SLICE_BYTES = 64 * 1024

_CONTENT_RANGE_RE = re.compile(r"^bytes\s+(\d+)-(\d+)/(\d+|\*)$", re.IGNORECASE)
_UNSATISFIED_RANGE_RE = re.compile(r"^bytes\s+\*/(\d+)$", re.IGNORECASE)


@dataclass(frozen=True, slots=True)
class ProgressContext:
    """Progress reporting metadata shared across single-stream and Range transfers."""

    emitter: object = None
    base_offset: int = 0
    reported_total: int | None = None
    stage: str = "downloading"
    step: int | None = None
    step_total: int | None = None
    detail: str | None = None

    def emit(self, downloaded_bytes: int, *, force: bool = False) -> None:
        if self.emitter is None:
            return
        self.emitter.update(
            self.stage,
            self.base_offset + downloaded_bytes,
            self.reported_total,
            force=force,
            step=self.step,
            step_total=self.step_total,
            detail=self.detail,
        )


def header_value(headers, name: str) -> str | None:
    """Case-insensitively extract and strip a response header value."""
    if headers is None:
        return None
    raw = headers.get(name)
    if raw is None and hasattr(headers, "items"):
        target = name.lower()
        for key, value in headers.items():
            if isinstance(key, str) and key.lower() == target:
                raw = value
                break
    return None if raw is None else str(raw).strip()


def parse_content_length(headers) -> int | None:
    """Safely parse Content-Length into a positive int or None."""
    text = header_value(headers, "content-length")
    if not text or not text.isdigit():
        return None
    value = int(text)
    return value if value > 0 else None


def parse_exact_content_length(headers) -> int | None:
    """Safely parse Content-Length into a non-negative int (including 0) or None."""
    text = header_value(headers, "content-length")
    if not text or not text.isdigit():
        return None
    return int(text)


def parse_bounded_content_range(
    headers, expected_start: int, max_end: int | None = None
) -> tuple[bool, int, int | None]:
    """Validate Content-Range for a 206 response starting at expected_start."""
    text = header_value(headers, "content-range")
    if not text:
        return False, 0, None
    match = _CONTENT_RANGE_RE.fullmatch(text)
    if match is None:
        return False, 0, None
    start, end = int(match.group(1)), int(match.group(2))
    raw_total = match.group(3)
    total = None if raw_total == "*" else int(raw_total)
    if start != expected_start or end < start:
        return False, 0, None
    if max_end is not None and end > max_end:
        return False, 0, None
    if total is not None and total <= end:
        return False, 0, None
    return True, end, total


def parse_unsatisfied_range_total(headers) -> int | None:
    """Parse Content-Range total from a 416 Range Not Satisfiable response."""
    text = header_value(headers, "content-range")
    if not text:
        return None
    match = _UNSATISFIED_RANGE_RE.fullmatch(text)
    if match is None:
        return None
    total = int(match.group(1))
    return total if total > 0 else None


def ensure_identity_encoding(headers, incomplete_reason: str) -> None:
    encoding = (header_value(headers, "content-encoding") or "identity").lower()
    if encoding != "identity":
        raise PreparationError(
            incomplete_reason,
            details=failure_details("download_open", "unexpected_content_encoding"),
        )


class _WindowCoordinator:
    """Synchronizes out-of-order Range chunks into contiguous writes and smooth progress."""

    def __init__(
        self,
        *,
        source_url: str,
        initial_direct_url: str | None,
        base_headers: dict[str, str],
        committed_ref: list[int],
        progress: ProgressContext,
        total_bytes: int | None = None,
        expected_etag: str | None = None,
        if_range: str | None = None,
    ) -> None:
        self.cond = threading.Condition()
        self.stop_event = threading.Event()
        self.source_url = source_url
        self.source_origin = origin_of(source_url)
        self._direct_url = initial_direct_url
        self.base_headers = dict(base_headers)
        self.cdn_headers = {k: v for k, v in base_headers.items() if k.lower() != "authorization"}
        self.total_bytes = total_bytes
        self.expected_etag = expected_etag
        self.if_range = if_range
        self.committed_ref = committed_ref
        self._buffered_bytes = 0
        self._in_flight: dict[int, int] = {}
        self._max_emitted = committed_ref[0]
        self.completed: dict[int, bytes] = {}
        self.first_error: BaseException | None = None
        self._progress = progress

    def emit_locked(self) -> None:
        raw = self.committed_ref[0] + self._buffered_bytes + sum(self._in_flight.values())
        if self._progress.reported_total is not None:
            raw = min(raw, self._progress.reported_total)
        self._max_emitted = max(self._max_emitted, raw)
        self._progress.emit(self._max_emitted)

    def get_direct_url(self) -> str | None:
        with self.cond:
            return self._direct_url

    def set_direct_url(self, candidate: str | None) -> None:
        if candidate and candidate != self.source_url:
            with self.cond:
                self._direct_url = candidate

    def clear_direct_url(self, stale: str) -> None:
        with self.cond:
            if self._direct_url == stale:
                self._direct_url = None

    def report_in_flight(self, idx: int, count: int) -> None:
        with self.cond:
            if not self.stop_event.is_set():
                self._in_flight[idx] = count
                self.emit_locked()

    def reset_in_flight(self, idx: int) -> None:
        with self.cond:
            self._in_flight.pop(idx, None)

    def record_committed(self, delta: int) -> None:
        with self.cond:
            self.committed_ref[0] += delta
            self.emit_locked()

    def finish_chunk(self, idx: int, payload: bytes) -> None:
        with self.cond:
            self._in_flight.pop(idx, None)
            self.completed[idx] = payload
            self._buffered_bytes += len(payload)
            self.emit_locked()
            self.cond.notify_all()

    def pop_ready_chunk(self, idx: int) -> bytes:
        while True:
            with self.cond:
                if idx in self.completed:
                    payload = self.completed.pop(idx)
                    self._buffered_bytes -= len(payload)
                    return payload
                if self.first_error is not None:
                    raise self.first_error
                self.cond.wait(timeout=0.2)

    def record_error(self, exc: BaseException) -> None:
        with self.cond:
            if self.first_error is None:
                self.first_error = exc
            self.stop_event.set()
            self.cond.notify_all()


def iter_response_raw(resp, chunk_size: int | None = None):
    """Yield raw response bytes across both live streams and pre-materialized test responses."""
    if getattr(resp, "is_stream_consumed", False):
        data = resp.content
        step = chunk_size if (chunk_size is not None and chunk_size > 0) else (len(data) or 1)
        for pos in range(0, len(data), step):
            if chunk := data[pos : pos + step]:
                yield chunk
        return
    iterator = resp.iter_raw(chunk_size) if chunk_size is not None else resp.iter_raw()
    yield from iterator


def _read_exact_chunk(
    resp,
    expected_len: int,
    *,
    incomplete_reason: str,
    stop_event: threading.Event,
    on_progress: Callable[[int], None],
) -> bytes | None:
    buf = bytearray()
    pending = 0
    for sub in iter_response_raw(resp, IO_SLICE_BYTES):
        if stop_event.is_set():
            return None
        if not sub:
            continue
        buf.extend(sub)
        if len(buf) > expected_len:
            raise PreparationError(
                incomplete_reason,
                details=failure_details("download_body", "transfer_error"),
            )
        pending += len(sub)
        if pending >= IO_SLICE_BYTES:
            on_progress(len(buf))
            pending = 0
    if stop_event.is_set():
        return None
    if len(buf) != expected_len:
        raise httpx.RemoteProtocolError("incomplete range chunk")
    return bytes(buf)


def _fetch_range_worker(
    client: httpx.Client,
    coord: _WindowCoordinator,
    idx: int,
    start: int,
    end: int,
    incomplete_reason: str,
    *,
    initial_attempt: int = 0,
) -> None:
    expected_len = end - start + 1
    refreshed_auth = False
    attempt = initial_attempt
    try:
        while not coord.stop_event.is_set():
            coord.reset_in_flight(idx)
            direct = coord.get_direct_url()
            target_url = direct or coord.source_url
            use_cdn = bool(direct and origin_of(direct) != coord.source_origin)
            req_headers = dict(coord.cdn_headers if use_cdn else coord.base_headers)
            req_headers["Range"] = f"bytes={start}-{end}"
            if coord.if_range:
                req_headers["If-Range"] = coord.if_range
            try:
                with client.stream("GET", target_url, headers=req_headers) as resp:
                    if direct and resp.status_code in (401, 403) and not refreshed_auth:
                        coord.clear_direct_url(direct)
                        refreshed_auth = True
                        continue
                    if resp.status_code in (408, 429, 500, 502, 503, 504):
                        if attempt < MAX_CHUNK_RETRIES:
                            attempt += 1
                            coord.stop_event.wait(min(0.25 * (2 ** (attempt - 1)), 1.0))
                            continue
                    if resp.status_code != 206:
                        cause = (
                            classify_http_status(resp.status_code)
                            if resp.status_code >= 400
                            else "transfer_error"
                        )
                        raise PreparationError(
                            incomplete_reason,
                            details=failure_details("download_body", cause),
                        )
                    ensure_identity_encoding(resp.headers, incomplete_reason)
                    ok, resp_end, resp_total = parse_bounded_content_range(resp.headers, start, end)
                    resp_etag = header_value(resp.headers, "etag")
                    bad_total = (
                        coord.total_bytes is not None
                        and resp_total is not None
                        and resp_total != coord.total_bytes
                    )
                    bad_etag = bool(coord.expected_etag and resp_etag and resp_etag != coord.expected_etag)
                    if not ok or resp_end != end or bad_total or bad_etag:
                        raise PreparationError(
                            incomplete_reason, details=failure_details("download_body", "transfer_error")
                        )
                    if target_url == coord.source_url:
                        coord.set_direct_url(str(resp.url))
                    payload = _read_exact_chunk(
                        resp,
                        expected_len,
                        incomplete_reason=incomplete_reason,
                        stop_event=coord.stop_event,
                        on_progress=lambda current: coord.report_in_flight(idx, current),
                    )
                    if payload is not None:
                        coord.finish_chunk(idx, payload)
                    return
            except httpx.HTTPError:
                if coord.stop_event.is_set():
                    return
                if attempt < MAX_CHUNK_RETRIES:
                    attempt += 1
                    coord.stop_event.wait(min(0.25 * (2 ** (attempt - 1)), 1.0))
                    continue
                raise
    except BaseException as exc:
        coord.record_error(exc)


def run_parallel_window(
    client: httpx.Client,
    opened_first,
    stream: BinaryIO,
    *,
    digest,
    committed_ref: list[int],
    url: str,
    base_headers: dict[str, str],
    offset: int,
    first_end: int,
    total_bytes: int,
    chunk_bytes: int,
    concurrency: int,
    incomplete_reason: str,
    progress: ProgressContext,
) -> int:
    """Read initial chunk from opened_first while fetching remaining chunks concurrently."""
    ranges: list[tuple[int, int]] = []
    cursor = first_end + 1
    while cursor < total_bytes:
        chunk_end = min(cursor + chunk_bytes - 1, total_bytes - 1)
        ranges.append((cursor, chunk_end))
        cursor = chunk_end + 1

    resolved_first = str(opened_first.url) if getattr(opened_first, "url", None) else None
    initial_direct = resolved_first if resolved_first and resolved_first != url else None
    first_headers = getattr(opened_first, "headers", None) or {}
    first_etag = header_value(first_headers, "etag")
    if_range = (
        first_etag
        if first_etag and not first_etag.startswith("W/")
        else header_value(first_headers, "last-modified")
    )
    coord = _WindowCoordinator(
        source_url=url,
        initial_direct_url=initial_direct,
        base_headers=base_headers,
        committed_ref=committed_ref,
        progress=progress,
        total_bytes=total_bytes,
        expected_etag=first_etag,
        if_range=if_range,
    )
    with coord.cond:
        coord.emit_locked()

    if not ranges:
        first_expected = first_end - offset + 1
        try:
            first_payload = _read_exact_chunk(
                opened_first,
                first_expected,
                incomplete_reason=incomplete_reason,
                stop_event=coord.stop_event,
                on_progress=lambda current: coord.report_in_flight(0, current),
            )
        except httpx.HTTPError:
            if MAX_CHUNK_RETRIES <= 0:
                raise
            coord.reset_in_flight(0)
            _fetch_range_worker(
                client, coord, 0, offset, first_end, incomplete_reason, initial_attempt=1
            )
            first_payload = coord.pop_ready_chunk(0)
        assert first_payload is not None
        coord.reset_in_flight(0)
        stream.write(first_payload)
        if digest is not None:
            digest.update(first_payload)
        coord.record_committed(len(first_payload))
        return coord.committed_ref[0]

    window_limit = max(1, concurrency)
    next_submit = 0
    executor = ThreadPoolExecutor(
        max_workers=max(1, min(concurrency, len(ranges))),
        thread_name_prefix="inferyard-range",
    )
    try:
        initial_batch = min(len(ranges), max(1, window_limit - 1))
        while next_submit < initial_batch:
            r_start, r_end = ranges[next_submit]
            executor.submit(
                _fetch_range_worker, client, coord, next_submit + 1, r_start, r_end, incomplete_reason
            )
            next_submit += 1

        first_expected = first_end - offset + 1
        try:
            first_payload = _read_exact_chunk(
                opened_first,
                first_expected,
                incomplete_reason=incomplete_reason,
                stop_event=threading.Event(),
                on_progress=lambda current: coord.report_in_flight(0, current),
            )
        except httpx.HTTPError:
            if MAX_CHUNK_RETRIES <= 0 or coord.stop_event.is_set():
                if coord.first_error is not None:
                    raise coord.first_error from None
                raise
            coord.reset_in_flight(0)
            _fetch_range_worker(
                client, coord, 0, offset, first_end, incomplete_reason, initial_attempt=1
            )
            first_payload = coord.pop_ready_chunk(0)
        if first_payload is None:
            if coord.first_error is not None:
                raise coord.first_error
            return coord.committed_ref[0]
        coord.reset_in_flight(0)
        stream.write(first_payload)
        if digest is not None:
            digest.update(first_payload)
        coord.record_committed(len(first_payload))

        for idx in range(1, len(ranges) + 1):
            while next_submit < len(ranges) and (next_submit + 1 - idx) < window_limit:
                r_start, r_end = ranges[next_submit]
                executor.submit(
                    _fetch_range_worker,
                    client,
                    coord,
                    next_submit + 1,
                    r_start,
                    r_end,
                    incomplete_reason,
                )
                next_submit += 1
            payload = coord.pop_ready_chunk(idx)
            stream.write(payload)
            if digest is not None:
                digest.update(payload)
            coord.record_committed(len(payload))
        return coord.committed_ref[0]
    except BaseException:
        coord.stop_event.set()
        with coord.cond:
            coord.cond.notify_all()
        raise
    finally:
        coord.stop_event.set()
        executor.shutdown(wait=True, cancel_futures=True)
