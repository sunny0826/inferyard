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


def _community_plan(monkeypatch, tmp_path: Path, libs: list[str], system: str) -> str:
    from types import SimpleNamespace

    from inferyard.config import serve_plan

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
    monkeypatch.setattr(device_preflight, "nvidia_snapshot", lambda: {"status": "observed"})
    monkeypatch.setattr(device_gpu, "amd_linux_snapshot", lambda: {"status": "unavailable"})
    monkeypatch.setattr(
        "inferyard.config.local_engines.candidate_batch.darwin_confirmed_no_metal",
        lambda: False,
    )
    req = SimpleNamespace(
        model_path=model, engine_path=exe, runtime_receipt=None, installation=None,
        context_size=2048, port=48857, out=tmp_path / "out",
    )
    argv = serve_plan.prepare(req)["argv"]
    return argv[argv.index("-ngl") + 1]


def test_community_serve_plan_offloads_linux_cuda_bundle(monkeypatch, tmp_path: Path):
    libs = ["libggml-base.so", "libggml-cpu-x64.so", "libggml-cuda.so"]
    assert _community_plan(monkeypatch, tmp_path, libs, "Linux") == "auto"


def test_community_serve_plan_keeps_linux_cpu_bundle_on_cpu(monkeypatch, tmp_path: Path):
    libs = ["libggml-base.so", "libggml-cpu-x64.so"]
    assert _community_plan(monkeypatch, tmp_path, libs, "Linux") == "0"


def test_prism_offload_check_accepts_auto_and_all_only_for_gpu_backends():
    import pytest

    from inferyard.adapters.prism import check_gpu_offload
    from inferyard.errors import PreflightError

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


def test_community_serve_plan_keeps_metal_layers_pinned(monkeypatch, tmp_path: Path):
    libs = ["libggml-base.dylib", "libggml-metal.dylib"]
    assert _community_plan(monkeypatch, tmp_path, libs, "Darwin") == "99"


def test_darwin_virtualized_vm_without_metal_falls_back_to_cpu(monkeypatch, tmp_path: Path):
    import json
    from types import SimpleNamespace

    from inferyard.config import serve_plan
    from inferyard.config.local_engines import launch
    from inferyard.platforms import device_macos

    eng_dir = tmp_path / "llama-mac"
    eng_dir.mkdir()
    exe = eng_dir / "llama-server"
    exe.write_bytes(b"\xcf\xfa\xed\xfe")
    (eng_dir / "libggml-metal.dylib").write_bytes(b"dylib")
    model = tmp_path / "model.gguf"
    model.write_bytes(b"GGUF")
    inst_file = tmp_path / "installation.json"
    inst_file.write_text(
        json.dumps(
            {
                "schema_version": 3,
                "definition": "local-engine-installation.v1",
                "family": "llama-cpp",
                "executable": str(exe),
                "working_directory": str(eng_dir),
                "runtime_roots": [str(eng_dir)],
                "environment": {},
            }
        ),
        encoding="utf-8",
    )

    vm_profiler = json.dumps(
        {"SPDisplaysDataType": [{"sppci_model": "Apple Paravirtual device"}]}
    )
    monkeypatch.setattr(launch.platform, "system", lambda: "Darwin")
    monkeypatch.setattr(serve_plan.platform, "system", lambda: "Darwin")
    monkeypatch.setattr(serve_plan, "_check_gguf_context", lambda _m, _c: {"general.name": "m"})
    monkeypatch.setattr(
        device_macos,
        "query",
        lambda args, **_kw: ("1", None)
        if "hw.optional.arm64" in args
        else (vm_profiler, None),
    )

    assert default_llama_cpp_backend(exe, "Darwin") == "cpu"
    assert _infer_llama_cpp_backend(["-ngl", "99"], "Darwin", exe) == "cpu"

    engine_plan = serve_plan.prepare(
        SimpleNamespace(
            model_path=model,
            engine_path=exe,
            runtime_receipt=None,
            installation=None,
            context_size=2048,
            port=48857,
            out=tmp_path / "out-engine",
        )
    )["argv"]
    assert engine_plan[engine_plan.index("-ngl") + 1] == "0"

    inst_plan = serve_plan.prepare(
        SimpleNamespace(
            model_path=model,
            engine_path=None,
            runtime_receipt=None,
            installation=inst_file,
            context_size=2048,
            port=48857,
            out=tmp_path / "out-inst",
        )
    )["argv"]
    assert inst_plan[inst_plan.index("-ngl") + 1] == "0"


def test_windows_vulkan_installation_serve_plan_preserves_auto_offload(
    monkeypatch, tmp_path: Path
):
    import json
    from types import SimpleNamespace

    from inferyard.config import serve_plan
    from inferyard.config.local_engines import launch

    eng_dir = tmp_path / "llama-win-vulkan"
    eng_dir.mkdir()
    exe = eng_dir / "llama-server.exe"
    exe.write_bytes(b"MZ")
    (eng_dir / "ggml.dll").write_bytes(b"dll")
    (eng_dir / "ggml-vulkan.dll").write_bytes(b"dll")
    model = tmp_path / "model.gguf"
    model.write_bytes(b"GGUF")
    inst_file = tmp_path / "installation.json"
    inst_file.write_text(
        json.dumps(
            {
                "schema_version": 3,
                "definition": "local-engine-installation.v1",
                "family": "llama-cpp",
                "executable": str(exe),
                "working_directory": str(eng_dir),
                "runtime_roots": [str(eng_dir)],
                "environment": {},
            }
        ),
        encoding="utf-8",
    )

    monkeypatch.setattr(serve_plan.platform, "system", lambda: "Windows")
    monkeypatch.setattr(launch.platform, "system", lambda: "Windows")
    monkeypatch.setattr(serve_plan, "_check_gguf_context", lambda _m, _c: {"general.name": "m"})
    monkeypatch.setattr(device_preflight, "nvidia_snapshot", lambda: {"status": "unavailable"})
    monkeypatch.setattr(device_gpu, "amd_windows_snapshot", lambda: {"status": "unavailable"})

    argv = serve_plan.prepare(
        SimpleNamespace(
            model_path=model,
            engine_path=None,
            runtime_receipt=None,
            installation=inst_file,
            context_size=2048,
            port=48857,
            out=tmp_path / "out-vulkan",
        )
    )["argv"]
    assert argv[argv.index("-ngl") + 1] == "auto"


def test_standalone_startup_uses_auto_only_for_discrete_gpus(monkeypatch):
    from inferyard.config.local_engines import launch

    inst = {"family": "llama-cpp", "working_directory": "/tmp"}

    def ngl(system, backend, standalone=True):
        monkeypatch.setattr(launch.platform, "system", lambda: system)
        args, _ = launch.startup(
            inst, "/tmp/m.gguf", "m", 2048, 48857, backend=backend, standalone=standalone
        )
        # Standalone services never get the measurement-only slot and context-shift flags.
        assert standalone != ("-np" in args or "--no-context-shift" in args)
        return args[args.index("-ngl") + 1]

    assert ngl("Linux", "cuda") == "auto"
    assert ngl("Windows", "cuda") == "auto"
    assert ngl("Linux", "cpu") == "0"
    assert ngl("Darwin", "metal") == "99"
    assert ngl("Linux", "cuda", standalone=False) == "99"
