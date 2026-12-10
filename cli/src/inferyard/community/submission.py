"""Build community-submission.v1 projections from sealed local runs and submit them."""

from __future__ import annotations

import hashlib
import json
import urllib.error
import urllib.request
from pathlib import Path
from typing import TYPE_CHECKING

from inferyard.bundles.registry import catalog_entry
from inferyard.catalog.loader import load_catalog
from inferyard.community.auth import (
    community_website_url,
    load_access_token,
    refresh_access_token,
    supabase_publishable_key,
    supabase_url,
)
from inferyard.evidence.storage import verify_manifest

if TYPE_CHECKING:
    from inferyard.contracts.json_digest import JSONRecord, JSONValue

COMMUNITY_SUBMISSION_SCHEMA_VERSION = "community-submission.v1"
_SUPPORTED_SUITE_MAJORS = {
    "zh-core": "3",
    "zh-svg-pelican": "1",
    "zh-context-speed": "2026",
    "zh-smoke": "3",
}
_SUITE_ALIASES = {
    "zh-core-v3": "zh-core",
    "zh-smoke-v3": "zh-smoke",
    "zh-svg-pelican-v1": "zh-svg-pelican",
    "zh-context-speed-2026": "zh-context-speed",
}


def normalize_hardware_class(label: str) -> str:
    chars: list[str] = []
    prev_dash = False
    for ch in label.strip().lower():
        if ch.isalnum():
            chars.append(ch)
            prev_dash = False
        elif not prev_dash:
            chars.append("-")
            prev_dash = True
    return "".join(chars).strip("-") or "unknown"


def _utf16_length(text: str) -> int:
    return len(text.encode("utf-16-le")) // 2


def _as_dict(value: JSONValue) -> JSONRecord:
    return value if isinstance(value, dict) else {}


def _read_json(path: Path) -> JSONRecord:
    doc = json.loads(path.read_text(encoding="utf-8"))
    return doc if isinstance(doc, dict) else {}


def _parse_bundle_label(label: str) -> tuple[str, str]:
    raw = label.strip()
    for sep in ("·", "@"):
        if sep in raw:
            left, right = raw.split(sep, 1)
            return left.strip(), right.strip()
    return raw, ""


def _normalize_suite_name(raw_suite: str) -> str:
    base = raw_suite.strip()
    if not base:
        return ""
    if base in _SUPPORTED_SUITE_MAJORS:
        return base
    if mapped := _SUITE_ALIASES.get(base):
        return mapped
    entry = catalog_entry(base)
    if isinstance(entry, dict) and isinstance(entry.get("name"), str) and entry["name"].strip():
        return entry["name"].strip()
    return base


def _catalog_lookup_tables(models_dir: Path | None) -> tuple[set[str], dict[str, str | None]]:
    catalog = load_catalog(models_dir=models_dir)
    known: set[str] = set()
    by_basename: dict[str, str | None] = {}
    for fam in catalog.get("models") or []:
        if not isinstance(fam, dict):
            continue
        for art in fam.get("artifacts") or []:
            if not isinstance(art, dict) or not isinstance(art.get("id"), str):
                continue
            aid = str(art["id"])
            known.add(aid)
            _index_artifact_sources(art, aid, by_basename)
    return known, by_basename


def _portable_basename(raw: str) -> str:
    norm = raw.strip().replace("\\", "/").rstrip("/")
    return norm.rsplit("/", 1)[-1] if "/" in norm else norm


def _portable_stem(raw: str) -> str:
    base = _portable_basename(raw)
    if "." in base and not base.startswith("."):
        return base.rsplit(".", 1)[0]
    return base


def _index_artifact_sources(art: JSONRecord, aid: str, by_basename: dict[str, str | None]) -> None:
    sources = _as_dict(art.get("sources"))
    for src_key in ("hf", "modelscope"):
        src_path = str(_as_dict(sources.get(src_key)).get("path") or "")
        if not src_path:
            continue
        key = _portable_basename(src_path).lower()
        existing = by_basename.get(key, "")
        if existing == "":
            by_basename[key] = aid
        elif existing != aid:
            by_basename[key] = None


def _safe_source_ref(candidates: list[str]) -> str:
    for raw in candidates:
        text = raw.strip()
        if not text or text.lower() == "local":
            continue
        if "/" in text or "\\" in text:
            return _portable_basename(text)[:320]
        return text[:320]
    return "local-model"


def _match_candidate(candidate: str, known: set[str], by_basename: dict[str, str | None]) -> str:
    text = candidate.strip()
    if not text or text.lower() == "local":
        return ""
    if text in known:
        return text
    matched = by_basename.get(_portable_basename(text).lower())
    return matched or ""


def _resolve_artifact_binding(
    candidates: list[str], *, explicit_artifact_id: str | None, models_dir: Path | None,
) -> tuple[str, str]:
    known, by_basename = _catalog_lookup_tables(models_dir)
    if explicit_artifact_id:
        aid = explicit_artifact_id.strip()
        return aid, ("catalog_matched" if aid in known else "unmatched_local")
    for cand in candidates:
        if matched := _match_candidate(cand, known, by_basename):
            return matched, "catalog_matched"
    fallback = _safe_source_ref(candidates)
    return (_portable_stem(fallback) or fallback or "local-model")[:160], "unmatched_local"


def _read_inputs_documents(run_dir: Path) -> JSONRecord:
    inputs_path = run_dir / "inputs.json"
    if not inputs_path.is_file():
        return {}
    try:
        doc = _read_json(inputs_path)
    except (OSError, ValueError):
        return {}
    return _as_dict(doc.get("documents")) or doc


def _frozen_config_dict(run_dir: Path) -> JSONRecord:
    docs = _read_inputs_documents(run_dir)
    cfg = _as_dict(_as_dict(docs.get("config")).get("payload")) or _as_dict(docs.get("config"))
    if cfg:
        return cfg
    cfg_path = run_dir / "config.json"
    return _read_json(cfg_path) if cfg_path.is_file() else {}


def _frozen_model_candidates(run_dir: Path, run_model: str) -> list[str]:
    model = _as_dict(_frozen_config_dict(run_dir).get("model"))
    raw_items = [
        str(model.get("artifact_id") or ""),
        str(model.get("local_path") or ""),
        str(model.get("path") or ""),
        str(model.get("repo") or ""),
        run_model,
        str(model.get("display_name") or ""),
    ]
    return [item.strip() for item in raw_items if item.strip()]


def _read_reasoning_mode(run_dir: Path, fallback: str = "") -> str:
    if fallback in ("off", "on"):
        return fallback
    mode = str(_as_dict(_frozen_config_dict(run_dir).get("generation")).get("reasoning_mode") or "").strip().lower()
    return mode if mode in ("off", "on") else "off"


def _scorer_from_event_line(line: str) -> str:
    if '"score"' not in line and '"request_scored"' not in line:
        return ""
    row = _as_dict(json.loads(line))
    if row.get("event_type") not in ("score", "request_scored"):
        return ""
    return str(_as_dict(row.get("data")).get("scorer_version") or "").strip()


def _scorer_from_events_file(run_dir: Path) -> str:
    events_path = run_dir / "events.jsonl"
    if not events_path.is_file():
        return ""
    with events_path.open("r", encoding="utf-8") as stream:
        for line in stream:
            if ver := _scorer_from_event_line(line):
                return ver
    return ""


def _read_scorer_version(run_dir: Path, fallback: str = "") -> str:
    docs = _read_inputs_documents(run_dir)
    run_doc = _as_dict(_as_dict(docs.get("run")).get("payload")) or _as_dict(docs.get("run"))
    if def_ver := str(_as_dict(run_doc.get("definition_versions")).get("scoring") or "").strip():
        return def_ver
    if ev_ver := _scorer_from_events_file(run_dir):
        return ev_ver
    if fallback:
        return fallback
    sum_path = run_dir / "summary.json"
    if sum_path.is_file():
        ver = str(_as_dict(_read_json(sum_path).get("selection")).get("scorer_version") or "").strip()
        if ver:
            return ver
    return "phase2.v3"


def _extract_speed(mapping: JSONRecord) -> tuple[str, float | None]:
    decode = mapping.get("decode_tokens_per_second")
    if isinstance(decode, (int, float)) and decode > 0:
        return "decode_tps", float(decode)
    output = mapping.get("output_tokens_per_second")
    if isinstance(output, (int, float)) and output > 0:
        return "output_tps", float(output)
    return "decode_tps", None


def _extract_quality(
    raw_passed: JSONValue, raw_total: JSONValue, *, complete: bool = True,
) -> tuple[int | None, int | None, float | None]:
    if not complete:
        return None, None, None
    passed = raw_passed if isinstance(raw_passed, int) else None
    total = raw_total if isinstance(raw_total, int) and raw_total > 0 else None
    pass_rate = round(passed / total, 6) if (passed is not None and total is not None) else None
    return passed, total, pass_rate


def _format_hardware_label(profile: JSONRecord) -> str:
    machine = _as_dict(profile.get("machine"))
    parts = [str(machine.get(k) or "").strip() for k in ("gpu", "cpu", "ram_label") if machine.get(k)]
    mem_bytes = machine.get("memory_total_bytes")
    if not machine.get("ram_label") and isinstance(mem_bytes, int) and mem_bytes > 0:
        parts.append(f"{(mem_bytes + (1 << 29)) // (1 << 30)}GB")
    return (" · ".join(parts) or str(profile.get("hardware_label") or "Unknown Hardware"))[:160]


def _extract_from_studio_run(run_dir: Path, run: JSONRecord) -> JSONRecord:
    if run.get("diagnostic") is True:
        raise ValueError("diagnostic_run_not_eligible")
    profile = _as_dict(run.get("profile"))
    eng = _as_dict(profile.get("engine"))
    facets = _as_dict(run.get("facets"))
    dash = _as_dict(run.get("dashboard"))
    qual = _as_dict(dash.get("quality"))

    suite, bundle_ver = _parse_bundle_label(str(facets.get("bundle_label") or ""))
    speed_metric, speed_tps = _extract_speed(_as_dict(dash.get("throughput")))
    passed, total, pass_rate = _extract_quality(
        qual.get("numerator"), qual.get("denominator"), complete=qual.get("complete") is True,
    )
    peak = dash.get("sampled_peak_rss_bytes")
    peak_mem = int(peak) if isinstance(peak, (int, float)) and peak >= 0 else None
    return {
        "model_candidates": _frozen_model_candidates(run_dir, str(run.get("model") or "")),
        "engine": str(eng.get("family") or eng.get("adapter") or "unknown"),
        "backend": str(eng.get("backend") or "unknown"),
        "suite": _normalize_suite_name(suite),
        "bundle_version": bundle_ver,
        "scorer_version": _read_scorer_version(run_dir, str(facets.get("scorer_version") or "").strip()),
        "reasoning_mode": _read_reasoning_mode(run_dir, str(facets.get("reasoning_mode") or "").strip().lower()),
        "speed_metric": speed_metric,
        "speed_tps": speed_tps,
        "passed": passed,
        "total": total,
        "pass_rate": pass_rate,
        "peak_mem_bytes": peak_mem,
        "hardware_label": _format_hardware_label(profile),
    }


def _extract_from_summary(run_dir: Path, summary: JSONRecord) -> JSONRecord:
    cfg = _frozen_config_dict(run_dir)
    sel = _as_dict(summary.get("selection"))
    eng = _as_dict(cfg.get("engine"))
    speed_metric, speed_tps = _extract_speed(_as_dict(summary.get("performance")))
    qual = _as_dict(summary.get("quality_summary"))
    complete = qual.get("complete") is not False
    passed, total, pass_rate = _extract_quality(qual.get("passed"), qual.get("total"), complete=complete)
    return {
        "model_candidates": _frozen_model_candidates(run_dir, ""),
        "engine": str(eng.get("family") or eng.get("name") or "unknown"),
        "backend": str(eng.get("backend") or "unknown"),
        "suite": _normalize_suite_name(str(sel.get("bundle") or "")),
        "bundle_version": str(sel.get("bundle_version") or ""),
        "scorer_version": _read_scorer_version(run_dir, str(sel.get("scorer_version") or "").strip()),
        "reasoning_mode": _read_reasoning_mode(run_dir),
        "speed_metric": speed_metric,
        "speed_tps": speed_tps,
        "passed": passed,
        "total": total,
        "pass_rate": pass_rate,
        "peak_mem_bytes": None,
        "hardware_label": str(summary.get("hardware_label") or "Unknown Hardware")[:160],
    }


def _extract_run_fields(run_dir: Path) -> JSONRecord:
    studio_path = run_dir / "report" / "studio.json"
    if studio_path.is_file():
        runs = _read_json(studio_path).get("runs")
        if isinstance(runs, list) and runs and isinstance(runs[0], dict):
            return _extract_from_studio_run(run_dir, runs[0])
    if (run_dir / "inputs.json").is_file() and (run_dir / "events.jsonl").is_file():
        from inferyard.reporting.studio_report import build_studio_report

        doc = build_studio_report([run_dir])
        runs = doc.get("runs")
        if isinstance(runs, list) and runs and isinstance(runs[0], dict):
            return _extract_from_studio_run(run_dir, runs[0])
    summary_path = run_dir / "summary.json"
    if summary_path.is_file():
        return _extract_from_summary(run_dir, _read_json(summary_path))
    raise ValueError("missing_studio_or_summary_report")


def project_run_to_submission(
    run_dir: Path, *, visibility: str = "public", note: str = "",
    artifact_id: str | None = None, models_dir: Path | None = None,
) -> JSONRecord:
    """Verify a sealed local run directory and project it into community-submission.v1."""
    if visibility not in ("public", "anonymous"):
        raise ValueError("visibility must be 'public' or 'anonymous'")
    trimmed_note = note.strip()
    if _utf16_length(trimmed_note) > 280:
        raise ValueError("note must be at most 280 UTF-16 code units")
    manifest_path = run_dir / "manifest.json"
    if not manifest_path.is_file():
        raise ValueError("run_not_sealed_missing_manifest")
    verify_manifest(run_dir)
    manifest_sha = hashlib.sha256(manifest_path.read_bytes()).hexdigest()

    fields = _extract_run_fields(run_dir)
    suite = str(fields["suite"])
    bver = str(fields["bundle_version"])
    want_major = _SUPPORTED_SUITE_MAJORS.get(suite)
    if not want_major or bver.split(".", 1)[0] != want_major:
        raise ValueError(f"unsupported_suite_or_bundle_version: {suite}@{bver}")

    raw_cands = fields.get("model_candidates")
    candidates = [str(c) for c in raw_cands] if isinstance(raw_cands, list) else []
    bound_id, confidence = _resolve_artifact_binding(
        candidates, explicit_artifact_id=artifact_id, models_dir=models_dir,
    )
    hw_label = str(fields["hardware_label"])
    return {
        "schema_version": COMMUNITY_SUBMISSION_SCHEMA_VERSION,
        "source_manifest_sha256": manifest_sha,
        "artifact_id": bound_id,
        "model_source_ref": _safe_source_ref(candidates),
        "binding_confidence": confidence,
        "engine": str(fields["engine"])[:64],
        "backend": str(fields["backend"])[:64],
        "suite": suite,
        "bundle_version": bver,
        "scorer_version": str(fields["scorer_version"]),
        "reasoning_mode": str(fields["reasoning_mode"]),
        "speed_metric": str(fields["speed_metric"]),
        "speed_tps": fields["speed_tps"],
        "passed": fields["passed"],
        "total": fields["total"],
        "pass_rate": fields["pass_rate"],
        "peak_mem_bytes": fields["peak_mem_bytes"],
        "hardware_label": hw_label,
        "hardware_class": normalize_hardware_class(hw_label)[:120],
        "visibility": visibility,
        "note": trimmed_note,
    }


def _post_submission(token: str, payload: JSONRecord) -> tuple[int, JSONRecord]:
    url = f"{supabase_url()}/functions/v1/inferyard-submit"
    req = urllib.request.Request(
        url,
        data=json.dumps(payload, ensure_ascii=False).encode("utf-8"),
        headers={
            "Authorization": f"Bearer {token}",
            "apikey": supabase_publishable_key(),
            "Content-Type": "application/json",
            "User-Agent": "InferYard-CLI/1",
        },
        method="POST",
    )
    try:
        with urllib.request.urlopen(req, timeout=20.0) as resp:
            doc = json.loads(resp.read().decode("utf-8", errors="replace"))
            return resp.status, doc if isinstance(doc, dict) else {}
    except urllib.error.HTTPError as exc:
        raw = exc.read().decode("utf-8", errors="replace")
        fallback: JSONRecord = {"error": raw[:200]}
        try:
            doc = json.loads(raw) if raw.strip() else {}
        except ValueError:
            return exc.code, fallback
        return exc.code, doc if isinstance(doc, dict) else fallback


def submit_benchmark(
    run_dir: Path, *, visibility: str = "public", note: str = "",
    artifact_id: str | None = None, dry_run: bool = False, models_dir: Path | None = None,
) -> JSONRecord:
    """Validate, project, and submit a sealed run to the community Edge Function."""
    payload = project_run_to_submission(
        run_dir, visibility=visibility, note=note, artifact_id=artifact_id, models_dir=models_dir,
    )
    if dry_run:
        return {"status": "previewed", "submission": payload}

    token = load_access_token()
    code, resp = _post_submission(token, payload)
    if code == 401:
        refreshed = refresh_access_token()
        code, resp = _post_submission(str(refreshed["access_token"]), payload)
    if code not in (200, 201):
        err = str(resp.get("error") or f"http_{code}")
        raise RuntimeError(f"submit_failed ({code}): {err}")
    return {
        **resp,
        "workspace_url": f"{community_website_url()}/me",
        "submission": payload,
    }
