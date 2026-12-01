"""Unit tests for Windows PolyStrata tokenizer discovery, CUDA DLL dirs, and service reuse."""

from __future__ import annotations

import json
from pathlib import Path
import struct
from types import SimpleNamespace

import pytest

from inferyard.bundles.registry import bundle_bytes
from inferyard.config.loader import load_config
from inferyard.config.local_engines import binding as binding_mod
from inferyard.config.local_engines.candidate import create as create_candidate
from inferyard.contracts.validation import json_bytes
from inferyard.platforms.local_engines.assets import preflight_assets
from inferyard.platforms.local_engines.detect import build_installation
from inferyard.platforms.local_engines.offline import validate_frozen_identity
from inferyard.provisioning.preparation_io import PreparationError


def _write_gguf(path: Path, metadata: dict[str, str | int], payload: bytes = b"tensors") -> Path:
    parts = [struct.pack("<4sIQQ", b"GGUF", 3, 1, len(metadata))]
    for key, value in metadata.items():
        key_bytes = key.encode("utf-8")
        parts.append(struct.pack("<Q", len(key_bytes)) + key_bytes)
        if isinstance(value, str):
            val_bytes = value.encode("utf-8")
            parts.append(struct.pack("<IQ", 8, len(val_bytes)) + val_bytes)
        else:
            parts.append(struct.pack("<II", 4, value))
    parts.append(payload)
    path.parent.mkdir(parents=True, exist_ok=True)
    path.write_bytes(b"".join(parts))
    return path


def _write_bundle(path: Path, bundle_id: str = "zh-smoke") -> Path:
    path.parent.mkdir(parents=True, exist_ok=True)
    path.write_bytes(bundle_bytes(bundle_id))
    return path


def _create_windows_polystrata_layout(
    root: Path, data_dir: Path
) -> tuple[Path, Path, Path, Path]:
    (root / "terminal" / "serve").mkdir(parents=True, exist_ok=True)
    (root / "terminal" / "serve" / "server.py").write_text(
        "print('strata server')\n", encoding="utf-8"
    )
    (root / "terminal" / "setup.py").write_text("print('setup')\n", encoding="utf-8")
    venv_dir = root / ".venv"
    (venv_dir / "Scripts").mkdir(parents=True, exist_ok=True)
    (venv_dir / "pyvenv.cfg").write_text(
        "home = C:\\Python312\ninclude-system-site-packages = false\n", encoding="utf-8"
    )
    exe = venv_dir / "Scripts" / "python.exe"
    exe.write_bytes(b"MZ-synthetic-python")
    engine_bin = root / "terminal" / "engine-poly" / "strata-poly.exe"
    engine_bin.parent.mkdir(parents=True, exist_ok=True)
    engine_bin.write_bytes(b"MZ-synthetic-strata-poly")
    cu13_bin = venv_dir / "Lib" / "site-packages" / "nvidia" / "cu13" / "bin" / "x86_64"
    cu13_bin.mkdir(parents=True, exist_ok=True)
    (cu13_bin / "cudart64_13.dll").write_bytes(b"MZ-cudart")
    (cu13_bin / "cublas64_13.dll").write_bytes(b"MZ-cublas")
    data_dir.mkdir(parents=True, exist_ok=True)
    return root, exe, engine_bin, cu13_bin


def _candidate_request(
    *,
    inst_path: Path,
    model_path: Path,
    bundle_path: Path,
    out_dir: Path,
    results_dir: Path,
    context_size: int | None = 8192,
    port: int = 48857,
) -> SimpleNamespace:
    return SimpleNamespace(
        installation=inst_path,
        model_path=model_path,
        bundle_path=bundle_path,
        out=out_dir,
        output_root=results_dir,
        context_size=context_size,
        served_model="lfm2-local",
        port=port,
        server_pid=None,
        model_repo="LiquidAI/LFM2-8B-A1B-GGUF",
        model_revision=None,
        max_tokens=512,
        timeout_seconds=600,
        prompt_cache=None,
    )


def test_windows_gguf_discovers_prefixed_pack_tokenizer_and_venv_cuda_lib_dirs(
    tmp_path: Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    monkeypatch.setattr("platform.system", lambda: "Windows")
    monkeypatch.setattr("platform.machine", lambda: "AMD64")
    monkeypatch.setattr(
        "inferyard.config.local_engines.candidate.environment_snapshot",
        lambda: {"ac_online": True},
    )

    ps_root, exe, engine_bin, cu13_bin = _create_windows_polystrata_layout(
        tmp_path / "polystrata", tmp_path / "polystrata-data"
    )
    (engine_bin.parent / "BUILD-poly.json").write_text(
        json.dumps({"backend": "cuda", "version": "v0.2.20-poly.5"}), encoding="utf-8"
    )
    inst_doc = build_installation("polystrata", exe, data_dir=tmp_path / "polystrata-data")
    inst_path = ps_root / "installation.json"
    inst_path.write_bytes(json_bytes(inst_doc))
    bundle = _write_bundle(tmp_path / "bundle.json")

    packs = tmp_path / "polystrata-data" / "packs"
    for name in (
        "qwen35-qwen3-5-35b-a3b-ud-q4_k_xl",
        "lfm25-lfm2-8b-a1b-ud-q8_0",
        "lfm25-lfm2-8b-a1b-ud-q4_k_xl",
    ):
        tok = packs / name / "tokenizer"
        tok.mkdir(parents=True)
        (tok / "vocab.json").write_text("{}", encoding="utf-8")

    lfm_gguf = _write_gguf(
        tmp_path / "models" / "LFM2-8B-A1B-UD-Q4_K_XL" / "LFM2-8B-A1B-UD-Q4_K_XL.gguf",
        {
            "general.name": "LFM2-8B-A1B",
            "general.architecture": "lfm2moe",
            "lfm2moe.context_length": 32768,
            "tokenizer.chat_template": "{{ messages }}",
        },
    )
    details = create_candidate(
        _candidate_request(
            inst_path=inst_path,
            model_path=lfm_gguf,
            bundle_path=bundle,
            out_dir=tmp_path / "cand-win-gguf",
            results_dir=tmp_path / "res-win-gguf",
        )
    )
    derived = json.loads(Path(details["polystrata_config"]).read_text(encoding="utf-8"))
    expected_tok = (packs / "lfm25-lfm2-8b-a1b-ud-q4_k_xl" / "tokenizer").resolve()
    assert derived["tokenizer"] == str(expected_tok)
    assert derived["lib_dirs"] == [str(cu13_bin.resolve())]

    bare_json = ps_root / "terminal" / "strata-bare.json"
    bare_json.write_text(
        json.dumps(
            {
                "exe": str(engine_bin.resolve()),
                "args": ["--model", str(lfm_gguf.resolve()), "--max-context", "8192"],
                "cwd": str(ps_root.resolve()),
                "tokenizer": str(expected_tok),
                "model_name": "lfm2-local",
            }
        ),
        encoding="utf-8",
    )
    json_details = create_candidate(
        _candidate_request(
            inst_path=inst_path,
            model_path=bare_json,
            bundle_path=bundle,
            out_dir=tmp_path / "cand-win-json",
            results_dir=tmp_path / "res-win-json",
        )
    )
    derived_from_json = json.loads(
        Path(json_details["polystrata_config"]).read_text(encoding="utf-8")
    )
    assert derived_from_json["lib_dirs"] == [str(cu13_bin.resolve())]

    cpu_json = ps_root / "terminal" / "strata-cpu.json"
    cpu_json.write_text(
        json.dumps(
            {
                "exe": str(engine_bin.resolve()),
                "args": ["--model", str(lfm_gguf.resolve()), "--max-context", "8192"],
                "cwd": str(ps_root.resolve()),
                "backend": "cpu",
                "model_name": "lfm2-local",
            }
        ),
        encoding="utf-8",
    )
    cpu_details = create_candidate(
        _candidate_request(
            inst_path=inst_path,
            model_path=cpu_json,
            bundle_path=bundle,
            out_dir=tmp_path / "cand-win-cpu",
            results_dir=tmp_path / "res-win-cpu",
        )
    )
    cpu_cfg = json.loads(Path(cpu_details["polystrata_config"]).read_text(encoding="utf-8"))
    assert "lib_dirs" not in cpu_cfg


def test_windows_api_key_config_tokenizer_lookup_and_build_cuda_dirs(
    tmp_path: Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    monkeypatch.setattr("platform.system", lambda: "Windows")
    monkeypatch.setattr("platform.machine", lambda: "AMD64")
    monkeypatch.setattr(
        "inferyard.config.local_engines.candidate.environment_snapshot",
        lambda: {"ac_online": True},
    )

    ps_root, exe, engine_bin, cu13_bin = _create_windows_polystrata_layout(
        tmp_path / "polystrata-local", tmp_path / "polystrata-data"
    )
    for dll in cu13_bin.glob("*.dll"):
        dll.unlink()
    toolkit_bin = tmp_path / "cuda-toolkit" / "bin"
    toolkit_bin.mkdir(parents=True)
    (engine_bin.parent / "BUILD.json").write_text(
        json.dumps({"backend": "cuda", "cuda_dirs": [str(toolkit_bin)]}),
        encoding="utf-8",
    )
    inst_doc = build_installation("polystrata", exe, data_dir=tmp_path / "polystrata-data")
    inst_path = ps_root / "installation.json"
    inst_path.write_bytes(json_bytes(inst_doc))
    bundle = _write_bundle(tmp_path / "bundle.json")

    shared_models = tmp_path / "shared-models"
    (shared_models / "tokenizer").mkdir(parents=True)
    (shared_models / "tokenizer" / "vocab.json").write_text("{}", encoding="utf-8")
    lfm25_gguf = _write_gguf(
        shared_models / "LFM2.5-24B-A2B-UD-Q4_K_XL.gguf",
        {
            "general.name": "LFM2.5-24B-A2B",
            "general.architecture": "lfm2moe",
            "lfm2moe.context_length": 32768,
            "tokenizer.chat_template": "{{ messages }}",
        },
    )
    exact_pack_tok = tmp_path / "polystrata-data" / "packs" / "lfm25-ud-q4_k_xl" / "tokenizer"
    exact_pack_tok.mkdir(parents=True)
    (exact_pack_tok / "vocab.json").write_text("{}", encoding="utf-8")

    upstream_key_json = ps_root / "terminal" / "strata-lfm25-keyed.json"
    upstream_key_json.write_text(
        json.dumps(
            {
                "exe": str(engine_bin.resolve()),
                "args": ["--model", str(lfm25_gguf.resolve()), "--max-context", "8192"],
                "cwd": str(ps_root.resolve()),
                "tokenizer": str(exact_pack_tok.resolve()),
                "api_key": "synthetic-local-key",
            }
        ),
        encoding="utf-8",
    )
    with pytest.raises(PreparationError, match="polystrata_plaintext_credential_rejected"):
        create_candidate(
            _candidate_request(
                inst_path=inst_path,
                model_path=upstream_key_json,
                bundle_path=bundle,
                out_dir=tmp_path / "cand-key-rejected",
                results_dir=tmp_path / "res-key-rejected",
            )
        )

    gguf_details = create_candidate(
        _candidate_request(
            inst_path=inst_path,
            model_path=lfm25_gguf,
            bundle_path=bundle,
            out_dir=tmp_path / "cand-gguf-keyed-tok",
            results_dir=tmp_path / "res-gguf-keyed-tok",
        )
    )
    gguf_cfg = json.loads(Path(gguf_details["polystrata_config"]).read_text(encoding="utf-8"))
    assert gguf_cfg["tokenizer"] == str(exact_pack_tok.resolve())
    assert gguf_cfg["lib_dirs"] == [str(toolkit_bin.resolve())]
    assert "api_key" not in gguf_cfg

    clean_json = ps_root / "terminal" / "strata-lfm25-clean.json"
    clean_json.write_text(
        json.dumps(
            {
                "exe": str(engine_bin.resolve()),
                "args": ["--model", str(lfm25_gguf.resolve()), "--max-context", "8192"],
                "cwd": str(ps_root.resolve()),
                "tokenizer": str(exact_pack_tok.resolve()),
                "model_name": "lfm2-local",
            }
        ),
        encoding="utf-8",
    )
    clean_details = create_candidate(
        _candidate_request(
            inst_path=inst_path,
            model_path=clean_json,
            bundle_path=bundle,
            out_dir=tmp_path / "cand-clean-cuda-dirs",
            results_dir=tmp_path / "res-clean-cuda-dirs",
        )
    )
    clean_cfg = json.loads(Path(clean_details["polystrata_config"]).read_text(encoding="utf-8"))
    assert clean_cfg["lib_dirs"] == [str(toolkit_bin.resolve())]


def test_polystrata_reused_service_preserves_installation_root_when_process_cwd_differs(
    tmp_path: Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    monkeypatch.setattr("platform.system", lambda: "Windows")
    monkeypatch.setattr("platform.machine", lambda: "AMD64")
    monkeypatch.setattr(
        "inferyard.config.local_engines.candidate.environment_snapshot",
        lambda: {"ac_online": True},
    )

    ps_root, exe, engine_bin, _ = _create_windows_polystrata_layout(
        tmp_path / "polystrata", tmp_path / "polystrata-data"
    )
    (engine_bin.parent / "BUILD-poly.json").write_text(
        json.dumps({"backend": "cuda"}), encoding="utf-8"
    )
    inst_doc = build_installation("polystrata", exe, data_dir=tmp_path / "polystrata-data")
    inst_path = ps_root / "installation.json"
    inst_path.write_bytes(json_bytes(inst_doc))

    lfm_gguf = _write_gguf(
        tmp_path / "models" / "LFM2.gguf",
        {
            "general.name": "LFM2-8B-A1B",
            "general.architecture": "lfm2moe",
            "lfm2moe.context_length": 32768,
            "tokenizer.chat_template": "{{ messages }}",
        },
    )
    serve_cfg = tmp_path / "service" / "strata-serve.json"
    serve_cfg.parent.mkdir(parents=True)
    serve_cfg.write_text(
        json.dumps(
            {
                "exe": str(engine_bin.resolve()),
                "args": ["--model", str(lfm_gguf.resolve()), "--max-context", "8192"],
                "cwd": str(ps_root.resolve()),
                "model_name": "LFM2-8B-A1B",
                "port": 48857,
            }
        ),
        encoding="utf-8",
    )
    server_py = (ps_root / "terminal" / "serve" / "server.py").resolve()
    temp_cwd = tmp_path / "Temp"
    temp_cwd.mkdir()
    live_argv = [
        str(exe.resolve()),
        str(server_py),
        "--engine",
        "strata",
        "--config",
        str(serve_cfg.resolve()),
        "--host",
        "127.0.0.1",
        "--port",
        "48857",
    ]
    raw_argv = b"\0".join(s.encode("utf-8") for s in live_argv) + b"\0"

    monkeypatch.setattr(
        "inferyard.config.local_engines.candidate._observe_managed_process",
        lambda pid, system: (live_argv, exe.resolve(), temp_cwd.resolve()),
    )
    b1 = _write_bundle(tmp_path / "b1.json", "zh-smoke")
    b2 = _write_bundle(tmp_path / "b2.json", "zh-core")
    req = _candidate_request(
        inst_path=inst_path,
        model_path=lfm_gguf,
        bundle_path=b1,
        out_dir=tmp_path / "cand-b1",
        results_dir=tmp_path / "results",
    )
    req.server_pid = 4321
    req.bundle_paths = [b1, b2]
    req.out_paths = [tmp_path / "cand-b1", tmp_path / "cand-b2"]
    created = create_candidate(req)
    assert len(created["candidates"]) == 2

    snap1 = json.loads((tmp_path / "cand-b1" / "installation.json").read_text(encoding="utf-8"))
    snap2 = json.loads((tmp_path / "cand-b2" / "installation.json").read_text(encoding="utf-8"))
    assert snap1["installation"]["working_directory"] == str(ps_root.resolve())
    assert snap2["installation"]["working_directory"] == str(ps_root.resolve())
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
    monkeypatch.setattr(
        "inferyard.platforms.local_engines.service._verify_same_user",
        lambda proc, psutil: None,
    )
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
