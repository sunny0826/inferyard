"""Tests for local engine custom env vars and CLI credential guards."""

from __future__ import annotations

from pathlib import Path

import pytest

from inferyard.errors import ContractError, PreflightError
from inferyard.platforms.local_engines import installation
from inferyard.platforms.local_engines.detect import build_installation
from inferyard.platforms.local_engines.startup import validate_arguments


def test_custom_env_vars_allowed_while_plaintext_credentials_blocked(tmp_path: Path) -> None:
    exe = tmp_path / "llama-server"
    exe.write_bytes(b"binary")

    decl = build_installation("llama-cpp", exe)
    decl["environment"] = {
        "HF_ENDPOINT": "https://hf-mirror.com",
        "CUDA_VISIBLE_DEVICES": "0,1",
        "TOKENIZERS_PARALLELISM": "false",
        "MAX_TOKENS": "4096",
        "MODEL_METADATA": '{"homepage":"https://models.example","contact":"ops@example.org"}',
    }
    validated = installation.description(decl)
    assert validated["environment"]["TOKENIZERS_PARALLELISM"] == "false"

    for bad_env in (
        {"OPENAI_API_KEY": "sk-live-secret"},
        {"PGPASSWORD": "db-password-123"},
        {"HF_TOKEN": "hf_secret_token"},
        {"HTTPS_PROXY": "http://user:pass@proxy.example.com:8080"},
        {"HTTPS_PROXY": "http://user:pa,ss;1'2@proxy.example.com:8080"},
        {"HF_ENDPOINT": "https://token@hf-mirror.com"},
    ):
        with pytest.raises(ContractError, match="plaintext credentials"):
            installation.description({**decl, "environment": bad_env})


def test_unknown_cli_flags_allowed_and_credential_flags_blocked(tmp_path: Path) -> None:
    model_dir = tmp_path / "model-dir"
    model_dir.mkdir()
    resolved_model = str(model_dir.resolve())

    cfg = {
        "engine": {
            "family": "vllm",
            "working_directory": str(tmp_path.resolve()),
            "startup_args": [
                "-m",
                "vllm.entrypoints.openai.api_server",
                "--model",
                resolved_model,
                "--max-model-len",
                "8192",
                "--enable-prefix-caching",
                "--kv-cache-dtype",
                "fp8",
            ],
        },
        "model": {"local_path": resolved_model},
        "conditions": {"context_size": 8192},
    }
    validate_arguments(cfg)

    cfg_cred = {
        **cfg,
        "engine": {
            **cfg["engine"],
            "startup_args": [*cfg["engine"]["startup_args"], "--api-key", "secret123"],
        },
    }
    with pytest.raises(PreflightError, match="engine_credentials_forbidden"):
        validate_arguments(cfg_cred)


def test_vllm_startup_defaults_to_040_gpu_memory_utilization() -> None:
    from inferyard.config.local_engines import launch

    inst = {"family": "vllm", "working_directory": "/tmp"}
    for backend in ("cpu", "metal"):
        args, _ = launch.startup(inst, "/tmp/model", "m", 8192, 48857, backend=backend)
        assert args.count("--gpu-memory-utilization") == 1, args
        assert args[args.index("--gpu-memory-utilization") + 1] == "0.40", args
    default_args, _ = launch.startup(inst, "/tmp/model", "m", 8192, 48857)
    assert default_args[default_args.index("--gpu-memory-utilization") + 1] == "0.40"


def test_vllm_startup_enforces_eager_only_when_cpu_is_confirmed(
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    import json
    import platform

    from inferyard.config.local_engines import launch
    from inferyard.platforms import device_macos

    inst = {"family": "vllm", "working_directory": "/tmp"}
    cpu_args, _ = launch.startup(inst, "/tmp/model", "m", 8192, 48857, backend="cpu")
    assert "--enforce-eager" in cpu_args

    metal_args, _ = launch.startup(inst, "/tmp/model", "m", 8192, 48857, backend="metal")
    assert "--enforce-eager" not in metal_args

    def fail_probe(*_args: object, **_kwargs: object) -> tuple[str | None, str | None]:
        raise AssertionError("unexpected native probe")

    monkeypatch.setattr(device_macos, "query", fail_probe)
    default_args, _ = launch.startup(inst, "/tmp/model", "m", 8192, 48857)
    assert "--enforce-eager" not in default_args

    # Linux CUDA host without nvidia-smi in PATH must preserve vLLM default compilation.
    monkeypatch.setattr(platform, "system", lambda: "Linux")
    monkeypatch.setenv("PATH", "")
    linux_standalone, _ = launch.startup(
        inst, "/tmp/model", "m", 8192, 48857, standalone=True
    )
    assert "--enforce-eager" not in linux_standalone

    # Darwin probe failure / timeout must preserve vLLM default compilation.
    monkeypatch.setattr(platform, "system", lambda: "Darwin")
    monkeypatch.setattr(
        device_macos,
        "query",
        lambda args, **_kw: ("1", None)
        if "hw.optional.arm64" in args
        else (None, "probe_timeout"),
    )
    timeout_standalone, _ = launch.startup(
        inst, "/tmp/model", "m", 8192, 48857, standalone=True
    )
    assert "--enforce-eager" not in timeout_standalone

    # Darwin with real Apple Silicon Metal GPU keeps compilation enabled.
    metal_profiler = json.dumps(
        {
            "SPDisplaysDataType": [
                {
                    "sppci_model": "Apple M3 Max",
                    "spdisplays_mtlgpufamilysupport": "spdisplays_metal3",
                }
            ]
        }
    )
    monkeypatch.setattr(
        device_macos,
        "query",
        lambda args, **_kw: ("1", None)
        if "hw.optional.arm64" in args
        else (metal_profiler, None),
    )
    darwin_metal, _ = launch.startup(
        inst, "/tmp/model", "m", 8192, 48857, standalone=True
    )
    assert "--enforce-eager" not in darwin_metal

    # Darwin virtualized VM confirmed without Metal GPU enables --enforce-eager.
    vm_profiler = json.dumps(
        {"SPDisplaysDataType": [{"sppci_model": "Apple Paravirtual device"}]}
    )
    monkeypatch.setattr(
        device_macos,
        "query",
        lambda args, **_kw: ("1", None)
        if "hw.optional.arm64" in args
        else (vm_profiler, None),
    )
    darwin_vm, _ = launch.startup(
        inst, "/tmp/model", "m", 8192, 48857, standalone=True
    )
    assert "--enforce-eager" in darwin_vm
