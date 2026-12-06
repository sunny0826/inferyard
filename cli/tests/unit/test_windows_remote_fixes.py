"""Regression tests for Windows/Linux remote node and llama-cpp fixes."""

from types import SimpleNamespace

import pytest

from inferyard.config import serve_plan
from inferyard.config.local_engines.candidate import _infer_llama_cpp_backend
from inferyard.config.local_engines.launch import startup
from inferyard.contracts.engine_profiles import LOCAL_ADAPTER, LOCAL_CONFIG
from inferyard.contracts.local_engines import validate_config
from inferyard.errors import ContractError, PreflightError
from inferyard.node import discovery
from inferyard.platforms.local_engines.installation import check_family_platform


def _minimal_local_config(family: str, backend: str) -> dict:
    is_dir = family == "mlx-lm"
    return {
        "definition": LOCAL_CONFIG,
        "engine": {"family": family, "adapter": LOCAL_ADAPTER, "backend": backend, "installation_path": "/tmp/installation.json", "working_directory": "/tmp", "environment": {}},
        "model": {"kind": "directory" if is_dir else "gguf", "local_path": "/tmp/model" if is_dir else "/tmp/model.gguf", "template_path": "/tmp/template.jinja"},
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


@pytest.mark.parametrize(("system", "machine"), [("Darwin", "arm64"), ("Windows", "AMD64"), ("Linux", "x86_64")])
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
    addrs = {
        name: [SimpleNamespace(family=2, address=ip, netmask=mask, broadcast=None)]
        for name, ip, mask in (
            ("tun0", "172.19.0.1", "255.255.255.0"),
            ("Wintun Userspace Tunnel", "10.0.0.2", "255.255.255.0"),
            ("WLAN", "192.168.1.112", "255.255.255.0"),
            ("Loopback", "127.0.0.1", "255.0.0.0"),
        )
    }
    monkeypatch.setattr(discovery.psutil, "net_if_addrs", lambda: addrs)
    monkeypatch.setattr(discovery.psutil, "net_if_stats", lambda: {k: SimpleNamespace(isup=True) for k in addrs})
    monkeypatch.setattr(discovery.socket, "AF_INET", 2)
    assert discovery._active_lan_ipv4_broadcasts() == [("192.168.1.112", "192.168.1.255")]


def test_serve_plan_community_metrics_and_backend_inference(tmp_path, monkeypatch):
    model = tmp_path / "model.gguf"
    model.write_bytes(b"GGUF")
    engine = tmp_path / "llama-server"
    engine.write_text("#!/bin/sh\n", encoding="utf-8")
    monkeypatch.setattr(serve_plan, "_check_gguf_context", lambda _m, _c: {"general.name": "SmolLM2"})
    req = SimpleNamespace(model_path=model, engine_path=engine, runtime_receipt=None, installation=None, context_size=2048, port=48857, out=tmp_path / "out")
    assert "--metrics" in serve_plan.prepare(req)["argv"]

    monkeypatch.setattr("inferyard.platforms.device_preflight.nvidia_snapshot", lambda: {"status": "observed", "devices": [{"name": "RTX 4060"}]})
    for argv, sys_name, want in (
        (["-m", "m.gguf", "-ngl", "0"], "Windows", "cpu"),
        (["-m", "m.gguf", "-ngl", "999"], "Windows", "cuda"),
        (["-m", "m.gguf", "--gpu-layers", "99"], "Windows", "cuda"),
        (["-m", "m.gguf", "--n-gpu-layers=99"], "Linux", "cuda"),
        (["-m", "m.gguf", "-ngl", "0"], "Darwin", "cpu"),
        (["-m", "m.gguf"], "Darwin", "metal"),
    ):
        assert _infer_llama_cpp_backend(argv, sys_name) == want

    inst = {"family": "llama-cpp", "working_directory": "/tmp"}
    for backend, want_ngl in (("cpu", "0"), ("cuda", "99")):
        args, _ = startup(inst, "/tmp/m.gguf", "m", 2048, 48857, backend=backend)
        assert args[args.index("-ngl") + 1] == want_ngl
