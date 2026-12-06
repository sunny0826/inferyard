from __future__ import annotations

import importlib.util
import json
from pathlib import Path
from types import SimpleNamespace

import pytest

from inferyard.adapters.lab_generation import GenerationDecoder, SIZE_REASON
from inferyard.adapters.local_engines.adapter import LocalEngineAdapter
from inferyard.adapters.native_observation import OpenAIGenerationDecoder
from inferyard.application.community import execute as execute_community
from inferyard.application.types import CommandRequest
from inferyard.cli.arguments import parser
from inferyard.cli.request import ArgumentError, build_request
from inferyard.config import community_candidates as cc
from inferyard.config.loader import load_config
from inferyard.config.local_engines import candidate as local_candidate
from inferyard.contracts.lab_observation_json import (
    MAX_GENERATION_WIRE_BYTES,
    MAX_RESPONSE_BYTES,
    LabProtocolError,
)
from inferyard.provisioning import preparation_io
from tests.factories import (
    candidate_request,
    create_polystrata_layout,
    write_built_installation,
    write_executable,
    write_gguf,
    write_json,
)


def _model_gguf(path: Path, *, context_length: int | None, arch: str = "qwen3") -> Path:
    return write_gguf(
        path,
        arch=arch,
        context_length=context_length,
        chat_template="{{ messages }}",
        payload=b"0" * 1024,
    )


@pytest.mark.parametrize(("reasoning_mode", "expected_effort"), [("off", "none"), ("on", "medium")])
def test_polystrata_request_body_maps_reasoning_mode(reasoning_mode: str, expected_effort: str) -> None:
    config = {
        "engine": {"family": "polystrata", "served_model": "demo-model"},
        "generation": {"temperature": 0, "max_tokens": 512, "reasoning_mode": reasoning_mode},
    }
    body = LocalEngineAdapter.request_body(config, "hi", stream=False)
    assert body["reasoning_effort"] == expected_effort and "chat_template_kwargs" not in body


def test_svg_pelican_context_and_token_budgets_scale_with_reasoning_and_model_limit(
    tmp_path: Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    monkeypatch.setattr(preparation_io, "native_platform", lambda: ("Darwin", "arm64"))
    exe = write_executable(tmp_path / "engines" / "llama-server")
    results = tmp_path / "results"
    results.mkdir()
    model_128k = _model_gguf(tmp_path / "models" / "Qwen4-128k.gguf", context_length=131072)
    model_8k = _model_gguf(tmp_path / "models" / "Small-8k.gguf", context_length=8192)

    def _create(model: Path, bundles: list[str], outs: list[str], mode: str):
        out_dirs = [tmp_path / name for name in outs]
        return local_candidate.create(
            CommandRequest(
                "config create",
                engine_path=exe,
                model_path=model,
                bundle_path=Path(bundles[0]),
                bundle_paths=[Path(b) for b in bundles],
                output_root=results,
                out=out_dirs[0],
                out_paths=out_dirs,
                reasoning_mode=mode,
            )
        )

    off_cfg = load_config(Path(_create(model_128k, ["zh-svg-pelican"], ["cand-svg-off"], "off")["candidate"])).config.to_dict()
    assert (off_cfg["conditions"]["context_size"], off_cfg["generation"]["max_tokens"], off_cfg["execution"]["timeout_seconds"]) == (8192, 7936, 600)

    batch_res = _create(model_128k, ["zh-core", "zh-svg-pelican"], ["cand-core-on", "cand-svg-on"], "on")
    core_cfg = load_config(Path(batch_res["candidates"][0]["candidate"])).config.to_dict()
    svg_cfg = load_config(Path(batch_res["candidates"][1]["candidate"])).config.to_dict()
    assert core_cfg["conditions"]["context_size"] == svg_cfg["conditions"]["context_size"] == 32768
    assert core_cfg["engine"]["startup_args"] == svg_cfg["engine"]["startup_args"]
    assert (core_cfg["generation"]["max_tokens"], core_cfg["execution"]["timeout_seconds"]) == (4096, 600)
    assert (svg_cfg["generation"]["max_tokens"], svg_cfg["execution"]["timeout_seconds"]) == (32512, 1200)

    core_only = load_config(Path(_create(model_128k, ["zh-core"], ["cand-core-only"], "on")["candidate"])).config.to_dict()
    assert (core_only["conditions"]["context_size"], core_only["generation"]["max_tokens"]) == (8192, 4096)

    small_cfg = load_config(Path(_create(model_8k, ["zh-svg-pelican"], ["cand-small-8k"], "on")["candidate"])).config.to_dict()
    assert (small_cfg["conditions"]["context_size"], small_cfg["generation"]["max_tokens"]) == (8192, 7936)


def test_generation_decoder_allows_multi_megabyte_sse_streams_up_to_wire_cap() -> None:
    decoder = OpenAIGenerationDecoder("0" * 32, "0" * 32, streaming=True, t_send_ns=1)
    chunk = (
        "data: "
        + json.dumps({
            "id": "chatcmpl-test", "object": "chat.completion.chunk", "model": "inferyard-local-model",
            "choices": [{"index": 0, "delta": {"reasoning_content": "x" * 200}, "finish_reason": None}],
        })
        + "\n\n"
    ).encode("utf-8")
    count = (MAX_RESPONSE_BYTES // len(chunk)) + 100
    for ts in range(10, 10 + count):
        decoder.feed(chunk, observed_ns=ts)
    decoder.feed(
        b'data: {"choices":[{"index":0,"delta":{"content":"<svg/>"},"finish_reason":"stop"}]}\n\ndata: [DONE]\n\n',
        observed_ns=11 + count,
    )
    result = decoder.finish(observed_ns=12 + count)
    assert result["content"] == "<svg/>" and len(result["reasoning"]) == count * 200

    overflow = GenerationDecoder("0" * 32, "0" * 32, streaming=False, t_send_ns=1)
    with pytest.raises(LabProtocolError, match=SIZE_REASON):
        overflow.feed(b"a" * (MAX_GENERATION_WIRE_BYTES + 1), observed_ns=2)


def test_cli_request_and_mlx_server_accept_32k_max_tokens(tmp_path: Path) -> None:
    base_argv = [
        "config", "create", "--engine", str(tmp_path / "llama-server"),
        "--model", str(tmp_path / "m.gguf"), "--results", str(tmp_path / "results"),
        "--bundle", "zh-svg-pelican", "--out", str(tmp_path / "out"), "--max-tokens",
    ]
    assert build_request(parser().parse_args([*base_argv, "32512"])).max_tokens == 32512
    with pytest.raises(ArgumentError, match="1..32768"):
        build_request(parser().parse_args([*base_argv, "32769"]))

    mlx_path = Path(__file__).parents[2] / "src/inferyard/data/engine_fit/mlx_server.py"
    spec = importlib.util.spec_from_file_location("test_mlx_server_mod", mlx_path)
    assert spec is not None and spec.loader is not None
    mlx_mod = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(mlx_mod)
    base_body = {
        "model": "m", "messages": [{"role": "user", "content": "hi"}],
        "max_tokens": 32512, "temperature": 0, "stream": True, "stream_options": {"include_usage": True},
    }
    assert mlx_mod.validate_request(base_body, "m") == ("hi", 32512)
    with pytest.raises(ValueError, match="invalid_request"):
        mlx_mod.validate_request({**base_body, "max_tokens": 32769}, "m")


def test_polystrata_strata_json_raises_context_for_pelican_without_downgrading(
    tmp_path: Path, monkeypatch
) -> None:
    """Real strata-*.json configs raise context for pelican (8K off / 32K on) without downgrading."""
    monkeypatch.setattr(preparation_io, "native_platform", lambda: ("Linux", "x64"))
    monkeypatch.setattr("inferyard.platforms.local_engines.detect_polystrata.platform", SimpleNamespace(system=lambda: "Linux"))
    monkeypatch.setattr(
        "inferyard.config.local_engines.candidate.environment_snapshot",
        lambda: {"ac_online": True, "platform": "Linux"},
    )

    root, py_exe, poly_exe, _ = create_polystrata_layout(tmp_path / "polystrata", build_json={"backend": "cpu"})
    inst_path = write_built_installation(tmp_path / "installation.json", "polystrata", py_exe, working_directory=root)
    gguf_128k = _model_gguf(tmp_path / "models" / "qwen35-128k.gguf", context_length=131072, arch="qwen35moe")
    gguf_8k = _model_gguf(tmp_path / "models" / "qwen35-8k.gguf", context_length=8192, arch="qwen35moe")

    def write_pack(name: str, gguf: Path, max_ctx: int | None) -> Path:
        args = ["--model", str(gguf)] + (["--max-context", str(max_ctx)] if max_ctx is not None else [])
        return write_json(tmp_path / "packs" / name, {"exe": str(poly_exe), "args": args, "cwd": str(root), "model_name": name})

    pack_no_ctx = write_pack("strata-default.json", gguf_128k, None)
    pack_8k_big = write_pack("strata-8k-big.json", gguf_128k, 8192)
    pack_16k_big = write_pack("strata-16k-big.json", gguf_128k, 16384)
    pack_8k_small = write_pack("strata-8k-small.json", gguf_8k, 8192)

    results = tmp_path / "results"
    results.mkdir()
    (tmp_path / "cands").mkdir()

    def make(pack: Path, bundle: str, mode: str | None, out_name: str):
        out_dir = tmp_path / "cands" / out_name
        res = local_candidate.create(
            candidate_request(
                installation=inst_path, model_path=pack, bundle_path=Path(bundle),
                out=out_dir, output_root=results, context_size=None, port=48890,
                reasoning_mode=mode, runtime_receipt=None, engine_path=None,
            )
        )
        assert res["candidate"], res
        cfg = load_config(out_dir / "candidate.toml").config.to_dict()
        derived_file = out_dir / "strata-candidate.json"
        derived = json.loads(derived_file.read_text(encoding="utf-8")) if derived_file.is_file() else None
        return cfg, derived

    cases = [
        (pack_no_ctx, "zh-core", "off", "core-off", 4096, None, None),
        (pack_no_ctx, "zh-svg-pelican", "off", "pel-off-default", 8192, 7936, "8192"),
        (pack_16k_big, "zh-svg-pelican", "off", "pel-off-16k", 16384, 8192, None),
        (pack_8k_big, "zh-svg-pelican", "on", "pel-on-big", 32768, 32512, "32768"),
        (pack_8k_small, "zh-svg-pelican", "on", "pel-on-small", 8192, 7936, None),
    ]
    for pack, bundle, mode, tag, want_ctx, want_max_tok, want_arg in cases:
        cfg, derived = make(pack, bundle, mode, tag)
        assert cfg["conditions"]["context_size"] == want_ctx
        if want_max_tok is not None:
            assert cfg["generation"]["max_tokens"] == want_max_tok
        if want_arg is not None:
            assert derived is not None
            assert derived["args"][derived["args"].index("--max-context") + 1] == want_arg


def test_community_preflight_entry_raises_context_for_thinking_pelican(tmp_path: Path, monkeypatch) -> None:
    """Public config create --preflight entry raises llama-server -c and max_tokens for pelican."""
    eng_dir = tmp_path / "engines"
    engine = write_executable(eng_dir / "llama-server", "#!/bin/sh\necho 'version: 10743 (adfffbe41)'\n")
    (eng_dir / "libggml-metal.dylib").write_bytes(b"metal")
    (eng_dir / "libggml.dylib").write_bytes(b"core")
    model_128k = _model_gguf(tmp_path / "models" / "Qwen4-128K.gguf", context_length=131072)
    model_8k = _model_gguf(tmp_path / "models" / "Small-8K.gguf", context_length=8192)
    results = tmp_path / "results"
    results.mkdir()
    (tmp_path / "out").mkdir()
    preflight = write_json(tmp_path / "device-preflight.json", {})

    monkeypatch.setattr(cc, "require_platform", lambda *args: ("Darwin", "arm64"))
    monkeypatch.setattr(cc, "query_version", lambda *args: {"stdout": "version: 10743 (adfffbe41)\n", "stderr": ""})
    monkeypatch.setattr("inferyard.platforms.identity.environment_snapshot", lambda: {"ac_online": True, "profile": "unknown", "platform": "Darwin"})

    for model, out_name, want_ctx, want_max_tok in ((model_128k, "big-on", 32768, 32512), (model_8k, "small-on", 8192, 7936)):
        selected = {
            "model_path": str(model), "model_name": model.name, "mode": "metal", "gpu_index": None,
            "gpu_name": "Apple M5", "estimated_gpu_memory_bytes": None, "min_available_memory_bytes": 1024**3,
            "min_disk_bytes": 5 * 1024**3, "context_size": 8192, "threads": 4, "reason": "unified_memory_fit_estimate",
        }
        monkeypatch.setattr(cc, "selected_preflight", lambda *args, _s=selected: dict(_s))
        monkeypatch.setattr(cc, "fresh_macos", lambda sel, _res: dict(sel))
        out_dir = tmp_path / "out" / out_name
        code, res = execute_community(
            CommandRequest(
                "config create", preflight=preflight, engine_path=engine, bundle_path=Path("zh-svg-pelican"),
                output_root=results, out=out_dir, port=48891, reasoning_mode="on",
            )
        )
        assert code == 0, res
        cfg = load_config(out_dir / "candidate.toml").config.to_dict()
        assert cfg["conditions"]["context_size"] == want_ctx
        assert cfg["generation"]["max_tokens"] == want_max_tok
        argv = cfg["engine"]["startup_args"]
        assert argv[argv.index("-c") + 1] == str(want_ctx)
