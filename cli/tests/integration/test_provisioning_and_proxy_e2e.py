"""Real loopback HTTP tests for resumable downloads, SHA-256 tamper rejection, and proxy isolation.

Invariants covered:
- INV-DL-01: Mid-stream drop preserves .part without publishing final file; resume sends
  Range: bytes=<offset>- on the resumed attempt, verifies SHA-256, and atomically publishes
  the final model and source.json via the production download pipeline; tampered digests are
  rejected and never promote corrupt files.
- INV-NET-01: Explicit download proxy overrides env proxy and routes external asset downloads
  through the explicit proxy, while loopback 127.0.0.1 service probes bypass HTTP_PROXY/HTTPS_PROXY
  even with NO_PROXY cleared.
"""

from __future__ import annotations

import hashlib
import json
import threading
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path
from types import SimpleNamespace

import httpx
import pytest

from inferyard.node.service_probe import probe_served_model_once
from inferyard.provisioning.http_client import open_http_client
from inferyard.provisioning.model_source_download import _download as download_model_source
from inferyard.provisioning.preparation_io import PreparationError
from inferyard.provisioning.transfer_progress import (
    ProgressEmitter,
    download_resumable_part,
    open_output_directory,
)


class _RangeDropServer:
    """Real loopback HTTP/1.1 server supporting bounded Range requests and deterministic drops."""

    def __init__(self, payload: bytes, *, drop_from_offset: int | None = None):
        self.payload = payload
        self.drop_from_offset = drop_from_offset
        self.fault_active = drop_from_offset is not None
        self.requests: list[tuple[str, str | None]] = []
        outer = self

        class Handler(BaseHTTPRequestHandler):
            protocol_version = "HTTP/1.1"

            def do_HEAD(self):
                outer.requests.append(("HEAD", self.headers.get("Range")))
                self.send_response(200)
                self.send_header("Accept-Ranges", "bytes")
                self.send_header("Content-Length", str(len(outer.payload)))
                self.send_header("Connection", "close")
                self.end_headers()

            def do_GET(self):
                rng = self.headers.get("Range")
                outer.requests.append(("GET", rng))
                start, end = 0, len(outer.payload) - 1
                status = 200
                if rng and rng.startswith("bytes="):
                    spec = rng.removeprefix("bytes=").split(",", 1)[0]
                    lo, hi = spec.split("-", 1)
                    start = int(lo) if lo else 0
                    end = min(int(hi), len(outer.payload) - 1) if hi else len(outer.payload) - 1
                    status = 206
                chunk = outer.payload[start : end + 1]
                self.send_response(status)
                self.send_header("Accept-Ranges", "bytes")
                if status == 206:
                    self.send_header(
                        "Content-Range", f"bytes {start}-{end}/{len(outer.payload)}"
                    )
                self.send_header("Content-Length", str(len(chunk)))
                self.send_header("Connection", "close")
                self.end_headers()
                if (
                    outer.fault_active
                    and outer.drop_from_offset is not None
                    and start >= outer.drop_from_offset
                ):
                    self.wfile.write(chunk[: min(512, max(0, len(chunk) - 1))])
                    self.wfile.flush()
                    self.close_connection = True
                    return
                self.wfile.write(chunk)
                self.wfile.flush()

            def log_message(self, *args):
                return

        self._server = ThreadingHTTPServer(("127.0.0.1", 0), Handler)
        self.url = f"http://127.0.0.1:{self._server.server_port}/model.gguf"
        self._thread = threading.Thread(target=self._server.serve_forever, daemon=True)
        self._thread.start()

    def close(self) -> None:
        self._server.shutdown()
        self._server.server_close()


def test_resumable_part_download_survives_midstream_drop_and_verifies_sha256(
    tmp_path: Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    """INV-DL-01: Mid-stream drop leaves .part intact; resume uses Range and atomically publishes."""
    import inferyard.provisioning.parallel_range as pr_mod
    import inferyard.provisioning.range_window as rw_mod

    chunk_size = 16384
    monkeypatch.setattr(pr_mod, "DEFAULT_CHUNK_BYTES", chunk_size)
    monkeypatch.setattr(rw_mod, "MAX_CHUNK_RETRIES", 1)

    payload = b"GGUF-PAYLOAD-BLOCK-" * 4096  # ~77 KiB (> 4 chunks)
    expected_sha = hashlib.sha256(payload).hexdigest()
    srv = _RangeDropServer(payload, drop_from_offset=chunk_size)
    out_dir = tmp_path / "dl"
    part_path = out_dir / "model.gguf.part"
    final_path = out_dir / "model.gguf"
    source_record_path = out_dir / "source.json"
    source = SimpleNamespace(
        platform="huggingface",
        repository="org/fake-model",
        revision="a" * 40,
        path="model.gguf",
        download_url=srv.url,
    )
    emitter = ProgressEmitter(enabled=False)
    try:
        with httpx.Client(trust_env=False, timeout=10.0) as client:
            with pytest.raises(httpx.RemoteProtocolError):
                download_model_source(
                    client, source, out_dir, None, emitter=emitter, resume=True
                )
            # First chunk was committed to .part; transfer aborted before publishing final artifacts.
            persisted = part_path.stat().st_size
            assert persisted == chunk_size
            assert not final_path.exists()
            assert not source_record_path.exists()

            # Snapshot request log before resume so assertions check ONLY the resumed attempt.
            before_resume = len(srv.requests)
            srv.fault_active = False
            result = download_model_source(
                client, source, out_dir, None, emitter=emitter, resume=True
            )
            resume_requests = srv.requests[before_resume:]
            assert resume_requests, "expected HTTP requests during resumed download"
            first_method, first_range = resume_requests[0]
            assert first_method == "GET" and first_range is not None
            assert first_range.startswith(f"bytes={persisted}-"), resume_requests

            # Production _download must verify SHA-256 and atomically publish model + source.json.
            assert result["bytes"] == len(payload)
            assert result["sha256"] == expected_sha
            assert final_path.read_bytes() == payload
            assert not part_path.exists()
            source_doc = json.loads(source_record_path.read_text(encoding="utf-8"))
            assert source_doc["bytes"] == len(payload)
            assert source_doc["sha256"] == expected_sha
    finally:
        srv.close()


def test_tampered_sha256_rejected_without_publishing_artifact(tmp_path: Path) -> None:
    """INV-DL-01: Tampered payload digest is rejected and never promoted to final path."""
    payload = b"CORRUPTED-WEIGHT-BYTES" * 1024
    wrong_sha = "0" * 64
    srv = _RangeDropServer(payload)
    out_dir = tmp_path / "tampered"
    try:
        output = open_output_directory(
            out_dir, resume=False, allowed_parts={"model.gguf.part"}, final_names={"model.gguf"}
        )
        with httpx.Client(trust_env=False, timeout=10.0) as client:
            with pytest.raises(PreparationError) as exc:
                download_resumable_part(
                    client,
                    srv.url,
                    output,
                    "model.gguf.part",
                    incomplete_reason="model_acquire_incomplete",
                    resume=False,
                    expected_size=len(payload),
                    expected_sha256=wrong_sha,
                    checksum_mismatch_reason="model_checksum_mismatch",
                )
            assert exc.value.reason == "model_checksum_mismatch"
            assert not (out_dir / "model.gguf").exists()
            assert not (out_dir / "model.gguf.part").exists()
    finally:
        srv.close()


def _make_proxy_server(hits: list[str], body: bytes) -> ThreadingHTTPServer:
    class ProxyHandler(BaseHTTPRequestHandler):
        def do_GET(self):
            hits.append(self.path)
            self.send_response(200)
            self.send_header("Content-Length", str(len(body)))
            self.end_headers()
            self.wfile.write(body)

        def log_message(self, *args):
            return

    srv = ThreadingHTTPServer(("127.0.0.1", 0), ProxyHandler)
    threading.Thread(target=srv.serve_forever, daemon=True).start()
    return srv


def test_proxy_isolation_downloads_use_explicit_proxy_while_loopback_probes_bypass(
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    """INV-NET-01: Loopback probe bypasses env proxy with NO_PROXY cleared; explicit proxy wins."""
    env_proxy_hits: list[str] = []
    explicit_proxy_hits: list[str] = []
    loopback_hits: list[str] = []

    class LocalServiceHandler(BaseHTTPRequestHandler):
        def do_GET(self):
            loopback_hits.append(self.path)
            body = b'{"data":[{"id":"local-model"}]}'
            self.send_response(200)
            self.send_header("Content-Type", "application/json")
            self.send_header("Content-Length", str(len(body)))
            self.end_headers()
            self.wfile.write(body)

        def log_message(self, *args):
            return

    env_proxy_srv = _make_proxy_server(env_proxy_hits, b"via-env-proxy")
    explicit_proxy_srv = _make_proxy_server(explicit_proxy_hits, b"via-explicit-proxy")
    local_srv = ThreadingHTTPServer(("127.0.0.1", 0), LocalServiceHandler)
    threading.Thread(target=local_srv.serve_forever, daemon=True).start()
    env_proxy_origin = f"http://127.0.0.1:{env_proxy_srv.server_port}"
    explicit_proxy_origin = f"http://127.0.0.1:{explicit_proxy_srv.server_port}"
    try:
        # Remove any host NO_PROXY exemptions so loopback bypass must come from product code.
        for key in ("NO_PROXY", "no_proxy", "ALL_PROXY", "all_proxy"):
            monkeypatch.delenv(key, raising=False)
        for key in ("HTTP_PROXY", "http_proxy", "HTTPS_PROXY", "https_proxy"):
            monkeypatch.setenv(key, env_proxy_origin)

        # 1. Loopback service probe MUST bypass HTTP_PROXY even when NO_PROXY is unset.
        served = probe_served_model_once(local_srv.server_port, timeout=5.0)
        assert served == "local-model"
        assert "/v1/models" in loopback_hits
        assert env_proxy_hits == [], f"loopback probe leaked into env proxy: {env_proxy_hits}"

        # 2. Explicit proxy_origin MUST route external requests to explicit proxy, NOT env proxy.
        with open_http_client(5.0, proxy_origin=explicit_proxy_origin) as client:
            resp = client.get("http://example.invalid/weights.gguf")
            assert resp.status_code == 200 and resp.content == b"via-explicit-proxy"
        assert any("example.invalid/weights.gguf" in p for p in explicit_proxy_hits), (
            explicit_proxy_hits
        )
        assert env_proxy_hits == [], f"explicit proxy call leaked into env proxy: {env_proxy_hits}"
    finally:
        env_proxy_srv.shutdown()
        env_proxy_srv.server_close()
        explicit_proxy_srv.shutdown()
        explicit_proxy_srv.server_close()
        local_srv.shutdown()
        local_srv.server_close()
