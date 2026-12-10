"""Tests for HF_ENDPOINT mirror routing and hf-mirror.com URL parsing."""

from __future__ import annotations

import httpx
import pytest

from inferyard.provisioning.model_resolve import parse_resolvable_source, resolve_model_url
from inferyard.provisioning.model_source import (
    DEFAULT_HF_ENDPOINT,
    build_file_download_url,
    build_tree_api_url,
    hf_endpoint_base,
    parse_directory_source,
    parse_source,
)

REV = "a" * 40


def test_hf_endpoint_base_validation(monkeypatch: pytest.MonkeyPatch) -> None:
    monkeypatch.delenv("HF_ENDPOINT", raising=False)
    assert hf_endpoint_base() == DEFAULT_HF_ENDPOINT

    monkeypatch.setenv("HF_ENDPOINT", "https://hf-mirror.com/")
    assert hf_endpoint_base() == "https://hf-mirror.com"

    monkeypatch.setenv("HF_ENDPOINT", "https://HF-Mirror.COM/prefix/")
    assert hf_endpoint_base() == "https://hf-mirror.com/prefix"

    for invalid in (
        "http://hf-mirror.com",
        "https://user:pass@hf-mirror.com",
        "https://hf-mirror.com?foo=1",
        "https://hf-mirror.com#frag",
        "https://hf-mirror.com:bad",
        "not-a-url",
    ):
        monkeypatch.setenv("HF_ENDPOINT", invalid)
        assert hf_endpoint_base() == DEFAULT_HF_ENDPOINT


def test_build_urls_respect_hf_endpoint(monkeypatch: pytest.MonkeyPatch) -> None:
    monkeypatch.setenv("HF_ENDPOINT", "https://hf-mirror.com")
    assert (
        build_file_download_url("huggingface", "org/model", REV, "dir/model.gguf")
        == f"https://hf-mirror.com/org/model/resolve/{REV}/dir/model.gguf"
    )
    assert (
        build_tree_api_url("huggingface", "org/model", REV, "sub")
        == f"https://hf-mirror.com/api/models/org/model/tree/{REV}/sub?recursive=true"
    )
    assert build_file_download_url("modelscope", "org/model", REV, "a.gguf").startswith(
        "https://modelscope.cn/"
    )


def test_parse_hf_mirror_urls_normalize_to_huggingface(monkeypatch: pytest.MonkeyPatch) -> None:
    monkeypatch.delenv("HF_ENDPOINT", raising=False)
    src = parse_source(f"https://hf-mirror.com/org/repo/blob/{REV}/weights.gguf")
    assert src.platform == "huggingface"
    assert src.host == "huggingface.co"

    dir_src = parse_directory_source(f"https://hf-mirror.com/org/repo/tree/{REV}")
    assert dir_src.platform == "huggingface"
    assert dir_src.pinned_url == f"https://huggingface.co/org/repo/tree/{REV}"

    resolvable = parse_resolvable_source("https://hf-mirror.com/org/repo/blob/main/weights.gguf")
    assert resolvable.platform == "huggingface"
    assert resolvable.ref == "main"


def test_resolve_model_url_uses_hf_endpoint_and_keeps_canonical_pinned_url(
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    monkeypatch.setenv("HF_ENDPOINT", "https://hf-mirror.com")
    monkeypatch.setenv("TEST_HF_TOKEN", "hf_secret_token")
    seen_requests: list[tuple[str, str, str | None]] = []

    def handler(request: httpx.Request) -> httpx.Response:
        seen_requests.append((request.method, str(request.url), request.headers.get("authorization")))
        if request.method == "GET" and "/api/models/org/repo/revision/main" in str(request.url):
            return httpx.Response(200, json={"sha": REV})
        if request.method == "HEAD":
            return httpx.Response(200, headers={"content-length": "12345"})
        return httpx.Response(404)

    with httpx.Client(transport=httpx.MockTransport(handler)) as client:
        resolved = resolve_model_url(
            "https://huggingface.co/org/repo/blob/main/weights.gguf",
            token_env="TEST_HF_TOKEN",
            client=client,
        )

    assert resolved["platform"] == "huggingface"
    assert resolved["pinned_url"] == f"https://huggingface.co/org/repo/blob/{REV}/weights.gguf"
    assert resolved["download_url"] == f"https://hf-mirror.com/org/repo/resolve/{REV}/weights.gguf"
    assert resolved["bytes"] == 12345
    assert seen_requests == [
        ("GET", "https://hf-mirror.com/api/models/org/repo/revision/main", "Bearer hf_secret_token"),
        ("HEAD", f"https://hf-mirror.com/org/repo/resolve/{REV}/weights.gguf", "Bearer hf_secret_token"),
    ]
