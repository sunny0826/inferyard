"""Benchmark evidence import from matrix-summary.json and studio.json (v3)."""

from __future__ import annotations

import json
from dataclasses import dataclass
from datetime import UTC, datetime
from pathlib import Path

from inferyard import __version__
from inferyard.catalog.loader import (
    clear_catalog_cache,
    find_artifact,
)
from inferyard.contracts.json_digest import JSONRecord, JSONValue

__all__ = ["import_evidence"]

_VALID_BACKENDS = frozenset({"metal", "cuda", "rocm", "cpu"})
_BACKEND_ALIASES = {"hip": "rocm"}


@dataclass(frozen=True)
class _ReportMeta:
    suite: str
    run_id: str
    hw_label: str
    version: str


def _as_dict(value: JSONValue) -> JSONRecord:
    return value if isinstance(value, dict) else {}


def _dict_items(value: JSONValue) -> list[JSONRecord]:
    return [item for item in value if isinstance(item, dict)] if isinstance(value, list) else []


def _opt_int(value: JSONValue) -> int | None:
    if isinstance(value, bool):
        return None
    if isinstance(value, int):
        return value
    if isinstance(value, float):
        return int(value)
    return None


def _opt_pos_float(value: JSONValue) -> float | None:
    if isinstance(value, (int, float)) and not isinstance(value, bool) and value > 0:
        return float(value)
    return None


def _first_str(*values: JSONValue, default: str = "") -> str:
    for val in values:
        if isinstance(val, str) and val.strip():
            return val.strip()
    return default


def _resolve_backend(raw: JSONValue, engine: str) -> str | None:
    text = str(raw or "").strip().lower()
    text = _BACKEND_ALIASES.get(text, text)
    if text in _VALID_BACKENDS:
        return text
    if engine in ("mlx-lm", "vllm-metal"):
        return "metal"
    return None


def _valid_metrics(passed: JSONValue, total: JSONValue, speed: JSONValue) -> tuple[int, int, float] | None:
    p_int, t_int, s_val = _opt_int(passed), _opt_int(total), _opt_pos_float(speed)
    if p_int is None or t_int is None or t_int <= 0 or s_val is None:
        return None
    return p_int, t_int, s_val


def _extract_speed(record: JSONRecord) -> tuple[float | None, str]:
    for key, metric in (
        ("decode_tokens_per_second", "decode_tps"),
        ("decode_tps", "decode_tps"),
        ("output_tokens_per_second", "output_tps"),
        ("output_tps", "output_tps"),
        ("speed_tps", str(record.get("speed_metric") or "output_tps")),
        ("tokens_per_second", "output_tps"),
    ):
        val = _opt_pos_float(record.get(key))
        if val is not None:
            norm = metric if metric in ("decode_tps", "output_tps") else "output_tps"
            return val, norm
    return None, "output_tps"


def _build_evidence_record(
    artifact_id: str, metrics: tuple[int, int, float], fields: JSONRecord,
) -> JSONRecord:
    passed, total, speed = metrics
    return {
        "artifact_id": artifact_id,
        "entry": {
            **fields,
            "passed": passed,
            "total": total,
            "pass_rate": round(passed / total, 4),
            "speed_tps": round(speed, 2),
            "measured_at": datetime.now(UTC).isoformat(),
        },
    }


def _extract_matrix_trial(
    trial: JSONRecord, meta: _ReportMeta, artifact_id: str | None,
) -> tuple[JSONRecord | None, JSONRecord | None]:
    tid = _first_str(artifact_id, trial.get("model"))
    status = str(trial.get("status") or "")
    if status != "done" or trial.get("below_speed_floor") is True:
        return None, {"artifact_id": tid, "reason": f"status={status}"}
    speed_val, speed_metric = _extract_speed(trial)
    metrics = _valid_metrics(trial.get("passed"), trial.get("total"), speed_val)
    if metrics is None:
        return None, {"artifact_id": tid, "reason": "incomplete_metrics_unranked"}
    engine = _first_str(trial.get("engine_family"), trial.get("engine"), default="llama-cpp")
    backend = _resolve_backend(trial.get("backend"), engine)
    if backend is None:
        return None, {"artifact_id": tid, "reason": "missing_backend"}
    fields: JSONRecord = {
        "engine": engine,
        "backends": [backend],
        "suite": _first_str(trial.get("suite"), meta.suite, default="zh-core"),
        "speed_metric": speed_metric,
        "peak_mem_bytes": _opt_int(trial.get("peak_rss_bytes")) or _opt_int(trial.get("peak_mem_bytes")),
        "hardware_label": _first_str(trial.get("hardware_label"), meta.hw_label),
        "inferyard_version": meta.version,
        "source_run_id": meta.run_id or "matrix-import",
    }
    return _build_evidence_record(tid, metrics, fields), None


def _extract_matrix_trials(
    report: JSONRecord, artifact_id: str | None,
) -> tuple[list[JSONRecord], list[JSONRecord]]:
    meta = _ReportMeta(
        suite=str(report.get("suite") or "zh-core"),
        run_id=str(report.get("run_id") or ""),
        hw_label=str(report.get("node") or ""),
        version=str(report.get("inferyard_version") or __version__),
    )
    accepted: list[JSONRecord] = []
    rejected: list[JSONRecord] = []
    for trial in _dict_items(report.get("trials")):
        ok, err = _extract_matrix_trial(trial, meta, artifact_id)
        if ok is not None:
            accepted.append(ok)
        elif err is not None:
            rejected.append(err)
    return accepted, rejected


def _extract_studio_run(
    run: JSONRecord, artifact_id: str | None,
) -> tuple[JSONRecord | None, JSONRecord | None]:
    tid = _first_str(artifact_id, run.get("model"))
    dashboard = _as_dict(run.get("dashboard"))
    quality = _as_dict(dashboard.get("quality"))
    if quality.get("complete") is False:
        return None, {"artifact_id": tid, "reason": "incomplete_metrics_unranked"}
    throughput = _as_dict(dashboard.get("throughput"))
    speed_val, speed_metric = _extract_speed(throughput)
    metrics = _valid_metrics(quality.get("numerator"), quality.get("denominator"), speed_val)
    if metrics is None:
        return None, {"artifact_id": tid, "reason": "incomplete_metrics_unranked"}
    profile = _as_dict(run.get("profile"))
    eng_obj = _as_dict(profile.get("engine"))
    engine = _first_str(eng_obj.get("family"), eng_obj.get("adapter"), default="llama-cpp")
    backend = _resolve_backend(eng_obj.get("backend"), engine)
    if backend is None:
        return None, {"artifact_id": tid, "reason": "missing_backend"}
    facets, source = _as_dict(run.get("facets")), _as_dict(run.get("source"))
    machine = _as_dict(profile.get("machine"))
    fields: JSONRecord = {
        "engine": engine,
        "backends": [backend],
        "suite": _first_str(facets.get("bundle_label"), default="zh-core"),
        "speed_metric": speed_metric,
        "peak_mem_bytes": _opt_int(dashboard.get("sampled_peak_rss_bytes")),
        "hardware_label": _first_str(profile.get("title"), machine.get("cpu")),
        "inferyard_version": __version__,
        "source_run_id": _first_str(source.get("run_id"), default="studio-import"),
    }
    return _build_evidence_record(tid, metrics, fields), None


def _extract_studio_runs(
    report: JSONRecord, artifact_id: str | None,
) -> tuple[list[JSONRecord], list[JSONRecord]]:
    runs = _dict_items(report.get("runs"))
    if not runs:
        return [], [{"artifact_id": artifact_id or "<unknown>", "reason": "unrecognized_report_format"}]
    accepted: list[JSONRecord] = []
    rejected: list[JSONRecord] = []
    use_explicit = artifact_id if len(runs) == 1 else None
    for run in runs:
        ok, err = _extract_studio_run(run, use_explicit)
        if ok is not None:
            accepted.append(ok)
        elif err is not None:
            rejected.append(err)
    return accepted, rejected


def _extract_trials_from_report(
    report: JSONRecord, artifact_id: str | None,
) -> tuple[list[JSONRecord], list[JSONRecord]]:
    if isinstance(report.get("trials"), list):
        return _extract_matrix_trials(report, artifact_id)
    if isinstance(report.get("runs"), list):
        return _extract_studio_runs(report, artifact_id)
    return [], [{"artifact_id": artifact_id or "<unknown>", "reason": "unrecognized_report_format"}]


def _upsert_evidence_entry(entries: list[JSONRecord], new_entry: JSONRecord) -> None:
    for idx, existing in enumerate(entries):
        if (
            existing.get("engine") == new_entry["engine"]
            and existing.get("backends") == new_entry["backends"]
            and existing.get("suite") == new_entry["suite"]
        ):
            entries[idx] = new_entry
            return
    entries.append(new_entry)


def import_evidence(
    report_path: Path, *, models_dir: Path, artifact_id: str | None = None,
) -> JSONRecord:
    """Verify and import benchmark evidence from matrix-summary.json or studio.json into models/evidence/."""
    report = json.loads(report_path.read_text(encoding="utf-8"))
    catalog_doc = json.loads((models_dir / "catalog.json").read_text(encoding="utf-8"))
    accepted, rejected = _extract_trials_from_report(report, artifact_id)

    ev_dir = models_dir / "evidence"
    ev_dir.mkdir(parents=True, exist_ok=True)
    imported: list[str] = []

    for item in accepted:
        aid = str(item["artifact_id"])
        if find_artifact(catalog_doc, aid) is None:
            rejected.append({"artifact_id": aid, "reason": "unknown_artifact_id"})
            continue
        ev_file = ev_dir / f"{aid}.json"
        entries = _dict_items(json.loads(ev_file.read_text(encoding="utf-8")).get("entries")) if ev_file.is_file() else []
        _upsert_evidence_entry(entries, _as_dict(item["entry"]))
        ev_doc: JSONRecord = {
            "schema_version": 1, "definition": "model-evidence.v1",
            "artifact_id": aid, "entries": entries,
        }
        ev_file.write_text(json.dumps(ev_doc, ensure_ascii=False, indent=2) + "\n", encoding="utf-8")
        imported.append(aid)

    clear_catalog_cache()
    return {"imported": imported, "rejected": rejected, "evidence_dir": str(ev_dir)}
