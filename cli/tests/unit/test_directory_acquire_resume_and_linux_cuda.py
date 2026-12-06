"""Regression tests for directory model --resume integrity and Linux CUDA runtime preparation."""

from __future__ import annotations

import json
import os

import httpx
import pytest

from inferyard.node.download_manager import _engine_part_names
from inferyard.node.engine_ops import can_reuse_prepared_upgrade_dest
from inferyard.provisioning import engine_prepare
from inferyard.provisioning.http_client import open_http_client
from inferyard.provisioning.linux_cuda_runtime import (
    LINUX_CUDA_12_8_CUBLAS_URL,
    LINUX_CUDA_12_8_CUDART_URL,
    PRISM_LINUX_CUDA_12_8_URL,
    UPSTREAM_B12973_LINUX_CUDA_12_8_URL,
    normalize_runtime_specs,
)
from inferyard.provisioning.model_bundle_download import acquire_directory_model
from inferyard.provisioning.preparation_io import PreparationError
from inferyard.provisioning.transfer_progress import download_resumable_part, open_output_directory
from tests.factories import sha256_hex, tar_gz_bytes, write_executable, write_json, zip_bytes


def test_directory_acquire_resume_preserves_completed_parts_against_eof_200_zero_body(tmp_path):
    tree_url = f"https://modelscope.cn/HuggingFaceTB/SmolLM2-135M-Instruct/tree/{'a' * 40}"
    files = {
        "config.json": b'{"architectures":["LlamaForCausalLM"]}\n',
        "tokenizer_config.json": b'{"chat_template":"{{ messages }}"}\n',
        "model.safetensors": b"SAFETENSORS_HEADER_" + (b"x" * 4096),
    }
    fail_weights, past_eof_hits = True, []

    class _DropHalfStream(httpx.SyncByteStream):
        def __init__(self, partial: bytes):
            self._partial = partial

        def __iter__(self):
            yield self._partial
            raise httpx.ReadTimeout("connection dropped mid-weights")

    def handler(request: httpx.Request) -> httpx.Response:
        if request.url.path.endswith("/repo/files"):
            return httpx.Response(
                200,
                json={"Success": True, "Data": {"Files": [{"Type": "blob", "Path": rel, "Size": len(p), "Sha256": sha256_hex(p)} for rel, p in files.items()]}},
            )
        file_path = request.url.params.get("FilePath")
        assert file_path in files
        payload, raw_range = files[file_path], request.headers.get("Range")
        if raw_range and file_path != "model.safetensors":
            if int(raw_range.removeprefix("bytes=").split("-", 1)[0]) >= len(payload):
                past_eof_hits.append(file_path)
                return httpx.Response(200, content=b"")
        if file_path == "model.safetensors":
            if fail_weights:
                return httpx.Response(200, stream=_DropHalfStream(payload[:1024]), headers={"Content-Length": str(len(payload))})
            if raw_range:
                start_s, end_s = raw_range.removeprefix("bytes=").split("-", 1)
                start = int(start_s)
                end = (len(payload) - 1) if not end_s else min(int(end_s), len(payload) - 1)
                body = payload[start : end + 1]
                return httpx.Response(206, content=body, headers={"Content-Range": f"bytes {start}-{end}/{len(payload)}", "Content-Length": str(len(body))})
        return httpx.Response(200, content=payload, headers={"Content-Length": str(len(payload))})

    out_dir = tmp_path / "SmolLM2-135M-Instruct-HF"
    with open_http_client(30, transport=httpx.MockTransport(handler)) as client:
        with pytest.raises(PreparationError, match="model_acquire_incomplete"):
            acquire_directory_model(tree_url, out_dir, None, timeout_factory=httpx.Timeout, timeout_seconds=30, client=client, resume=True)
        assert (out_dir / "config.json.part").read_bytes() == files["config.json"]
        assert (out_dir / "model.safetensors.part").stat().st_size == 1024

        fail_weights = False
        result = acquire_directory_model(tree_url, out_dir, None, timeout_factory=httpx.Timeout, timeout_seconds=30, client=client, resume=True)

    assert past_eof_hits == [] and result["bytes"] == sum(len(v) for v in files.values())
    by_path = {e["path"]: e for e in json.loads((out_dir / "model-assets.json").read_text(encoding="utf-8"))["files"]}
    for rel, expected in files.items():
        assert (out_dir / rel).read_bytes() == expected
        assert (by_path[rel]["size"], by_path[rel]["sha256"]) == (len(expected), sha256_hex(expected))


def test_directory_acquire_rejects_empty_body_and_preserves_existing_part_on_shrunken_200(tmp_path):
    tree_url = f"https://huggingface.co/org/repo/tree/{'b' * 40}"

    def empty_handler(request: httpx.Request) -> httpx.Response:
        if "/api/models/" in request.url.path:
            return httpx.Response(200, json=[
                {"type": "file", "path": "config.json", "size": 32},
                {"type": "file", "path": "tokenizer.json", "size": 64},
                {"type": "file", "path": "model.safetensors", "size": 128},
            ])
        return httpx.Response(200, content=b"")

    out_dir = tmp_path / "broken-dir"
    with open_http_client(30, transport=httpx.MockTransport(empty_handler)) as client:
        with pytest.raises(PreparationError, match="model_acquire_incomplete"):
            acquire_directory_model(tree_url, out_dir, None, timeout_factory=httpx.Timeout, timeout_seconds=30, client=client, resume=True)
    assert not (out_dir / "config.json").exists() and not (out_dir / "model-assets.json").exists()

    part_dir = tmp_path / "partial"
    part_dir.mkdir()
    prior_bytes = b"already-downloaded-prefix-bytes"
    (part_dir / "weights.bin.part").write_bytes(prior_bytes)
    output = open_output_directory(part_dir, resume=True, allowed_parts={"weights.bin.part"}, final_names={"weights.bin"})

    class _EmptyChunkedStream(httpx.SyncByteStream):
        def __iter__(self):
            yield b""

    for handler in (
        lambda _req: httpx.Response(200, content=b"", headers={"Content-Length": "0"}),
        lambda _req: httpx.Response(200, stream=_EmptyChunkedStream()),
    ):
        with open_http_client(30, transport=httpx.MockTransport(handler)) as client:
            with pytest.raises(PreparationError, match="model_acquire_incomplete"):
                download_resumable_part(
                    client, "https://modelscope.cn/api/v1/models/org/repo/repo", output,
                    "weights.bin.part", incomplete_reason="model_acquire_incomplete", resume=True,
                )
        assert (part_dir / "weights.bin.part").read_bytes() == prior_bytes


def test_engine_prepare_extracts_linux_cuda_runtime_wheels_and_records_metadata(tmp_path, capsys):
    engine_url = "https://example.test/llama-bin-linux-cuda-12.8-x64.tar.gz"
    cudart_url = "https://example.test/nvidia_cuda_runtime_cu12-12.8.90.whl"
    cublas_url = "https://example.test/nvidia_cublas_cu12-12.8.5.5.whl"
    engine_payload = tar_gz_bytes([
        ("llama-b12232/llama-server", b"#!/bin/sh\nexit 0\n" + (b"#" * 2048), 0o755),
        ("llama-b12232/libggml-cuda.so", b"GGML_CUDA_SO", 0o755),
    ])
    cudart_payload = zip_bytes({"nvidia/cuda_runtime/lib/libcudart.so.12": b"CUDART_12_8_SO", "nvidia_cuda_runtime_cu12-12.8.90.dist-info/METADATA": b"Name: cudart\n"}, executable=True)
    cublas_payload = zip_bytes({"nvidia/cublas/lib/libcublas.so.12": b"CUBLAS_12_8_SO", "nvidia/cublas/lib/libcublasLt.so.12": b"CUBLASLT_12_8_SO"}, executable=True)
    routes = {engine_url: engine_payload, cudart_url: cudart_payload, cublas_url: cublas_payload}

    def handler(request: httpx.Request) -> httpx.Response:
        body = routes[str(request.url)]
        return httpx.Response(200, content=body, headers={"Content-Length": str(len(body))})

    out_dir = tmp_path / "cuda-engine"
    runtime_sources = [
        {"source_url": cudart_url, "expected_sha256": sha256_hex(cudart_payload)},
        {"source_url": cublas_url, "expected_sha256": sha256_hex(cublas_payload)},
    ]
    with open_http_client(30, transport=httpx.MockTransport(handler)) as client:
        details = engine_prepare.prepare(
            engine_url, out_dir, expected_sha256=sha256_hex(engine_payload),
            runtime_sources=runtime_sources, client=client, progress_stream=True, resume=True,
        )

    progress_events = [json.loads(line) for line in capsys.readouterr().err.splitlines() if line.startswith("{")]
    transfer_events = [ev for ev in progress_events if ev["stage"] in ("downloading", "verifying")]
    assert transfer_events and all(ev["total_bytes"] is None for ev in transfer_events)
    assert all(ev["total_bytes"] is None or ev["downloaded_bytes"] <= ev["total_bytes"] for ev in progress_events)

    bin_dir = out_dir / "llama-b12232"
    assert details["engine"] == str(bin_dir / "llama-server")
    assert (bin_dir / "libcudart.so.12").read_bytes() == b"CUDART_12_8_SO"
    assert (bin_dir / "libcublas.so.12").read_bytes() == b"CUBLAS_12_8_SO"
    assert (bin_dir / "libcublasLt.so.12").read_bytes() == b"CUBLASLT_12_8_SO"
    if os.name != "nt":
        assert os.access(bin_dir / "libcudart.so.12", os.X_OK)

    assert len(json.loads((out_dir / "engine-prepare.json").read_text(encoding="utf-8"))["runtime_archives"]) == 2
    assert can_reuse_prepared_upgrade_dest(out_dir, "llama-cpp", {"source_url": engine_url, "runtime_sources": runtime_sources})
    assert not can_reuse_prepared_upgrade_dest(out_dir, "llama-cpp", {"source_url": engine_url, "runtime_sources": [{"source_url": "https://example.test/other.whl"}]})


def test_prism_linux_cuda_12_8_auto_attaches_default_runtime_wheels_and_upgrade_check(tmp_path):
    expected_urls = [LINUX_CUDA_12_8_CUDART_URL, LINUX_CUDA_12_8_CUBLAS_URL]
    assert [s.source.url for s in normalize_runtime_specs(PRISM_LINUX_CUDA_12_8_URL)] == expected_urls
    assert [s.source.url for s in normalize_runtime_specs(UPSTREAM_B12973_LINUX_CUDA_12_8_URL)] == expected_urls
    explicit_specs = normalize_runtime_specs(PRISM_LINUX_CUDA_12_8_URL, runtime_url=expected_urls)
    assert all(s.known_bytes and s.known_bytes > 0 for s in explicit_specs)
    part_names = _engine_part_names({"source_url": PRISM_LINUX_CUDA_12_8_URL})
    assert len(part_names) == 3 and all(name.endswith(".part") for name in part_names)

    legacy_dir = tmp_path / "legacy-linux-cuda"
    exe = write_executable(legacy_dir / ("llama-server.exe" if os.name == "nt" else "llama-server"))
    write_json(
        legacy_dir / "engine-prepare.json",
        {"kind": "engine_prepare.v1", "source_url": PRISM_LINUX_CUDA_12_8_URL, "sha256": "5aeef1a6c543765a488920a771c4cde0931b95f4cb52dfa9aa3c7e0e106d329f", "engine": str(exe)},
    )
    assert not can_reuse_prepared_upgrade_dest(legacy_dir, "llama-cpp", {"source_url": PRISM_LINUX_CUDA_12_8_URL})


@pytest.mark.parametrize(
    ("listing", "slug", "want_cause"),
    [
        ([{"type": "file", "path": "../escape.safetensors", "size": 10}], "bad", "invalid_directory_entry"),
        ([{"type": "file", "path": "config.json", "size": 2}], "incomplete", "incomplete_model_directory"),
    ],
)
def test_acquire_directory_rejects_traversal_and_incomplete_tree(tmp_path, listing, slug, want_cause):
    from inferyard.provisioning.model_source_download import acquire

    sha = "73e3e38d981303bc594367cd910ea6eb48349da8"
    with httpx.Client(transport=httpx.MockTransport(lambda _r: httpx.Response(200, json=listing))) as client:
        with pytest.raises(PreparationError) as exc:
            acquire(f"https://huggingface.co/mlx-community/{slug}/tree/{sha}", tmp_path / slug, client=client)
        assert exc.value.details["failure_cause"] == want_cause
