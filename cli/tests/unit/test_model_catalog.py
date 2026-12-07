"""Unit tests for unified root models/ catalog, 5-tier fit, curation, and batch matrix planning."""

from __future__ import annotations

import json
from pathlib import Path

from jsonschema import Draft202012Validator

from inferyard.application.preparation import _resolve_acquire_source
from inferyard.catalog.curation import MatrixPlanOptions, import_evidence, list_pending, plan_pending_matrix
from inferyard.catalog.fit import recommend_catalog
from inferyard.catalog.loader import load_catalog, validate_catalog
from inferyard.cli import main
from inferyard.contracts.schemas import export_schema

GIB = 1 << 30

MAC_64G = {
    "platform": "Darwin",
    "os_version": "15.4",
    "memory": {"total_bytes": 64 * GIB, "available_bytes": 52 * GIB},
    "storage": {"models_disk_free_bytes": 400 * GIB},
    "gpu": {"devices": [{"vendor": "apple", "name": "Apple M4 Max", "metal_supported": True}]},
}

RTX_5090 = {
    "platform": "Windows",
    "os_version": "11",
    "memory": {"total_bytes": 64 * GIB, "available_bytes": 50 * GIB},
    "storage": {"models_disk_free_bytes": 500 * GIB},
    "gpu": {"devices": [{"vendor": "nvidia", "name": "NVIDIA GeForce RTX 5090", "memory_total_bytes": 32 * GIB, "compute_capability": "12.0"}]},
}

AIR_16G = {
    "platform": "Darwin",
    "os_version": "15.4",
    "memory": {"total_bytes": 16 * GIB, "available_bytes": 12 * GIB},
    "storage": {"models_disk_free_bytes": 120 * GIB},
    "gpu": {"devices": [{"vendor": "apple", "name": "Apple M3", "metal_supported": True}]},
}


def test_root_catalog_validates_cleanly() -> None:
    cat = load_catalog(use_cache=False)
    errors = validate_catalog(cat)
    assert errors == []
    assert len(cat["models"]) >= 18


def test_recommend_catalog_spotlight_and_fit_across_machines() -> None:
    cat = load_catalog(use_cache=False)
    mac_snap = recommend_catalog(cat, MAC_64G)
    assert mac_snap["spotlight"]["primary"] is not None
    primary_fam = next(f for f in mac_snap["families"] if f["id"] == mac_snap["spotlight"]["primary"]["family_id"])
    assert primary_fam["curation_tier"] == "verified"
    assert primary_fam["best_variant"]["fit"]["level"] in ("optimal", "fits")
    assert 0.0 < primary_fam["best_variant"]["fit"]["mem_ratio"] <= 1.0

    rtx_snap = recommend_catalog(cat, RTX_5090)
    assert rtx_snap["hardware"]["backend"] == "cuda"
    assert rtx_snap["spotlight"]["primary"] is not None
    # On RTX 5090 Windows, MLX variants must be incompatible while GGUF/ninfer variants fit
    q36 = next(f for f in rtx_snap["families"] if f["id"] == "qwen3.6-35b-a3b")
    mlx_v = next(v for v in q36["variants"] if v["engine"] == "mlx-lm")
    assert mlx_v["fit"]["level"] == "incompatible"
    assert q36["best_variant"]["engine"] != "mlx-lm"

    air_snap = recommend_catalog(cat, AIR_16G, only_compatible=True)
    assert all(f["best_variant"]["fit"]["level"] != "incompatible" for f in air_snap["families"])
    assert len(air_snap["families"]) < len(mac_snap["families"])


def test_pending_and_plan_matrix_produces_valid_matrix_plan(tmp_path: Path) -> None:
    cat = load_catalog(use_cache=False)
    pending = list_pending(cat, platform="Windows")
    assert len(pending) > 0

    bundle = plan_pending_matrix(
        cat,
        hardware=RTX_5090,
        node_name="win-rtx5090",
        options=MatrixPlanOptions(disk_budget_bytes=40 * GIB, max_models=4),
    )
    plan = bundle["matrix_plan"]
    Draft202012Validator(export_schema("matrix_plan")).validate(plan)
    assert plan["node"] == "win-rtx5090"
    assert bundle["planned_download_bytes"] <= 40 * GIB
    assert len(plan["groups"]) >= 1


def test_import_evidence_promotes_l1_and_rejects_unranked(tmp_path: Path) -> None:
    models_dir = tmp_path / "models"
    models_dir.mkdir()
    cat = load_catalog(use_cache=False)
    # Pick one pending artifact from catalog
    pending_items = list_pending(cat)
    assert pending_items
    target_id = pending_items[0]["artifact_id"]

    # Copy catalog.json without evidence for target_id
    clean_cat = json.loads((Path(__file__).resolve().parents[3] / "models" / "catalog.json").read_text(encoding="utf-8"))
    (models_dir / "catalog.json").write_text(json.dumps(clean_cat, ensure_ascii=False, indent=2), encoding="utf-8")

    summary_path = tmp_path / "matrix-summary.json"
    summary_path.write_text(
        json.dumps({
            "run_id": "test-run-01",
            "node": "Win RTX 5090",
            "suite": "zh-core",
            "trials": [
                {"model": target_id, "engine_family": "llama-cpp", "backend": "cuda", "status": "done", "passed": 102, "total": 120, "decode_tps": 94.5},
                {"model": "model-smollm2-135m", "engine_family": "llama-cpp", "backend": "cuda", "status": "done", "passed": 10, "total": 120, "below_speed_floor": True},
                {"model": "model-qwen3-4b-q4km", "engine_family": "llama-cpp", "backend": "cuda", "status": "done", "passed": None, "total": 120, "decode_tps": 50.0},
            ],
        }),
        encoding="utf-8",
    )

    res = import_evidence(summary_path, models_dir=models_dir)
    assert res["imported"] == [target_id]
    assert len(res["rejected"]) == 2

    reloaded = load_catalog(models_dir=models_dir, use_cache=False)
    promoted = next(
        a for f in reloaded["models"] for a in f["artifacts"] if a["id"] == target_id
    )
    assert promoted["curation_tier"] == "verified"
    assert promoted["evidence"][0]["passed"] == 102
    assert promoted["evidence"][0]["peak_mem_bytes"] is None


def test_cli_catalog_verify_and_acquire_id_resolution(capsys) -> None:
    code = main(["catalog", "verify"])
    assert code == 0
    out = json.loads(capsys.readouterr().out)
    assert out["status"] == "verified"

    hf_url = _resolve_acquire_source("model-qwen3-4b-q4km", "huggingface")
    ms_url = _resolve_acquire_source("model-qwen3-4b-q4km", "modelscope")
    assert hf_url.startswith("https://huggingface.co/")
    assert ms_url.startswith("https://modelscope.cn/")
