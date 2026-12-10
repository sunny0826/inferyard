from __future__ import annotations

from inferyard.application.types import CommandResult
from inferyard.cli.device_output import format_result
from inferyard.platforms.hardware_recommendation import recommend_starter
from inferyard.platforms.polystrata_sizing import load_starter_catalog

GIB = 1024**3


def _hw(platform: str, ram_gb: int, disk_gb: int, *, gpu: dict | None = None, arch: str = "x64", **extra) -> dict:
    return {
        "platform": platform,
        "architecture": arch,
        "memory_total_bytes": ram_gb * GIB,
        "disk_free_bytes": disk_gb * GIB,
        "gpu": {"devices": [gpu] if gpu else []},
        **extra,
    }


def _darwin_m5_pro_64g() -> dict:
    return _hw(
        "Darwin", 64, 200, arch="arm64", apple_silicon=True, os_version="26.4",
        cpu_model="Apple M5 Pro", logical_cpus=18, memory_available_bytes=52 * GIB,
        xcode_clt_installed=False,
        gpu={"name": "Apple M5 Pro", "vendor": "apple", "metal_supported": True, "memory_kind": "shared_host"},
    )


def _windows_rtx4060_8g_16g() -> dict:
    return _hw(
        "Windows", 16, 150, cpu_model="12th Gen Intel Core i5-12400F", logical_cpus=12,
        memory_available_bytes=11 * GIB, page_file_total_bytes=8 * GIB,
        cpu_features={"avx2": True, "avx512": False},
        gpu={"name": "NVIDIA GeForce RTX 4060", "vendor": "nvidia", "memory_total_bytes": 8188 * 1024**2, "driver_version": "595.79", "compute_capability": "8.9"},
    )


def _linux_mx550_2g_39g() -> dict:
    return _hw(
        "Linux", 39, 180, cpu_model="12th Gen Intel Core i5-1240P", logical_cpus=16,
        memory_available_bytes=34 * GIB, cpu_features={"avx2": True, "avx512": False},
        gpu={"name": "NVIDIA GeForce MX550", "vendor": "nvidia", "memory_total_bytes": 2048 * 1024**2, "driver_version": "595.58", "compute_capability": "7.5"},
    )


def _windows_rtx5090_32g_128g() -> dict:
    return _hw(
        "Windows", 128, 500, cpu_model="AMD Ryzen 9 9950X", logical_cpus=32,
        memory_available_bytes=110 * GIB, page_file_total_bytes=32 * GIB,
        cpu_features={"avx2": True, "avx512": True},
        gpu={"name": "NVIDIA GeForce RTX 5090", "vendor": "nvidia", "memory_total_bytes": 32 * GIB, "driver_version": "595.79", "compute_capability": "12.0"},
    )


def test_recommend_starter_macos_m5_pro_64g_picks_benchmarked_mlx_and_vllm():
    rec = recommend_starter(_darwin_m5_pro_64g())
    assert (rec["status"], rec["engine"], rec["model_id"], rec["reason"]) == ("recommended", "mlx-lm", "model-gemma4-31b-mlx-4bit", "benchmark_hardware_fit")
    assert (rec["benchmark"]["passed"], rec["benchmark"]["total"], rec["benchmark"]["speed_tps"]) == (101, 120, 13.94)
    assert "xcode_clt_missing" not in rec["notes"] and rec["polystrata_models"]
    assert [a["model_id"] for a in rec["alternatives"]] == ["model-gemma4-26b-a4b-mlx-4bit", "model-qwen4-35b-a3b-ud-iq4xs", "model-qwen3.5-9b-mlx-4bit"]
    rec_32g = recommend_starter({**_darwin_m5_pro_64g(), "memory_total_bytes": 32 * GIB, "memory_available_bytes": 24 * GIB})
    assert any(a["engine"] == "vllm" and a["model_id"] == "model-gpt-oss-20b-mxfp4-q8" for a in rec_32g["alternatives"])


def test_recommend_starter_windows_rtx4060_8g_includes_llama_cpp_and_ninfer():
    rec = recommend_starter(_windows_rtx4060_8g_16g())
    assert (rec["status"], rec["engine"], rec["backend"], rec["model_id"], rec["recommended_context"], rec["reason"]) == (
        "recommended", "llama-cpp", "cuda", "model-qwen3-8b-q4km", 8192, "benchmark_hardware_fit",
    )
    assert rec["benchmark"]["speed_tps"] == 48.96
    assert (rec["gpu"]["compute_capability"], rec["gpu"]["driver_version"]) == ("8.9", "595.79")
    assert rec["recommended_args"] == ["-fa", "on", "-ctk", "q8_0", "-ctv", "q8_0", "--no-mmap"]
    assert "windows_page_file_low" not in rec["notes"]
    assert [a["model_id"] for a in rec["alternatives"]] == ["model-qwen3.5-9b-ud-q4kxl", "model-lfm2-8b-a1b-ud-q4kxl", "model-qwen3.5-4b-ninfer"]
    assert rec["alternatives"][2]["engine"] == "ninfer" and "benchmark" not in rec["alternatives"][2]


def test_recommend_starter_linux_mx550_2g_39g_picks_hybrid_offload_and_resident_light():
    rec = recommend_starter(_linux_mx550_2g_39g())
    assert (rec["status"], rec["engine"], rec["model_id"], rec["recommended_context"], rec["reason"]) == (
        "recommended", "llama-cpp", "model-lfm2-8b-a1b-q4km", 4096,
        "fallback_llama_cpp_insufficient_vram_for_polystrata",
    )
    assert "benchmark" not in rec
    assert [a["model_id"] for a in rec["alternatives"]] == ["model-gemma4-26b-a4b-ud-q4km", "model-qwen3.6-35b-a3b-ud-q4kxl", "model-qwen3-1.7b-q4km"]
    assert rec["alternatives"][2]["recommended_args"] == ["-ngl", "auto", "-fa", "on", "-ctk", "q8_0", "-ctv", "q8_0"]


def test_recommend_starter_cpu_high_vram_and_low_ram_hosts():
    rec = recommend_starter(_hw("Linux", 16, 80))
    assert (rec["backend"], rec["model_id"], rec["reason"]) == (
        "cpu", "model-lfm2-8b-a1b-q4km", "benchmark_hardware_fit",
    )
    assert (rec["benchmark"]["passed"], rec["benchmark"]["total"], rec["benchmark"]["speed_tps"]) == (49, 120, 18.9)
    assert "-ngl" not in rec.get("recommended_args", [])
    by_id = {alt["model_id"]: alt for alt in rec["alternatives"]}
    assert (by_id["model-qwen3-4b-q4km"]["benchmark"]["passed"], by_id["model-qwen3-4b-q4km"]["benchmark"]["speed_tps"]) == (61, 7.05)
    assert (by_id["model-qwen3-1.7b-q4km"]["benchmark"]["passed"], by_id["model-qwen3-1.7b-q4km"]["benchmark"]["speed_tps"]) == (39, 15.7)
    assert "recommended_args" not in by_id["model-qwen3-1.7b-q4km"]

    pc = recommend_starter(_windows_rtx5090_32g_128g())
    assert (pc["status"], pc["engine"], pc["model_id"], pc["reason"]) == ("recommended", "polystrata", "polystrata-qwen38-iq3-s", "polystrata_hardware_fit")
    assert "ninfer" in {alt["engine"] for alt in pc["alternatives"]}

    low = recommend_starter({**_hw("Linux", 1, 50), "memory_total_bytes": 512 * 1024**2})
    assert (low["status"], low["reason"]) == ("blocked", "insufficient_host_memory")


def test_device_output_human_formats_vllm_metal_and_benchmark_metrics():
    def _render(hw: dict, starter: dict) -> str:
        return format_result(
            CommandResult(
                command="device-check", status="inspected", completeness="complete",
                details={"hardware": hw, "models": [], "recommendation": {"reason": "no_local_model"}, "starter_recommendation": starter, "platform_capabilities": {"live_single_run": True, "live_experiments": True}},
            ),
            "human",
        )

    hw = {**_darwin_m5_pro_64g(), "memory_total_bytes": 32 * GIB, "memory_available_bytes": 24 * GIB}
    starter = recommend_starter(hw)
    vllm_alt = next(a for a in starter["alternatives"] if a["engine"] == "vllm")
    text = _render(hw, {**starter, **vllm_alt, "status": "recommended", "reason": "benchmark_hardware_fit"})
    assert "默认推荐：vllm-metal（GPU · Metal）· GPT-OSS-20B-MXFP4-Q8" in text
    assert "zh-core 得分 111/120（92.5%），输出吞吐 80.3 tok/s" in text
    assert "按硬件实测表现匹配推荐组合" in text

    win_hw = _windows_rtx4060_8g_16g()
    assert "推荐启动参数 -fa on -ctk q8_0 -ctv q8_0 --no-mmap" in _render(win_hw, recommend_starter(win_hw))


def test_starter_catalog_includes_benchmarked_qwen4_models_with_safe_args():
    fallback = {m["id"]: m for m in load_starter_catalog()["fallback_models"]}
    q4, q6 = fallback["model-qwen4-35b-a3b-q4km"], fallback["model-qwen4-35b-a3b-ud-q6kxl"]
    assert q4["recommended_args"] == q6["recommended_args"] == ["-fa", "on"]
    assert "--no-mmap" not in q4["recommended_args"] and "-ctk" not in q4["recommended_args"]
    assert (q4["benchmark"]["passed"], q4["benchmark"]["speed_metric"], q4["benchmark"]["speed_tps"]) == (115, "decode_tps", 62.99)
    assert (q6["benchmark"]["passed"], q6["benchmark"]["speed_tps"]) == (117, 51.69)
    assert q6["quality_rank"] > q4["quality_rank"]
