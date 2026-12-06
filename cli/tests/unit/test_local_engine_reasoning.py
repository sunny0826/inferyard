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


def _write_gguf(path: Path, *, context_length: int | None, arch: str = "qwen3") -> Path:
    meta: dict[str, str | int] = {
        "general.architecture": arch,
        "tokenizer.chat_template": "{{ messages }}",
    }
    if context_length is not None:
        meta[f"{arch}.context_length"] = context_length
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


def test_polystrata_strata_json_raises_context_for_pelican_without_downgrading(
    tmp_path: Path, monkeypatch
) -> None:
    """Real strata-*.json configs raise context for pelican (8K off / 32K on) without downgrading."""
    from types import SimpleNamespace

    from inferyard.contracts.validation import json_bytes
    from inferyard.platforms.local_engines.detect import build_installation

    monkeypatch.setattr(preparation_io, "native_platform", lambda: ("Linux", "x64"))
    # A Windows host must still validate this synthetic Linux layout as Linux, without
    # changing the host platform that other modules gate on.
    monkeypatch.setattr(
        "inferyard.platforms.local_engines.detect_polystrata.platform",
        SimpleNamespace(system=lambda: "Linux"),
    )
    monkeypatch.setattr(
        "inferyard.config.local_engines.candidate.environment_snapshot",
        lambda: {"ac_online": True, "platform": "Linux"},
    )

    root = tmp_path / "polystrata"
    (root / "serve").mkdir(parents=True)
    (root / "serve" / "server.py").write_text("print('strata')\n", encoding="utf-8")
    (root / "setup.py").write_text("print('setup')\n", encoding="utf-8")
    venv_dir = root / ".venv"
    venv_dir.mkdir()
    (venv_dir / "pyvenv.cfg").write_text("home = /usr/bin\n", encoding="utf-8")
    py_exe = venv_dir / "bin" / "python"
    py_exe.parent.mkdir(parents=True)
    py_exe.write_bytes(b"#!/bin/sh\n")
    py_exe.chmod(0o755)
    poly_exe = root / "engine-poly" / "strata-poly"
    poly_exe.parent.mkdir(parents=True)
    poly_exe.write_bytes(b"synthetic-engine")
    poly_exe.chmod(0o755)
    (poly_exe.parent / "BUILD.json").write_text('{"backend": "cpu"}', encoding="utf-8")
    (root / "data").mkdir()

    inst_path = tmp_path / "installation.json"
    inst_path.write_bytes(json_bytes(build_installation("polystrata", py_exe, working_directory=root)))

    gguf_128k = _write_gguf(
        tmp_path / "models" / "qwen35-128k.gguf", context_length=131072, arch="qwen35moe"
    )
    gguf_8k = _write_gguf(
        tmp_path / "models" / "qwen35-8k.gguf", context_length=8192, arch="qwen35moe"
    )

    def write_pack(name: str, gguf: Path, max_ctx: int | None) -> Path:
        args = ["--model", str(gguf)]
        if max_ctx is not None:
            args.extend(["--max-context", str(max_ctx)])
        pack = tmp_path / "packs" / name
        pack.parent.mkdir(parents=True, exist_ok=True)
        pack.write_text(
            json.dumps({"exe": str(poly_exe), "args": args, "cwd": str(root), "model_name": name}),
            encoding="utf-8",
        )
        return pack

    pack_no_ctx = write_pack("strata-default.json", gguf_128k, None)
    pack_8k_big = write_pack("strata-8k-big.json", gguf_128k, 8192)
    pack_16k_big = write_pack("strata-16k-big.json", gguf_128k, 16384)
    pack_8k_small = write_pack("strata-8k-small.json", gguf_8k, 8192)

    results = tmp_path / "results"
    results.mkdir()
    (tmp_path / "cands").mkdir()

    def make(pack: Path, bundle: str, mode: str | None, out_name: str):
        req = SimpleNamespace(
            installation=inst_path,
            runtime_receipt=None,
            engine_path=None,
            model_path=pack,
            bundle_path=Path(bundle),
            bundle_paths=[Path(bundle)],
            out=tmp_path / "cands" / out_name,
            out_paths=[tmp_path / "cands" / out_name],
            output_root=results,
            context_size=None,
            served_model=None,
            port=48890,
            server_pid=None,
            model_repo=None,
            model_revision=None,
            max_tokens=None,
            timeout_seconds=None,
            prompt_cache=None,
            reasoning_mode=mode,
            backend=None,
        )
        res = local_candidate.create(req)
        assert res["candidate"], res
        out_dir = tmp_path / "cands" / out_name
        cfg = load_config(out_dir / "candidate.toml").config.to_dict()
        derived_file = out_dir / "strata-candidate.json"
        derived = (
            json.loads(derived_file.read_text(encoding="utf-8")) if derived_file.is_file() else None
        )
        return cfg, derived

    cfg_core, _ = make(pack_no_ctx, "zh-core", "off", "core-off")
    assert cfg_core["conditions"]["context_size"] == 4096

    cfg_pel_off, derived_pel_off = make(pack_no_ctx, "zh-svg-pelican", "off", "pel-off-default")
    assert cfg_pel_off["conditions"]["context_size"] == 8192
    assert cfg_pel_off["generation"]["max_tokens"] == 7936
    assert derived_pel_off is not None
    assert derived_pel_off["args"][derived_pel_off["args"].index("--max-context") + 1] == "8192"

    cfg_pel_16k, _ = make(pack_16k_big, "zh-svg-pelican", "off", "pel-off-16k")
    assert cfg_pel_16k["conditions"]["context_size"] == 16384
    assert cfg_pel_16k["generation"]["max_tokens"] == 8192

    cfg_pel_on, derived_pel_on = make(pack_8k_big, "zh-svg-pelican", "on", "pel-on-big")
    assert cfg_pel_on["conditions"]["context_size"] == 32768
    assert cfg_pel_on["generation"]["max_tokens"] == 32512
    assert derived_pel_on is not None
    assert derived_pel_on["args"][derived_pel_on["args"].index("--max-context") + 1] == "32768"

    cfg_pel_small, _ = make(pack_8k_small, "zh-svg-pelican", "on", "pel-on-small")
    assert cfg_pel_small["conditions"]["context_size"] == 8192
    assert cfg_pel_small["generation"]["max_tokens"] == 7936


def test_community_preflight_entry_raises_context_for_thinking_pelican(
    tmp_path: Path, monkeypatch
) -> None:
    """Public config create --preflight entry raises llama-server -c and max_tokens for pelican."""
    from inferyard.application.community import execute as execute_community
    from inferyard.config import community_candidates as cc

    eng_dir = tmp_path / "engines"
    eng_dir.mkdir()
    engine = eng_dir / "llama-server"
    engine.write_text("#!/bin/sh\necho 'version: 10743 (adfffbe41)'\n", encoding="utf-8")
    engine.chmod(0o755)
    (eng_dir / "libggml-metal.dylib").write_bytes(b"metal")
    (eng_dir / "libggml.dylib").write_bytes(b"core")

    model_128k = _write_gguf(tmp_path / "models" / "Qwen4-128K.gguf", context_length=131072)
    model_8k = _write_gguf(tmp_path / "models" / "Small-8K.gguf", context_length=8192)
    results = tmp_path / "results"
    results.mkdir()
    (tmp_path / "out").mkdir()
    preflight = tmp_path / "device-preflight.json"
    preflight.write_text("{}", encoding="utf-8")

    monkeypatch.setattr(cc, "require_platform", lambda *args: ("Darwin", "arm64"))
    monkeypatch.setattr(
        cc, "query_version", lambda *args: {"stdout": "version: 10743 (adfffbe41)\n", "stderr": ""}
    )
    monkeypatch.setattr(
        "inferyard.platforms.identity.environment_snapshot",
        lambda: {"ac_online": True, "profile": "unknown", "platform": "Darwin"},
    )

    def run_preflight(model: Path, out_name: str, mode: str) -> dict:
        selected = {
            "model_path": str(model),
            "model_name": model.name,
            "mode": "metal",
            "gpu_index": None,
            "gpu_name": "Apple M5",
            "estimated_gpu_memory_bytes": None,
            "min_available_memory_bytes": 1024**3,
            "min_disk_bytes": 5 * 1024**3,
            "context_size": 8192,
            "threads": 4,
            "reason": "unified_memory_fit_estimate",
        }
        monkeypatch.setattr(cc, "selected_preflight", lambda *args: dict(selected))
        monkeypatch.setattr(cc, "fresh_macos", lambda sel, res: dict(sel))
        out_dir = tmp_path / "out" / out_name
        code, res = execute_community(
            CommandRequest(
                "config create",
                preflight=preflight,
                engine_path=engine,
                bundle_path=Path("zh-svg-pelican"),
                output_root=results,
                out=out_dir,
                port=48891,
                reasoning_mode=mode,
            )
        )
        assert code == 0, res
        return load_config(out_dir / "candidate.toml").config.to_dict()

    cfg_big = run_preflight(model_128k, "big-on", "on")
    assert cfg_big["conditions"]["context_size"] == 32768
    assert cfg_big["generation"]["max_tokens"] == 32512
    argv = cfg_big["engine"]["startup_args"]
    assert argv[argv.index("-c") + 1] == "32768"

    cfg_small = run_preflight(model_8k, "small-on", "on")
    assert cfg_small["conditions"]["context_size"] == 8192
    assert cfg_small["generation"]["max_tokens"] == 7936
    argv_small = cfg_small["engine"]["startup_args"]
    assert argv_small[argv_small.index("-c") + 1] == "8192"
