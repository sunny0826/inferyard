"""Unit tests for macOS scutil proxy detection, bypass isolation, and download failure stages."""

from __future__ import annotations

import socket

import httpx
import pytest

import inferyard.provisioning.parallel_range as pr_mod
import inferyard.provisioning.system_proxy as sp_mod
from inferyard.provisioning.engine_source import acquire as acquire_engine
from inferyard.provisioning.http_client import open_http_client, validate_proxy_origin
from inferyard.provisioning.model_source_download import acquire as acquire_model
from inferyard.provisioning.preparation_io import PreparationError
from inferyard.provisioning.system_proxy import (
    detect_system_proxy_origin,
    parse_darwin_scutil_proxy,
    parse_no_proxy_mounts,
)

_DARWIN_SCUTIL_HTTPS_AND_HTTP = """<dictionary> {
  ExceptionsList : <array> {
    0 : 127.0.0.1
    1 : 192.168.0.0/16
    2 : *.local
    3 : <local>
    4 : 127.*
    5 : *.example.test
    6 : huggingface.co
  }
  HTTPEnable : 1
  HTTPPort : 7890
  HTTPProxy : 127.0.0.1
  HTTPSEnable : 1
  HTTPSPort : 7897
  HTTPSProxy : 127.0.0.1
  SOCKSEnable : 1
  SOCKSPort : 7897
  SOCKSProxy : 127.0.0.1
}
"""

_DARWIN_SCUTIL_HTTP_ONLY = """<dictionary> {
  HTTPEnable : 1
  HTTPPort : 8080
  HTTPProxy : ::1
  HTTPSEnable : 0
}
"""

_DARWIN_SCUTIL_DISABLED = """<dictionary> {
  HTTPEnable : 0
  HTTPSEnable : 0
  SOCKSEnable : 1
  SOCKSPort : 1080
  SOCKSProxy : 127.0.0.1
}
"""


def test_parse_darwin_scutil_proxy_formats_and_exceptions():
    origin, bypass = parse_darwin_scutil_proxy(_DARWIN_SCUTIL_HTTPS_AND_HTTP, validate_proxy_origin)
    assert origin == "http://127.0.0.1:7897"
    assert bypass == [
        "127.0.0.1", "192.168.0.0/16", "*.local", "<local>", "127.*", "*.example.test", "huggingface.co",
    ]

    http_only, http_bypass = parse_darwin_scutil_proxy(_DARWIN_SCUTIL_HTTP_ONLY, validate_proxy_origin)
    assert http_only == "http://[::1]:8080" and http_bypass == []

    assert parse_darwin_scutil_proxy(_DARWIN_SCUTIL_DISABLED, validate_proxy_origin) == (None, [])
    assert parse_darwin_scutil_proxy("", validate_proxy_origin) == (None, [])


def test_detect_system_proxy_falls_back_to_darwin_scutil_and_isolates_env_proxy(monkeypatch):
    with socket.socket(socket.AF_INET, socket.SOCK_STREAM) as listener:
        listener.bind(("127.0.0.1", 0))
        listener.listen(8)
        live_port = listener.getsockname()[1]
        live_proxy = f"http://127.0.0.1:{live_port}"
        scutil_raw = _DARWIN_SCUTIL_HTTPS_AND_HTTP.replace("7897", str(live_port))

        detected = detect_system_proxy_origin(
            validate_proxy_origin,
            environ={},
            windows_reader=lambda _: None,
            darwin_reader=lambda v: parse_darwin_scutil_proxy(scutil_raw, v)[0],
        )
        assert detected == live_proxy

        _, exceptions = parse_darwin_scutil_proxy(scutil_raw, validate_proxy_origin)
        bypass_all, mounts = parse_no_proxy_mounts(
            environ={},
            windows_override_reader=lambda: None,
            darwin_exceptions_reader=lambda: exceptions,
        )
        assert not bypass_all
        assert "all://*.local" in mounts and "all://*.example.test" in mounts
        assert "all://huggingface.co" in mounts and "all://*huggingface.co" not in mounts
        assert "all://127.0.0.1" in mounts and "all://localhost" in mounts
        assert all("127.*" not in key and "192.168.0.0/16" not in key for key in mounts)

        # When macOS scutil proxy is chosen, ExceptionsList applies exact bare-host + wildcard matching.
        for key in (
            "HTTPS_PROXY", "https_proxy", "HTTP_PROXY", "http_proxy",
            "ALL_PROXY", "all_proxy", "NO_PROXY", "no_proxy", "INFERYARD_NO_SYSTEM_PROXY",
        ):
            monkeypatch.delenv(key, raising=False)
        monkeypatch.setattr(sp_mod, "read_windows_registry_proxy", lambda _v: None)
        monkeypatch.setattr(sp_mod, "_query_darwin_scutil_proxy", lambda: scutil_raw)
        with open_http_client(10) as darwin_client:
            assert isinstance(darwin_client, httpx.Client)
            assert type(darwin_client._transport_for_url(httpx.URL("https://api.example.test/v1"))._pool).__name__ == "ConnectionPool"
            assert type(darwin_client._transport_for_url(httpx.URL("https://huggingface.co/model.gguf"))._pool).__name__ == "ConnectionPool"
            assert type(darwin_client._transport_for_url(httpx.URL("https://cdn.huggingface.co/model.gguf"))._pool).__name__ == "HTTPProxy"
            cidr_transport = darwin_client._transport_for_url(httpx.URL("https://192.168.42.7/archive.zip"))
            prefix_transport = darwin_client._transport_for_url(httpx.URL("https://127.0.1.5/archive.zip"))
            assert cidr_transport is darwin_client._transport and prefix_transport is darwin_client._transport
            assert type(cidr_transport._pool).__name__ == "ConnectionPool"
            assert type(darwin_client._transport_for_url(httpx.URL("https://203.0.113.5/archive.zip"))._pool).__name__ == "HTTPProxy"
        assert darwin_client.is_closed and len(darwin_client._transport._pool.connections) == 0

        # When explicit env HTTPS_PROXY is chosen, macOS ExceptionsList must NOT bypass huggingface.co or LAN CIDRs.
        monkeypatch.setenv("HTTPS_PROXY", live_proxy)
        with open_http_client(10) as env_client:
            assert type(env_client._transport_for_url(httpx.URL("https://huggingface.co/model.gguf"))._pool).__name__ == "HTTPProxy"
            assert type(env_client._transport_for_url(httpx.URL("https://api.example.test/v1"))._pool).__name__ == "HTTPProxy"
            assert type(env_client._transport_for_url(httpx.URL("https://192.168.42.7/archive.zip"))._pool).__name__ == "HTTPProxy"

        assert detect_system_proxy_origin(
            validate_proxy_origin,
            environ={"INFERYARD_NO_SYSTEM_PROXY": "1"},
            windows_reader=lambda _: None,
            darwin_reader=lambda v: parse_darwin_scutil_proxy(scutil_raw, v)[0],
        ) is None


def test_download_failure_stage_distinguishes_open_body_and_directory_listing(tmp_path, monkeypatch):
    monkeypatch.setattr(pr_mod._rw, "MAX_CHUNK_RETRIES", 0)
    rev = "a" * 40
    gguf_url = f"https://huggingface.co/org/repo/blob/{rev}/model.gguf"
    tree_url = f"https://huggingface.co/org/repo/tree/{rev}"

    def timeout_open(_req: httpx.Request) -> httpx.Response:
        raise httpx.ConnectTimeout("connect timed out")

    with open_http_client(10, transport=httpx.MockTransport(timeout_open)) as client:
        with pytest.raises(PreparationError) as open_exc:
            acquire_model(gguf_url, tmp_path / "open-timeout", client=client)
    assert open_exc.value.reason == "model_acquire_incomplete"
    assert open_exc.value.details == {"failure_stage": "download_open", "failure_cause": "network_timeout"}

    engine_url = "https://github.com/ggml-org/llama.cpp/releases/download/b12973/llama-b12973-bin-macos-arm64.tar.gz"
    with open_http_client(10, transport=httpx.MockTransport(timeout_open)) as client:
        with pytest.raises(PreparationError) as engine_open_exc:
            acquire_engine(engine_url, tmp_path / "engine-open-timeout", client=client)
    assert engine_open_exc.value.reason == "engine_acquire_incomplete"
    assert engine_open_exc.value.details == {"failure_stage": "download_open", "failure_cause": "network_timeout"}

    class _TimeoutBodyStream(httpx.SyncByteStream):
        def __iter__(self):
            yield b"GGUF"
            raise httpx.ReadTimeout("body stalled")

    def timeout_body(_req: httpx.Request) -> httpx.Response:
        return httpx.Response(
            206, stream=_TimeoutBodyStream(),
            headers={"Content-Range": "bytes 0-1023/1024", "Content-Length": "1024"},
        )

    with open_http_client(10, transport=httpx.MockTransport(timeout_body)) as client:
        with pytest.raises(PreparationError) as body_exc:
            acquire_model(gguf_url, tmp_path / "body-timeout", client=client)
    assert body_exc.value.reason == "model_acquire_incomplete"
    assert body_exc.value.details == {"failure_stage": "download_body", "failure_cause": "network_timeout"}

    def timeout_listing(_req: httpx.Request) -> httpx.Response:
        raise httpx.ReadTimeout("tree listing timed out")

    with open_http_client(10, transport=httpx.MockTransport(timeout_listing)) as client:
        with pytest.raises(PreparationError) as list_exc:
            acquire_model(tree_url, tmp_path / "tree-timeout", client=client)
    assert list_exc.value.reason == "model_acquire_incomplete"
    assert list_exc.value.details == {"failure_stage": "listing", "failure_cause": "network_timeout"}
