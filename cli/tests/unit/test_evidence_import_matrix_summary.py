"""Tests for reasoning_mode propagation when importing cross-node matrix summaries."""

from __future__ import annotations

import json
from pathlib import Path

from inferyard.catalog.evidence_import import import_evidence
from inferyard.contracts.validation import validate_document
from inferyard.matrix.runner import _summary


def test_import_evidence_preserves_reasoning_mode_from_matrix_summary_only(tmp_path: Path) -> None:
    models_dir = tmp_path / "models"
    models_dir.mkdir()
    clean_cat = json.loads((Path(__file__).resolve().parents[3] / "models" / "catalog.json").read_text(encoding="utf-8"))
    (models_dir / "catalog.json").write_text(json.dumps(clean_cat, ensure_ascii=False, indent=2), encoding="utf-8")

    # Cross-node collection workflow: only matrix-summary.json + report/studio.json (no matrix-plan.json).
    bundle_dir = tmp_path / "collected"
    report_dir = bundle_dir / "report"
    report_dir.mkdir(parents=True)
    studio_path = report_dir / "studio.json"
    run_path = "/remote/node/trials/t1/attempt-1/run"
    studio_path.write_text(
        json.dumps({
            "kind": "studio-report.v1",
            "runs": [{
                "source": {"run_id": "r1", "path": run_path},
                "model": "model-smollm2-135m",
                "facets": {"bundle_label": "zh-core-v3 · 3.1.0"},
                "profile": {"title": "Mac Studio", "engine": {"adapter": "prism_llama_server_v1", "backend": "metal"}},
                "dashboard": {
                    "quality": {"numerator": 80, "denominator": 120, "excluded": 0, "complete": True},
                    "throughput": {"decode_tokens_per_second": 150.0, "output_tokens_per_second": 120.0},
                    "sampled_peak_rss_bytes": 512 * (1 << 20),
                },
            }],
        }),
        encoding="utf-8",
    )
    plan = {"run_id": "mx-collect", "node": "Mac Studio"}
    state = {"started_at": "2026-12-10T00:00:00+00:00", "smoke": {}}
    records = [{
        "trial_id": "g1--e0m0--c8192--base", "group": "g1", "engine": "llama.cpp",
        "model": "model-smollm2-135m", "context_size": 8192, "variant": "base",
        "extra_args": [], "suite": "zh-core", "status": "done", "reason": None,
        "passed": 80, "total": 120, "decode_tokens_per_second": 150.0,
        "output_tokens_per_second": 120.0, "speed_metric": "decode_tokens_per_second",
        "below_speed_floor": False, "peak_rss_bytes": 512 * (1 << 20), "run_path": run_path,
    }]
    summary = _summary(plan, state, records, "complete", None, str(studio_path))
    assert summary["reasoning_mode"] == "on"
    summary_path = bundle_dir / "matrix-summary.json"
    summary_path.write_text(json.dumps(summary), encoding="utf-8")

    res = import_evidence(summary_path, models_dir=models_dir)
    assert res["imported"] == ["model-smollm2-135m"]
    ev = json.loads((models_dir / "evidence" / "model-smollm2-135m.json").read_text(encoding="utf-8"))
    assert ev["entries"][0]["reasoning_mode"] == "on"

    # Legacy matrix-summary.json without reasoning_mode remains schema-valid.
    legacy_summary = {k: v for k, v in summary.items() if k != "reasoning_mode"}
    validate_document("matrix_summary", legacy_summary)
