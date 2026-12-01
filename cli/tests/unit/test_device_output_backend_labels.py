from inferyard.application.types import CommandResult
from inferyard.cli.device_output import format_result


def _device_result(selected_mode: str, starter_backend: str) -> CommandResult:
    return CommandResult(
        command="device-check",
        status="inspected",
        completeness="complete",
        details={
            "hardware": {
                "platform": "Darwin",
                "architecture": "arm64",
                "cpu_model": "Apple M3",
                "logical_cpus": 8,
                "memory_total_bytes": 16 * 1024**3,
                "memory_available_bytes": 10 * 1024**3,
                "disk_free_bytes": 100 * 1024**3,
                "gpu": {"devices": []},
            },
            "models": [],
            "recommendation": {
                "selected": {
                    "mode": selected_mode,
                    "model_name": "Qwen2.5-7B.gguf",
                    "model_path": "/models/Qwen2.5-7B.gguf",
                    "context_size": 4096,
                    "threads": 8,
                }
            },
            "starter_recommendation": {
                "status": "recommended",
                "engine": "llama-cpp",
                "backend": starter_backend,
                "model_title": "Qwen2.5-7B",
                "estimated_download_bytes": 4 * 1024**3,
                "reason": "best_fit",
            },
            "platform_capabilities": {"live_single_run": True, "live_experiments": True},
        },
    )


def test_device_output_distinguishes_cpu_and_gpu_backends():
    metal_text = format_result(_device_result("metal", "metal"), "human")
    assert "容量建议：GPU · Metal；" in metal_text
    assert "默认推荐：llama.cpp（GPU · Metal）" in metal_text

    cuda_text = format_result(_device_result("cuda", "cuda"), "human")
    assert "容量建议：GPU · CUDA；" in cuda_text
    assert "默认推荐：llama.cpp（GPU · CUDA）" in cuda_text

    cpu_text = format_result(_device_result("cpu", "cpu"), "human")
    assert "容量建议：CPU；" in cpu_text
    assert "默认推荐：llama.cpp（CPU）" in cpu_text


def test_infer_llama_cpp_backend_respects_darwin_zero_gpu_layers():
    from inferyard.config.local_engines.candidate import _infer_llama_cpp_backend

    assert _infer_llama_cpp_backend(["--n-gpu-layers", "0"], "Darwin") == "cpu"
    assert _infer_llama_cpp_backend(["-ngl", "0"], "Darwin") == "cpu"
    assert _infer_llama_cpp_backend(["--ctx-size", "4096"], "Darwin") == "metal"


def test_execution_backend_details_from_run_dir(tmp_path):
    import json

    from inferyard.application.execution import _backend_details_from_run_dir

    (tmp_path / "inputs.json").write_text(
        json.dumps(
            {
                "documents": {
                    "config": {
                        "payload": {"engine": {"backend": "cuda"}},
                    }
                }
            }
        ),
        encoding="utf-8",
    )
    assert _backend_details_from_run_dir(tmp_path) == {
        "compute_backend": "cuda",
        "compute_backend_label": "GPU · CUDA",
    }
