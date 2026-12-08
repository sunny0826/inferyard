"""Unit tests for HuggingFace -> ModelScope mirror probing, `catalog add`, and companion evidence import."""

from __future__ import annotations

import json
from pathlib import Path

import httpx
import pytest

from inferyard.catalog.curation import CatalogAddOptions, add_catalog_entry
from inferyard.catalog.evidence_import import import_evidence
from inferyard.catalog.loader import load_catalog, validate_catalog
from inferyard.cli import main
from inferyard.provisioning import model_resolve
from inferyard.provisioning.model_mirror import (
    build_modelscope_mirror_url,
    mirror_sizes_compatible,
    probe_modelscope_mirror,
    verify_mirror_equivalence,
)
from inferyard.provisioning.model_resolve import parse_resolvable_source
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


def _hf_gguf_payload(
    repo: str = "unsloth/Demo-GGUF", path: str = "Demo-Q4_K_M.gguf", size: int | None = 2_500_000_000,
) -> dict:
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


def _ms_gguf_payload(
    repo: str = "unsloth/Demo-GGUF", path: str = "Demo-Q4_K_M.gguf", size: int | None = 2_500_000_000,
) -> dict:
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


def _dir_payload(platform: str, repo: str, rev: str, assets: dict[str, int] | None, total: int) -> dict:
    host = "huggingface.co" if platform == "huggingface" else "modelscope.cn"
    url = f"https://{host}/{repo}/tree/{rev}"
    return {
        "definition": "model-resolve.v1",
        "kind": "directory",
        "platform": platform,
        "repository": repo,
        "revision": rev,
        "path": "",
        "pinned_url": url,
        "download_url": url,
        "filename": repo.rsplit("/", 1)[-1],
        "bytes": total,
        "directory_assets": assets,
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


def test_build_modelscope_mirror_url_and_directory_asset_verification() -> None:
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

    # Exact byte match required for single files; missing either side fails verification.
    assert mirror_sizes_compatible("gguf", 2_500_000_000, 2_500_000_000) is True
    assert mirror_sizes_compatible("gguf", 2_500_000_000, 2_500_000_001) is False
    assert mirror_sizes_compatible("gguf", None, 2_500_000_000) is False
    assert mirror_sizes_compatible("gguf", 2_500_000_000, None) is False

    # Directory verification checks runtime assets by path+size, ignoring README/configuration.json diffs.
    base_assets = {
        "config.json": 1_024,
        "tokenizer.model": 5_000_000,
        "model.safetensors": 20_000_000_000,
    }
    hf_dir = _dir_payload("huggingface", "mlx-community/Demo-4bit", _HF_REV, base_assets, 20_005_001_024)
    ms_dir_ok = _dir_payload("modelscope", "mlx-community/Demo-4bit", _MS_REV, dict(base_assets), 20_005_001_856)
    assert verify_mirror_equivalence(hf_dir, ms_dir_ok, checked_url="https://modelscope.cn/models/mlx-community/Demo-4bit") is None

    # Missing tokenizer.model (5 MB out of 20 GB) must be rejected even though total size is within 0.1%.
    ms_dir_missing_tok = _dir_payload(
        "modelscope", "mlx-community/Demo-4bit", _MS_REV,
        {"config.json": 1_024, "model.safetensors": 20_000_000_000},
        20_000_001_024,
    )
    err = verify_mirror_equivalence(hf_dir, ms_dir_missing_tok, checked_url="https://modelscope.cn/models/mlx-community/Demo-4bit")
    assert err is not None
    assert err["status"] == "assets_mismatch"


def test_probe_modelscope_mirror_credentials_errors_and_missing_bytes(monkeypatch) -> None:
    calls: list[dict] = []

    def fake_resolve(url: str, **kwargs) -> dict:
        calls.append({"url": url, **kwargs})
        return _ms_gguf_payload()

    monkeypatch.setattr(model_resolve, "resolve_model_url", fake_resolve)
    mirror, report = probe_modelscope_mirror(_hf_gguf_payload())
    assert mirror is not None
    assert report["status"] == "matched"
    assert calls[0]["token_env"] is None

    # Missing primary bytes (e.g. HF HEAD 405) must NOT accept an unverified mirror.
    mirror, report = probe_modelscope_mirror(_hf_gguf_payload(size=None))
    assert mirror is None
    assert report["status"] == "size_unverified"

    # Missing mirror bytes must also be rejected.
    monkeypatch.setattr(model_resolve, "resolve_model_url", lambda *_a, **_k: _ms_gguf_payload(size=None))
    mirror, report = probe_modelscope_mirror(_hf_gguf_payload())
    assert mirror is None
    assert report["status"] == "size_unverified"

    # Distinguish 404 (not_found) vs HTTP 429 / transient errors (probe_failed).
    def raise_404(*_a, **_k) -> dict:
        raise PreparationError("model_resolve_failed", details={"stage": "resolve", "failure_cause": "not_found"})

    monkeypatch.setattr(model_resolve, "resolve_model_url", raise_404)
    mirror, report = probe_modelscope_mirror(_hf_gguf_payload())
    assert mirror is None and report["status"] == "not_found"

    def raise_429(*_a, **_k) -> dict:
        raise PreparationError("model_resolve_failed", details={"stage": "resolve", "failure_cause": "rate_limited"})

    monkeypatch.setattr(model_resolve, "resolve_model_url", raise_429)
    mirror, report = probe_modelscope_mirror(_hf_gguf_payload())
    assert mirror is None and report["status"] == "probe_failed"


def test_catalog_add_auto_probe_explicit_mirror_and_vllm_metal_normalization(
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

    # vllm-metal normalizes to schema-valid engine="vllm" with Darwin/metal constraint.
    code = main([
        "catalog", "add",
        "--source", "https://huggingface.co/mlx-community/Demo-vLLM/blob/main/Demo-Q4_K_M.gguf",
        "--model", "demo-vllm-mac",
        "--artifact-id", "model-demo-vllm-mac",
        "--engine", "vllm-metal",
        "--no-mirror-probe",
        "--models-dir", str(models_dir),
    ])
    assert code == 0
    _ = capsys.readouterr()

    cat = load_catalog(models_dir=models_dir, use_cache=False)
    assert validate_catalog(cat, evidence_map={}) == []
    sources = cat["models"][0]["artifacts"][0]["sources"]
    assert list(sources.keys()) == ["hf", "modelscope"]
    vllm_art = cat["models"][1]["artifacts"][0]
    assert vllm_art["platform"] == "darwin/arm64"
    assert vllm_art["profiles"][0]["engine"] == "vllm"
    assert vllm_art["profiles"][0]["platforms"] == {"Darwin": ["metal"]}


def test_catalog_add_blocks_missing_bytes_and_maps_mirror_404_cleanly(
    tmp_path: Path, monkeypatch, capsys,
) -> None:
    models_dir = _empty_models_dir(tmp_path)
    hf_url = "https://huggingface.co/unsloth/Demo-GGUF/blob/main/Demo-Q4_K_M.gguf"
    ms_url = "https://modelscope.cn/models/other/Demo-GGUF/resolve/master/Demo-Q4_K_M.gguf"

    # Explicit mirror 404 must return PreparationError exit code 2 (not 4 / tool_internal_error).
    def resolve_404_mirror(url: str, **_kwargs) -> dict:
        if "modelscope.cn" in url:
            raise PreparationError(
                "model_resolve_failed",
                code=2,
                details={"stage": "resolve", "failure_cause": "not_found"},
            )
        return _hf_gguf_payload()

    monkeypatch.setattr(model_resolve, "resolve_model_url", resolve_404_mirror)
    code = main([
        "catalog", "add",
        "--source", hf_url,
        "--mirror-source", ms_url,
        "--model", "demo-404",
        "--models-dir", str(models_dir),
    ])
    assert code == 2
    out = json.loads(capsys.readouterr().out)
    assert out["status"] == "blocked"
    assert out["limitations"] == ["model_resolve_failed"]
    assert out["details"]["failure_cause"] == "not_found"

    # Explicit mirror with missing HEAD bytes (405 -> None) must be rejected, not written.
    def resolve_missing_ms_bytes(url: str, **_kwargs) -> dict:
        if "modelscope.cn" in url:
            return _ms_gguf_payload(repo="other/Demo-GGUF", size=None)
        return _hf_gguf_payload()

    monkeypatch.setattr(model_resolve, "resolve_model_url", resolve_missing_ms_bytes)
    with pytest.raises(ValueError, match="size_unverified"):
        add_catalog_entry(
            source_url=hf_url,
            model_id="demo-unverified",
            models_dir=models_dir,
            options=CatalogAddOptions(mirror_source_url=ms_url),
        )
    assert load_catalog(models_dir=models_dir, use_cache=False)["models"] == []


def test_import_evidence_uses_sibling_companion_studio_report_across_machines(tmp_path: Path) -> None:
    models_dir = _empty_models_dir(tmp_path)
    cat_doc = json.loads((models_dir / "catalog.json").read_text(encoding="utf-8"))
    cat_doc["models"].append({
        "id": "demo-cuda",
        "title": "Demo CUDA",
        "publisher": "unsloth",
        "architecture": "Demo",
        "params": "8B",
        "max_context": 8192,
        "intents": ["balanced"],
        "capabilities": [],
        "featured_rank": 50,
        "status": "active",
        "summary": {"en": "Demo", "zh-Hans": "演示"},
        "artifacts": [{
            "id": "model-demo-cuda",
            "title": {"en": "Demo CUDA", "zh-Hans": "Demo CUDA"},
            "summary": {"en": "Demo", "zh-Hans": "演示"},
            "format": "gguf",
            "quantization": "Q4_K_M",
            "publisher": "unsloth",
            "platform": "any",
            "download_bytes": 1000,
            "sources": {"hf": {"repo": "unsloth/Demo", "revision": _HF_REV, "path": "demo.gguf"}},
            "profiles": [{
                "engine": "llama-cpp",
                "min_ram_bytes": 1000,
                "min_disk_bytes": 1000,
                "estimated_mem_bytes": 1000,
                "recommended_context": 8192,
                "quality_rank": 50,
            }],
        }],
    })
    (models_dir / "catalog.json").write_text(json.dumps(cat_doc), encoding="utf-8")

    node_dir = tmp_path / "win-node"
    (node_dir / "report").mkdir(parents=True)
    remote_run_path = r"D:\inferyard\run1\runs\trial-ok"
    remote_slow_path = r"D:\inferyard\run1\runs\trial-slow"
    (node_dir / "report" / "studio.json").write_text(
        json.dumps({
            "runs": [
                {
                    "source": {"path": remote_run_path},
                    "profile": {"engine": {"family": "llama-cpp", "backend": "cuda"}},
                    "facets": {"bundle_label": "zh-core · v3.1.0"},
                },
                {
                    "source": {"path": remote_slow_path},
                    "profile": {"engine": {"family": "llama-cpp", "backend": "cuda"}},
                    "facets": {"bundle_label": "zh-core · v3.1.0"},
                },
            ]
        }),
        encoding="utf-8",
    )
    summary_path = node_dir / "matrix-summary.json"
    summary_path.write_text(
        json.dumps({
            "run_id": "cross-machine-test",
            "node": "win-rtx",
            "suite": "zh-core",
            "studio_report": r"D:\inferyard\run1\report\studio.json",
            "trials": [
                {
                    "model": "model-demo-cuda",
                    "engine_family": "llama-cpp",
                    "status": "done",
                    "passed": 80,
                    "total": 120,
                    "decode_tps": 48.5,
                    "below_speed_floor": False,
                    "run_path": remote_run_path,
                },
                {
                    "model": "model-demo-cuda",
                    "engine_family": "llama-cpp",
                    "status": "done",
                    "passed": 80,
                    "total": 120,
                    "decode_tps": 5.0,
                    "below_speed_floor": True,
                    "run_path": remote_slow_path,
                },
            ],
        }),
        encoding="utf-8",
    )

    res = import_evidence(summary_path, models_dir=models_dir)
    assert res["imported"] == ["model-demo-cuda"]
    assert len(res["rejected"]) == 1
    ev_doc = json.loads((models_dir / "evidence" / "model-demo-cuda.json").read_text(encoding="utf-8"))
    assert ev_doc["entries"][0]["backends"] == ["cuda"]
    assert ev_doc["entries"][0]["speed_tps"] == 48.5


def test_http_directory_probe_handles_pagination_503_and_zero_byte_assets() -> None:
    hf_files = [
        {"type": "file", "path": "config.json", "size": 120},
        {"type": "file", "path": "tokenizer.model", "size": 5000},
        {"type": "file", "path": "__init__.py", "size": 0},
        {"type": "file", "path": "model-00001.safetensors", "size": 10000},
    ]
    ms_files = [
        {"Type": "blob", "Path": "config.json", "Size": 120, "Revision": _MS_REV},
        {"Type": "blob", "Path": "tokenizer.model", "Size": 5000, "Revision": _MS_REV},
        {"Type": "blob", "Path": "__init__.py", "Size": 0, "Revision": _MS_REV},
        {"Type": "blob", "Path": "model-00001.safetensors", "Size": 10000, "Revision": _MS_REV},
        {"Type": "blob", "Path": "configuration.json", "Size": 72, "Revision": _MS_REV},
    ]
    state = {"hf_paginated": False, "ms_503_on_pinned": False}

    def handler(request: httpx.Request) -> httpx.Response:
        url = str(request.url)
        if request.url.host == "huggingface.co" and "/api/models/" in url and "/revision/" in url:
            return httpx.Response(200, json={"sha": _HF_REV})
        if request.url.host == "huggingface.co" and "/tree/" in url:
            headers = {"Link": '<https://huggingface.co/api/models/org/repo/tree/next>; rel="next"'} if state["hf_paginated"] else {}
            return httpx.Response(200, json=hf_files, headers=headers)
        if request.url.host == "modelscope.cn" and "Revision=master" in url:
            return httpx.Response(200, json={"Code": 200, "Success": True, "Data": {"Files": ms_files}})
        if request.url.host == "modelscope.cn" and f"Revision={_MS_REV}" in url:
            if state["ms_503_on_pinned"]:
                return httpx.Response(503, text="service unavailable")
            return httpx.Response(200, json={"Code": 200, "Success": True, "Data": {"Files": ms_files}})
        return httpx.Response(404)

    with httpx.Client(transport=httpx.MockTransport(handler)) as client:
        # 1. Zero-byte __init__.py on both sides matches cleanly.
        hf_ok = model_resolve.resolve_model_url("https://huggingface.co/org/repo", kind="directory", client=client)
        assert hf_ok["directory_assets"]["__init__.py"] == 0
        mirror, rep = probe_modelscope_mirror(hf_ok, client=client)
        assert mirror is not None and rep["status"] == "matched"

        # 2. Paginated HF tree must NOT claim mirror match -> assets_unverified.
        state["hf_paginated"] = True
        hf_paged = model_resolve.resolve_model_url("https://huggingface.co/org/repo", kind="directory", client=client)
        assert hf_paged["directory_assets"] is None
        mirror, rep = probe_modelscope_mirror(hf_paged, client=client)
        assert mirror is None and rep["status"] == "assets_unverified"

        # 3. ModelScope pinned tree 503 must surface as probe_failed (not assets_unverified).
        state["hf_paginated"] = False
        state["ms_503_on_pinned"] = True
        mirror, rep = probe_modelscope_mirror(hf_ok, client=client)
        assert mirror is None and rep["status"] == "probe_failed"

