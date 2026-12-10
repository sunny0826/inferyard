"""In-process streaming acquisition: one pinned URL, one directory, atomic rename."""

from __future__ import annotations

from pathlib import Path
from typing import TYPE_CHECKING

from inferyard.contracts.json_digest import JSONRecord
from inferyard.provisioning.http_client import (
    build_http_timeout, origin_of, run_with_http_client, validate_proxy_origin,
)
from inferyard.provisioning.model_source import (
    DEFINITION_V3, PARSER, ModelSource, parse_gguf_shard_filename, parse_source, read_token_env,
)

if TYPE_CHECKING:
    import httpx
from inferyard.provisioning.preparation_io import (
    PreparationError, StreamOpenError, failure_details, new_path, utc_now_iso,
)
from inferyard.provisioning.transfer_progress import (
    ProgressEmitter, cleanup_parts, download_resumable_part, open_output_directory, publish_file,
)

INCOMPLETE = "model_acquire_incomplete"


def _timeout(seconds):
    return build_http_timeout(seconds, error_reason="invalid_model_source")


def _token(name):
    return read_token_env(name, missing_reason=INCOMPLETE)


def _record(source, size, digest):
    return {
        "definition": DEFINITION_V3, "parser": PARSER, "platform": source.platform,
        "repository": source.repository, "revision": source.revision, "path": source.path,
        "bytes": size, "sha256": digest, "retrieved_at": utc_now_iso(),
    }


def _download(
    client: httpx.Client, source: ModelSource, out: Path, token: str | None, *,
    emitter: ProgressEmitter, resume: bool,
) -> JSONRecord:
    name = source.path.rsplit("/", 1)[-1]
    temporary = name + ".part"
    output = open_output_directory(
        out, resume=resume, allowed_parts={temporary, "source.json.part"},
        final_names={name, "source.json"},
    )
    headers = {"Accept-Encoding": "identity"}
    if token is not None:
        headers["Authorization"] = f"Bearer {token}"
    try:
        size, digest = download_resumable_part(
            client, source.download_url, output, temporary, incomplete_reason=INCOMPLETE,
            headers=headers, resume=resume, require_nonempty=True, emitter=emitter,
        )
        emitter.update("preparing", size, size)
        publish_file(output.path, temporary, name)
        output.json("source.json.part", _record(source, size, digest))
        publish_file(output.path, "source.json.part", "source.json")
    except StreamOpenError as exc:
        cleanup_parts(
            output.path, ("source.json.part",) if resume else (temporary, "source.json.part")
        )
        raise PreparationError(INCOMPLETE, details=failure_details("download_open", exc.cause)) from None
    except BaseException:
        cleanup_parts(
            output.path, ("source.json.part",) if resume else (temporary, "source.json.part")
        )
        raise
    return {
        "out": str(output.path), "model": str(output.path / name),
        "source_record": str(output.path / "source.json"), "bytes": size, "sha256": digest,
        "ready_to_run": False, "model_requests_sent": 0,
    }


def acquire(
    url, out, token_env=None, *, kind="auto", timeout_seconds=1800, client=None,
    progress_stream=False, resume=False, proxy_origin=None,
):
    if kind not in ("auto", "gguf", "ninfer", "directory"):
        raise PreparationError("invalid_model_source")
    validate_proxy_origin(proxy_origin)
    _timeout(timeout_seconds)
    token = _token(token_env)
    is_tree_url = isinstance(url, str) and "/tree/" in url
    if kind == "directory" or (kind == "auto" and is_tree_url):
        from inferyard.provisioning.model_bundle_download import acquire_directory_model

        return acquire_directory_model(
            url, out, token, timeout_factory=_timeout, timeout_seconds=timeout_seconds,
            client=client, progress_stream=progress_stream, resume=resume, proxy_origin=proxy_origin,
        )
    source = parse_source(url)
    filename = source.path.rsplit("/", 1)[-1]
    lower_name = filename.lower()
    if (kind == "gguf" and not lower_name.endswith(".gguf")) or (
        kind == "ninfer" and not lower_name.endswith(".ninfer")
    ):
        raise PreparationError("invalid_model_source")
    if parse_gguf_shard_filename(filename) is not None:
        from inferyard.provisioning.model_bundle_download import acquire_sharded_gguf

        return acquire_sharded_gguf(
            source, out, token, timeout_factory=_timeout, timeout_seconds=timeout_seconds,
            client=client, progress_stream=progress_stream, resume=resume, proxy_origin=proxy_origin,
        )
    out = Path(out).absolute() if resume else new_path(out)
    emitter = ProgressEmitter(enabled=progress_stream)
    auth_origin = origin_of(source.download_url) if token is not None else None
    return run_with_http_client(
        timeout_seconds, client,
        lambda active: _download(active, source, out, token, emitter=emitter, resume=resume),
        proxy_origin=proxy_origin, auth_origin=auth_origin, timeout_factory=_timeout,
        http_error_reason=INCOMPLETE,
    )
