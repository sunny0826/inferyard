"""Unit tests for Windows PolyStrata tokenizer discovery, CUDA DLL dirs, and service reuse."""

from __future__ import annotations

import json
from pathlib import Path
from types import SimpleNamespace

import pytest

from inferyard.config.loader import load_config
from inferyard.config.local_engines import binding as binding_mod
from inferyard.config.local_engines.candidate import create as create_candidate
from inferyard.platforms.local_engines.assets import preflight_assets
from inferyard.platforms.local_engines.offline import validate_frozen_identity
from inferyard.provisioning.preparation_io import PreparationError
from tests.factories import (
    candidate_request,
    create_polystrata_layout,
    patch_platform,
    write_built_installation,
    write_bundle,
    write_gguf,
    write_json,
)


def _req(inst_path: Path, model_path: Path, bundle_path: Path, tmp_path: Path, tag: str, **extra):
    output_root = extra.pop("output_root", tmp_path / f"res-{tag}")
    return candidate_request(
        installation=inst_path,
        model_path=model_path,
        bundle_path=bundle_path,
        out=tmp_path / f"cand-{tag}",
        output_root=output_root,
        context_size=8192,
        served_model="lfm2-local",
        model_repo="LiquidAI/LFM2-8B-A1B-GGUF",
        max_tokens=512,
        timeout_seconds=600,
        **extra,
    )


def _lfm_gguf(path: Path, name: str = "LFM2-8B-A1B") -> Path:
    return write_gguf(
        path,
        name=name,
        arch="lfm2moe",
        context_length=32768,
        chat_template="{{ messages }}",
    )


def _win_setup(
    tmp_path: Path,
    monkeypatch: pytest.MonkeyPatch,
    *,
    root_name: str = "polystrata",
    build_json: dict | None = None,
    build_name: str = "BUILD-poly.json",
):
    patch_platform(monkeypatch, "Windows", "AMD64")
    data_dir = tmp_path / "polystrata-data"
    ps_root, exe, engine_bin, cu13_bin = create_polystrata_layout(
        tmp_path / root_name,
        windows=True,
        data_dir=data_dir,
        build_json=build_json,
        build_name=build_name,
    )
    inst_path = write_built_installation(
        ps_root / "installation.json", "polystrata", exe, data_dir=data_dir
    )
    return ps_root, exe, engine_bin, cu13_bin, inst_path, data_dir


def test_windows_gguf_discovers_prefixed_pack_tokenizer_and_venv_cuda_lib_dirs(
    tmp_path: Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    ps_root, _, engine_bin, cu13_bin, inst_path, data_dir = _win_setup(
        tmp_path, monkeypatch, build_json={"backend": "cuda", "version": "v0.2.20-poly.5"}
    )
    assert cu13_bin is not None
    bundle = write_bundle(tmp_path / "bundle.json")

    packs = data_dir / "packs"
    for name in (
        "qwen35-qwen3-5-35b-a3b-ud-q4_k_xl",
        "lfm25-lfm2-8b-a1b-ud-q8_0",
        "lfm25-lfm2-8b-a1b-ud-q4_k_xl",
    ):
        write_json(packs / name / "tokenizer" / "vocab.json", {})

    lfm_gguf = _lfm_gguf(tmp_path / "models" / "LFM2-8B-A1B-UD-Q4_K_XL" / "LFM2-8B-A1B-UD-Q4_K_XL.gguf")
    details = create_candidate(_req(inst_path, lfm_gguf, bundle, tmp_path, "win-gguf"))
    derived = json.loads(Path(details["polystrata_config"]).read_text(encoding="utf-8"))
    expected_tok = (packs / "lfm25-lfm2-8b-a1b-ud-q4_k_xl" / "tokenizer").resolve()
    assert derived["tokenizer"] == str(expected_tok)
    assert derived["lib_dirs"] == [str(cu13_bin.resolve())]

    base = {
        "exe": str(engine_bin.resolve()),
        "args": ["--model", str(lfm_gguf.resolve()), "--max-context", "8192"],
        "cwd": str(ps_root.resolve()),
        "model_name": "lfm2-local",
    }
    bare_json = write_json(ps_root / "terminal" / "strata-bare.json", {**base, "tokenizer": str(expected_tok)})
    json_details = create_candidate(_req(inst_path, bare_json, bundle, tmp_path, "win-json"))
    assert json.loads(Path(json_details["polystrata_config"]).read_text(encoding="utf-8"))["lib_dirs"] == [
        str(cu13_bin.resolve())
    ]

    cpu_json = write_json(ps_root / "terminal" / "strata-cpu.json", {**base, "backend": "cpu"})
    cpu_details = create_candidate(_req(inst_path, cpu_json, bundle, tmp_path, "win-cpu"))
    assert "lib_dirs" not in json.loads(Path(cpu_details["polystrata_config"]).read_text(encoding="utf-8"))


def test_windows_api_key_config_tokenizer_lookup_and_build_cuda_dirs(
    tmp_path: Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    toolkit_bin = tmp_path / "cuda-toolkit" / "bin"
    toolkit_bin.mkdir(parents=True)
    ps_root, _, engine_bin, cu13_bin, inst_path, data_dir = _win_setup(
        tmp_path,
        monkeypatch,
        root_name="polystrata-local",
        build_json={"backend": "cuda", "cuda_dirs": [str(toolkit_bin)]},
        build_name="BUILD.json",
    )
    assert cu13_bin is not None
    for dll in cu13_bin.glob("*.dll"):
        dll.unlink()
    bundle = write_bundle(tmp_path / "bundle.json")

    shared_models = tmp_path / "shared-models"
    write_json(shared_models / "tokenizer" / "vocab.json", {})
    lfm25_gguf = _lfm_gguf(shared_models / "LFM2.5-24B-A2B-UD-Q4_K_XL.gguf", name="LFM2.5-24B-A2B")
    exact_pack_tok = data_dir / "packs" / "lfm25-ud-q4_k_xl" / "tokenizer"
    write_json(exact_pack_tok / "vocab.json", {})

    base_cfg = {
        "exe": str(engine_bin.resolve()),
        "args": ["--model", str(lfm25_gguf.resolve()), "--max-context", "8192"],
        "cwd": str(ps_root.resolve()),
        "tokenizer": str(exact_pack_tok.resolve()),
    }
    keyed_json = write_json(
        ps_root / "terminal" / "strata-lfm25-keyed.json", {**base_cfg, "api_key": "synthetic-local-key"}
    )
    with pytest.raises(PreparationError, match="polystrata_plaintext_credential_rejected"):
        create_candidate(_req(inst_path, keyed_json, bundle, tmp_path, "key-rejected"))

    gguf_details = create_candidate(_req(inst_path, lfm25_gguf, bundle, tmp_path, "gguf-keyed-tok"))
    gguf_cfg = json.loads(Path(gguf_details["polystrata_config"]).read_text(encoding="utf-8"))
    assert gguf_cfg["tokenizer"] == str(exact_pack_tok.resolve())
    assert gguf_cfg["lib_dirs"] == [str(toolkit_bin.resolve())]
    assert "api_key" not in gguf_cfg

    clean_json = write_json(ps_root / "terminal" / "strata-lfm25-clean.json", {**base_cfg, "model_name": "lfm2-local"})
    clean_details = create_candidate(_req(inst_path, clean_json, bundle, tmp_path, "clean-cuda-dirs"))
    assert json.loads(Path(clean_details["polystrata_config"]).read_text(encoding="utf-8"))["lib_dirs"] == [
        str(toolkit_bin.resolve())
    ]


def test_polystrata_reused_service_preserves_installation_root_when_process_cwd_differs(
    tmp_path: Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    ps_root, exe, engine_bin, _, inst_path, _ = _win_setup(
        tmp_path, monkeypatch, build_json={"backend": "cuda"}
    )
    lfm_gguf = _lfm_gguf(tmp_path / "models" / "LFM2.gguf")
    serve_cfg = write_json(
        tmp_path / "service" / "strata-serve.json",
        {
            "exe": str(engine_bin.resolve()),
            "args": ["--model", str(lfm_gguf.resolve()), "--max-context", "8192"],
            "cwd": str(ps_root.resolve()),
            "model_name": "LFM2-8B-A1B",
            "port": 48857,
        },
    )
    server_py = (ps_root / "terminal" / "serve" / "server.py").resolve()
    temp_cwd = tmp_path / "Temp"
    temp_cwd.mkdir()
    live_argv = [
        str(exe.resolve()), str(server_py), "--engine", "strata",
        "--config", str(serve_cfg.resolve()), "--host", "127.0.0.1", "--port", "48857",
    ]
    raw_argv = b"\0".join(s.encode("utf-8") for s in live_argv) + b"\0"

    monkeypatch.setattr(
        "inferyard.config.local_engines.candidate._observe_managed_process",
        lambda pid, system: (live_argv, exe.resolve(), temp_cwd.resolve()),
    )
    b1 = write_bundle(tmp_path / "b1.json", "zh-smoke")
    b2 = write_bundle(tmp_path / "b2.json", "zh-core")
    req = _req(
        inst_path, lfm_gguf, b1, tmp_path, "b1",
        server_pid=4321,
        output_root=tmp_path / "results",
        bundle_paths=[b1, b2],
        out_paths=[tmp_path / "cand-b1", tmp_path / "cand-b2"],
    )
    created = create_candidate(req)
    assert len(created["candidates"]) == 2

    for tag in ("cand-b1", "cand-b2"):
        snap = json.loads((tmp_path / tag / "installation.json").read_text(encoding="utf-8"))
        assert snap["installation"]["working_directory"] == str(ps_root.resolve())
    cand_cfg = load_config(tmp_path / "cand-b1" / "candidate.toml").config.to_dict()
    assert cand_cfg["engine"]["working_directory"] == str(temp_cwd.resolve())

    class _DummyProcess:
        def __init__(self, pid: int) -> None:
            self.pid = pid

        def children(self, recursive: bool = True) -> list:
            return []

    monkeypatch.setattr(
        "inferyard.platforms.engine_fit_macos.psutil_module",
        lambda: SimpleNamespace(Process=_DummyProcess, Error=OSError),
    )
    monkeypatch.setattr(binding_mod, "process_start_ticks", lambda pid: 999888)
    monkeypatch.setattr(binding_mod, "process_arguments", lambda pid: live_argv)
    monkeypatch.setattr("inferyard.platforms.local_engines.service._verify_same_user", lambda *_: None)
    monkeypatch.setattr(
        "inferyard.platforms.local_engines.service._psutil_process_state",
        lambda pid, psutil: (999888, live_argv, raw_argv, exe.resolve(), temp_cwd.resolve()),
    )
    monkeypatch.setattr(
        "inferyard.platforms.local_engines.service._psutil_listener_identity",
        lambda psutil, proc, pid, addr, port: f"tcp://{addr}:{port}/pid:{pid}",
    )

    bound = binding_mod.prepare(
        SimpleNamespace(
            candidate=tmp_path / "cand-b1" / "candidate.toml",
            server_pid=4321,
            endpoint_url="http://127.0.0.1:48857",
            out=tmp_path / "bound-b1",
        )
    )
    bound_cfg = load_config(Path(bound["config"])).config.to_dict()
    local_identity, asset_files = preflight_assets(bound_cfg)
    validate_frozen_identity(bound_cfg, local_identity["local_engine"], files=asset_files)
