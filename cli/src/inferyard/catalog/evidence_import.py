"""Benchmark evidence import from matrix-summary.json and studio.json (v3)."""

from __future__ import annotations

import json
from dataclasses import dataclass
from datetime import UTC, datetime
from pathlib import Path

from jsonschema import Draft202012Validator

from inferyard.bundles.registry import catalog_entry, resolve_bundle_spec
from inferyard.catalog.loader import clear_catalog_cache, find_artifact
from inferyard.contracts.json_digest import JSONRecord, JSONValue, SCORER_VERSION
from inferyard.contracts.schemas_model_catalog import MODEL_EVIDENCE
from inferyard.provisioning.preparation_io import PreparationError

__all__ = ["import_evidence"]

_VALID_BACKENDS = frozenset({"metal", "cuda", "hip", "cpu"})
_BACKEND_ALIASES = {"rocm": "hip"}
_VALID_ENGINES = frozenset({"llama-cpp", "mlx-lm", "vllm", "omlx", "ninfer", "strata", "strata-poly"})
_ENGINE_ALIASES = {
    "llama-cpp": "llama-cpp",
    "llama.cpp": "llama-cpp",
    "llama_cpp": "llama-cpp",
    "llama_server_v1": "llama-cpp",
    "prism_llama_server_v1": "llama-cpp",
    "llama_cpp_b11146_v1": "llama-cpp",
    "ik-llama": "llama-cpp",
    "mlx-lm": "mlx-lm",
    "mlx_lm": "mlx-lm",
    "mlx_lm_v1": "mlx-lm",
    "vllm": "vllm",
    "vllm-metal": "vllm",
    "vllm_v1": "vllm",
    "omlx": "omlx",
    "omlx_v1": "omlx",
    "ninfer": "ninfer",
    "strata": "strata",
    "polystrata": "strata",
    "strata-poly": "strata-poly",
}
_EVIDENCE_VALIDATOR = Draft202012Validator(MODEL_EVIDENCE)


@dataclass(frozen=True)
class _ReportMeta:
    suite: str
    reasoning_mode: str
    bundle_version: str
    scorer_version: str
    run_id: str
    hw_label: str
    base_dir: Path
    companion_runs: dict[str, JSONRecord]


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


def _split_bundle_label(raw: JSONValue) -> tuple[str, str]:
    text = _first_str(raw)
    if "·" not in text:
        return text, ""
    base, ver = text.split("·", 1)
    return base.strip(), ver.strip()


def _normalize_suite(raw: JSONValue) -> str | None:
    base, _ = _split_bundle_label(raw)
    if not base:
        return None
    entry = catalog_entry(base)
    if isinstance(entry, dict) and isinstance(entry.get("name"), str) and entry["name"].strip():
        return entry["name"].strip()
    return None


def _default_bundle_version(suite: str) -> str:
    try:
        return _first_str(resolve_bundle_spec(suite)[2].get("version"))
    except (OSError, ValueError, PreparationError):
        return ""


def _scorer_version_from_event_line(line: str) -> str:
    if '"request_scored"' not in line:
        return ""
    row = _as_dict(json.loads(line))
    if row.get("event_type") != "request_scored":
        return ""
    return _first_str(_as_dict(row.get("data")).get("scorer_version"))


def _read_run_scorer_version(run_path_raw: JSONValue, base_dir: Path) -> str:
    run_dir = _resolve_companion_path(run_path_raw, base_dir)
    events_file = (run_dir / "events.jsonl") if run_dir is not None and run_dir.is_dir() else None
    if events_file is None or not events_file.is_file():
        return ""
    try:
        with events_file.open("r", encoding="utf-8") as stream:
            for line in stream:
                if ver := _scorer_version_from_event_line(line):
                    return ver
    except (OSError, ValueError):
        return ""
    return ""


def _normalize_engine(*candidates: JSONValue) -> str | None:
    for raw in candidates:
        key = str(raw or "").strip().lower()
        if not key:
            continue
        if mapped := _ENGINE_ALIASES.get(key):
            return mapped
        if key in _VALID_ENGINES:
            return key
    return None


def _resolve_backend(raw: JSONValue, engine: str) -> str | None:
    text = str(raw or "").strip().lower()
    text = _BACKEND_ALIASES.get(text, text)
    if text in _VALID_BACKENDS:
        return text
    if engine in ("mlx-lm", "omlx"):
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


def _resolve_companion_path(raw: JSONValue, base_dir: Path) -> Path | None:
    text = _first_str(raw)
    if not text:
        return None
    cand = Path(text)
    if not cand.is_absolute():
        cand = base_dir / cand
    return cand if cand.exists() else None


def _load_companion_studio_runs(report: JSONRecord, base_dir: Path) -> dict[str, JSONRecord]:
    studio_path = _resolve_companion_path(report.get("studio_report"), base_dir)
    if studio_path is None or not studio_path.is_file():
        local_fallback = base_dir / "report" / "studio.json"
        studio_path = local_fallback if local_fallback.is_file() else None
    if studio_path is None:
        return {}
    try:
        doc = json.loads(studio_path.read_text(encoding="utf-8"))
    except (OSError, ValueError):
        return {}
    indexed: dict[str, JSONRecord] = {}
    for run in _dict_items(_as_dict(doc).get("runs")):
        src_path = _first_str(_as_dict(run.get("source")).get("path"))
        if src_path:
            indexed[src_path] = run
            indexed[str(Path(src_path).resolve())] = run
    return indexed


def _read_run_inputs_meta(run_path_raw: JSONValue, base_dir: Path) -> JSONRecord:
    run_dir = _resolve_companion_path(run_path_raw, base_dir)
    if run_dir is None:
        return {}
    inputs_file = run_dir / "inputs.json" if run_dir.is_dir() else run_dir
    if not inputs_file.is_file():
        return {}
    try:
        raw = json.loads(inputs_file.read_text(encoding="utf-8"))
    except (OSError, ValueError):
        return {}
    doc = _as_dict(raw)
    documents = _as_dict(doc.get("documents"))
    cfg = _as_dict(_as_dict(documents.get("config")).get("payload")) or _as_dict(doc.get("config"))
    bnd = _as_dict(_as_dict(documents.get("bundle")).get("payload")) or _as_dict(doc.get("bundle"))
    return {"config": cfg, "bundle": bnd}


def _normalize_reasoning_mode(*candidates: JSONValue) -> str:
    return next((t for raw in candidates if (t := str(raw or "").strip().lower()) in ("off", "on")), "")


def _read_plan_reasoning_mode(base_dir: Path) -> str:
    plan_file = base_dir / "matrix-plan.json"
    if not plan_file.is_file():
        return ""
    try:
        return _normalize_reasoning_mode(_as_dict(json.loads(plan_file.read_text(encoding="utf-8"))).get("reasoning_mode"))
    except (OSError, ValueError):
        return ""


def _trial_companion_context(trial: JSONRecord, meta: _ReportMeta) -> tuple[JSONRecord, JSONRecord]:
    run_path = _first_str(trial.get("run_path"))
    run_view = meta.companion_runs.get(run_path, {})
    if not run_view and run_path:
        resolved = _resolve_companion_path(run_path, meta.base_dir)
        if resolved is not None:
            run_view = meta.companion_runs.get(str(resolved.resolve()), {})
    inputs_doc = _read_run_inputs_meta(trial.get("run_path"), meta.base_dir) if (not run_view or not meta.reasoning_mode) else {}
    return run_view, inputs_doc


def _resolve_trial_engine_and_backend(
    trial: JSONRecord, run_view: JSONRecord, inputs_doc: JSONRecord, meta: _ReportMeta,
) -> tuple[str | None, str | None, str | None, str, str]:
    rv_eng = _as_dict(_as_dict(run_view.get("profile")).get("engine"))
    in_eng = _as_dict(_as_dict(inputs_doc.get("config")).get("engine"))
    engine = _normalize_engine(
        trial.get("engine_family"), rv_eng.get("family"), rv_eng.get("adapter"),
        in_eng.get("family"), in_eng.get("adapter"), trial.get("engine"),
    )
    if engine is None:
        return None, None, None, "", ""
    backend = _resolve_backend(
        trial.get("backend") or rv_eng.get("backend") or in_eng.get("backend"), engine,
    )
    facets = _as_dict(run_view.get("facets"))
    label_raw = facets.get("bundle_label")
    _, label_ver = _split_bundle_label(label_raw)
    in_bnd = _as_dict(inputs_doc.get("bundle"))
    suite = _normalize_suite(label_raw or in_bnd.get("bundle_id") or trial.get("suite") or meta.suite)
    if suite is None:
        return engine, backend, None, "", ""
    bundle_version = _first_str(
        trial.get("bundle_version"), in_bnd.get("version"), label_ver,
        meta.bundle_version, _default_bundle_version(suite),
    )
    scorer_version = _first_str(
        trial.get("scorer_version"), facets.get("scorer_version"),
        _read_run_scorer_version(trial.get("run_path"), meta.base_dir),
        meta.scorer_version, SCORER_VERSION,
    )
    return engine, backend, suite, bundle_version, scorer_version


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
    run_view, inputs_doc = _trial_companion_context(trial, meta)
    engine, backend, suite, bundle_ver, scorer_ver = _resolve_trial_engine_and_backend(
        trial, run_view, inputs_doc, meta,
    )
    if engine is None:
        return None, {"artifact_id": tid, "reason": "unknown_engine"}
    if backend is None:
        return None, {"artifact_id": tid, "reason": "missing_backend"}
    if suite is None:
        return None, {"artifact_id": tid, "reason": "unsupported_suite"}
    reasoning_mode = _normalize_reasoning_mode(
        trial.get("reasoning_mode"),
        meta.reasoning_mode,
        _as_dict(_as_dict(inputs_doc.get("config")).get("generation")).get("reasoning_mode"),
    )
    fields: JSONRecord = {
        "engine": engine,
        "backends": [backend],
        "suite": suite,
        **({"reasoning_mode": reasoning_mode} if reasoning_mode else {}),
        "bundle_version": bundle_ver,
        "scorer_version": scorer_ver,
        "speed_metric": speed_metric,
        "peak_mem_bytes": _opt_int(trial.get("peak_rss_bytes")) or _opt_int(trial.get("peak_mem_bytes")),
        "hardware_label": _first_str(trial.get("hardware_label"), meta.hw_label),
        "source_run_id": meta.run_id or "matrix-import",
    }
    return _build_evidence_record(tid, metrics, fields), None


def _extract_matrix_trials(
    report: JSONRecord, base_dir: Path, artifact_id: str | None,
) -> tuple[list[JSONRecord], list[JSONRecord]]:
    meta = _ReportMeta(
        suite=_first_str(report.get("suite")),
        reasoning_mode=_normalize_reasoning_mode(report.get("reasoning_mode"), _read_plan_reasoning_mode(base_dir)),
        bundle_version=_first_str(report.get("bundle_version")),
        scorer_version=_first_str(report.get("scorer_version")),
        run_id=str(report.get("run_id") or ""),
        hw_label=str(report.get("node") or ""),
        base_dir=base_dir,
        companion_runs=_load_companion_studio_runs(report, base_dir),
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
    run: JSONRecord, base_dir: Path, artifact_id: str | None,
) -> tuple[JSONRecord | None, JSONRecord | None]:
    tid = _first_str(artifact_id, run.get("model"))
    dashboard = _as_dict(run.get("dashboard"))
    quality = _as_dict(dashboard.get("quality"))
    if quality.get("complete") is False:
        return None, {"artifact_id": tid, "reason": "incomplete_metrics_unranked"}
    speed_val, speed_metric = _extract_speed(_as_dict(dashboard.get("throughput")))
    metrics = _valid_metrics(quality.get("numerator"), quality.get("denominator"), speed_val)
    if metrics is None:
        return None, {"artifact_id": tid, "reason": "incomplete_metrics_unranked"}
    profile = _as_dict(run.get("profile"))
    eng_obj = _as_dict(profile.get("engine"))
    engine = _normalize_engine(eng_obj.get("family"), eng_obj.get("adapter"))
    if engine is None:
        return None, {"artifact_id": tid, "reason": "unknown_engine"}
    backend = _resolve_backend(eng_obj.get("backend"), engine)
    if backend is None:
        return None, {"artifact_id": tid, "reason": "missing_backend"}
    facets, source = _as_dict(run.get("facets")), _as_dict(run.get("source"))
    label_raw = facets.get("bundle_label")
    suite = _normalize_suite(label_raw)
    if suite is None:
        return None, {"artifact_id": tid, "reason": "unsupported_suite"}
    _, label_ver = _split_bundle_label(label_raw)
    bundle_ver = _first_str(facets.get("bundle_version"), label_ver, _default_bundle_version(suite))
    scorer_ver = _first_str(
        facets.get("scorer_version"),
        _read_run_scorer_version(source.get("path"), base_dir),
        SCORER_VERSION,
    )
    machine = _as_dict(profile.get("machine"))
    inputs_doc = _read_run_inputs_meta(source.get("path"), base_dir)
    reasoning_mode = _normalize_reasoning_mode(
        facets.get("reasoning_mode"),
        _as_dict(_as_dict(inputs_doc.get("config")).get("generation")).get("reasoning_mode"),
    )
    fields: JSONRecord = {
        "engine": engine,
        "backends": [backend],
        "suite": suite,
        **({"reasoning_mode": reasoning_mode} if reasoning_mode else {}),
        "bundle_version": bundle_ver,
        "scorer_version": scorer_ver,
        "speed_metric": speed_metric,
        "peak_mem_bytes": _opt_int(dashboard.get("sampled_peak_rss_bytes")),
        "hardware_label": _first_str(profile.get("title"), machine.get("cpu")),
        "source_run_id": _first_str(source.get("run_id"), default="studio-import"),
    }
    return _build_evidence_record(tid, metrics, fields), None


def _extract_studio_runs(
    report: JSONRecord, base_dir: Path, artifact_id: str | None,
) -> tuple[list[JSONRecord], list[JSONRecord]]:
    runs = _dict_items(report.get("runs"))
    if not runs:
        return [], [{"artifact_id": artifact_id or "<unknown>", "reason": "unrecognized_report_format"}]
    accepted: list[JSONRecord] = []
    rejected: list[JSONRecord] = []
    use_explicit = artifact_id if len(runs) == 1 else None
    for run in runs:
        ok, err = _extract_studio_run(run, base_dir, use_explicit)
        if ok is not None:
            accepted.append(ok)
        elif err is not None:
            rejected.append(err)
    return accepted, rejected


def _extract_trials_from_report(
    report: JSONRecord, base_dir: Path, artifact_id: str | None,
) -> tuple[list[JSONRecord], list[JSONRecord]]:
    if isinstance(report.get("trials"), list):
        return _extract_matrix_trials(report, base_dir, artifact_id)
    if isinstance(report.get("runs"), list):
        return _extract_studio_runs(report, base_dir, artifact_id)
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
    accepted, rejected = _extract_trials_from_report(report, report_path.parent, artifact_id)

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
        if any(_EVIDENCE_VALIDATOR.iter_errors(ev_doc)):
            rejected.append({"artifact_id": aid, "reason": "invalid_evidence_schema"})
            continue
        ev_file.write_text(json.dumps(ev_doc, ensure_ascii=False, indent=2) + "\n", encoding="utf-8")
        imported.append(aid)

    clear_catalog_cache()
    return {"imported": imported, "rejected": rejected, "evidence_dir": str(ev_dir)}
