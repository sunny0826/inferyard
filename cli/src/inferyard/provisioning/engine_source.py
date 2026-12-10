"""Engine archive URL parsing, validation, and in-process resumable acquisition."""

from __future__ import annotations

from collections.abc import Callable
import re
from contextlib import contextmanager
from dataclasses import dataclass
from pathlib import Path
from typing import TYPE_CHECKING
from urllib.parse import unquote, urlsplit

if TYPE_CHECKING:
    import httpx

from inferyard._io import sha256_bytes
from inferyard.provisioning.http_client import build_http_timeout, run_with_http_client, validate_proxy_origin
from inferyard.provisioning.parallel_range import execute_transfer
from inferyard.provisioning.preparation_io import (
    PreparationError, StreamOpenError, failure_details, new_path, utc_now_iso,
)
from inferyard.provisioning.transfer_progress import (
    ProgressEmitter, cleanup_parts, download_resumable_part, open_output_directory, publish_file,
)

DEFINITION = "remote_engine_source.v1"
PARSER = "remote-engine-source-parser.v1"
INCOMPLETE = "engine_acquire_incomplete"
HOST = re.compile(r"[a-z0-9]([a-z0-9.-]*[a-z0-9])?\Z")


@dataclass(frozen=True, slots=True)
class EngineSource:
    url: str
    filename: str

    @property
    def download_url(self):
        return self.url


def parse_engine_source(url):
    try:
        if not isinstance(url, str) or not url.isascii() or any(ord(c) < 33 or ord(c) == 127 or c in "?#@" for c in url):
            raise ValueError
        parsed = urlsplit(url)
        host = parsed.netloc.lower()
        if parsed.scheme != "https" or ":" in host or not HOST.fullmatch(host):
            raise ValueError
        parts = parsed.path.split("/")
        if len(parts) < 2 or parts[0] != "" or any(re.search(r"%(?![0-9a-fA-F]{2})", p) for p in parts[1:]):
            raise ValueError
        decoded = [unquote(part, errors="strict") for part in parts[1:]]
        for part in decoded:
            if (
                part in ("", ".", "..") or not part.isascii()
                or any(ord(c) < 32 or ord(c) == 127 or c in "/\\:" for c in part)
                or part != part.strip()
            ):
                raise ValueError
        return EngineSource(f"https://{host}{parsed.path}", decoded[-1])
    except ValueError, UnicodeError:
        raise PreparationError("invalid_engine_source") from None


def validate_sha256(value):
    if value is None:
        return None
    if type(value) is not str or re.fullmatch(r"[0-9a-f]{64}", value) is None:
        raise PreparationError("invalid_input")
    return value


def _timeout(seconds):
    return build_http_timeout(seconds, error_reason="invalid_engine_source")


def _record(source, size, digest):
    return {
        "definition": DEFINITION, "parser": PARSER, "source_url": source.url,
        "bytes": size, "sha256": digest, "retrieved_at": utc_now_iso(),
    }


def download_to_stream(
    client, url, stream, *, expected_sha256=None, emitter=None, base_offset=0,
    combined_total=None, use_file_total=True, download_stage="downloading",
    verify_stage="verifying", step=None, step_total=None, detail=None,
):
    expected = validate_sha256(expected_sha256)

    @contextmanager
    def _existing_stream(_append: bool, _offset: int):
        yield stream

    size, file_total, inline_digest = execute_transfer(
        client, url, _existing_stream, incomplete_reason=INCOMPLETE,
        headers={"Accept-Encoding": "identity"}, offset=0, resume=False, compute_sha256=True,
        emitter=emitter, base_offset=base_offset, combined_total=combined_total,
        use_file_total=use_file_total, download_stage=download_stage,
        step=step, step_total=step_total, detail=detail,
    )
    final_bytes = base_offset + size
    reported_total = combined_total if combined_total is not None else ((file_total or final_bytes) if use_file_total else None)
    if emitter is not None:
        emitter.update(verify_stage, final_bytes, reported_total, step=step, step_total=step_total, detail=detail)
    actual = inline_digest if inline_digest is not None else sha256_bytes(b"")
    if expected is not None and actual != expected:
        raise PreparationError("engine_checksum_mismatch", details=failure_details("verify", "engine_checksum_mismatch"))
    return size, actual


def run_with_client[T](
    timeout_seconds: int | float | httpx.Timeout,
    client: httpx.Client | None,
    action: Callable[[httpx.Client], T],
    *,
    proxy_origin: str | None = None,
) -> T:
    try:
        return run_with_http_client(
            timeout_seconds, client, action, proxy_origin=proxy_origin,
            timeout_factory=_timeout, http_error_reason=INCOMPLETE,
        )
    except StreamOpenError as exc:
        raise PreparationError(INCOMPLETE, details=failure_details("download_open", exc.cause)) from None


def _download(client, source, out, *, emitter, resume):
    temporary = source.filename + ".part"
    output = open_output_directory(
        out, resume=resume, allowed_parts={temporary, "engine-source.json.part"},
        final_names={source.filename, "engine-source.json"},
    )
    try:
        size, digest = download_resumable_part(
            client, source.download_url, output, temporary,
            incomplete_reason=INCOMPLETE, resume=resume, emitter=emitter,
        )
        emitter.update("preparing", size, size)
        publish_file(output.path, temporary, source.filename)
        output.json("engine-source.json.part", _record(source, size, digest))
        publish_file(output.path, "engine-source.json.part", "engine-source.json")
    except BaseException:
        cleanup_parts(output.path, ("engine-source.json.part",) if resume else (temporary, "engine-source.json.part"))
        raise
    return {
        "out": str(output.path), "engine": str(output.path / source.filename),
        "source_record": str(output.path / "engine-source.json"), "bytes": size, "sha256": digest,
        "ready_to_run": False, "model_requests_sent": 0,
    }


def acquire(url, out, *, timeout_seconds=1800, client=None, progress_stream=False, resume=False, proxy_origin=None):
    source = parse_engine_source(url)
    validate_proxy_origin(proxy_origin)
    out = Path(out).absolute() if resume else new_path(out)
    emitter = ProgressEmitter(enabled=progress_stream)
    return run_with_client(
        timeout_seconds, client,
        lambda active: _download(active, source, out, emitter=emitter, resume=resume),
        proxy_origin=proxy_origin,
    )
