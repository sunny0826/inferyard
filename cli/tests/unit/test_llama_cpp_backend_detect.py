"""Unit tests for llama.cpp bundled shared-library backend detection."""

import json
from pathlib import Path
from types import SimpleNamespace

import pytest

from inferyard.adapters.prism import check_gpu_offload
from inferyard.config import serve_plan
from inferyard.config.local_engines import launch
from inferyard.config.local_engines.candidate import _infer_llama_cpp_backend
from inferyard.config.local_engines.candidate_batch import default_llama_cpp_backend
from inferyard.errors import PreflightError
from inferyard.platforms import device_gpu, device_macos, device_preflight
from tests.factories import write_installation


def _patch_gpu(monkeypatch, *, nvidia="observed", amd_win="unavailable", amd_linux="unavailable"):
    monkeypatch.setattr(device_preflight, "nvidia_snapshot", lambda: {"status": nvidia})
    monkeypatch.setattr(device_gpu, "amd_windows_snapshot", lambda: {"status": amd_win})
    monkeypatch.setattr(device_gpu, "amd_linux_snapshot", lambda: {"status": amd_linux})


def _serve_req(model: Path, out: Path, *, engine_path: Path | None = None, installation: Path | None = None):
    return SimpleNamespace(
        model_path=model, engine_path=engine_path, runtime_receipt=None,
        installation=installation, context_size=2048, port=48857, out=out,
    )


@pytest.mark.parametrize(
    ("libs", "want_default", "want_ngl99", "want_ngl0"),
    [
        (["ggml.dll", "ggml-cpu.dll"], "cpu", "cpu", None),
        (["ggml.dll", "ggml-cuda.dll"], "cuda", "cuda", "cpu"),
        ([], "cuda", None, None),
    ],
    ids=["win-cpu-dll", "win-cuda-dll", "win-static-fallback"],
)
def test_windows_dll_bundles_and_static_fallback(monkeypatch, tmp_path: Path, libs, want_default, want_ngl99, want_ngl0):
    eng_dir = tmp_path / "engine"
    eng_dir.mkdir(parents=True)
    exe = eng_dir / "llama-server.exe"
    exe.write_bytes(b"MZ")
    for lib in libs:
        (eng_dir / lib).write_bytes(b"dll")
    _patch_gpu(monkeypatch)
    assert default_llama_cpp_backend(exe, "Windows") == want_default
    if want_ngl99 is not None:
        assert _infer_llama_cpp_backend(["-ngl", "99"], "Windows", exe) == want_ngl99
    if want_ngl0 is not None:
        assert _infer_llama_cpp_backend(["-ngl", "0"], "Windows", exe) == want_ngl0


def test_linux_bin_lib_layout_distinguishes_cpu_cuda_and_hip(monkeypatch, tmp_path: Path):
    bin_dir, lib_dir = tmp_path / "llama-linux" / "bin", tmp_path / "llama-linux" / "lib"
    bin_dir.mkdir(parents=True)
    lib_dir.mkdir(parents=True)
    exe = bin_dir / "llama-server"
    exe.write_bytes(b"\x7fELF")
    (lib_dir / "libggml-cpu.so").write_bytes(b"so")
    _patch_gpu(monkeypatch, amd_linux="observed")
    assert default_llama_cpp_backend(exe, "Linux") == "cpu"
    (lib_dir / "libggml-hip.so").write_bytes(b"so")
    assert default_llama_cpp_backend(exe, "Linux") == "hip"
    (lib_dir / "libggml-cuda.so.0").write_bytes(b"so")
    assert default_llama_cpp_backend(exe, "Linux") == "cuda"


@pytest.mark.parametrize(
    ("libs", "system", "want_ngl"),
    [
        (["libggml-base.so", "libggml-cpu-x64.so", "libggml-cuda.so"], "Linux", "auto"),
        (["libggml-base.so", "libggml-cpu-x64.so"], "Linux", "0"),
        (["libggml-base.dylib", "libggml-metal.dylib"], "Darwin", "99"),
    ],
    ids=["linux-cuda", "linux-cpu", "darwin-metal"],
)
def test_community_serve_plan_offload_selection(monkeypatch, tmp_path: Path, libs, system, want_ngl):
    eng_dir = tmp_path / "engine"
    eng_dir.mkdir()
    exe = eng_dir / "llama-server"
    exe.write_bytes(b"\x7fELF")
    for name in libs:
        (eng_dir / name).write_bytes(b"so")
    model = tmp_path / "model.gguf"
    model.write_bytes(b"GGUF")
    monkeypatch.setattr(serve_plan, "_check_gguf_context", lambda _m, _c: {"general.name": "m"})
    monkeypatch.setattr(serve_plan.platform, "system", lambda: system)
    _patch_gpu(monkeypatch)
    monkeypatch.setattr("inferyard.config.local_engines.candidate_batch.darwin_confirmed_no_metal", lambda: False)
    argv = serve_plan.prepare(_serve_req(model, tmp_path / "out", engine_path=exe))["argv"]
    assert argv[argv.index("-ngl") + 1] == want_ngl


def test_prism_offload_check_accepts_auto_and_all_only_for_gpu_backends():
    for backend in ("cuda", "metal"):
        for value in ("auto", "all", "99"):
            check_gpu_offload(backend, value)
        for value in ("0", None, "bogus"):
            with pytest.raises(PreflightError, match=f"{backend}_offload_not_requested"):
                check_gpu_offload(backend, value)
    check_gpu_offload("cpu", "0")
    for value in ("auto", "all", "99", None):
        with pytest.raises(PreflightError, match="required_startup_option_unverified"):
            check_gpu_offload("cpu", value)


def test_darwin_virtualized_vm_without_metal_falls_back_to_cpu(monkeypatch, tmp_path: Path):
    eng_dir = tmp_path / "llama-mac"
    eng_dir.mkdir()
    exe = eng_dir / "llama-server"
    exe.write_bytes(b"\xcf\xfa\xed\xfe")
    (eng_dir / "libggml-metal.dylib").write_bytes(b"dylib")
    model = tmp_path / "model.gguf"
    model.write_bytes(b"GGUF")
    inst_file = write_installation(tmp_path / "installation.json", "llama-cpp", exe, working_directory=eng_dir, runtime_roots=[eng_dir])

    vm_profiler = json.dumps({"SPDisplaysDataType": [{"sppci_model": "Apple Paravirtual device"}]})
    monkeypatch.setattr(launch.platform, "system", lambda: "Darwin")
    monkeypatch.setattr(serve_plan.platform, "system", lambda: "Darwin")
    monkeypatch.setattr(serve_plan, "_check_gguf_context", lambda _m, _c: {"general.name": "m"})
    monkeypatch.setattr(device_macos, "query", lambda args, **_kw: ("1", None) if "hw.optional.arm64" in args else (vm_profiler, None))

    assert default_llama_cpp_backend(exe, "Darwin") == "cpu"
    assert _infer_llama_cpp_backend(["-ngl", "99"], "Darwin", exe) == "cpu"
    for req in (_serve_req(model, tmp_path / "out-engine", engine_path=exe), _serve_req(model, tmp_path / "out-inst", installation=inst_file)):
        argv = serve_plan.prepare(req)["argv"]
        assert argv[argv.index("-ngl") + 1] == "0"


def test_windows_vulkan_installation_serve_plan_preserves_auto_offload(monkeypatch, tmp_path: Path):
    eng_dir = tmp_path / "llama-win-vulkan"
    eng_dir.mkdir()
    exe = eng_dir / "llama-server.exe"
    exe.write_bytes(b"MZ")
    for dll in ("ggml.dll", "ggml-vulkan.dll"):
        (eng_dir / dll).write_bytes(b"dll")
    model = tmp_path / "model.gguf"
    model.write_bytes(b"GGUF")
    inst_file = write_installation(tmp_path / "installation.json", "llama-cpp", exe, working_directory=eng_dir, runtime_roots=[eng_dir])

    monkeypatch.setattr(serve_plan.platform, "system", lambda: "Windows")
    monkeypatch.setattr(launch.platform, "system", lambda: "Windows")
    monkeypatch.setattr(serve_plan, "_check_gguf_context", lambda _m, _c: {"general.name": "m"})
    _patch_gpu(monkeypatch, nvidia="unavailable")
    argv = serve_plan.prepare(_serve_req(model, tmp_path / "out-vulkan", installation=inst_file))["argv"]
    assert argv[argv.index("-ngl") + 1] == "auto"


def test_standalone_startup_uses_auto_only_for_discrete_gpus(monkeypatch):
    inst = {"family": "llama-cpp", "working_directory": "/tmp"}

    def ngl(system, backend, standalone=True):
        monkeypatch.setattr(launch.platform, "system", lambda: system)
        args, _ = launch.startup(
            inst,
            "/tmp/m.gguf",
            "m",
            2048,
            48857,
            options=launch.StartupOptions(backend=backend, standalone=standalone),
        )
        assert standalone != ("-np" in args or "--no-context-shift" in args)
        return args[args.index("-ngl") + 1]

    for system, backend, standalone, want in (
        ("Linux", "cuda", True, "auto"),
        ("Windows", "cuda", True, "auto"),
        ("Linux", "cpu", True, "0"),
        ("Darwin", "metal", True, "99"),
        ("Linux", "cuda", False, "99"),
    ):
        assert ngl(system, backend, standalone) == want
