from __future__ import annotations

import json
from pathlib import Path
from types import SimpleNamespace

import pytest

from inferyard.config import serve_plan
from inferyard.config.local_engines.polystrata import resolve_polystrata_model
from inferyard.platforms.asset_scan import scan_assets
from inferyard.provisioning.preparation_io import PreparationError
from tests.factories import (
    create_strata_layout,
    patch_platform,
    write_built_installation,
    write_executable,
    write_gguf,
    write_installation,
    write_json,
)


def _serve_req(
    *,
    model_path: Path,
    out: Path,
    context_size: int = 8192,
    port: int | None = 48857,
    installation: Path | None = None,
    engine_path: Path | None = None,
) -> SimpleNamespace:
    return SimpleNamespace(
        model_path=model_path,
        context_size=context_size,
        port=port,
        out=out,
        installation=installation,
        engine_path=engine_path,
        runtime_receipt=None,
    )


def _write_dir_model(
    model_dir: Path,
    config: dict[str, object],
    *,
    weight_file: str = "model.safetensors",
    extra_files: tuple[str, ...] = (),
) -> Path:
    model_dir.mkdir(parents=True, exist_ok=True)
    write_json(model_dir / "config.json", config)
    write_json(model_dir / "tokenizer_config.json", {"chat_template": "{{ messages }}"})
    (model_dir / weight_file).write_bytes(b"weights")
    for rel in extra_files:
        (model_dir / rel).write_text("{}", encoding="utf-8")
    return model_dir


def test_auxiliary_mtp_gguf_marked_unavailable_and_blocked_in_serve(tmp_path: Path) -> None:
    models = tmp_path / "models"
    mtp_dir = models / "qwen4-35b-a3b-mtp-q8"
    mtp = write_gguf(
        mtp_dir / "mtp-Qwen4-35B-A3B-Q8_0.gguf",
        {
            "general.name": "Qwen4-35B-A3B",
            "general.architecture": "qwen4exp",
            "qwen4exp.context_length": 1048576,
            "qwen4exp.block_count": 41,
            "tokenizer.chat_template": "{{ messages }}",
        },
    )
    write_json(mtp_dir / "source.json", {"path": "MTP/mtp-Qwen4-35B-A3B-Q8_0.gguf"})
    renamed = write_gguf(
        models / "renamed-mtp" / "sidecar.gguf",
        {
            "general.name": "Qwen4-Sidecar",
            "general.architecture": "qwen4exp",
            "qwen4exp.context_length": 65536,
            "qwen4exp.block_count": 40,
            "tokenizer.chat_template": "{{ messages }}",
        },
    )
    shard1 = write_gguf(
        models / "split-qwen4" / "Qwen4-00001-of-00002.gguf",
        {
            "general.name": "Qwen4-Split",
            "general.architecture": "qwen4exp",
            "qwen4exp.context_length": 65536,
            "qwen4exp.block_count": 40,
            "split.count": 2,
            "tokenizer.chat_template": "{{ messages }}",
        },
    )
    write_gguf(models / "split-qwen4" / "Qwen4-00002-of-00002.gguf", {"split.count": 2})

    scanned = scan_assets([models])
    by_path = {entry["path"]: entry for entry in scanned["models"]}
    assert by_path[str(mtp.resolve())]["available"] is False
    assert by_path[str(mtp.resolve())]["reason"] == "auxiliary_gguf_not_standalone"
    assert by_path[str(renamed.resolve())]["available"] is False
    assert by_path[str(renamed.resolve())]["reason"] == "auxiliary_gguf_not_standalone"
    assert by_path[str(shard1.resolve())]["available"] is True

    llama_bin = write_executable(tmp_path / "engines" / "llama-server", b"bin")
    with pytest.raises(PreparationError, match="auxiliary_gguf_not_standalone"):
        serve_plan.prepare(_serve_req(model_path=mtp, out=tmp_path / "out", engine_path=llama_bin))

    # HF cache snapshot symlink (snapshots/<rev>/mtp-*.gguf -> ../../blobs/<sha>) preserves filename for auxiliary detection.
    hf_repo = tmp_path / "hf_models" / "models--org--demo"
    blob = write_gguf(
        hf_repo / "blobs" / "deadbeef01",
        {"general.architecture": "qwen4exp", "qwen4exp.context_length": 32768, "tokenizer.chat_template": "{{ messages }}"},
    )
    snap_dir = hf_repo / "snapshots" / "rev1"
    snap_dir.mkdir(parents=True)
    (snap_dir / "mtp-Qwen4-draft.gguf").symlink_to(blob)
    hf_scan = scan_assets([hf_repo / "snapshots"])
    assert len(hf_scan["models"]) == 1
    assert hf_scan["models"][0]["available"] is False
    assert hf_scan["models"][0]["reason"] == "auxiliary_gguf_not_standalone"

    # Reverse symlink (plain draft.gguf -> download/mtp-helper.gguf) also marks the target auxiliary.
    rev_root = tmp_path / "rev_models"
    rev_target = write_gguf(
        rev_root / "download" / "mtp-helper.gguf",
        {"general.architecture": "qwen4exp", "qwen4exp.context_length": 32768, "tokenizer.chat_template": "{{ messages }}"},
    )
    (rev_root / "draft.gguf").symlink_to(rev_target)
    rev_scan = scan_assets([rev_root])
    assert len(rev_scan["models"]) == 1
    assert rev_scan["models"][0]["available"] is False
    assert rev_scan["models"][0]["reason"] == "auxiliary_gguf_not_standalone"


def test_scan_emits_gguf_file_type_and_directory_quant_format(tmp_path: Path) -> None:
    models = tmp_path / "models"
    prism = write_gguf(
        models / "bonsai" / "custom-name.gguf",
        {
            "general.name": "Bonsai",
            "general.architecture": "qwen35",
            "general.file_type": 141,
            "qwen35.context_length": 32768,
            "tokenizer.chat_template": "{{ messages }}",
        },
    )
    mlx_dir = _write_dir_model(
        models / "mlx-model",
        {"model_type": "qwen3_5", "max_position_embeddings": 32768, "quantization": {"bits": 4, "group_size": 64}},
    )
    awq_dir = _write_dir_model(
        models / "awq-model",
        {"model_type": "qwen3", "max_position_embeddings": 32768, "quantization_config": {"quant_method": "awq", "bits": 4}},
    )
    bin_dir = _write_dir_model(
        models / "pt-bin-model",
        {"model_type": "qwen3", "max_position_embeddings": 32768},
        weight_file="pytorch_model.bin",
    )

    scanned = scan_assets([models])
    by_path = {entry["path"]: entry for entry in scanned["models"]}
    assert by_path[str(prism.resolve())]["file_type"] == 141
    assert by_path[str(mlx_dir.resolve())]["quant_format"] == "mlx"
    assert by_path[str(awq_dir.resolve())]["quant_format"] == "hf_quant"
    assert by_path[str(bin_dir.resolve())]["quant_format"] == "pytorch_bin"
    from inferyard.platforms.gguf_metadata import is_prism_gguf_file_type

    assert is_prism_gguf_file_type(141) is True
    assert is_prism_gguf_file_type(143) is True
    assert is_prism_gguf_file_type(140) is False
    assert is_prism_gguf_file_type(15) is False


def test_serve_prepare_checks_directory_quant_and_ensures_mlx_cache(
    tmp_path: Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    mlx_dir = _write_dir_model(
        tmp_path / "models" / "mlx-4bit",
        {"model_type": "qwen3", "max_position_embeddings": 32768, "quantization": {"bits": 4, "group_size": 64}},
    )
    awq_dir = _write_dir_model(
        tmp_path / "models" / "awq-4bit",
        {"model_type": "qwen3", "max_position_embeddings": 32768, "quantization_config": {"quant_method": "awq"}},
    )
    py_mlx = write_executable(tmp_path / "engines" / "mlx" / "venv" / "bin" / "python3", b"py")
    inst_mlx = write_installation(tmp_path / "engines" / "mlx", "mlx-lm", py_mlx)
    py_vllm_metal = write_executable(tmp_path / "engines" / "vllm-metal" / "venv" / "bin" / "python3", b"py")
    metal_site = tmp_path / "engines" / "vllm-metal" / "venv" / "lib" / "python3.12" / "site-packages"
    (metal_site / "vllm").mkdir(parents=True)
    (metal_site / "vllm" / "__init__.py").write_text("", encoding="utf-8")
    (metal_site / "vllm_metal-0.31.0.dist-info").mkdir()
    inst_vllm = write_installation(tmp_path / "engines" / "vllm-metal", "vllm", py_vllm_metal)

    py_vllm_cpu = write_executable(tmp_path / "engines" / "vllm-cpu" / "venv" / "bin" / "python3", b"py")
    cpu_site = tmp_path / "engines" / "vllm-cpu" / "venv" / "lib" / "python3.12" / "site-packages"
    (cpu_site / "vllm").mkdir(parents=True)
    (cpu_site / "vllm" / "__init__.py").write_text("", encoding="utf-8")
    inst_vllm_cpu = write_installation(tmp_path / "engines" / "vllm-cpu", "vllm", py_vllm_cpu)

    monkeypatch.delenv("HF_HUB_CACHE", raising=False)
    monkeypatch.delenv("HF_HOME", raising=False)
    monkeypatch.setattr(Path, "home", classmethod(lambda cls: tmp_path / "empty-home"))

    patch_platform(monkeypatch, "Darwin")
    plan = serve_plan.prepare(_serve_req(model_path=mlx_dir, out=tmp_path / "out-mlx", installation=inst_mlx))
    hub_cache = Path(plan["environment"]["HF_HUB_CACHE"])
    assert hub_cache.is_dir()

    with pytest.raises(PreparationError, match="directory_quant_incompatible"):
        serve_plan.prepare(_serve_req(model_path=awq_dir, out=tmp_path / "out-awq-mlx", installation=inst_mlx))

    vllm_mac = serve_plan.prepare(_serve_req(model_path=mlx_dir, out=tmp_path / "out-vllm-mac", installation=inst_vllm))
    assert vllm_mac["family"] == "vllm"

    with pytest.raises(PreparationError, match="directory_quant_incompatible"):
        serve_plan.prepare(_serve_req(model_path=mlx_dir, out=tmp_path / "out-vllm-mac-cpu", installation=inst_vllm_cpu))

    from inferyard.platforms.engine_scan_meta import extract_installation_engine_meta

    plain_vllm_dir = tmp_path / "engines" / "vllm-0.31.0"
    plain_py = write_executable(plain_vllm_dir / "venv" / "bin" / "python3", b"py")
    plain_site = plain_vllm_dir / "venv" / "lib" / "python3.12" / "site-packages"
    (plain_site / "vllm").mkdir(parents=True)
    (plain_site / "vllm" / "__init__.py").write_text("", encoding="utf-8")
    (plain_site / "vllm-0.31.0.dist-info").mkdir()
    (plain_site / "vllm-0.31.0.dist-info" / "METADATA").write_text("Name: vllm\nVersion: 0.31.0\n", encoding="utf-8")
    plain_inst = write_installation(plain_vllm_dir, "vllm", plain_py)
    plain_doc = json.loads(plain_inst.read_text(encoding="utf-8"))
    cpu_meta = extract_installation_engine_meta(plain_inst, plain_doc)
    assert cpu_meta.get("distribution") == "0.31.0"
    assert cpu_meta.get("backend") == "cpu"

    (plain_site / "vllm_metal-0.31.0.dist-info").mkdir()
    metal_meta = extract_installation_engine_meta(plain_inst, plain_doc)
    assert metal_meta.get("distribution") == "0.31.0"
    assert metal_meta.get("backend") == "metal"

    patch_platform(monkeypatch, "Linux")
    with pytest.raises(PreparationError, match="directory_quant_incompatible"):
        serve_plan.prepare(_serve_req(model_path=mlx_dir, out=tmp_path / "out-vllm-linux", installation=inst_vllm))


def test_strata_polystrata_isolation_and_poly9_upgrade_rebind(
    tmp_path: Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    patch_platform(monkeypatch, "Darwin")
    strata_root = tmp_path / "engines" / "strata-v0.2.26"
    strata_py, _, strata_term = create_strata_layout(strata_root, with_vision=True)
    strata_ep = strata_term / "data" / "expert-profile.bin"
    strata_ep.parent.mkdir(parents=True, exist_ok=True)
    strata_ep.write_bytes(b"strata-ep")
    strata_inst = json.loads(
        write_built_installation(strata_root / "installation.json", "strata", strata_py).read_text(encoding="utf-8")
    )

    poly_root = tmp_path / "engines" / "polystrata-v0.2.20-poly.9"
    poly_py = write_executable(poly_root / ".venv" / "bin" / "python", b"py")
    (poly_root / "terminal" / "serve").mkdir(parents=True)
    (poly_root / "terminal" / "serve" / "server.py").write_text("", encoding="utf-8")
    (poly_root / "terminal" / "setup.py").write_text("", encoding="utf-8")
    poly_bin = write_executable(poly_root / "terminal" / "engine-poly" / "strata-poly", b"poly")
    poly_vis = write_executable(poly_root / "terminal" / "engine-poly" / "strata-vision", b"vis")
    poly_ep = poly_root / "terminal" / "data" / "expert-profile.bin"
    poly_ep.parent.mkdir(parents=True, exist_ok=True)
    poly_ep.write_bytes(b"poly-ep")
    poly_inst = json.loads(
        write_installation(
            poly_root, "polystrata", poly_py,
            runtime_roots=[poly_root / ".venv", poly_root / "terminal" / "engine-poly", poly_root / "terminal" / "serve"],
        ).read_text(encoding="utf-8")
    )

    # PolyStrata config left over from poly.5 referencing deleted engine/build-metal/strata
    poly_data = tmp_path / "models" / "polystrata-data"
    pack_dir = poly_data / "packs" / "q2_0"
    (pack_dir / "tokenizer").mkdir(parents=True)
    (pack_dir / "tokenizer" / "chat_template.jinja").write_text("{{ messages }}", encoding="utf-8")
    native_gguf = write_gguf(
        poly_data / "models" / "Q2_0" / "model.gguf",
        {"general.architecture": "qwen4exp", "qwen4exp.context_length": 32768, "tokenizer.chat_template": "{{ messages }}"},
    )
    mmproj = poly_data / "models" / "mmproj.gguf"
    mmproj.write_bytes(b"mmproj")
    poly_cfg = write_json(
        poly_data / "strata-q2_0.json",
        {
            "exe": str(tmp_path / "engines" / "polystrata-v0.2.20-poly.5" / "engine" / "build-metal" / "strata"),
            "args": [
                "--pack", str(pack_dir),
                "--native", str(native_gguf),
                "--expert-profile", str(tmp_path / "engines" / "polystrata-v0.2.20-poly.5" / "terminal" / "data" / "expert-profile.bin"),
                "--max-context", "32768",
            ],
            "cwd": str(tmp_path / "engines" / "polystrata-v0.2.20-poly.5" / "engine"),
            "tokenizer": str(pack_dir / "tokenizer"),
            "model_name": "qwen3.8-flash-next-q2_0",
            "backend": "metal",
            "vision": {
                "exe": str(tmp_path / "engines" / "polystrata-v0.2.20-poly.5" / "engine" / "build-vision" / "bin" / "strata-vision"),
                "mmproj": str(mmproj),
                "model": str(native_gguf),
            },
        },
    )

    # 1. Strata rejects PolyStrata pack AND rejects raw GGUF
    with pytest.raises(PreparationError, match="polystrata_model_unsupported"):
        resolve_polystrata_model(
            strata_inst, poly_cfg, tmp_path / "out-cross", 8192, system="Darwin", served_model=None, port=48857
        )
    raw_gemma = write_gguf(
        tmp_path / "models" / "gemma4.gguf",
        {"general.architecture": "gemma4", "gemma4.context_length": 32768, "tokenizer.chat_template": "{{ messages }}"},
    )
    with pytest.raises(PreparationError, match="polystrata_config_required"):
        resolve_polystrata_model(
            strata_inst, raw_gemma, tmp_path / "out-raw-strata", 8192, system="Darwin", served_model=None, port=48857
        )

    # 2. PolyStrata poly.9 cleanly rebinds old poly.5 config -> strata-poly, strata-vision, poly.9 expert-profile
    _, _, derived, _, _, _, _ = resolve_polystrata_model(
        poly_inst, poly_cfg, tmp_path / "out-poly9", 8192, system="Darwin", served_model=None, port=48857
    )
    assert derived is not None
    assert derived["exe"] == str(poly_bin.resolve())
    assert derived["vision"]["exe"] == str(poly_vis.resolve())
    args = derived["args"]
    assert args[args.index("--expert-profile") + 1] == str(poly_ep.resolve())

    # 3. Strata versioned terminal rebinds missing expert-profile to terminal/0.1.74/data/expert-profile.bin
    strata_data = tmp_path / "models" / "Strata-data" / "models" / "qwen4-35b-a3b"
    strata_pack = strata_data / "metal" / "compact" / "pack"
    (strata_pack / "tokenizer").mkdir(parents=True)
    (strata_pack / "tokenizer" / "chat_template.jinja").write_text("{{ messages }}", encoding="utf-8")
    compact_gguf = write_gguf(
        strata_data / "metal" / "compact" / "Compact.gguf",
        {"general.architecture": "qwen4exp", "qwen4exp.context_length": 32768, "tokenizer.chat_template": "{{ messages }}"},
    )
    ple = strata_data / "Qwen4-35B-A3B-PLE-Q4.gguf"
    ple.write_bytes(b"ple")
    strata_cfg = write_json(
        strata_data / "strata-qwen4-35b-a3b-compact.json",
        {
            "exe": "component:strata-q4-lite",
            "args": [
                "--pack", str(strata_pack),
                "--native", str(compact_gguf),
                "--native-dense-gguf", str(compact_gguf),
                "--ple-gguf", str(ple),
                "--expert-profile", str(tmp_path / "engines" / "strata-v0.2.25" / "terminal" / "0.1.73" / "data" / "expert-profile.bin"),
                "--max-ctx=32768",
            ],
            "cwd": str(tmp_path / "engines" / "strata-v0.2.25" / "terminal" / "0.1.73"),
            "tokenizer": str(strata_pack / "tokenizer"),
            "model_name": "qwen4-35b-a3b-compact",
            "arch": "qwen4exp_q4_lite",
            "backend": "metal",
        },
    )
    with pytest.raises(PreparationError, match="polystrata_model_unsupported"):
        resolve_polystrata_model(
            poly_inst, strata_cfg, tmp_path / "out-poly-rejects-strata", 8192, system="Darwin", served_model=None, port=48857
        )
    _, _, strata_derived, _, _, _, _ = resolve_polystrata_model(
        strata_inst, strata_cfg, tmp_path / "out-strata-ep", 8192, system="Darwin", served_model=None, port=48857
    )
    assert strata_derived is not None
    s_args = strata_derived["args"]
    assert s_args[s_args.index("--expert-profile") + 1] == str(strata_ep.resolve())
    assert "--max-ctx=8192" in s_args
    assert "--max-context" not in s_args
