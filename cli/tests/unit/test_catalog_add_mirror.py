"""Unit tests for HuggingFace -> ModelScope mirror probing and dual-source `catalog add`."""

from __future__ import annotations

import json
from pathlib import Path

import pytest

from inferyard.catalog.curation import CatalogAddOptions, add_catalog_entry
from inferyard.catalog.loader import load_catalog, validate_catalog
from inferyard.cli import main
from inferyard.provisioning import model_resolve
from inferyard.provisioning.model_resolve import (
    build_modelscope_mirror_url,
    mirror_sizes_compatible,
    parse_resolvable_source,
    probe_modelscope_mirror,
)
from inferyard.provisioning.preparation_io import PreparationError

_HF_REV = "a" * 40
_MS_REV = "b" * 40


def _empty_models_dir(tmp_path: Path) -> Path:
    models_dir = tmp_path / "models"
    (models_dir / "evidence").mkdir(parents=True)
    (models_dir / "catalog.json").write_text(
        json.dumps({"schema_version": 1, "definition": "model-catalog.v1", "models": []}) + "\n",
        encoding="utf-8",
    )
    return models_dir


def _hf_gguf_payload(repo: str = "unsloth/Demo-GGUF", path: str = "Demo-Q4_K_M.gguf", size: int = 2_500_000_000) -> dict:
    return {
        "definition": "model-resolve.v1",
        "platform": "huggingface",
        "repository": repo,
        "revision": _HF_REV,
        "path": path,
        "pinned_url": f"https://huggingface.co/{repo}/blob/{_HF_REV}/{path}",
        "download_url": f"https://huggingface.co/{repo}/resolve/{_HF_REV}/{path}",
        "filename": path.rsplit("/", 1)[-1],
        "bytes": size,
        "already_pinned": False,
        "model_requests_sent": 0,
    }


def _ms_gguf_payload(repo: str = "unsloth/Demo-GGUF", path: str = "Demo-Q4_K_M.gguf", size: int = 2_500_000_000) -> dict:
    return {
        "definition": "model-resolve.v1",
        "platform": "modelscope",
        "repository": repo,
        "revision": _MS_REV,
        "path": path,
        "pinned_url": f"https://modelscope.cn/{repo}/blob/{_MS_REV}/{path}",
        "download_url": f"https://modelscope.cn/api/v1/models/{repo}/repo?Revision={_MS_REV}&FilePath={path}",
        "filename": path.rsplit("/", 1)[-1],
        "bytes": size,
        "already_pinned": False,
        "model_requests_sent": 0,
    }


def test_parse_modelscope_directory_urls_under_auto_kind() -> None:
    for url in (
        "https://modelscope.cn/models/mlx-community/Qwen3.6-35B-A3B-4bit",
        "https://modelscope.cn/models/mlx-community/Qwen3.6-35B-A3B-4bit/files",
        "https://modelscope.cn/models/mlx-community/Qwen3.6-35B-A3B-4bit/summary",
    ):
        parsed = parse_resolvable_source(url, kind="auto")
        assert parsed.platform == "modelscope"
        assert parsed.repository == "mlx-community/Qwen3.6-35B-A3B-4bit"
        assert parsed.ref == "master"
        assert parsed.kind == "directory"
        assert parsed.path == ""


def test_build_modelscope_mirror_url_and_size_compatibility() -> None:
    assert (
        build_modelscope_mirror_url(_hf_gguf_payload(path="Q4_K_M/Demo.gguf"))
        == "https://modelscope.cn/models/unsloth/Demo-GGUF/resolve/master/Q4_K_M/Demo.gguf"
    )
    assert (
        build_modelscope_mirror_url(
            {"platform": "huggingface", "repository": "mlx-community/Demo-4bit", "kind": "directory", "path": ""},
        )
        == "https://modelscope.cn/models/mlx-community/Demo-4bit"
    )
    assert build_modelscope_mirror_url(_ms_gguf_payload()) is None

    # Exact match for GGUF/NInfer files; tiny metadata tolerance for MLX/safetensors directories.
    assert mirror_sizes_compatible("gguf", 2_500_000_000, 2_500_000_000) is True
    assert mirror_sizes_compatible("gguf", 2_500_000_000, 2_500_000_001) is False
    assert mirror_sizes_compatible("directory", 20_429_169_263, 20_429_170_095) is True
    assert mirror_sizes_compatible("directory", 20_429_169_263, 10_000_000_000) is False


def test_probe_modelscope_mirror_never_forwards_hf_token_and_checks_bytes(monkeypatch) -> None:
    calls: list[dict] = []

    def fake_resolve(url: str, **kwargs) -> dict:
        calls.append({"url": url, **kwargs})
        return _ms_gguf_payload()

    monkeypatch.setattr(model_resolve, "resolve_model_url", fake_resolve)
    mirror, report = probe_modelscope_mirror(_hf_gguf_payload())
    assert mirror is not None
    assert report["status"] == "matched"
    assert calls[0]["token_env"] is None
    assert calls[0]["url"] == "https://modelscope.cn/models/unsloth/Demo-GGUF/resolve/master/Demo-Q4_K_M.gguf"

    # Reject byte-size mismatch on auto-probe.
    monkeypatch.setattr(model_resolve, "resolve_model_url", lambda *_a, **_k: _ms_gguf_payload(size=1234))
    mirror, report = probe_modelscope_mirror(_hf_gguf_payload())
    assert mirror is None
    assert report["status"] == "size_mismatch"

    # Reject unverified (missing) mirror byte count when primary size is known.
    monkeypatch.setattr(model_resolve, "resolve_model_url", lambda *_a, **_k: {**_ms_gguf_payload(), "bytes": None})
    mirror, report = probe_modelscope_mirror(_hf_gguf_payload())
    assert mirror is None
    assert report["status"] == "size_unverified"

    # Gracefully handle 404 not found.
    def raise_404(*_a, **_k) -> dict:
        raise PreparationError("model_resolve_failed", details={"stage": "resolve", "cause": "not_found"})

    monkeypatch.setattr(model_resolve, "resolve_model_url", raise_404)
    mirror, report = probe_modelscope_mirror(_hf_gguf_payload())
    assert mirror is None
    assert report["status"] == "not_found"


def test_catalog_add_auto_probes_modelscope_and_writes_valid_dual_source(
    tmp_path: Path, monkeypatch, capsys,
) -> None:
    models_dir = _empty_models_dir(tmp_path)
    hf_url = "https://huggingface.co/unsloth/Demo-GGUF/blob/main/Demo-Q4_K_M.gguf"

    def fake_resolve(url: str, **_kwargs) -> dict:
        if "modelscope.cn" in url:
            return _ms_gguf_payload()
        return _hf_gguf_payload()

    monkeypatch.setattr(model_resolve, "resolve_model_url", fake_resolve)
    code = main([
        "catalog", "add",
        "--source", hf_url,
        "--model", "demo-7b",
        "--artifact-id", "model-demo-7b-q4km",
        "--quantization", "Q4_K_M",
        "--models-dir", str(models_dir),
    ])
    assert code == 0
    payload = json.loads(capsys.readouterr().out)["details"]
    assert payload["mirror_probe"]["status"] == "matched"
    assert payload["preferred_source"]["platform"] == "modelscope"
    assert payload["preferred_source"]["pinned_url"].startswith("https://modelscope.cn/")

    cat = load_catalog(models_dir=models_dir, use_cache=False)
    assert validate_catalog(cat, evidence_map={}) == []
    sources = cat["models"][0]["artifacts"][0]["sources"]
    assert list(sources.keys()) == ["hf", "modelscope"]
    assert sources["hf"]["revision"] == _HF_REV
    assert sources["modelscope"]["revision"] == _MS_REV


def test_catalog_add_explicit_cross_org_mirror_and_no_probe_modes(
    tmp_path: Path, monkeypatch, capsys,
) -> None:
    models_dir = _empty_models_dir(tmp_path)
    hf_url = "https://huggingface.co/meta-llama/Demo-GGUF/blob/main/Demo-Q4_K_M.gguf"
    ms_url = "https://modelscope.cn/models/LLM-Research/Demo-GGUF/resolve/master/Demo-Q4_K_M.gguf"

    def fake_resolve(url: str, **_kwargs) -> dict:
        if "modelscope.cn" in url:
            return _ms_gguf_payload(repo="LLM-Research/Demo-GGUF")
        return _hf_gguf_payload(repo="meta-llama/Demo-GGUF")

    monkeypatch.setattr(model_resolve, "resolve_model_url", fake_resolve)
    code = main([
        "catalog", "add",
        "--source", hf_url,
        "--mirror-source", ms_url,
        "--model", "demo-cross-org",
        "--artifact-id", "model-demo-cross-org-q4km",
        "--quantization", "Q4_K_M",
        "--models-dir", str(models_dir),
    ])
    assert code == 0
    details = json.loads(capsys.readouterr().out)["details"]
    assert details["mirror_probe"]["status"] == "explicit"
    assert details["preferred_source"]["platform"] == "modelscope"

    # --no-mirror-probe skips ModelScope lookup and falls back cleanly to HF only.
    seen_urls: list[str] = []

    def track_resolve(url: str, **_kwargs) -> dict:
        seen_urls.append(url)
        return _hf_gguf_payload()

    monkeypatch.setattr(model_resolve, "resolve_model_url", track_resolve)
    res = add_catalog_entry(
        source_url=hf_url,
        model_id="demo-no-probe",
        models_dir=models_dir,
        options=CatalogAddOptions(artifact_id="model-demo-no-probe", probe_modelscope_mirror=False),
    )
    assert seen_urls == [hf_url]
    assert res["mirror_probe"] == {"status": "disabled"}
    assert res["preferred_source"]["platform"] == "huggingface"


def test_catalog_add_blocks_invalid_explicit_mirror(tmp_path: Path, monkeypatch, capsys) -> None:
    models_dir = _empty_models_dir(tmp_path)
    hf_url = "https://huggingface.co/unsloth/Demo-GGUF/blob/main/Demo-Q4_K_M.gguf"
    bad_ms_url = "https://modelscope.cn/models/other/Demo-GGUF/resolve/master/Demo-Q4_K_M.gguf"

    def mismatch_resolve(url: str, **_kwargs) -> dict:
        if "modelscope.cn" in url:
            return _ms_gguf_payload(repo="other/Demo-GGUF", size=999)
        return _hf_gguf_payload()

    monkeypatch.setattr(model_resolve, "resolve_model_url", mismatch_resolve)
    code = main([
        "catalog", "add",
        "--source", hf_url,
        "--mirror-source", bad_ms_url,
        "--model", "demo-mismatch",
        "--models-dir", str(models_dir),
    ])
    assert code == 2
    out = json.loads(capsys.readouterr().out)
    assert out["status"] == "blocked"
    assert "size mismatch" in out["details"]["reason"]
    cat = load_catalog(models_dir=models_dir, use_cache=False)
    assert cat["models"] == []

    # Same-platform explicit mirror must also be rejected.
    monkeypatch.setattr(model_resolve, "resolve_model_url", lambda *_a, **_k: _hf_gguf_payload())
    with pytest.raises(ValueError, match="complementary platform"):
        add_catalog_entry(
            source_url=hf_url,
            model_id="demo-same-platform",
            models_dir=models_dir,
            options=CatalogAddOptions(mirror_source_url=hf_url),
        )
