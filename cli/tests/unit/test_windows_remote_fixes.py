"""Regression tests for Windows/Linux remote node and llama-cpp fixes."""

from types import SimpleNamespace

import pytest

from inferyard.contracts.engine_profiles import LOCAL_ADAPTER, LOCAL_CONFIG
from inferyard.contracts.local_engines import validate_config
from inferyard.errors import ContractError, PreflightError
from inferyard.node import discovery
from inferyard.platforms.local_engines.installation import check_family_platform


def _minimal_local_config(family: str, backend: str) -> dict:
    is_dir = family == "mlx-lm"
    return {
        "definition": LOCAL_CONFIG,
        "engine": {
            "family": family,
            "adapter": LOCAL_ADAPTER,
            "backend": backend,
            "installation_path": "/tmp/installation.json",
            "working_directory": "/tmp",
            "environment": {},
        },
        "model": {
            "kind": "directory" if is_dir else "gguf",
            "local_path": "/tmp/model" if is_dir else "/tmp/model.gguf",
            "template_path": "/tmp/template.jinja",
        },
        "generation": {"max_tokens": 256},
        "conditions": {"model_loaded": True, "context_size": 2048},
        "endpoint": {"url": "http://127.0.0.1:48857"},
        "bundle": {"path": "/tmp/bundle.json"},
        "environment": {},
    }


@pytest.mark.parametrize("backend", ["cpu", "cuda", "metal"])
def test_llama_cpp_allows_cross_platform_backends(backend: str):
    validate_config(_minimal_local_config("llama-cpp", backend))


def test_mlx_lm_still_requires_metal_backend():
    with pytest.raises(ContractError, match="metal backend"):
        validate_config(_minimal_local_config("mlx-lm", "cpu"))


@pytest.mark.parametrize(
    ("system", "machine"),
    [("Darwin", "arm64"), ("Windows", "AMD64"), ("Linux", "x86_64")],
)
def test_check_family_platform_allows_llama_cpp_cross_platform(monkeypatch, system, machine):
    monkeypatch.setattr("platform.system", lambda: system)
    monkeypatch.setattr("platform.machine", lambda: machine)
    check_family_platform("llama-cpp")


def test_check_family_platform_rejects_unsupported_arch(monkeypatch):
    monkeypatch.setattr("platform.system", lambda: "Windows")
    monkeypatch.setattr("platform.machine", lambda: "arm64")
    with pytest.raises(PreflightError, match="local_engine_platform_unsupported"):
        check_family_platform("llama-cpp")


def test_discovery_filters_tun_and_keeps_active_lan_broadcasts(monkeypatch):
    fake_addrs = {
        "tun0": [
            SimpleNamespace(family=2, address="172.19.0.1", netmask="255.255.255.0", broadcast=None)
        ],
        "Wintun Userspace Tunnel": [
            SimpleNamespace(family=2, address="10.0.0.2", netmask="255.255.255.0", broadcast=None)
        ],
        "WLAN": [
            SimpleNamespace(
                family=2, address="192.168.1.112", netmask="255.255.255.0", broadcast=None
            )
        ],
        "Loopback": [
            SimpleNamespace(family=2, address="127.0.0.1", netmask="255.0.0.0", broadcast=None)
        ],
    }
    fake_stats = {
        "tun0": SimpleNamespace(isup=True),
        "Wintun Userspace Tunnel": SimpleNamespace(isup=True),
        "WLAN": SimpleNamespace(isup=True),
        "Loopback": SimpleNamespace(isup=True),
    }
    monkeypatch.setattr(discovery.psutil, "net_if_addrs", lambda: fake_addrs)
    monkeypatch.setattr(discovery.psutil, "net_if_stats", lambda: fake_stats)
    monkeypatch.setattr(discovery.socket, "AF_INET", 2)

    pairs = discovery._active_lan_ipv4_broadcasts()
    assert pairs == [("192.168.1.112", "192.168.1.255")]


def test_serve_plan_community_includes_metrics_flag(tmp_path, monkeypatch):
    from inferyard.config import serve_plan

    model = tmp_path / "model.gguf"
    model.write_bytes(b"GGUF")
    engine = tmp_path / "llama-server"
    engine.write_text("#!/bin/sh\n", encoding="utf-8")
    monkeypatch.setattr(
        serve_plan,
        "_check_gguf_context",
        lambda _model, _ctx: {"general.name": "SmolLM2"},
    )
    req = SimpleNamespace(
        model_path=model,
        engine_path=engine,
        runtime_receipt=None,
        installation=None,
        context_size=2048,
        port=48857,
        out=tmp_path / "out",
    )
    plan = serve_plan.prepare(req)
    assert "--metrics" in plan["argv"]


def test_llama_cpp_backend_inference_and_cpu_launch_args(monkeypatch):
    from inferyard.config.local_engines.candidate import _infer_llama_cpp_backend
    from inferyard.config.local_engines.launch import startup

    monkeypatch.setattr(
        "inferyard.platforms.device_preflight.nvidia_snapshot",
        lambda: {"status": "observed", "devices": [{"name": "RTX 4060"}]},
    )
    assert _infer_llama_cpp_backend(["-m", "m.gguf", "-ngl", "0"], "Windows") == "cpu"
    assert _infer_llama_cpp_backend(["-m", "m.gguf", "-ngl", "999"], "Windows") == "cuda"
    assert _infer_llama_cpp_backend(["-m", "m.gguf", "--gpu-layers", "99"], "Windows") == "cuda"
    assert _infer_llama_cpp_backend(["-m", "m.gguf", "--n-gpu-layers=99"], "Linux") == "cuda"
    assert _infer_llama_cpp_backend(["-m", "m.gguf", "-ngl", "0"], "Darwin") == "cpu"
    assert _infer_llama_cpp_backend(["-m", "m.gguf"], "Darwin") == "metal"

    inst = {"family": "llama-cpp", "working_directory": "/tmp"}
    cpu_args, _ = startup(inst, "/tmp/m.gguf", "m", 2048, 48857, backend="cpu")
    assert cpu_args[cpu_args.index("-ngl") + 1] == "0"
    cuda_args, _ = startup(inst, "/tmp/m.gguf", "m", 2048, 48857, backend="cuda")
    assert cuda_args[cuda_args.index("-ngl") + 1] == "99"

