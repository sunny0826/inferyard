from __future__ import annotations

import json
from pathlib import Path
import struct
from types import SimpleNamespace

from inferyard.config import serve_plan
from inferyard.platforms.asset_scan import scan_assets
from inferyard.platforms.ninfer_metadata import inspect_ninfer_file
from inferyard.provisioning.engine_prepare import _finalize_ninfer_bundle
from inferyard.provisioning.model_resolve import parse_resolvable_source
from inferyard.provisioning.model_source import parse_source
from inferyard.provisioning.transfer_progress import open_output_directory


def _write_ninfer_v2(path: Path, *, has_mtp: bool = True, with_chat: bool = True) -> Path:
    objects = [{"name": "blk.0.weight", "kind": "tensor", "bytes": 4096}]
    if has_mtp:
        objects.append({"name": "mtp.0.weight", "kind": "tensor", "bytes": 1024})
    if with_chat:
        objects.append({"name": "chat_template.jinja", "kind": "resource", "bytes": 128})
    directory = {
        "identity": {"model_id": "qwen3.5-4b", "architecture": "qwen3_5"},
        "objects": objects,
    }
    raw_dir = json.dumps(directory).encode("utf-8")
    header = b"NINFER\x00\x02" + struct.pack("<Q", len(raw_dir))
    payload_offset = (16 + len(raw_dir) + 4095) // 4096 * 4096
    pad = b"\x00" * (payload_offset - 16 - len(raw_dir))
    path.write_bytes(header + raw_dir + pad + b"\x00" * 4096)
    return path


def _write_ninfer_v3(path: Path) -> Path:
    directory = {
        "components": {
            "text": {
                "config": {
                    "model_type": "bonsai",
                    "max_position_embeddings": 32768,
                }
            },
            "mtp": {"layers": 1},
        },
        "objects": [
            {"id": "tokenizer_config.json", "kind": "resource", "bytes": 256},
        ],
    }
    raw_dir = json.dumps(directory).encode("utf-8")
    header = b"NINFER\x00\x03" + struct.pack("<Q", len(raw_dir)) + (b"\x11" * 16)
    path.write_bytes(header + raw_dir + b"\x00" * 1024)
    return path


def test_inspect_ninfer_v2_and_v3_containers(tmp_path: Path):
    v2_path = _write_ninfer_v2(tmp_path / "qwen3_5_4b.ninfer")
    v2 = inspect_ninfer_file(v2_path)
    assert v2["status"] == "available"
    assert v2["version"] == 2
    assert v2["name"] == "qwen3.5-4b"
    assert v2["architecture"] == "qwen3_5"
    assert v2["has_mtp"] is True
    assert v2["chat_template_available"] is True

    v3_path = _write_ninfer_v3(tmp_path / "Ternary-Bonsai-2.5-27B.ninfer")
    v3 = inspect_ninfer_file(v3_path)
    assert v3["status"] == "available"
    assert v3["version"] == 3
    assert v3["architecture"] == "bonsai"
    assert v3["context_length"] == 32768
    assert v3["has_mtp"] is True
    assert v3["chat_template_available"] is True

    bad = tmp_path / "corrupt.ninfer"
    bad.write_bytes(b"NOT_NINFER_HEADER")
    bad_info = inspect_ninfer_file(bad)
    assert bad_info["status"] == "unavailable"
    assert bad_info["reason"] == "invalid_or_unreadable_ninfer"


def test_model_source_and_resolve_accept_ninfer_urls():
    blob_url = (
        "https://huggingface.co/v381654729/qwen3.5-4b-ninfer/blob/"
        "743a5a6ccbb79cab6ccac0ea20420caa4c64f25e/qwen3_5_4b.ninfer"
    )
    parsed = parse_source(blob_url)
    assert parsed.repository == "v381654729/qwen3.5-4b-ninfer"
    assert parsed.path == "qwen3_5_4b.ninfer"

    resolvable = parse_resolvable_source(
        "https://huggingface.co/v381654729/qwen3.5-4b-ninfer/blob/main/qwen3_5_4b.ninfer",
        kind="ninfer",
    )
    assert resolvable.kind == "ninfer"
    assert resolvable.path == "qwen3_5_4b.ninfer"

    import pytest
    from inferyard.provisioning.model_source_download import acquire
    from inferyard.provisioning.preparation_io import PreparationError

    gguf_pinned = (
        "https://huggingface.co/Qwen/Qwen3-0.6B-GGUF/blob/"
        "23749fefcc72300e3a2ad315e1317431b06b590a/Qwen3-0.6B-Q8_0.gguf"
    )
    with pytest.raises(PreparationError, match="invalid_model_source"):
        acquire(gguf_pinned, "/tmp/unused-ninfer-out", kind="ninfer")
    with pytest.raises(PreparationError, match="invalid_model_source"):
        acquire(blob_url, "/tmp/unused-gguf-out", kind="gguf")


def test_finalize_ninfer_bundle_copies_cuda_dlls_and_writes_installation(tmp_path: Path):
    out_dir = tmp_path / "ninfer-out"
    output = open_output_directory(
        out_dir,
        resume=False,
        allowed_parts=set(),
        final_names={"installation.json"},
    )
    bin_dir = output.path / "pkg" / "bin"
    cuda_dir = output.path / "pkg" / "runtime" / "cuda"
    bin_dir.mkdir(parents=True)
    cuda_dir.mkdir(parents=True)
    exe_path = bin_dir / "ninfer-kvmem-server.exe"
    exe_path.write_bytes(b"MZ")
    (cuda_dir / "cublas64_13.dll").write_bytes(b"DLL1")
    (cuda_dir / "cublasLt64_13.dll").write_bytes(b"DLL2")

    _finalize_ninfer_bundle(output, exe_path)

    assert (bin_dir / "cublas64_13.dll").read_bytes() == b"DLL1"
    assert (bin_dir / "cublasLt64_13.dll").read_bytes() == b"DLL2"
    inst = json.loads((output.path / "installation.json").read_text(encoding="utf-8"))
    assert inst["family"] == "ninfer"
    assert Path(inst["executable"]).name == "ninfer-kvmem-server.exe"


def test_scan_assets_and_serve_plan_support_ninfer(tmp_path: Path):
    models_root = tmp_path / "models"
    engines_root = tmp_path / "engines"
    models_root.mkdir()
    eng_dir = engines_root / "ninfer-rtx40" / "bin"
    eng_dir.mkdir(parents=True)

    model_path = _write_ninfer_v2(models_root / "qwen3_5_4b.ninfer", has_mtp=True)
    exe_path = eng_dir / "ninfer-kvmem-server.exe"
    exe_path.write_bytes(b"MZ")
    exe_path.chmod(0o755)

    scanned = scan_assets(
        models_roots=[models_root],
        engine_roots=[engines_root],
        include_engine_meta=True,
    )
    assert any(m["format"] == "ninfer" and m["available"] is True for m in scanned["models"])
    assert any(e["family"] == "ninfer" for e in scanned["engines"])

    plan_out = tmp_path / "serve-out"
    plan = serve_plan.prepare(
        SimpleNamespace(
            model_path=model_path,
            engine_path=exe_path,
            installation=None,
            runtime_receipt=None,
            context_size=8192,
            port=48857,
            out=plan_out,
        )
    )
    assert plan["family"] == "ninfer"
    assert plan["model_kind"] == "ninfer"
    assert "--kv-dtype" in plan["argv"]
    assert "--spec" in plan["argv"]
    assert "mtp" in plan["argv"]
