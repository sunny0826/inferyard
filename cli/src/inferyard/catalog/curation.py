"""Model curation workflow: pending backlog scan, batch matrix_plan generation, evidence import, and add."""

from __future__ import annotations

import json
import re
from dataclasses import dataclass, field
from datetime import UTC, datetime
from pathlib import Path
from typing import TYPE_CHECKING

from inferyard import __version__
from inferyard.catalog.evidence_import import import_evidence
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

    from inferyard.contracts.json_digest import JSONRecord

__all__ = [
    "CatalogAddOptions",
    "MatrixPlanOptions",
    "add_catalog_entry",
    "import_evidence",
    "list_pending",
    "plan_pending_matrix",
]

_SLUG_RE = re.compile(r"[^a-z0-9._-]+")
GIB = 1 << 30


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
    mirror_source_url: str | None = None
    probe_modelscope_mirror: bool = True


@dataclass(slots=True)
class _PlanState:
    budget: int | None
    planned_download_bytes: int = 0
    groups: list[JSONRecord] = field(default_factory=list)
    acquire_list: list[JSONRecord] = field(default_factory=list)
    skipped: list[JSONRecord] = field(default_factory=list)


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


def _platform_allowed_for_artifact(art: JSONRecord, profile: JSONRecord, platform: str) -> bool:
    platforms = profile.get("platforms")
    if isinstance(platforms, dict) and platforms:
        return platform in platforms
    art_plat = str(art.get("platform") or "").strip().lower()
    if art_plat.startswith("darwin"):
        return platform == "Darwin"
    if art_plat.startswith("linux"):
        return platform == "Linux"
    if art_plat.startswith("windows"):
        return platform == "Windows"
    return True


def list_pending(
    catalog: JSONRecord, *, platform: str | None = None, suite: str = "zh-core",
) -> list[JSONRecord]:
    """List all active L1 artifacts missing verified benchmark evidence for the requested suite."""
    items: list[JSONRecord] = []
    for fam, art in _iter_active_artifacts(catalog):
        if _has_suite_evidence(art, suite):
            continue
        profile = _first_profile(art)
        if platform and not _platform_allowed_for_artifact(art, profile, platform):
            continue
        items.append(_build_pending_item(fam, art, profile))
    items.sort(key=lambda item: _as_int(item.get("quality_rank")), reverse=True)
    return items


def _expected_filenames(art: JSONRecord) -> set[str]:
    names: set[str] = set()
    sources = _as_dict(art.get("sources"))
    for key in ("hf", "modelscope"):
        rel = str(_as_dict(sources.get(key)).get("path") or "").strip()
        if rel:
            names.add(Path(rel).name.lower())
    gguf_name = str(_as_dict(_as_dict(sources.get("polystrata")).get("gguf_sources")).get("filename") or "").strip()
    if gguf_name:
        names.add(Path(gguf_name).name.lower())
    return names


def _matches_filename_and_size(
    model: JSONRecord, raw_path: str, wanted_names: set[str], expected_bytes: int,
) -> bool:
    if not wanted_names or expected_bytes <= 0:
        return False
    cand_names = {Path(raw_path).name.lower()}
    if model_name := str(model.get("name") or "").strip():
        cand_names.add(Path(model_name).name.lower())
    if not (cand_names & wanted_names):
        return False
    scanned_bytes = _opt_int(model.get("size_bytes"))
    return scanned_bytes is not None and scanned_bytes == expected_bytes


def _scanned_model_matches(
    model: JSONRecord, sha: str, wanted_urls: set[str], wanted_names: set[str], expected_bytes: int,
) -> bool:
    if model.get("available") is False:
        return False
    raw_path = str(model.get("path") or "")
    if not raw_path:
        return False
    if sha and str(model.get("sha256") or "").lower() == sha:
        return True
    if wanted_urls and str(model.get("source_url") or "") in wanted_urls:
        return True
    return _matches_filename_and_size(model, raw_path, wanted_names, expected_bytes)


def _match_scanned_model(art: JSONRecord, assets_scan: JSONRecord | None) -> str | None:
    if not isinstance(assets_scan, dict):
        return None
    sha = str(art.get("sha256") or "").lower()
    urls = artifact_urls(art)
    wanted_urls = {u for u in (urls["url"], urls["mirror_url"]) if u}
    wanted_names = _expected_filenames(art)
    expected_bytes = _as_int(art.get("download_bytes"))
    for model in _dict_items(assets_scan.get("models")):
        if _scanned_model_matches(model, sha, wanted_urls, wanted_names, expected_bytes):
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
    if state.budget is not None and state.planned_download_bytes + dl_bytes > state.budget:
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
    art: JSONRecord, hw: JSONRecord, assets_scan: JSONRecord | None, suite: str, state: _PlanState,
) -> None:
    if _has_suite_evidence(art, suite):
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
    disk_free = _opt_int(hw.get("disk_free_bytes"))
    if opts.disk_budget_bytes is not None:
        budget: int | None = max(0, opts.disk_budget_bytes)
    elif disk_free is not None:
        budget = max(0, disk_free - 10 * GIB)
    else:
        budget = None
    state = _PlanState(budget=budget)

    for _, art in _iter_active_artifacts(catalog):
        if len(state.groups) >= opts.max_models:
            break
        _plan_single_artifact(art, hw, assets_scan, opts.suite, state)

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


def _source_entry(resolved: JSONRecord) -> tuple[str, str, dict[str, str]]:
    repo = str(resolved.get("repository") or "")
    rev = str(resolved.get("revision") or "")
    src_key = "modelscope" if str(resolved.get("platform") or "") == "modelscope" else "hf"
    src_obj: dict[str, str] = {"repo": repo, "revision": rev}
    if rel_path := str(resolved.get("path") or ""):
        src_obj["path"] = rel_path
    return src_key, repo, src_obj


def _build_source_map(
    resolved: JSONRecord, mirror_resolved: JSONRecord | None = None,
) -> tuple[str, dict[str, dict[str, str]]]:
    primary_key, primary_repo, primary_obj = _source_entry(resolved)
    sources: dict[str, dict[str, str]] = {primary_key: primary_obj}
    if mirror_resolved is not None:
        mirror_key, _, mirror_obj = _source_entry(mirror_resolved)
        if mirror_key == primary_key:
            raise ValueError("mirror source must use the complementary platform (hf vs modelscope)")
        sources[mirror_key] = mirror_obj
    ordered = {key: sources[key] for key in ("hf", "modelscope") if key in sources}
    hf_repo = str(ordered.get("hf", {}).get("repo") or "")
    return hf_repo or primary_repo, ordered


def _default_artifact_id(model_id: str, opts: CatalogAddOptions) -> str:
    if opts.artifact_id:
        return opts.artifact_id
    slug_model = _SLUG_RE.sub("-", model_id.lower())
    slug_tail = _SLUG_RE.sub("-", (opts.quantization or opts.engine).lower())
    return f"model-{slug_model}-{slug_tail}"


def _build_new_artifact(
    resolved: JSONRecord,
    model_id: str,
    opts: CatalogAddOptions,
    *,
    mirror_resolved: JSONRecord | None = None,
) -> JSONRecord:
    from inferyard.provisioning.model_resolve import resolved_kind

    repo, sources = _build_source_map(resolved, mirror_resolved)
    kind = resolved_kind(resolved)
    size_bytes = _as_int(resolved.get("bytes")) or (
        _as_int(mirror_resolved.get("bytes")) if mirror_resolved is not None else 0
    )
    disp = opts.title or model_id
    est_mem = int(size_bytes * 1.2) + GIB if size_bytes > 0 else 4 * GIB
    is_apple_only = opts.engine in ("mlx-lm", "vllm-metal")
    profile: JSONRecord = {
        "engine": opts.engine,
        "min_ram_bytes": max(est_mem, 2 * GIB),
        "min_disk_bytes": int(size_bytes * 1.15) + GIB,
        "estimated_mem_bytes": est_mem,
        "recommended_context": 8192,
        "quality_rank": 50,
    }
    if is_apple_only:
        profile["platforms"] = {"Darwin": ["metal"]}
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
        "platform": "darwin/arm64" if is_apple_only else "any",
        "download_bytes": size_bytes,
        "sources": sources,
        "profiles": [profile],
    }


def _resolve_mirror_for_add(
    resolved: JSONRecord, opts: CatalogAddOptions,
) -> tuple[JSONRecord | None, JSONRecord]:
    from inferyard.provisioning.model_resolve import (
        mirror_sizes_compatible,
        probe_modelscope_mirror,
        resolve_model_url,
        resolved_kind,
    )

    if opts.mirror_source_url:
        mirror = resolve_model_url(opts.mirror_source_url, proxy_origin=opts.proxy_origin)
        if str(mirror.get("platform") or "") == str(resolved.get("platform") or ""):
            raise ValueError("mirror source must use the complementary platform (hf vs modelscope)")
        kind = resolved_kind(resolved)
        if resolved_kind(mirror) != kind:
            raise ValueError(f"mirror format mismatch: primary={kind}, mirror={resolved_kind(mirror)}")
        primary_bytes, mirror_bytes = _opt_int(resolved.get("bytes")), _opt_int(mirror.get("bytes"))
        if (
            primary_bytes is not None
            and primary_bytes > 0
            and mirror_bytes is not None
            and mirror_bytes > 0
            and not mirror_sizes_compatible(kind, primary_bytes, mirror_bytes)
        ):
            raise ValueError(f"mirror byte size mismatch: primary={primary_bytes}, mirror={mirror_bytes}")
        return mirror, {
            "status": "explicit",
            "checked_url": opts.mirror_source_url,
            "pinned_url": mirror["pinned_url"],
        }
    if not opts.probe_modelscope_mirror:
        return None, {"status": "disabled"}
    return probe_modelscope_mirror(resolved, proxy_origin=opts.proxy_origin)


def _select_preferred_source(resolved: JSONRecord, mirror_resolved: JSONRecord | None) -> JSONRecord:
    if str(resolved.get("platform") or "") == "modelscope":
        return resolved
    if mirror_resolved is not None and str(mirror_resolved.get("platform") or "") == "modelscope":
        return mirror_resolved
    return resolved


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
    """Resolve an HF/ModelScope URL (probing ModelScope mirror first) and append an L1 entry."""
    from inferyard.provisioning.model_resolve import resolve_model_url

    opts = options or CatalogAddOptions()
    resolved = resolve_model_url(source_url, token_env=opts.token_env, proxy_origin=opts.proxy_origin)
    mirror_resolved, mirror_probe = _resolve_mirror_for_add(resolved, opts)
    cat_path = models_dir / "catalog.json"
    doc = json.loads(cat_path.read_text(encoding="utf-8"))

    new_artifact = _build_new_artifact(resolved, model_id, opts, mirror_resolved=mirror_resolved)
    aid = str(new_artifact["id"])
    if find_artifact(doc, aid) is not None:
        raise ValueError(f"artifact already exists in catalog: {aid}")

    _append_artifact_to_catalog(doc, model_id, new_artifact, opts)
    cat_path.write_text(json.dumps(doc, ensure_ascii=False, indent=2) + "\n", encoding="utf-8")
    clear_catalog_cache()
    preferred = _select_preferred_source(resolved, mirror_resolved)
    return {
        "status": "added",
        "family_id": model_id,
        "artifact_id": aid,
        "resolved": resolved,
        "mirror_resolved": mirror_resolved,
        "mirror_probe": mirror_probe,
        "preferred_source": {
            "platform": preferred["platform"],
            "pinned_url": preferred["pinned_url"],
            "download_url": preferred["download_url"],
        },
    }
