from __future__ import annotations

from inferyard.application.types import CommandResult
from inferyard.cli.device_output import format_result
from inferyard.platforms.hardware_recommendation import recommend_starter

GIB = 1024**3


def _darwin_m5_pro_64g() -> dict:
    return {
        "platform": "Darwin",
        "architecture": "arm64",
        "apple_silicon": True,
        "os_version": "26.4",
        "cpu_model": "Apple M5 Pro",
        "logical_cpus": 18,
        "memory_total_bytes": 64 * GIB,
        "memory_available_bytes": 52 * GIB,
        "disk_free_bytes": 200 * GIB,
        "xcode_clt_installed": False,
        "gpu": {
            "devices": [
                {
                    "name": "Apple M5 Pro",
                    "vendor": "apple",
                    "metal_supported": True,
                    "memory_kind": "shared_host",
                }
            ]
        },
    }


def _windows_rtx4060_8g_16g() -> dict:
    return {
        "platform": "Windows",
        "architecture": "x64",
        "cpu_model": "12th Gen Intel Core i5-12400F",
        "logical_cpus": 12,
        "memory_total_bytes": 16 * GIB,
        "memory_available_bytes": 11 * GIB,
        "disk_free_bytes": 150 * GIB,
        "page_file_total_bytes": 8 * GIB,
        "cpu_features": {"avx2": True, "avx512": False},
        "gpu": {
            "devices": [
                {
                    "name": "NVIDIA GeForce RTX 4060",
                    "vendor": "nvidia",
                    "memory_total_bytes": 8188 * 1024**2,
                    "driver_version": "595.79",
                    "compute_capability": "8.9",
                }
            ]
        },
    }


def _linux_mx550_2g_39g() -> dict:
    return {
        "platform": "Linux",
        "architecture": "x64",
        "cpu_model": "12th Gen Intel Core i5-1240P",
        "logical_cpus": 16,
        "memory_total_bytes": 39 * GIB,
        "memory_available_bytes": 34 * GIB,
        "disk_free_bytes": 180 * GIB,
        "cpu_features": {"avx2": True, "avx512": False},
        "gpu": {
            "devices": [
                {
                    "name": "NVIDIA GeForce MX550",
                    "vendor": "nvidia",
                    "memory_total_bytes": 2048 * 1024**2,
                    "driver_version": "595.58",
                    "compute_capability": "7.5",
                }
            ]
        },
    }


def _windows_rtx5090_32g_128g() -> dict:
    return {
        "platform": "Windows",
        "architecture": "x64",
        "cpu_model": "AMD Ryzen 9 9950X",
        "logical_cpus": 32,
        "memory_total_bytes": 128 * GIB,
        "memory_available_bytes": 110 * GIB,
        "disk_free_bytes": 500 * GIB,
        "page_file_total_bytes": 32 * GIB,
        "cpu_features": {"avx2": True, "avx512": True},
        "gpu": {
            "devices": [
                {
                    "name": "NVIDIA GeForce RTX 5090",
                    "vendor": "nvidia",
                    "memory_total_bytes": 32 * GIB,
                    "driver_version": "595.79",
                    "compute_capability": "12.0",
                }
            ]
        },
    }


def test_recommend_starter_macos_m5_pro_64g_picks_benchmarked_mlx_and_vllm():
    rec = recommend_starter(_darwin_m5_pro_64g())
    assert rec["status"] == "recommended"
    assert rec["engine"] == "mlx-lm"
    assert rec["model_id"] == "model-qwen3.6-35b-a3b-mlx-8bit"
    assert rec["reason"] == "benchmark_hardware_fit"
    assert rec["benchmark"]["passed"] == 104
    assert rec["benchmark"]["total"] == 120
    assert rec["benchmark"]["speed_tps"] == 30.59
    assert "xcode_clt_missing" not in rec["notes"]

    alt_ids = [alt["model_id"] for alt in rec["alternatives"]]
    assert alt_ids == [
        "model-qwen3.8-27b-mlx-4bit",
        "model-gpt-oss-20b-mxfp4-q8",
        "model-qwen3.5-9b-mlx-4bit",
    ]
    assert rec["alternatives"][1]["engine"] == "vllm"
    assert rec["polystrata_models"]


def test_recommend_starter_windows_rtx4060_8g_includes_llama_cpp_and_ninfer():
    rec = recommend_starter(_windows_rtx4060_8g_16g())
    assert rec["status"] == "recommended"
    assert rec["engine"] == "llama-cpp"
    assert rec["backend"] == "cuda"
    assert rec["model_id"] == "model-qwen3-8b-q4km"
    assert rec["recommended_context"] == 8192
    assert rec["benchmark"]["speed_tps"] == 48.3
    assert rec["reason"] == "benchmark_hardware_fit"
    assert rec["gpu"]["compute_capability"] == "8.9"
    assert rec["gpu"]["driver_version"] == "595.79"
    assert rec["recommended_args"] == ["-fa", "on", "-ctk", "q8_0", "-ctv", "q8_0", "--no-mmap"]
    assert "windows_page_file_low" not in rec["notes"]

    alt_ids = [alt["model_id"] for alt in rec["alternatives"]]
    assert alt_ids == [
        "model-qwen3.5-9b-ud-q4kxl",
        "model-lfm2-8b-a1b-ud-q4kxl",
        "model-qwen3.5-4b-ninfer",
    ]
    assert rec["alternatives"][2]["engine"] == "ninfer"
    assert "benchmark" not in rec["alternatives"][2]


def test_recommend_starter_linux_mx550_2g_39g_picks_hybrid_offload_and_resident_light():
    rec = recommend_starter(_linux_mx550_2g_39g())
    assert rec["status"] == "recommended"
    assert rec["engine"] == "llama-cpp"
    assert rec["model_id"] == "model-lfm2-8b-a1b-q4km"
    assert rec["recommended_context"] == 4096
    assert rec["reason"] == "benchmark_hardware_fit"
    assert rec["benchmark"]["passed"] == 95

    alt_ids = [alt["model_id"] for alt in rec["alternatives"]]
    assert alt_ids == [
        "model-gemma4-26b-a4b-ud-q4km",
        "model-qwen3.6-35b-a3b-ud-q4kxl",
        "model-qwen3-1.7b-q4km",
    ]
    assert rec["alternatives"][2]["recommended_args"] == [
        "-ngl",
        "auto",
        "-fa",
        "on",
        "-ctk",
        "q8_0",
        "-ctv",
        "q8_0",
    ]


def test_recommend_starter_cpu_host_uses_cpu_benchmarks_without_gpu_flags():
    cpu_host = {
        "platform": "Linux",
        "architecture": "x64",
        "memory_total_bytes": 16 * GIB,
        "disk_free_bytes": 80 * GIB,
        "gpu": {"devices": []},
    }
    rec = recommend_starter(cpu_host)
    assert rec["backend"] == "cpu"
    assert rec["model_id"] == "model-lfm2-8b-a1b-q4km"
    assert rec["benchmark"]["passed"] == 93
    assert rec["benchmark"]["speed_tps"] == 20.87
    assert "-ngl" not in rec.get("recommended_args", [])
    by_id = {alt["model_id"]: alt for alt in rec["alternatives"]}
    assert "benchmark" not in by_id["model-qwen3-4b-q4km"]
    assert "recommended_args" not in by_id["model-qwen3-1.7b-q4km"]


def test_recommend_starter_high_vram_pc_retains_polystrata_primary():
    rec = recommend_starter(_windows_rtx5090_32g_128g())
    assert rec["status"] == "recommended"
    assert rec["engine"] == "polystrata"
    assert rec["model_id"] == "polystrata-qwen38-iq3-s"
    assert rec["reason"] == "polystrata_hardware_fit"
    alt_engines = {alt["engine"] for alt in rec["alternatives"]}
    assert "ninfer" in alt_engines


def test_recommend_starter_blocks_when_ram_or_disk_insufficient():
    low_ram = {
        "platform": "Linux",
        "architecture": "x64",
        "memory_total_bytes": 512 * 1024**2,
        "disk_free_bytes": 50 * GIB,
        "gpu": {"devices": []},
    }
    blocked = recommend_starter(low_ram)
    assert blocked["status"] == "blocked"
    assert blocked["reason"] == "insufficient_host_memory"


def test_device_output_human_formats_vllm_metal_and_benchmark_metrics():
    hw = _darwin_m5_pro_64g()
    starter = recommend_starter(hw)
    vllm_starter = {
        **starter,
        **starter["alternatives"][1],
        "status": "recommended",
        "reason": "benchmark_hardware_fit",
    }
    res = CommandResult(
        command="device-check",
        status="inspected",
        completeness="complete",
        details={
            "hardware": hw,
            "models": [],
            "recommendation": {"reason": "no_local_model"},
            "starter_recommendation": vllm_starter,
            "platform_capabilities": {"live_single_run": True, "live_experiments": True},
        },
    )
    text = format_result(res, "human")
    assert "默认推荐：vllm-metal（GPU · Metal）· GPT-OSS-20B-MXFP4-Q8" in text
    assert "zh-core 得分 102/120（85.0%），输出吞吐 69.0 tok/s" in text
    assert "按硬件实测表现匹配推荐组合" in text

    win_hw = _windows_rtx4060_8g_16g()
    win_res = CommandResult(
        command="device-check",
        status="inspected",
        completeness="complete",
        details={
            "hardware": win_hw,
            "models": [],
            "recommendation": {"reason": "no_local_model"},
            "starter_recommendation": recommend_starter(win_hw),
            "platform_capabilities": {"live_single_run": True, "live_experiments": True},
        },
    )
    win_text = format_result(win_res, "human")
    assert "推荐启动参数 -fa on -ctk q8_0 -ctv q8_0 --no-mmap" in win_text


def test_starter_catalog_includes_benchmarked_qwen4_models_with_safe_args():
    from inferyard.platforms.polystrata_sizing import load_starter_catalog

    fallback = {m["id"]: m for m in load_starter_catalog()["fallback_models"]}
    q4 = fallback["model-qwen4-35b-a3b-q4km"]
    q6 = fallback["model-qwen4-35b-a3b-ud-q6kxl"]
    assert q4["recommended_args"] == ["-fa", "on"]
    assert q6["recommended_args"] == ["-fa", "on"]
    assert "--no-mmap" not in q4["recommended_args"]
    assert "-ctk" not in q4["recommended_args"]
    assert q4["benchmark"]["passed"] == 103
    assert q4["benchmark"]["speed_metric"] == "decode_tps"
    assert q4["benchmark"]["speed_tps"] == 64.03
    assert q6["benchmark"]["passed"] == 103
    assert q6["benchmark"]["speed_tps"] == 53.27
    assert q4["quality_rank"] > q6["quality_rank"]
