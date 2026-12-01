"""Unit tests for sliding-window HTTP Range downloads and system proxy detection."""

from __future__ import annotations

from contextlib import contextmanager
import hashlib
import io
import re
import socket
import threading
import time

import httpx
import pytest

from inferyard.provisioning.http_client import (
    open_http_client,
    resolve_effective_proxy_origin,
    validate_proxy_origin,
)
from inferyard.provisioning.parallel_range import execute_transfer
from inferyard.provisioning.preparation_io import PreparationError
from inferyard.provisioning.system_proxy import (
    apply_subprocess_proxy_env,
    detect_system_proxy_origin,
    is_proxy_reachable,
    parse_no_proxy_mounts,
    parse_windows_proxy_server,
)
from inferyard.provisioning.transfer_progress import (
    ProgressEmitter,
    download_resumable_part,
    open_output_directory,
)

_RANGE_HEADER_RE = re.compile(r"^bytes=(\d+)-(\d*)$")


def _distinct_bytes(size: int) -> bytes:
    return bytes(((i * 31) ^ (i >> 8) ^ ((i >> 15) * 13) ^ 0x5A) & 0xFF for i in range(size))


def _parse_req_range(request: httpx.Request, total: int) -> tuple[int, int] | None:
    raw = request.headers.get("Range")
    if not raw:
        return None
    match = _RANGE_HEADER_RE.fullmatch(raw.strip())
    if match is None:
        return None
    start = int(match.group(1))
    end = (total - 1) if match.group(2) == "" else int(match.group(2))
    return start, min(end, total - 1)


def test_parallel_range_reuses_redirect_cdn_and_orders_out_of_order_chunks():
    payload = _distinct_bytes(600 * 1024)
    assert payload[: 128 * 1024] != payload[128 * 1024 : 256 * 1024]
    expected_sha = hashlib.sha256(payload).hexdigest()
    source_url = "https://github.com/PrismML-Eng/llama.cpp/releases/download/v1/cudart.zip"
    cdn_url = "https://objects.githubusercontent.com/asset/cudart.zip?sig=v1"

    lock = threading.Lock()
    github_hits = 0
    cdn_ranges: list[tuple[int, int]] = []
    leaked_auth = False

    def handler(request: httpx.Request) -> httpx.Response:
        nonlocal github_hits, leaked_auth
        url_str = str(request.url)
        if url_str == source_url:
            with lock:
                github_hits += 1
            return httpx.Response(302, headers={"Location": cdn_url})
        assert url_str == cdn_url
        if "authorization" in {k.lower() for k in request.headers.keys()}:
            with lock:
                leaked_auth = True
        rng = _parse_req_range(request, len(payload))
        assert rng is not None
        start, end = rng
        with lock:
            cdn_ranges.append((start, end))
        if start == 128 * 1024:
            time.sleep(0.04)
        body = payload[start : end + 1]
        return httpx.Response(
            206,
            content=body,
            headers={
                "Content-Range": f"bytes {start}-{end}/{len(payload)}",
                "Content-Length": str(len(body)),
            },
        )

    out_buf = io.BytesIO()

    @contextmanager
    def _writer(_append: bool, _offset: int):
        yield out_buf

    with open_http_client(
        30,
        auth_origin=source_url,
        transport=httpx.MockTransport(handler),
    ) as client:
        size, total, inline_sha = execute_transfer(
            client,
            source_url,
            _writer,
            incomplete_reason="engine_acquire_incomplete",
            headers={"Accept-Encoding": "identity", "Authorization": "Bearer secret-token"},
            compute_sha256=True,
            chunk_bytes=128 * 1024,
            concurrency=4,
        )

    assert size == total == len(payload)
    assert inline_sha == expected_sha
    assert out_buf.getvalue() == payload
    assert github_hits == 1
    assert len(cdn_ranges) == 5
    assert not leaked_auth


def test_parallel_range_retries_first_chunk_open_and_body_plus_expired_cdn():
    payload = _distinct_bytes(400 * 1024)
    expected_sha = hashlib.sha256(payload).hexdigest()
    source_url = "https://github.com/PrismML-Eng/llama.cpp/releases/download/v1/engine.zip"
    cdn_v1 = "https://objects.githubusercontent.com/asset/engine.zip?sig=v1"
    cdn_v2 = "https://objects.githubusercontent.com/asset/engine.zip?sig=v2"

    lock = threading.Lock()
    redirects = 0
    chunk0_attempts = 0
    chunk1_failures = 0

    class _TruncatedStream(httpx.SyncByteStream):
        def __init__(self, partial: bytes):
            self._partial = partial

        def __iter__(self):
            yield self._partial
            raise httpx.ReadTimeout("mid-chunk0 body drop")

    def handler(request: httpx.Request) -> httpx.Response:
        nonlocal redirects, chunk0_attempts, chunk1_failures
        url_str = str(request.url)
        if url_str == source_url:
            with lock:
                redirects += 1
                if redirects == 1:
                    return httpx.Response(503, content=b"edge busy")
                target = cdn_v1 if redirects == 2 else cdn_v2
            return httpx.Response(302, headers={"Location": target})
        rng = _parse_req_range(request, len(payload))
        assert rng is not None
        start, end = rng
        if start == 0:
            with lock:
                chunk0_attempts += 1
                c0 = chunk0_attempts
            if c0 == 1:
                return httpx.Response(
                    206,
                    stream=_TruncatedStream(payload[:1024]),
                    headers={"Content-Range": f"bytes {start}-{end}/{len(payload)}"},
                )
        if url_str == cdn_v1 and start >= 200 * 1024:
            return httpx.Response(403, content=b"expired signature")
        if start == 100 * 1024:
            with lock:
                chunk1_failures += 1
                attempt = chunk1_failures
            if attempt == 1:
                raise httpx.ReadTimeout("simulated cross-border timeout")
            if attempt == 2:
                return httpx.Response(503, content=b"gateway busy")
        body = payload[start : end + 1]
        return httpx.Response(
            206,
            content=body,
            headers={"Content-Range": f"bytes {start}-{end}/{len(payload)}"},
        )

    out_buf = io.BytesIO()

    @contextmanager
    def _writer(_append: bool, _offset: int):
        yield out_buf

    with open_http_client(30, transport=httpx.MockTransport(handler)) as client:
        size, total, inline_sha = execute_transfer(
            client,
            source_url,
            _writer,
            incomplete_reason="engine_acquire_incomplete",
            compute_sha256=True,
            chunk_bytes=100 * 1024,
            concurrency=3,
        )

    assert size == total == len(payload)
    assert inline_sha == expected_sha
    assert out_buf.getvalue() == payload
    assert chunk0_attempts == 2
    assert chunk1_failures == 3


def test_interrupted_parallel_download_leaves_contiguous_prefix_and_resumes(
    tmp_path, monkeypatch
):
    import inferyard.provisioning.parallel_range as pr_mod

    monkeypatch.setattr(pr_mod, "DEFAULT_CHUNK_BYTES", 64 * 1024)
    monkeypatch.setattr(pr_mod, "DEFAULT_CONCURRENCY", 4)

    payload = _distinct_bytes(320 * 1024)
    expected_sha = hashlib.sha256(payload).hexdigest()
    url = "https://github.com/PrismML-Eng/llama.cpp/releases/download/v1/win.zip"
    fail_middle_chunk = True

    def handler(request: httpx.Request) -> httpx.Response:
        rng = _parse_req_range(request, len(payload))
        assert rng is not None
        start, end = rng
        if fail_middle_chunk and start == 128 * 1024:
            return httpx.Response(404, content=b"missing shard")
        body = payload[start : end + 1]
        return httpx.Response(
            206,
            content=body,
            headers={"Content-Range": f"bytes {start}-{end}/{len(payload)}"},
        )

    target_dir = tmp_path / "dl"
    part_name = "win.zip.part"
    output1 = open_output_directory(
        target_dir,
        resume=True,
        allowed_parts={part_name},
        final_names={"win.zip"},
    )
    with open_http_client(30, transport=httpx.MockTransport(handler)) as client:
        with pytest.raises(PreparationError) as exc_info:
            download_resumable_part(
                client,
                url,
                output1,
                part_name,
                incomplete_reason="engine_acquire_incomplete",
                resume=True,
                expected_sha256=expected_sha,
                emitter=ProgressEmitter(enabled=True, stream=io.StringIO()),
            )
    assert exc_info.value.reason == "engine_acquire_incomplete"

    partial_bytes = (target_dir / part_name).read_bytes()
    assert 0 < len(partial_bytes) <= 128 * 1024
    assert partial_bytes == payload[: len(partial_bytes)]

    fail_middle_chunk = False
    output2 = open_output_directory(
        target_dir,
        resume=True,
        allowed_parts={part_name},
        final_names={"win.zip"},
    )
    with open_http_client(30, transport=httpx.MockTransport(handler)) as client:
        size, digest = download_resumable_part(
            client,
            url,
            output2,
            part_name,
            incomplete_reason="engine_acquire_incomplete",
            resume=True,
            expected_sha256=expected_sha,
        )
    assert size == len(payload)
    assert digest == expected_sha
    assert (target_dir / part_name).read_bytes() == payload


@pytest.mark.parametrize("probe_status", [200, 501])
@pytest.mark.parametrize("with_existing_part", [False, True])
def test_parallel_probe_falls_back_cleanly_when_range_unsupported(
    tmp_path, monkeypatch, probe_status, with_existing_part
):
    import inferyard.provisioning.parallel_range as pr_mod

    monkeypatch.setattr(pr_mod, "DEFAULT_CHUNK_BYTES", 1024)
    monkeypatch.setattr(pr_mod, "DEFAULT_CONCURRENCY", 4)

    payload = _distinct_bytes(5000)
    expected_sha = hashlib.sha256(payload).hexdigest()
    url = "https://github.com/simplexai-labs/PolyStrata/archive/commit.tar.gz"

    def handler(request: httpx.Request) -> httpx.Response:
        if "Range" in request.headers and probe_status == 501:
            return httpx.Response(501, content=b"range unsupported")
        return httpx.Response(200, content=payload)

    target_dir = tmp_path / f"fb-{probe_status}-{with_existing_part}"
    part_name = "commit.tar.gz.part"
    if with_existing_part:
        out_init = open_output_directory(
            target_dir, resume=True, allowed_parts={part_name}, final_names={"commit.tar.gz"}
        )
        out_init.write(part_name, payload[:600])

    out_run = open_output_directory(
        target_dir,
        resume=with_existing_part,
        allowed_parts={part_name},
        final_names={"commit.tar.gz"},
    )
    with open_http_client(30, transport=httpx.MockTransport(handler)) as client:
        size, digest = download_resumable_part(
            client,
            url,
            out_run,
            part_name,
            incomplete_reason="engine_acquire_incomplete",
            resume=with_existing_part,
            expected_sha256=expected_sha,
        )
    assert size == len(payload)
    assert digest == expected_sha
    assert (target_dir / part_name).read_bytes() == payload


@pytest.mark.parametrize(
    ("raw", "expected"),
    [
        ("127.0.0.1:7890", "http://127.0.0.1:7890"),
        ("http://127.0.0.1:7890/", "http://127.0.0.1:7890"),
        ("http=127.0.0.1:7890;https=127.0.0.1:7891;ftp=127.0.0.1:2121", "http://127.0.0.1:7891"),
        ("socks=127.0.0.1:1080;http=127.0.0.1:7890", "http://127.0.0.1:7890"),
        ("socks=127.0.0.1:1080", None),
        ("http://user:pass@127.0.0.1:7890", None),
        ("http://127.0.0.1:7890/pac", None),
        ("", None),
    ],
)
def test_parse_windows_proxy_server_formats(raw, expected):
    assert parse_windows_proxy_server(raw, validate_proxy_origin) == expected


def test_detect_system_proxy_no_proxy_mounts_and_subprocess_env_cleanup(monkeypatch):
    with socket.socket(socket.AF_INET, socket.SOCK_STREAM) as listener:
        listener.bind(("127.0.0.1", 0))
        listener.listen(8)
        live_port = listener.getsockname()[1]
        live_proxy = f"http://127.0.0.1:{live_port}"

        assert is_proxy_reachable(live_proxy) is True
        detected = detect_system_proxy_origin(
            validate_proxy_origin,
            environ={},
            windows_reader=lambda v: parse_windows_proxy_server(f"127.0.0.1:{live_port}", v),
        )
        assert detected == live_proxy

        monkeypatch.setenv("HTTPS_PROXY", live_proxy)
        monkeypatch.setenv("NO_PROXY", "modelscope.cn:443,.github.com,<local>")
        monkeypatch.delenv("INFERYARD_NO_SYSTEM_PROXY", raising=False)
        bypass_all, mounts = parse_no_proxy_mounts(windows_override_reader=lambda: None)
        assert not bypass_all
        assert "https://*modelscope.cn" in mounts
        assert "all://*.github.com" in mounts
        with open_http_client(10) as auto_client:
            ms_pool = auto_client._transport_for_url(httpx.URL("https://modelscope.cn/m.gguf"))
            ms_http = auto_client._transport_for_url(httpx.URL("http://modelscope.cn/m.gguf"))
            gh_pool = auto_client._transport_for_url(httpx.URL("https://github.com/a.zip"))
            api_pool = auto_client._transport_for_url(httpx.URL("https://api.github.com/x"))
            assert type(ms_pool._pool).__name__ == "ConnectionPool"
            assert type(ms_http._pool).__name__ == "HTTPProxy"
            assert type(api_pool._pool).__name__ == "ConnectionPool"
            assert type(gh_pool._pool).__name__ == "HTTPProxy"

    stale_env = {
        "HTTPS_PROXY": f"http://127.0.0.1:{live_port}",
        "http_proxy": f"http://127.0.0.1:{live_port}",
        "ALL_PROXY": "socks5://127.0.0.1:1080",
        "PATH": "/usr/bin",
    }
    apply_subprocess_proxy_env(stale_env, None)
    assert set(stale_env.keys()) == {"PATH"}

    with pytest.raises(PreparationError) as exc_info:
        resolve_effective_proxy_origin("socks5://127.0.0.1:1080")
    assert exc_info.value.reason == "invalid_proxy_origin"
