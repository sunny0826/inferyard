"""Unit tests for node service extra_args flag replacement."""

from inferyard.node.service_args import merge_extra_service_flags


def test_merge_extra_service_flags_replaces_vllm_defaults_in_place() -> None:
    base = [
        "python",
        "-m",
        "vllm.entrypoints.openai.api_server",
        "--model",
        "/models/qwen",
        "--gpu-memory-utilization",
        "0.20",
        "--max-num-seqs",
        "1",
    ]
    merged = merge_extra_service_flags(
        "vllm",
        base,
        ["--gpu-memory-utilization", "0.90", "--kv-cache-dtype", "fp8", "--max-num-seqs=64"],
    )
    assert merged.count("--gpu-memory-utilization") == 1
    assert merged[merged.index("--gpu-memory-utilization") + 1] == "0.90"
    assert merged.count("--max-num-seqs") == 1
    assert merged[merged.index("--max-num-seqs") + 1] == "64"
    assert "--kv-cache-dtype" in merged


def test_merge_extra_service_flags_preserves_bare_boolean_flag_before_next_flag() -> None:
    base = ["llama-server", "-m", "/models/m.gguf", "--n-gpu-layers", "99"]
    merged = merge_extra_service_flags(
        "llama-cpp",
        base,
        ["--flash-attn", "--ctx-shift", "-ngl", "-1"],
    )
    assert merged == [
        "llama-server",
        "-m",
        "/models/m.gguf",
        "--n-gpu-layers",
        "-1",
        "--flash-attn",
        "--ctx-shift",
    ]
