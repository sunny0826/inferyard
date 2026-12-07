"""Model curation workflow: pending backlog scan, batch matrix_plan generation, evidence import, and add."""

from __future__ import annotations

import json
import re
from dataclasses import dataclass, field
from datetime import UTC, datetime
from pathlib import Path
from typing import TYPE_CHECKING

from inferyard import __version__
from inferyard.catalog.fit import _as_int, _extract_hardware_profile, _opt_int, evaluate_artifact_fit
from inferyard.catalog.loader import (
    _as_dict,
    _dict_items,
    artifact_urls,
    clear_catalog_cache,
    find_artifact,
)

if TYPE_CHECKING:
    from collections.abc import Iterator

    from inferyard.contracts.json_digest import JSONRecord, JSONValue

_SLUG_RE = re.compile(r"[^a-z0-9._-]+")
GIB = 1 << 30
_VALID_BACKENDS = frozenset({"metal", "cuda", "hip", "cpu"})


@dataclass(frozen=True, slots=True)
class MatrixPlanOptions:
    suite: str = "zh-core"
    smoke_suite: str = "zh-smoke"
    smoke_min_pass_rate: float = 0.6
    reasoning_mode: str = "off"
    run_id: str | None = None
    expected_version: str | None = None
    disk_budget_bytes: int | None = None
    max_models: int = 8


@dataclass(frozen=True, slots=True)
class CatalogAddOptions:
    artifact_id: str | None = None
    title: str | None = None
    engine: str = "llama-cpp"
    quantization: str = ""
    summary_en: str = ""
    summary_zh: str = ""
    token_env: str | None = None
    proxy_origin: str | None = None


@dataclass(slots=True)
class _PlanState:
    budget: int
    planned_download_bytes: int = 0
    groups: list[JSONRecord] = field(default_factory=list)
    acquire_list: list[JSONRecord] = field(default_factory=list)
    skipped: list[JSONRecord] = field(default_factory=list)


@dataclass(frozen=True, slots=True)
class _ReportMeta:
    suite: str
    run_id: str
    hw_label: str
    version: str


def _first_str(*values: JSONValue, default: str = "") -> str:
    for value in values:
        if value:
            return str(value)
    return default


def _first_profile(art: JSONRecord) -> JSONRecord:
    profiles = _dict_items(art.get("profiles"))
    return profiles[0] if profiles else {}


def _iter_active_artifacts(catalog: JSONRecord) -> Iterator[tuple[JSONRecord, JSONRecord]]:
    for fam in _dict_items(catalog.get("models")):
        if fam.get("status", "active") != "active":
            continue
        for art in _dict_items(fam.get("artifacts")):
            yield fam, art


def _has_suite_evidence(art: JSONRecord, suite: str) -> bool:
    return any(
        ev.get("suite") == suite
        and isinstance(ev.get("passed"), int)
        and isinstance(ev.get("speed_tps"), (int, float))
        for ev in _dict_items(art.get("evidence"))
    )


def _build_pending_item(fam: JSONRecord, art: JSONRecord, profile: JSONRecord) -> JSONRecord:
    urls = artifact_urls(art)
    return {
        "family_id": fam["id"], "family_title": fam["title"],
        "artifact_id": art["id"], "format": art["format"],
        "quantization": art["quantization"], "engine": profile.get("engine", "llama-cpp"),
        "download_bytes": art["download_bytes"], "quality_rank": profile.get("quality_rank", 0),
        "url": urls["url"], "mirror_url": urls["mirror_url"], "sha256": art.get("sha256", ""),
    }


def list_pending(
    catalog: JSONRecord, *, platform: str | None = None, suite: str = "zh-core",
) -> list[JSONRecord]:
    """List all active L1 artifacts missing verified benchmark evidence for the requested suite."""
    items: list[JSONRecord] = []
    for fam, art in _iter_active_artifacts(catalog):
        if _has_suite_evidence(art, suite):
            continue
        profile = _first_profile(art)
        platforms = profile.get("platforms")
        if platform and isinstance(platforms, dict) and platform not in platforms:
            continue
        items.append(_build_pending_item(fam, art, profile))
    items.sort(key=lambda item: _as_int(item.get("quality_rank")), reverse=True)
    return items


def _scanned_model_matches(model: JSONRecord, sha: str, wanted_urls: set[str]) -> bool:
    if not model.get("path"):
        return False
    if sha and str(model.get("sha256") or "").lower() == sha:
        return True
    return bool(wanted_urls and str(model.get("source_url") or "") in wanted_urls)


def _match_scanned_model(art: JSONRecord, assets_scan: JSONRecord | None) -> str | None:
    if not isinstance(assets_scan, dict):
        return None
    sha = str(art.get("sha256") or "").lower()
    urls = artifact_urls(art)
    wanted_urls = {u for u in (urls["url"], urls["mirror_url"]) if u}
    for model in _dict_items(assets_scan.get("models")):
        if _scanned_model_matches(model, sha, wanted_urls):
            return str(model["path"])
    return None


def _match_scanned_engine(engine_family: str, assets_scan: JSONRecord | None) -> dict[str, str]:
    if isinstance(assets_scan, dict):
        for eng in _dict_items(assets_scan.get("engines")):
            if str(eng.get("family") or "") == engine_family and eng.get("path"):
                return {
                    "name": str(eng.get("name") or engine_family),
                    "path": str(eng["path"]),
                    "family": engine_family,
                }
    return {"name": engine_family, "path": f"<install:{engine_family}>", "family": engine_family}


def _resolve_plan_model_path(
    art: JSONRecord, assets_scan: JSONRecord | None, state: _PlanState,
) -> str | None:
    if (local_path := _match_scanned_model(art, assets_scan)) is not None:
        return local_path
    art_id, dl_bytes = str(art["id"]), _as_int(art.get("download_bytes"))
    if state.budget > 0 and state.planned_download_bytes + dl_bytes > state.budget:
        state.skipped.append({"artifact_id": art_id, "reason": "disk_budget_exceeded"})
        return None
    state.planned_download_bytes += dl_bytes
    urls = artifact_urls(art)
    state.acquire_list.append({
        "artifact_id": art_id, "format": art["format"], "download_bytes": dl_bytes,
        "url": urls["url"], "mirror_url": urls["mirror_url"], "sha256": art.get("sha256", ""),
    })
    return f"<acquire:{art_id}>"


def _plan_single_artifact(
    art: JSONRecord, hw: JSONRecord, assets_scan: JSONRecord | None, state: _PlanState,
) -> None:
    if art.get("curation_tier") == "verified":
        return
    profile = _first_profile(art)
    engine = str(profile.get("engine") or "llama-cpp")
    engine_family = "strata" if engine in ("strata", "strata-poly") else engine
    fit = evaluate_artifact_fit(art, profile, hw)
    if fit.get("level") == "incompatible":
        state.skipped.append({"artifact_id": art["id"], "reason": fit["reason_code"]})
        return
    if (local_path := _resolve_plan_model_path(art, assets_scan, state)) is None:
        return
    art_id = str(art["id"])
    state.groups.append({
        "id": _SLUG_RE.sub("-", art_id.lower())[:64],
        "engines": [_match_scanned_engine(engine_family, assets_scan)],
        "models": [{"name": art_id, "path": local_path}],
        "context_sizes": [_as_int(profile.get("recommended_context"), 8192) or 8192],
    })


def plan_pending_matrix(
    catalog: JSONRecord,
    *,
    hardware: JSONRecord,
    node_name: str,
    assets_scan: JSONRecord | None = None,
    options: MatrixPlanOptions | None = None,
) -> JSONRecord:
    """Build a deterministic matrix_plan v3 JSON + acquire_list for L1 pending models fitting this node."""
    opts = options or MatrixPlanOptions()
    hw = _extract_hardware_profile(hardware)
    run_tag = opts.run_id or f"catalog-pending-{datetime.now(UTC).strftime('%Y%m%d-%H%M')}"
    disk_free = _as_int(hw.get("disk_free_bytes"))
    budget = opts.disk_budget_bytes if opts.disk_budget_bytes is not None else max(0, disk_free - 10 * GIB)
    state = _PlanState(budget=budget)

    for _, art in _iter_active_artifacts(catalog):
        if len(state.groups) >= opts.max_models:
            break
        _plan_single_artifact(art, hw, assets_scan, state)

    matrix_plan: JSONRecord = {
        "schema_version": 3, "run_id": run_tag, "node": node_name,
        "expected_version": opts.expected_version or __version__,
        "suite": opts.suite, "reasoning_mode": opts.reasoning_mode,
        "smoke": {"suite": opts.smoke_suite, "min_pass_rate": opts.smoke_min_pass_rate},
        "groups": state.groups,
    }
    return {
        "matrix_plan": matrix_plan, "acquire_list": state.acquire_list,
        "planned_download_bytes": state.planned_download_bytes,
        "skipped": state.skipped, "hardware": hw,
    }


def _normalize_backend(raw: JSONValue) -> str:
    backend = str(raw or "metal")
    return backend if backend in _VALID_BACKENDS else "metal"


def _valid_metrics(passed: JSONValue, total: JSONValue, speed: JSONValue) -> tuple[int, int, float] | None:
    p_int, t_int = _opt_int(passed), _opt_int(total)
    if p_int is None or t_int is None or t_int <= 0:
        return None
    if isinstance(speed, (int, float)) and not isinstance(speed, bool) and speed > 0:
        return p_int, t_int, float(speed)
    return None


def _pick_speed_metric(trial: JSONRecord) -> str:
    raw = str(trial.get("speed_metric") or ("decode_tps" if trial.get("decode_tps") else "output_tps"))
    return raw if raw in ("decode_tps", "output_tps") else "output_tps"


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
    speed_raw = trial.get("speed_tps") or trial.get("decode_tps") or trial.get("output_tps")
    metrics = _valid_metrics(trial.get("passed"), trial.get("total"), speed_raw)
    if metrics is None:
        return None, {"artifact_id": tid, "reason": "incomplete_metrics_unranked"}
    fields: JSONRecord = {
        "engine": _first_str(trial.get("engine_family"), trial.get("engine"), default="llama-cpp"),
        "backends": [_normalize_backend(trial.get("backend"))],
        "suite": meta.suite,
        "speed_metric": _pick_speed_metric(trial),
        "peak_mem_bytes": _opt_int(trial.get("peak_mem_bytes")),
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


def _extract_studio_trial(
    report: JSONRecord, artifact_id: str,
) -> tuple[list[JSONRecord], list[JSONRecord]]:
    meta, summary = _as_dict(report.get("metadata")), _as_dict(report.get("summary"))
    speed_raw = summary.get("decode_tokens_per_second") or summary.get("tokens_per_second")
    metrics = _valid_metrics(summary.get("passed"), summary.get("total"), speed_raw)
    if metrics is None:
        return [], [{"artifact_id": artifact_id, "reason": "incomplete_metrics_unranked"}]
    fields: JSONRecord = {
        "engine": str(meta.get("engine_family") or "llama-cpp"),
        "backends": [_normalize_backend(meta.get("backend"))],
        "suite": str(meta.get("suite") or "zh-core"),
        "speed_metric": "decode_tps" if summary.get("decode_tokens_per_second") else "output_tps",
        "peak_mem_bytes": _opt_int(summary.get("peak_memory_bytes")),
        "hardware_label": str(meta.get("hardware_label") or ""),
        "inferyard_version": str(meta.get("inferyard_version") or __version__),
        "source_run_id": str(meta.get("run_id") or "studio-import"),
    }
    return [_build_evidence_record(artifact_id, metrics, fields)], []


def _extract_trials_from_report(
    report: JSONRecord, artifact_id: str | None,
) -> tuple[list[JSONRecord], list[JSONRecord]]:
    if isinstance(report.get("trials"), list):
        return _extract_matrix_trials(report, artifact_id)
    if _as_dict(report.get("summary")) and artifact_id:
        return _extract_studio_trial(report, artifact_id)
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


def _build_source_map(resolved: JSONRecord) -> tuple[str, dict[str, dict[str, str]]]:
    repo = str(resolved.get("repository") or "")
    rev = str(resolved.get("revision") or "")
    src_key = "modelscope" if str(resolved.get("platform") or "") == "modelscope" else "hf"
    src_obj: dict[str, str] = {"repo": repo, "revision": rev}
    if rel_path := str(resolved.get("path") or ""):
        src_obj["path"] = rel_path
    return repo, {src_key: src_obj}


def _default_artifact_id(model_id: str, opts: CatalogAddOptions) -> str:
    if opts.artifact_id:
        return opts.artifact_id
    slug_model = _SLUG_RE.sub("-", model_id.lower())
    slug_tail = _SLUG_RE.sub("-", (opts.quantization or opts.engine).lower())
    return f"model-{slug_model}-{slug_tail}"


def _build_new_artifact(resolved: JSONRecord, model_id: str, opts: CatalogAddOptions) -> JSONRecord:
    repo, sources = _build_source_map(resolved)
    kind = str(resolved.get("kind") or "gguf")
    size_bytes = _as_int(resolved.get("bytes"))
    disp = opts.title or model_id
    est_mem = int(size_bytes * 1.2) + GIB if size_bytes > 0 else 4 * GIB
    return {
        "id": _default_artifact_id(model_id, opts),
        "title": {"en": disp, "zh-Hans": disp},
        "summary": {
            "en": opts.summary_en or f"{disp} (L1 listed, pending benchmark verification).",
            "zh-Hans": opts.summary_zh or f"{disp}（L1 新收录，待批量测评验证）。",
        },
        "format": kind if kind in ("gguf", "directory", "ninfer") else "gguf",
        "quantization": opts.quantization or "default",
        "publisher": repo.split("/")[0] if "/" in repo else "community",
        "platform": "darwin/arm64" if opts.engine == "mlx-lm" else "any",
        "download_bytes": size_bytes,
        "sources": sources,
        "profiles": [{
            "engine": opts.engine,
            "min_ram_bytes": max(est_mem, 2 * GIB),
            "min_disk_bytes": int(size_bytes * 1.15) + GIB,
            "estimated_mem_bytes": est_mem,
            "recommended_context": 8192,
            "quality_rank": 50,
        }],
    }


def _append_artifact_to_catalog(
    doc: JSONRecord, model_id: str, new_artifact: JSONRecord, opts: CatalogAddOptions,
) -> None:
    models = doc.get("models")
    if not isinstance(models, list):
        models = []
        doc["models"] = models
    target_fam = next((f for f in models if isinstance(f, dict) and f.get("id") == model_id), None)
    if target_fam is not None:
        if isinstance(artifacts := target_fam.get("artifacts"), list):
            artifacts.append(new_artifact)
        return
    disp = opts.title or model_id
    models.append({
        "id": model_id, "title": disp, "publisher": new_artifact["publisher"],
        "architecture": disp, "params": opts.quantization or "custom",
        "max_context": 32768, "intents": ["balanced"], "capabilities": [],
        "featured_rank": 50, "status": "active",
        "summary": new_artifact["summary"], "artifacts": [new_artifact],
    })


def add_catalog_entry(
    *, source_url: str, model_id: str, models_dir: Path, options: CatalogAddOptions | None = None,
) -> JSONRecord:
    """Resolve an unpinned/pinned HF or ModelScope URL and append an L1 pending entry to models/catalog.json."""
    from inferyard.provisioning.model_resolve import resolve_model_url

    opts = options or CatalogAddOptions()
    resolved = resolve_model_url(source_url, token_env=opts.token_env, proxy_origin=opts.proxy_origin)
    cat_path = models_dir / "catalog.json"
    doc = json.loads(cat_path.read_text(encoding="utf-8"))

    new_artifact = _build_new_artifact(resolved, model_id, opts)
    aid = str(new_artifact["id"])
    if find_artifact(doc, aid) is not None:
        raise ValueError(f"artifact already exists in catalog: {aid}")

    _append_artifact_to_catalog(doc, model_id, new_artifact, opts)
    cat_path.write_text(json.dumps(doc, ensure_ascii=False, indent=2) + "\n", encoding="utf-8")
    clear_catalog_cache()
    return {"status": "added", "family_id": model_id, "artifact_id": aid, "resolved": resolved}
