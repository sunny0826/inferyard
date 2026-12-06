from __future__ import annotations

import json
import struct
from pathlib import Path
from types import SimpleNamespace

import pytest

from inferyard.config import serve_plan
from inferyard.platforms.asset_scan import scan_assets
from inferyard.platforms.ninfer_metadata import inspect_ninfer_file
from inferyard.provisioning.engine_prepare import _finalize_ninfer_bundle
from inferyard.provisioning.model_resolve import parse_resolvable_source
from inferyard.provisioning.model_source import parse_source
from inferyard.provisioning.model_source_download import acquire
from inferyard.provisioning.preparation_io import PreparationError
from inferyard.provisioning.transfer_progress import open_output_directory
from tests.factories import write_executable


def _write_ninfer_v2(path: Path, *, has_mtp: bool = True, with_chat: bool = True) -> Path:
    objects = [{"name": "blk.0.weight", "kind": "tensor", "bytes": 4096}]
    if has_mtp:
        objects.append({"name": "mtp.0.weight", "kind": "tensor", "bytes": 1024})
    if with_chat:
        objects.append({"name": "chat_template.jinja", "kind": "resource", "bytes": 128})
    raw_dir = json.dumps({"identity": {"model_id": "qwen3.5-4b", "architecture": "qwen3_5"}, "objects": objects}).encode("utf-8")
    payload_offset = (16 + len(raw_dir) + 4095) // 4096 * 4096
    path.write_bytes(b"NINFER\x00\x02" + struct.pack("<Q", len(raw_dir)) + raw_dir + b"\x00" * (payload_offset - 16 - len(raw_dir)) + b"\x00" * 4096)
    return path


def _write_ninfer_v3(path: Path) -> Path:
    directory = {
        "components": {"text": {"config": {"model_type": "bonsai", "max_position_embeddings": 32768}}, "mtp": {"layers": 1}},
        "objects": [{"id": "tokenizer_config.json", "kind": "resource", "bytes": 256}],
    }
    raw_dir = json.dumps(directory).encode("utf-8")
    path.write_bytes(b"NINFER\x00\x03" + struct.pack("<Q", len(raw_dir)) + (b"\x11" * 16) + raw_dir + b"\x00" * 1024)
    return path


def test_inspect_ninfer_v2_and_v3_containers(tmp_path: Path):
    v2 = inspect_ninfer_file(_write_ninfer_v2(tmp_path / "qwen3_5_4b.ninfer"))
    assert (v2["status"], v2["version"], v2["name"], v2["architecture"], v2["has_mtp"], v2["chat_template_available"]) == ("available", 2, "qwen3.5-4b", "qwen3_5", True, True)

    v3 = inspect_ninfer_file(_write_ninfer_v3(tmp_path / "Ternary-Bonsai-2.5-27B.ninfer"))
    assert (v3["status"], v3["version"], v3["architecture"], v3["context_length"], v3["has_mtp"], v3["chat_template_available"]) == ("available", 3, "bonsai", 32768, True, True)

    bad = tmp_path / "corrupt.ninfer"
    bad.write_bytes(b"NOT_NINFER_HEADER")
    bad_info = inspect_ninfer_file(bad)
    assert (bad_info["status"], bad_info["reason"]) == ("unavailable", "invalid_or_unreadable_ninfer")


def test_model_source_and_resolve_accept_ninfer_urls():
    blob_url = "https://huggingface.co/v381654729/qwen3.5-4b-ninfer/blob/743a5a6ccbb79cab6ccac0ea20420caa4c64f25e/qwen3_5_4b.ninfer"
    parsed = parse_source(blob_url)
    assert (parsed.repository, parsed.path) == ("v381654729/qwen3.5-4b-ninfer", "qwen3_5_4b.ninfer")

    resolvable = parse_resolvable_source("https://huggingface.co/v381654729/qwen3.5-4b-ninfer/blob/main/qwen3_5_4b.ninfer", kind="ninfer")
    assert (resolvable.kind, resolvable.path) == ("ninfer", "qwen3_5_4b.ninfer")

    gguf_pinned = "https://huggingface.co/Qwen/Qwen3-0.6B-GGUF/blob/23749fefcc72300e3a2ad315e1317431b06b590a/Qwen3-0.6B-Q8_0.gguf"
    for url, out_dir, kind in ((gguf_pinned, "/tmp/unused-ninfer-out", "ninfer"), (blob_url, "/tmp/unused-gguf-out", "gguf")):
        with pytest.raises(PreparationError, match="invalid_model_source"):
            acquire(url, out_dir, kind=kind)


def test_finalize_ninfer_bundle_copies_cuda_dlls_and_writes_installation(tmp_path: Path):
    output = open_output_directory(tmp_path / "ninfer-out", resume=False, allowed_parts=set(), final_names={"installation.json"})
    bin_dir, cuda_dir = output.path / "pkg" / "bin", output.path / "pkg" / "runtime" / "cuda"
    bin_dir.mkdir(parents=True)
    cuda_dir.mkdir(parents=True)
    exe_path = bin_dir / "ninfer-kvmem-server.exe"
    exe_path.write_bytes(b"MZ")
    (cuda_dir / "cublas64_13.dll").write_bytes(b"DLL1")
    (cuda_dir / "cublasLt64_13.dll").write_bytes(b"DLL2")

    _finalize_ninfer_bundle(output, exe_path)
    assert (bin_dir / "cublas64_13.dll").read_bytes() == b"DLL1" and (bin_dir / "cublasLt64_13.dll").read_bytes() == b"DLL2"
    inst = json.loads((output.path / "installation.json").read_text(encoding="utf-8"))
    assert inst["family"] == "ninfer" and Path(inst["executable"]).name == "ninfer-kvmem-server.exe"


def test_scan_assets_and_serve_plan_support_ninfer(tmp_path: Path):
    models_root, engines_root = tmp_path / "models", tmp_path / "engines"
    models_root.mkdir()
    model_path = _write_ninfer_v2(models_root / "qwen3_5_4b.ninfer", has_mtp=True)
    exe_path = write_executable(engines_root / "ninfer-rtx40" / "bin" / "ninfer-kvmem-server.exe", b"MZ")

    scanned = scan_assets(models_roots=[models_root], engine_roots=[engines_root], include_engine_meta=True)
    assert any(m["format"] == "ninfer" and m["available"] is True for m in scanned["models"])
    assert any(e["family"] == "ninfer" for e in scanned["engines"])

    plan = serve_plan.prepare(
        SimpleNamespace(model_path=model_path, engine_path=exe_path, installation=None, runtime_receipt=None, context_size=8192, port=48857, out=tmp_path / "serve-out")
    )
    assert (plan["family"], plan["model_kind"]) == ("ninfer", "ninfer")
    assert all(tok in plan["argv"] for tok in ("--kv-dtype", "--spec", "mtp"))
