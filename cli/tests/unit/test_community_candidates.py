"""Service binding refusal tests."""

from pathlib import Path

import pytest

from inferyard.application.community import execute as execute_community
from inferyard.application.types import CommandRequest
from inferyard.config import community_candidates as cc
from inferyard.config import service_binding
from inferyard.config.loader import load_config
from inferyard.provisioning import preparation_io
from inferyard.provisioning.preparation_io import PreparationError
from tests.factories import write_executable, write_gguf, write_json


@pytest.mark.parametrize("failure", ["ticks", "argv"])
def test_binding_mismatch_does_not_write(tmp_path, config_path, monkeypatch, failure):
    monkeypatch.setattr(preparation_io, "native_platform", lambda: ("Linux", "x64"))
    config = load_config(config_path).config.to_dict()
    ticks = iter([1, 2] if failure == "ticks" else [1, 1])
    monkeypatch.setattr(service_binding, "process_start_ticks", lambda _pid: next(ticks))
    argv = ["engine", *config["engine"]["startup_args"], *(["--changed"] if failure == "argv" else [])]
    monkeypatch.setattr(service_binding, "arguments", lambda _pid: argv)
    with pytest.raises(PreparationError):
        service_binding.prepare(
            CommandRequest("config bind", candidate=config_path, server_pid=123, endpoint_url=config["endpoint"]["url"], out=tmp_path / "new")
        )
    assert not (tmp_path / "new").exists()


@pytest.mark.parametrize(("reasoning_mode", "timeout"), [("off", 600), ("on", 1200)])
def test_svg_pelican_community_candidate_uses_the_bundle_timeout(
    tmp_path, monkeypatch, reasoning_mode, timeout
):
    """The 180s config default cannot cover an 8K-token SVG generation; the bundle budget applies."""
    eng_dir = tmp_path / "engines"
    engine = write_executable(eng_dir / "llama-server", "#!/bin/sh\necho 'version: 10743 (adfffbe41)'\n")
    (eng_dir / "libggml-metal.dylib").write_bytes(b"metal")
    (eng_dir / "libggml.dylib").write_bytes(b"core")
    model = write_gguf(tmp_path / "models" / "Qwen4-128K.gguf", arch="qwen3", context_length=131072, chat_template="{{ messages }}", payload=b"0" * 1024)
    results = tmp_path / "results"
    results.mkdir()
    (tmp_path / "out").mkdir()
    preflight = write_json(tmp_path / "device-preflight.json", {})

    monkeypatch.setattr(cc, "require_platform", lambda *args: ("Darwin", "arm64"))
    monkeypatch.setattr(cc, "query_version", lambda *args: {"stdout": "version: 10743 (adfffbe41)\n", "stderr": ""})
    monkeypatch.setattr("inferyard.platforms.identity.environment_snapshot", lambda: {"ac_online": True, "profile": "unknown", "platform": "Darwin"})
    selected = {
        "model_path": str(model), "model_name": model.name, "mode": "metal", "gpu_index": None,
        "gpu_name": "Apple M5", "estimated_gpu_memory_bytes": None, "min_available_memory_bytes": 1024**3,
        "min_disk_bytes": 5 * 1024**3, "context_size": 8192, "threads": 4, "reason": "unified_memory_fit_estimate",
    }
    monkeypatch.setattr(cc, "selected_preflight", lambda *args: dict(selected))
    monkeypatch.setattr(cc, "fresh_macos", lambda sel, _res: dict(sel))

    out_dir = tmp_path / "out" / f"pelican-{reasoning_mode}"
    code, res = execute_community(
        CommandRequest(
            "config create", preflight=preflight, engine_path=engine, bundle_path=Path("zh-svg-pelican"),
            output_root=results, out=out_dir, port=48892, reasoning_mode=reasoning_mode,
        )
    )
    assert code == 0, res
    assert load_config(out_dir / "candidate.toml").config.to_dict()["execution"]["timeout_seconds"] == timeout
