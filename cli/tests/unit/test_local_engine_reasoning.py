from __future__ import annotations

import json
import struct
from pathlib import Path

import pytest

from inferyard.adapters.lab_generation import GenerationDecoder, SIZE_REASON
from inferyard.adapters.local_engines.adapter import LocalEngineAdapter
from inferyard.adapters.native_observation import OpenAIGenerationDecoder
from inferyard.cli.arguments import parser
from inferyard.cli.request import ArgumentError, build_request
from inferyard.config.loader import load_config
from inferyard.config.local_engines import candidate as local_candidate
from inferyard.contracts.lab_observation_json import (
    MAX_GENERATION_WIRE_BYTES,
    MAX_RESPONSE_BYTES,
    LabProtocolError,
)
from inferyard.application.types import CommandRequest
from inferyard.provisioning import preparation_io


def _write_gguf(path: Path, *, context_length: int | None) -> Path:
    meta: dict[str, str | int] = {
        "general.architecture": "qwen3",
        "tokenizer.chat_template": "{{ messages }}",
    }
    if context_length is not None:
        meta["qwen3.context_length"] = context_length
    parts = [struct.pack("<4sIQQ", b"GGUF", 3, 1, len(meta))]
    for key, val in meta.items():
        kb = key.encode("utf-8")
        if isinstance(val, str):
            vb = val.encode("utf-8")
            parts.append(struct.pack("<Q", len(kb)) + kb + struct.pack("<IQ", 8, len(vb)) + vb)
        else:
            parts.append(struct.pack("<Q", len(kb)) + kb + struct.pack("<II", 4, val))
    parts.append(b"0" * 1024)
    path.parent.mkdir(parents=True, exist_ok=True)
    path.write_bytes(b"".join(parts))
    return path


def _make_llama_server(tmp_path: Path) -> Path:
    exe = tmp_path / "engines" / "llama-server"
    exe.parent.mkdir(parents=True, exist_ok=True)
    exe.write_bytes(b"#!/bin/sh\nexit 0\n")
    exe.chmod(0o755)
    return exe


@pytest.mark.parametrize(
    ("reasoning_mode", "expected_effort"),
    [("off", "none"), ("on", "medium")],
)
def test_polystrata_request_body_maps_reasoning_mode(
    reasoning_mode: str, expected_effort: str
) -> None:
    config = {
        "engine": {"family": "polystrata", "served_model": "demo-model"},
        "generation": {"temperature": 0, "max_tokens": 512, "reasoning_mode": reasoning_mode},
    }
    body = LocalEngineAdapter.request_body(config, "hi", stream=False)
    assert body["reasoning_effort"] == expected_effort
    assert "chat_template_kwargs" not in body


def test_svg_pelican_context_and_token_budgets_scale_with_reasoning_and_model_limit(
    tmp_path: Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    monkeypatch.setattr(preparation_io, "native_platform", lambda: ("Darwin", "arm64"))
    exe = _make_llama_server(tmp_path)
    results = tmp_path / "results"
    results.mkdir()

    model_128k = _write_gguf(tmp_path / "models" / "Qwen4-128k.gguf", context_length=131072)
    model_8k = _write_gguf(tmp_path / "models" / "Small-8k.gguf", context_length=8192)

    # 1. Thinking OFF on zh-svg-pelican keeps 8K context and allows 7936 tokens (8192 - 256 headroom).
    off_out = tmp_path / "cand-svg-off"
    off_res = local_candidate.create(
        CommandRequest(
            "config create",
            engine_path=exe,
            model_path=model_128k,
            bundle_path=Path("zh-svg-pelican"),
            bundle_paths=[Path("zh-svg-pelican")],
            output_root=results,
            out=off_out,
            out_paths=[off_out],
            reasoning_mode="off",
        )
    )
    off_cfg = load_config(Path(off_res["candidate"])).config.to_dict()
    assert off_cfg["conditions"]["context_size"] == 8192
    assert off_cfg["generation"]["max_tokens"] == 7936
    assert off_cfg["execution"]["timeout_seconds"] == 600

    # 2. Thinking ON on [zh-core, zh-svg-pelican] elevates shared batch context to 32K for 128K model.
    core_on_out = tmp_path / "cand-core-on"
    svg_on_out = tmp_path / "cand-svg-on"
    batch_res = local_candidate.create(
        CommandRequest(
            "config create",
            engine_path=exe,
            model_path=model_128k,
            bundle_path=Path("zh-core"),
            bundle_paths=[Path("zh-core"), Path("zh-svg-pelican")],
            output_root=results,
            out=core_on_out,
            out_paths=[core_on_out, svg_on_out],
            reasoning_mode="on",
        )
    )
    core_cfg = load_config(Path(batch_res["candidates"][0]["candidate"])).config.to_dict()
    svg_cfg = load_config(Path(batch_res["candidates"][1]["candidate"])).config.to_dict()
    assert core_cfg["conditions"]["context_size"] == 32768
    assert svg_cfg["conditions"]["context_size"] == 32768
    assert core_cfg["engine"]["startup_args"] == svg_cfg["engine"]["startup_args"]
    assert core_cfg["generation"]["max_tokens"] == 4096
    assert svg_cfg["generation"]["max_tokens"] == 32512
    assert core_cfg["execution"]["timeout_seconds"] == 600
    assert svg_cfg["execution"]["timeout_seconds"] == 1200

    # 3. Thinking ON on zh-core alone remains at 8K context.
    core_only_out = tmp_path / "cand-core-only"
    core_only = local_candidate.create(
        CommandRequest(
            "config create",
            engine_path=exe,
            model_path=model_128k,
            bundle_path=Path("zh-core"),
            bundle_paths=[Path("zh-core")],
            output_root=results,
            out=core_only_out,
            out_paths=[core_only_out],
            reasoning_mode="on",
        )
    )
    core_only_cfg = load_config(Path(core_only["candidate"])).config.to_dict()
    assert core_only_cfg["conditions"]["context_size"] == 8192
    assert core_only_cfg["generation"]["max_tokens"] == 4096

    # 4. Thinking ON on zh-svg-pelican with an 8K-context model clamps context to 8K.
    small_out = tmp_path / "cand-small-8k"
    small_res = local_candidate.create(
        CommandRequest(
            "config create",
            engine_path=exe,
            model_path=model_8k,
            bundle_path=Path("zh-svg-pelican"),
            bundle_paths=[Path("zh-svg-pelican")],
            output_root=results,
            out=small_out,
            out_paths=[small_out],
            reasoning_mode="on",
        )
    )
    small_cfg = load_config(Path(small_res["candidate"])).config.to_dict()
    assert small_cfg["conditions"]["context_size"] == 8192
    assert small_cfg["generation"]["max_tokens"] == 7936


def test_generation_decoder_allows_multi_megabyte_sse_streams_up_to_wire_cap() -> None:
    decoder = OpenAIGenerationDecoder("0" * 32, "0" * 32, streaming=True, t_send_ns=1)
    chunk = (
        "data: "
        + json.dumps(
            {
                "id": "chatcmpl-test",
                "object": "chat.completion.chunk",
                "model": "inferyard-local-model",
                "choices": [{"index": 0, "delta": {"reasoning_content": "x" * 200}, "finish_reason": None}],
            }
        )
        + "\n\n"
    ).encode("utf-8")
    # Exceed old 2 MiB MAX_RESPONSE_BYTES limit (simulating >8K SSE token chunks).
    count = (MAX_RESPONSE_BYTES // len(chunk)) + 100
    ts = 10
    for _ in range(count):
        decoder.feed(chunk, observed_ns=ts)
        ts += 1
    decoder.feed(
        b'data: {"choices":[{"index":0,"delta":{"content":"<svg/>"},"finish_reason":"stop"}]}\n\n'
        b"data: [DONE]\n\n",
        observed_ns=ts + 1,
    )
    result = decoder.finish(observed_ns=ts + 2)
    assert result["content"] == "<svg/>"
    assert len(result["reasoning"]) == count * 200

    # Exceeding MAX_GENERATION_WIRE_BYTES still fails cleanly with lab_generation_size.
    overflow = GenerationDecoder("0" * 32, "0" * 32, streaming=False, t_send_ns=1)
    with pytest.raises(LabProtocolError, match=SIZE_REASON):
        overflow.feed(b"a" * (MAX_GENERATION_WIRE_BYTES + 1), observed_ns=2)


def test_cli_request_and_mlx_server_accept_32k_max_tokens(tmp_path: Path) -> None:
    import importlib.util

    args = parser().parse_args(
        [
            "config",
            "create",
            "--engine",
            str(tmp_path / "llama-server"),
            "--model",
            str(tmp_path / "m.gguf"),
            "--results",
            str(tmp_path / "results"),
            "--bundle",
            "zh-svg-pelican",
            "--out",
            str(tmp_path / "out"),
            "--max-tokens",
            "32512",
        ]
    )
    req = build_request(args)
    assert req.max_tokens == 32512

    bad_args = parser().parse_args(
        [
            "config",
            "create",
            "--engine",
            str(tmp_path / "llama-server"),
            "--model",
            str(tmp_path / "m.gguf"),
            "--results",
            str(tmp_path / "results"),
            "--bundle",
            "zh-svg-pelican",
            "--out",
            str(tmp_path / "out"),
            "--max-tokens",
            "32769",
        ]
    )
    with pytest.raises(ArgumentError, match="1..32768"):
        build_request(bad_args)

    mlx_path = Path(__file__).parents[2] / "src/inferyard/data/engine_fit/mlx_server.py"
    spec = importlib.util.spec_from_file_location("test_mlx_server_mod", mlx_path)
    assert spec is not None and spec.loader is not None
    mlx_mod = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(mlx_mod)
    base_body = {
        "model": "m",
        "messages": [{"role": "user", "content": "hi"}],
        "max_tokens": 32512,
        "temperature": 0,
        "stream": True,
        "stream_options": {"include_usage": True},
    }
    assert mlx_mod.validate_request(base_body, "m") == ("hi", 32512)
    with pytest.raises(ValueError, match="invalid_request"):
        mlx_mod.validate_request({**base_body, "max_tokens": 32769}, "m")
