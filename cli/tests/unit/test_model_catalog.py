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
                {
                    "model": target_id,
                    "engine_family": "llama-cpp",
                    "backend": "cuda",
                    "status": "done",
                    "passed": 102,
                    "total": 120,
                    "decode_tokens_per_second": 94.5,
                    "output_tokens_per_second": 88.2,
                    "peak_rss_bytes": 8 * (1 << 30),
                },
                {
                    "model": "model-smollm2-135m",
                    "engine_family": "llama-cpp",
                    "backend": "cuda",
                    "status": "done",
                    "passed": 10,
                    "total": 120,
                    "below_speed_floor": True,
                },
                {
                    "model": "model-qwen3-4b-q4km",
                    "engine_family": "llama-cpp",
                    "backend": "cuda",
                    "status": "done",
                    "passed": None,
                    "total": 120,
                    "decode_tokens_per_second": 50.0,
                },
                {
                    "model": "model-qwen3-4b-q4km",
                    "engine_family": "llama-cpp",
                    "status": "done",
                    "passed": 80,
                    "total": 120,
                    "decode_tokens_per_second": 55.0,
                },
            ],
        }),
        encoding="utf-8",
    )

    res = import_evidence(summary_path, models_dir=models_dir)
    assert res["imported"] == [target_id]
    assert len(res["rejected"]) == 3
    assert any(r["reason"] == "missing_backend" for r in res["rejected"])

    reloaded = load_catalog(models_dir=models_dir, use_cache=False)
    promoted = next(
        a for f in reloaded["models"] for a in f["artifacts"] if a["id"] == target_id
    )
    assert promoted["curation_tier"] == "verified"
    assert promoted["evidence"][0]["passed"] == 102
    assert promoted["evidence"][0]["speed_tps"] == 94.5
    assert promoted["evidence"][0]["speed_metric"] == "decode_tps"
    assert promoted["evidence"][0]["peak_mem_bytes"] == 8 * (1 << 30)


def test_import_evidence_reads_real_studio_v3_report(tmp_path: Path) -> None:
    models_dir = tmp_path / "models"
    models_dir.mkdir()
    clean_cat = json.loads((Path(__file__).resolve().parents[3] / "models" / "catalog.json").read_text(encoding="utf-8"))
    (models_dir / "catalog.json").write_text(json.dumps(clean_cat, ensure_ascii=False, indent=2), encoding="utf-8")

    # 1. Real Studio v3 report with real bundle_label ("zh-core-v3 · 3.0.0"), hip backend, and llama_cpp_b11146_v1 adapter.
    studio_report = tmp_path / "studio.json"
    studio_report.write_text(
        json.dumps({
            "kind": "studio-report.v1",
            "runs": [
                {
                    "source": {"run_id": "run-studio-01", "path": str(tmp_path / "trials" / "t1")},
                    "model": "Qwen3-4B-Q4_K_M.gguf",
                    "facets": {"bundle_label": "zh-core-v3 · 3.0.0"},
                    "profile": {
                        "title": "AMD ROCm Node",
                        "engine": {"adapter": "llama_cpp_b11146_v1", "backend": "hip"},
                        "machine": {"cpu": "AMD Ryzen 9"},
                    },
                    "dashboard": {
                        "quality": {"numerator": 96, "denominator": 120, "excluded": 0, "complete": True, "reason": None},
                        "throughput": {
                            "output_tokens_per_second": 112.4,
                            "decode_tokens_per_second": 128.6,
                        },
                        "sampled_peak_rss_bytes": 4 * (1 << 30),
                    },
                }
            ],
        }),
        encoding="utf-8",
    )
    res = import_evidence(studio_report, models_dir=models_dir, artifact_id="model-qwen3-4b-q4km")
    assert res["imported"] == ["model-qwen3-4b-q4km"]
    ev = json.loads((models_dir / "evidence" / "model-qwen3-4b-q4km.json").read_text(encoding="utf-8"))
    assert ev["entries"][0]["engine"] == "llama-cpp"
    assert ev["entries"][0]["backends"] == ["hip"]
    assert ev["entries"][0]["suite"] == "zh-core"
    assert ev["entries"][0]["speed_tps"] == 128.6
    assert ev["entries"][0]["peak_mem_bytes"] == 4 * (1 << 30)
    assert main(["catalog", "verify", "--models-dir", str(models_dir)]) == 0
    # Imported artifact must no longer be listed as pending for zh-core.
    reloaded = load_catalog(models_dir=models_dir, use_cache=False)
    assert "model-qwen3-4b-q4km" not in {p["artifact_id"] for p in list_pending(reloaded, suite="zh-core")}

    # 2. Real matrix-summary.json when studio_report export failed (None) resolves engine/backend/suite from inputs.json envelope.
    run_dir = tmp_path / "trials" / "t2"
    run_dir.mkdir(parents=True)
    (run_dir / "inputs.json").write_text(
        json.dumps({
            "layout_version": 2,
            "documents": {
                "config": {
                    "payload": {
                        "engine": {"adapter": "prism_llama_server_v1", "backend": "cuda"},
                    }
                },
                "bundle": {
                    "payload": {
                        "bundle_id": "zh-core-v3",
                    }
                },
            },
        }),
        encoding="utf-8",
    )
    matrix_summary = tmp_path / "matrix-summary.json"
    matrix_summary.write_text(
        json.dumps({
            "schema_version": 3,
            "run_id": "matrix-01",
            "node": "Win RTX 5090",
            "studio_report": None,
            "trials": [
                {
                    "trial_id": "t2",
                    "engine": "llama.cpp",
                    "model": "model-smollm2-135m",
                    "status": "done",
                    "run_path": str(run_dir),
                    "passed": 88,
                    "total": 120,
                    "decode_tokens_per_second": 210.0,
                    "peak_rss_bytes": 512 * (1 << 20),
                }
            ],
        }),
        encoding="utf-8",
    )
    mres = import_evidence(matrix_summary, models_dir=models_dir)
    assert mres["imported"] == ["model-smollm2-135m"]
    smol_ev = json.loads((models_dir / "evidence" / "model-smollm2-135m.json").read_text(encoding="utf-8"))
    assert smol_ev["entries"][0]["backends"] == ["cuda"]
    assert smol_ev["entries"][0]["suite"] == "zh-core"
    assert main(["catalog", "verify", "--models-dir", str(models_dir)]) == 0


def test_plan_matrix_suite_parity_empty_out_assets_scan_and_zero_budget(tmp_path: Path, capsys) -> None:
    import pytest

    from inferyard.catalog.curation import CatalogAddOptions, _build_new_artifact
    from inferyard.catalog.fit import _extract_hardware_profile, evaluate_artifact_fit
    from inferyard.errors import ContractError

    cat = load_catalog(use_cache=False)

    # 1. lfm25-24b-a2b is separated from lfm2-8b-a1b and PolyStrata GGUF raises actionable ContractError.
    lfm25 = next((f for f in cat["models"] if f["id"] == "lfm25-24b-a2b"), None)
    lfm8 = next((f for f in cat["models"] if f["id"] == "lfm2-8b-a1b"), None)
    assert lfm25 is not None and lfm8 is not None
    assert {a["id"] for a in lfm25["artifacts"]} == {"polystrata-lfm25-ud-q4-k-xl", "polystrata-lfm25-ud-q3-k-xl"}
    assert all("lfm25" not in a["id"] for a in lfm8["artifacts"])
    with pytest.raises(ContractError, match="acquire-polystrata.*--model"):
        _resolve_acquire_source("polystrata-lfm25-ud-q4-k-xl", "huggingface")

    # 2. pending --suite zh-smoke and plan-matrix --suite zh-smoke share suite-specific evidence check.
    smoke_pending_ids = {p["artifact_id"] for p in list_pending(cat, suite="zh-smoke")}
    assert "model-qwen3-4b-q4km" in smoke_pending_ids
    win_hw = {
        "platform": "Windows",
        "architecture": "amd64",
        "memory_total_bytes": 64 * (1 << 30),
        "disk_free_bytes": 200 * (1 << 30),
        "gpus": [{"vendor": "NVIDIA", "name": "RTX 5090", "memory_total_bytes": 32 * (1 << 30)}],
    }
    # Real assets scan format: unavailable or unknown-size GGUFs must NOT match; valid available GGUF matches.
    qwen4b = next(a for f in cat["models"] for a in f["artifacts"] if a["id"] == "model-qwen3-4b-q4km")
    qwen4b_name = Path(qwen4b["sources"]["hf"]["path"]).name
    qwen4b_local_path = f"C:/models/{qwen4b_name}"
    broken_scan = {
        "models": [
            {"path": qwen4b_local_path, "name": qwen4b_name, "format": "gguf", "available": False, "size_bytes": qwen4b["download_bytes"]},
            {"path": "C:/models/unknown-size/" + qwen4b_name, "name": qwen4b_name, "format": "gguf", "available": True, "size_bytes": None},
        ],
        "engines": [],
    }
    broken_plan = plan_pending_matrix(
        cat, hardware=win_hw, node_name="win-5090", assets_scan=broken_scan,
        options=MatrixPlanOptions(suite="zh-smoke", max_models=30),
    )
    broken_models = {m["name"]: m["path"] for g in broken_plan["matrix_plan"]["groups"] for m in g["models"]}
    assert broken_models.get("model-qwen3-4b-q4km") == "<acquire:model-qwen3-4b-q4km>"

    assets_scan = {
        "models": [
            {
                "path": qwen4b_local_path,
                "name": qwen4b_name,
                "format": "gguf",
                "available": True,
                "size_bytes": qwen4b["download_bytes"],
            }
        ],
        "engines": [],
    }
    smoke_plan = plan_pending_matrix(
        cat,
        hardware=win_hw,
        node_name="win-5090",
        assets_scan=assets_scan,
        options=MatrixPlanOptions(suite="zh-smoke", max_models=30),
    )
    planned_models = {m["name"]: m["path"] for g in smoke_plan["matrix_plan"]["groups"] for m in g["models"]}
    assert planned_models.get("model-qwen3-4b-q4km") == qwen4b_local_path

    # 3. Zero remaining disk budget (10 GiB free OR explicit 0 bytes free) must block downloads.
    for free_bytes in (10 * (1 << 30), 0):
        tight_hw = {**win_hw, "models_disk_free_bytes": free_bytes, "disk_free_bytes": 200 * (1 << 30)}
        zero_plan = plan_pending_matrix(cat, hardware=tight_hw, node_name="tight-node")
        assert zero_plan["acquire_list"] == []

    # 4. CLI plan-matrix --out must NOT write an invalid empty matrix_plan file when no groups fit.
    hw_file = tmp_path / "tiny-hw.json"
    hw_file.write_text(
        json.dumps({**win_hw, "memory_total_bytes": 128 * (1 << 20), "disk_free_bytes": 1 << 20, "gpus": []}),
        encoding="utf-8",
    )
    out_file = tmp_path / "empty-plan.json"
    code = main(["catalog", "plan-matrix", "--hardware-json", str(hw_file), "--out", str(out_file)])
    assert code == 0
    payload = json.loads(capsys.readouterr().out)
    assert payload["status"] == "empty"
    assert not out_file.exists()

    # 5. catalog add --engine mlx-lm must enforce Darwin/Metal constraint and be incompatible on Windows.
    mlx_art = _build_new_artifact(
        {"platform": "huggingface", "repository": "mlx-community/Test-4bit", "revision": "a" * 40, "kind": "directory", "bytes": 4 * (1 << 30)},
        "test-mlx",
        CatalogAddOptions(engine="mlx-lm", quantization="4-bit"),
    )
    assert mlx_art["profiles"][0]["platforms"] == {"Darwin": ["metal"]}
    win_fit = evaluate_artifact_fit(mlx_art, mlx_art["profiles"][0], _extract_hardware_profile(win_hw))
    assert win_fit["level"] == "incompatible"
    assert win_fit["reason_code"] == "platform_unsupported"


def test_cli_catalog_verify_and_acquire_id_resolution(capsys) -> None:
    code = main(["catalog", "verify"])
    assert code == 0
    out = json.loads(capsys.readouterr().out)
    assert out["status"] == "verified"

    hf_url = _resolve_acquire_source("model-qwen3-4b-q4km", "huggingface")
    ms_url = _resolve_acquire_source("model-qwen3-4b-q4km", "modelscope")
    assert hf_url.startswith("https://huggingface.co/")
    assert ms_url.startswith("https://modelscope.cn/")


def test_v3_only_evidence_and_strict_backend_isolation() -> None:
    cat = load_catalog(use_cache=False)

    # 1. Single benchmark standard: no legacy zh-core-v2 evidence entries remain in root models/evidence/.
    for fam in cat["models"]:
        for art in fam["artifacts"]:
            for ev in art.get("evidence", []):
                assert ev.get("suite") == "zh-core"

    # 2. On Windows CUDA 16 GiB VRAM, spotlight picks verified v3 CUDA Qwen3-8B (67/120).
    win_16g_vram = {
        "platform": "Windows",
        "os_version": "11",
        "memory": {"total_bytes": 32 * GIB, "available_bytes": 24 * GIB},
        "storage": {"models_disk_free_bytes": 300 * GIB},
        "gpu": {"devices": [{"vendor": "nvidia", "name": "NVIDIA GeForce RTX 4080", "memory_total_bytes": 16 * GIB, "compute_capability": "8.9"}]},
    }
    win_snap = recommend_catalog(cat, win_16g_vram)
    assert win_snap["spotlight"]["primary"] is not None
    assert win_snap["spotlight"]["primary"]["artifact_id"] == "model-qwen3-8b-q4km"

    # 3. Backend mismatch returns None instead of leaking Apple Metal speed onto CUDA/CPU users.
    qwen4_fam = next(f for f in win_snap["families"] if f["id"] == "qwen4-35b-a3b")
    q4km = next(v for v in qwen4_fam["variants"] if v["id"] == "model-qwen4-35b-a3b-q4km")
    assert q4km["evidence"] is None

    q06_win = next(f for f in win_snap["families"] if f["id"] == "qwen3-0.6b")
    q06_win_v = next(v for v in q06_win["variants"] if v["id"] == "model-qwen3-0.6b-q8")
    assert q06_win_v["evidence"] is None

    # 4. On macOS Metal, Metal-measured v3 evidence attaches cleanly.
    mac_snap = recommend_catalog(cat, MAC_64G)
    q06_mac = next(f for f in mac_snap["families"] if f["id"] == "qwen3-0.6b")
    q06_mac_v = next(v for v in q06_mac["variants"] if v["id"] == "model-qwen3-0.6b-q8")
    assert q06_mac_v["evidence"] is not None
    assert q06_mac_v["evidence"]["backends"] == ["metal"]
    assert q06_mac_v["evidence"]["passed"] == 26


def test_stale_v2_cache_falls_back_to_bundled_and_import_rejects_v2(tmp_path: Path) -> None:
    clean_cat = json.loads((Path(__file__).resolve().parents[3] / "models" / "catalog.json").read_text(encoding="utf-8"))
    legacy_entry = {
        "engine": "llama-cpp", "backends": ["cuda"], "suite": "zh-core-v2",
        "passed": 95, "total": 120, "pass_rate": 0.792,
        "speed_tps": 28.75, "speed_metric": "decode_tps",
        "peak_mem_bytes": 5808943923, "hardware_label": "MX550 2GB",
    }

    # 1. Stale cache with zh-core-v2 suite OR pre-v3 unversioned zh-core must be ignored.
    for case_name, entry in (
        ("v2-suite", legacy_entry),
        ("pre-v3-unversioned", {**legacy_entry, "suite": "zh-core"}),
    ):
        cache_dir = tmp_path / case_name
        cache_dir.mkdir()
        (cache_dir / "catalog.bundle.json").write_text(
            json.dumps({"catalog": clean_cat, "evidence": {"model-lfm2-8b-a1b-q4km": [entry]}}),
            encoding="utf-8",
        )
        loaded = load_catalog(use_cache=True, cache_dir=cache_dir)
        assert loaded["_source_kind"] == "bundled"
        lfm = next(a for f in loaded["models"] for a in f["artifacts"] if a["id"] == "model-lfm2-8b-a1b-q4km")
        assert lfm["evidence"] == []

    # 2. import_evidence rejects zh-core-v2 and missing bundle_label on both Studio and matrix reports.
    models_dir = tmp_path / "models"
    models_dir.mkdir()
    (models_dir / "catalog.json").write_text(json.dumps(clean_cat), encoding="utf-8")

    def _studio_run(label: str | None) -> dict:
        facets = {"bundle_label": label} if label is not None else {}
        return {
            "source": {"run_id": "legacy-run"}, "model": "model-lfm2-8b-a1b-q4km",
            "facets": facets,
            "profile": {"title": "Host", "engine": {"family": "llama-cpp", "backend": "cuda"}, "machine": {"cpu": "x86"}},
            "dashboard": {
                "quality": {"numerator": 95, "denominator": 120, "complete": True},
                "throughput": {"decode_tokens_per_second": 28.75},
                "sampled_peak_rss_bytes": 5808943923,
            },
        }

    bad_studio = tmp_path / "bad-studio.json"
    bad_studio.write_text(
        json.dumps({"kind": "studio-report.v1", "runs": [_studio_run("zh-core-v2 · 2.0.0"), _studio_run(None)]}),
        encoding="utf-8",
    )
    res_studio = import_evidence(bad_studio, models_dir=models_dir)
    assert res_studio["imported"] == []
    assert [r["reason"] for r in res_studio["rejected"]] == ["unsupported_suite", "unsupported_suite"]

    bad_matrix = tmp_path / "bad-matrix.json"
    bad_matrix.write_text(
        json.dumps({
            "run_id": "legacy-m", "node": "Host", "suite": "zh-core-v2",
            "trials": [{
                "model": "model-lfm2-8b-a1b-q4km", "engine_family": "llama-cpp", "backend": "cuda",
                "status": "done", "passed": 95, "total": 120, "decode_tokens_per_second": 28.75,
            }],
        }),
        encoding="utf-8",
    )
    res_matrix = import_evidence(bad_matrix, models_dir=models_dir)
    assert res_matrix["imported"] == []
    assert [r["reason"] for r in res_matrix["rejected"]] == ["unsupported_suite"]
