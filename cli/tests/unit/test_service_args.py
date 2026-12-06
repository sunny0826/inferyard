"""Unit tests for node service extra_args flag replacement."""

from inferyard.config.local_engines import launch
from inferyard.node.service_args import merge_extra_service_flags


def test_vllm_startup_defaults_to_040_gpu_memory_utilization() -> None:
    inst = {"family": "vllm", "working_directory": "/tmp"}
    args, _ = launch.startup(inst, "/tmp/model", "m", 8192, 48857, backend="metal")
    assert args.count("--gpu-memory-utilization") == 1
    assert args[args.index("--gpu-memory-utilization") + 1] == "0.40"


def test_merge_extra_service_flags_replaces_vllm_defaults_in_place() -> None:
    base = [
        "python",
        "-m",
        "vllm.entrypoints.openai.api_server",
        "--model",
        "/models/qwen",
        "--gpu-memory-utilization",
        "0.40",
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
