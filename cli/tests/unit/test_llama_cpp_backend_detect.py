"""Unit tests for llama.cpp bundled shared-library backend detection."""

from pathlib import Path

from inferyard.config.local_engines.candidate import _infer_llama_cpp_backend
from inferyard.config.local_engines.candidate_batch import default_llama_cpp_backend
from inferyard.platforms import device_gpu, device_preflight


def test_windows_cpu_dll_bundle_stays_cpu_even_with_nvidia_gpu(monkeypatch, tmp_path: Path):
    eng_dir = tmp_path / "llama-win-cpu" / "engine"
    eng_dir.mkdir(parents=True)
    exe = eng_dir / "llama-server.exe"
    exe.write_bytes(b"MZ")
    (eng_dir / "ggml.dll").write_bytes(b"dll")
    (eng_dir / "ggml-cpu.dll").write_bytes(b"dll")

    monkeypatch.setattr(device_preflight, "nvidia_snapshot", lambda: {"status": "observed"})
    monkeypatch.setattr(device_gpu, "amd_windows_snapshot", lambda: {"status": "unavailable"})

    assert default_llama_cpp_backend(exe, "Windows") == "cpu"
    assert _infer_llama_cpp_backend(["-ngl", "99"], "Windows", exe) == "cpu"


def test_windows_cuda_dll_bundle_selects_cuda_when_nvidia_observed(monkeypatch, tmp_path: Path):
    eng_dir = tmp_path / "llama-win-cuda" / "engine"
    eng_dir.mkdir(parents=True)
    exe = eng_dir / "llama-server.exe"
    exe.write_bytes(b"MZ")
    (eng_dir / "ggml.dll").write_bytes(b"dll")
    (eng_dir / "ggml-cuda.dll").write_bytes(b"dll")

    monkeypatch.setattr(device_preflight, "nvidia_snapshot", lambda: {"status": "observed"})
    monkeypatch.setattr(device_gpu, "amd_windows_snapshot", lambda: {"status": "unavailable"})

    assert default_llama_cpp_backend(exe, "Windows") == "cuda"
    assert _infer_llama_cpp_backend(["-ngl", "99"], "Windows", exe) == "cuda"
    assert _infer_llama_cpp_backend(["-ngl", "0"], "Windows", exe) == "cpu"


def test_linux_bin_lib_layout_distinguishes_cpu_cuda_and_hip(monkeypatch, tmp_path: Path):
    bin_dir = tmp_path / "llama-linux" / "bin"
    lib_dir = tmp_path / "llama-linux" / "lib"
    bin_dir.mkdir(parents=True)
    lib_dir.mkdir(parents=True)
    exe = bin_dir / "llama-server"
    exe.write_bytes(b"\x7fELF")
    (lib_dir / "libggml-cpu.so").write_bytes(b"so")

    monkeypatch.setattr(device_preflight, "nvidia_snapshot", lambda: {"status": "observed"})
    monkeypatch.setattr(device_gpu, "amd_linux_snapshot", lambda: {"status": "observed"})
    assert default_llama_cpp_backend(exe, "Linux") == "cpu"

    (lib_dir / "libggml-hip.so").write_bytes(b"so")
    assert default_llama_cpp_backend(exe, "Linux") == "hip"

    (lib_dir / "libggml-cuda.so.0").write_bytes(b"so")
    assert default_llama_cpp_backend(exe, "Linux") == "cuda"


def test_static_binary_without_ggml_libs_falls_back_to_hardware(monkeypatch, tmp_path: Path):
    exe = tmp_path / "llama-server.exe"
    exe.write_bytes(b"MZ")

    monkeypatch.setattr(device_preflight, "nvidia_snapshot", lambda: {"status": "observed"})
    monkeypatch.setattr(device_gpu, "amd_windows_snapshot", lambda: {"status": "unavailable"})

    assert default_llama_cpp_backend(exe, "Windows") == "cuda"
