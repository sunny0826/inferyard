"""Regression tests for Transformers v5 standalone chat_template.jinja and multimodal processor configs."""

from __future__ import annotations

import hashlib
import json
from pathlib import Path

import httpx
import pytest

from inferyard.errors import UnsupportedFormat
from inferyard.platforms.asset_scan import scan_assets
from inferyard.platforms.model_asset_manifest import model_asset_manifest
from inferyard.platforms.model_assets import DEFINITION as MODEL_ASSETS_DEFINITION, is_asset
from inferyard.provisioning.model_bundle_download import acquire_directory_model


def _sha256(data: bytes) -> str:
    return hashlib.sha256(data).hexdigest()


def test_is_asset_accepts_multimodal_processor_and_quantization_configs():
    for accepted in (
        "preprocessor_config.json",
        "processor_config.json",
        "video_preprocessor_config.json",
        "audio_tokenizer_config.json",
        "quantize_config.json",
        "quantization_config.json",
        "chat_template.jinja",
    ):
        assert is_asset(Path(accepted)), f"expected {accepted} to be recognized as a model asset"

    for ignored in ("README.md", ".gitattributes", "LICENSE", "figure.png"):
        assert not is_asset(Path(ignored)), f"expected {ignored} not to be treated as a model asset"


def test_acquire_directory_model_preserves_multimodal_processor_configs_and_jinja_template(
    tmp_path,
):
    rev = "b" * 40
    tree_url = f"https://huggingface.co/mlx-community/Qwen3.8-27B-4bit/tree/{rev}"
    repo_files = {
        "README.md": b"# ignored card\n",
        "config.json": json.dumps(
            {
                "architectures": ["Qwen3_5ForConditionalGeneration"],
                "model_type": "qwen3_5",
                "text_config": {"max_position_embeddings": 262144},
            }
        ).encode("utf-8"),
        "tokenizer.json": b'{"version":"1.0"}\n',
        "tokenizer_config.json": b'{"tokenizer_class":"Qwen2Tokenizer"}\n',
        "chat_template.jinja": b"{% for m in messages %}{{ m.content }}{% endfor %}\n",
        "preprocessor_config.json": b'{"image_processor_type":"Qwen2VLImageProcessorFast"}\n',
        "processor_config.json": b'{"processor_class":"Qwen3VLProcessor"}\n',
        "video_preprocessor_config.json": b'{"video_processor_type":"Qwen2VLVideoProcessor"}\n',
        "model.safetensors": b"SAFETENSORS_WEIGHTS",
    }

    def handler(request: httpx.Request) -> httpx.Response:
        if "/api/models/" in request.url.path:
            listing = [
                {
                    "type": "file",
                    "path": rel,
                    "size": len(payload),
                    "lfs": {"oid": _sha256(payload), "size": len(payload)},
                }
                for rel, payload in repo_files.items()
            ]
            return httpx.Response(200, json=listing)
        for rel, payload in repo_files.items():
            if request.url.path.endswith(f"/{rel}"):
                return httpx.Response(
                    200, content=payload, headers={"Content-Length": str(len(payload))}
                )
        return httpx.Response(404)

    out_dir = tmp_path / "models" / "qwen3.8-27b-4bit"
    out_dir.parent.mkdir(parents=True)
    transport = httpx.MockTransport(handler)
    with httpx.Client(timeout=httpx.Timeout(10.0), transport=transport, trust_env=False) as client:
        acquire_directory_model(
            tree_url,
            out_dir,
            None,
            timeout_factory=lambda s: httpx.Timeout(s),
            timeout_seconds=30.0,
            client=client,
        )

    assert not (out_dir / "README.md").exists()
    for expected in (
        "preprocessor_config.json",
        "processor_config.json",
        "video_preprocessor_config.json",
        "chat_template.jinja",
    ):
        assert (out_dir / expected).is_file()

    manifest = json.loads((out_dir / "model-assets.json").read_text(encoding="utf-8"))
    assert manifest["definition"] == MODEL_ASSETS_DEFINITION == "model-assets.v3"
    manifest_paths = {item["path"] for item in manifest["files"]}
    assert {
        "preprocessor_config.json",
        "processor_config.json",
        "video_preprocessor_config.json",
        "chat_template.jinja",
    }.issubset(manifest_paths)

    scanned = scan_assets([out_dir.parent])
    assert len(scanned["models"]) == 1
    model = scanned["models"][0]
    assert model["name"] == "qwen3.8-27b-4bit"
    assert model["format"] == "directory"
    assert model["architecture"] == "qwen3_5"
    assert model["context_length"] == 262144
    assert model["available"] is True
    assert model["reason"] is None


def test_scan_assets_directory_chat_template_variants_and_symlink_boundary(tmp_path):
    models_root = tmp_path / "models"
    outside = tmp_path / "outside.jinja"
    outside.write_text("{{ messages }}", encoding="utf-8")

    # 1. tokenizer.json + standalone chat_template.jinja without tokenizer_config.json
    jinja_only = models_root / "jinja-only"
    jinja_only.mkdir(parents=True)
    (jinja_only / "config.json").write_text(
        '{"model_type":"qwen3","max_position_embeddings":32768}'
    )
    (jinja_only / "tokenizer.json").write_text("{}")
    (jinja_only / "chat_template.jinja").write_text("{{ messages }}")
    (jinja_only / "model.safetensors").write_bytes(b"weights")

    # 2. Whitespace-only chat_template.jinja and no chat_template in tokenizer_config.json
    empty_tpl = models_root / "empty-template"
    empty_tpl.mkdir(parents=True)
    (empty_tpl / "config.json").write_text('{"model_type":"qwen3"}')
    (empty_tpl / "tokenizer_config.json").write_text('{"tokenizer_class":"Fast"}')
    (empty_tpl / "chat_template.jinja").write_text("   \n")
    (empty_tpl / "model.safetensors").write_bytes(b"weights")

    # 3. Symlinked chat_template.jinja escaping models_root must not be trusted
    escaped = models_root / "escaped-jinja"
    escaped.mkdir(parents=True)
    (escaped / "config.json").write_text('{"model_type":"qwen3"}')
    (escaped / "tokenizer.json").write_text("{}")
    (escaped / "chat_template.jinja").symlink_to(outside)
    (escaped / "model.safetensors").write_bytes(b"weights")

    scanned = scan_assets([models_root])
    by_name = {m["name"]: m for m in scanned["models"]}

    assert by_name["jinja-only"]["available"] is True
    assert by_name["jinja-only"]["context_length"] == 32768
    assert by_name["jinja-only"]["reason"] is None

    assert by_name["empty-template"]["available"] is False
    assert by_name["empty-template"]["reason"] == "chat_template_unavailable"

    assert by_name["escaped-jinja"]["available"] is False
    assert by_name["escaped-jinja"]["reason"] == "chat_template_unavailable"

    with pytest.raises(UnsupportedFormat):
        model_asset_manifest(jinja_only, definition="model-assets.v2")
