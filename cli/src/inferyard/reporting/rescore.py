"""Offline scoring revisions preserve execution history and original analyses."""

from __future__ import annotations

from copy import deepcopy
from dataclasses import dataclass
from pathlib import Path

from inferyard import SCHEMA_VERSION
from inferyard.analysis.comparison_input import comparison_input
from inferyard.analysis.observations import Observations, quality_observations
from inferyard.analysis.scoring import ScoringContext, resolve
from inferyard.contracts.json_digest import JSONRecord, JSONRows, SCORER_VERSION, digest, is_hex
from inferyard.contracts.validation import json_bytes, validate_document
from inferyard.errors import ContractError, EvidenceError
from inferyard.evidence.storage import local_file, read_json, require_core
from inferyard.provenance import tool_source_hash
from inferyard.reporting.export import trial_analysis, write_files

_SCORER_RUNTIME_ERRORS = (ContractError, ValueError, TypeError, LookupError, ArithmeticError, RuntimeError)


def _rescore_completed(
    row: JSONRecord, old: JSONRecord | None, policy: JSONRecord,
    context: ScoringContext, version: str, identity_val: str,
) -> JSONRecord:
    if (old or {}).get("reason") == "redacted_scoring_input" or "[REDACTED]" in row["content"]:
        return context.missing(row["category"], "redacted_scoring_input", version)
    try:
        new = context.score(
            row["case_id"], row["content"], policy, version,
            finish_reason=row.get("raw_finish_reason"),
        )
    except EvidenceError:
        raise
    except _SCORER_RUNTIME_ERRORS:
        return context.missing(row["category"], "scorer_exception", version)
    if new["category"] != row["category"] or new["scorer_sha256"] != identity_val:
        raise EvidenceError("rescore_scorer_identity_mismatch")
    return new


def rescore_rows(
    cases: JSONRows, requests: JSONRows, policy: JSONRecord, *,
    context: ScoringContext | None = None, version: str = SCORER_VERSION,
    recorded_identity: str | None = None,
) -> tuple[JSONRows, JSONRows]:
    ctx = context or ScoringContext()
    resolve(version)
    selected = {r["case_id"] for r in requests if r["execution_state"] == "completed"}
    ctx.prepare([c for c in cases if c["case_id"] in selected])
    identity_val = ctx.identity(version)
    rows: JSONRows = []
    changes: JSONRows = []
    for req in requests:
        row, old = deepcopy(req), req.get("score")
        row["score"] = None
        if row["execution_state"] == "completed":
            new = _rescore_completed(row, old, policy, ctx, version, identity_val)
            if recorded_identity is not None:
                new["scorer_sha256"] = recorded_identity
            row["score"] = new
        changes.append({
            "request_id": row["request_id"], "case_id": row["case_id"],
            "execution_state": row["execution_state"], "old_score": old, "new_score": row["score"],
        })
        rows.append(row)
    return rows, changes


@dataclass(frozen=True)
class _RescoreOptions:
    parent: JSONRecord | None = None
    producer: str | None = None
    parent_evidence: dict[str, JSONRecord] | None = None
    depth: int = 0
    context: ScoringContext | None = None
    loaded: tuple[JSONRecord, JSONRecord] | None = None
    saved_record: JSONRecord | None = None


def replay_lineage(
    root: Path, files: dict[str, JSONRecord], depth: int, *,
    context: ScoringContext | None = None, loaded: tuple[JSONRecord, JSONRecord] | None = None,
) -> dict[str, JSONRecord]:
    if depth > 16:
        raise EvidenceError("rescore_lineage_depth_exceeded")
    if type(files) is not dict or not {"analysis.json", "rescore.json", "parent-analysis.json"} <= files.keys():
        raise EvidenceError("rescore_parent_evidence_missing")
    rec = files["rescore.json"]
    _check_saved_hashes(files)
    expected = build_rescore(
        root, scorer_id=rec["scorer_id"], reason=rec["reason"],
        options=_RescoreOptions(
            parent=files["parent-analysis.json"], producer=rec["producer"],
            parent_evidence=files.get("parent-lineage.json"), depth=depth,
            context=context, loaded=loaded, saved_record=rec,
        ),
    )
    if files != expected:
        raise EvidenceError("rescore_parent_recomputation_mismatch")
    return expected


def _prepare_rescore_parent(
    root: Path, data: JSONRecord, original: JSONRecord, opts: _RescoreOptions, context: ScoringContext,
) -> tuple[JSONRecord, JSONRows]:
    parent = original if opts.parent is None else deepcopy(opts.parent)
    if opts.parent_evidence is not None:
        _check_saved_hashes(opts.parent_evidence)
    require_core(parent, "analysis")
    validate_document("analysis", parent)
    if parent["source_runs"] != original["source_runs"]:
        raise EvidenceError("rescore_parent_source_mismatch")
    requests: JSONRows = [r for r in deepcopy(data["requests"]) if isinstance(r, dict)]
    if opts.parent_evidence is None:
        if parent != original:
            raise EvidenceError("rescore_parent_evidence_required")
        return parent, requests
    prev = replay_lineage(root, opts.parent_evidence, opts.depth + 1, context=context, loaded=opts.loaded)
    if parent != prev["analysis.json"]:
        raise EvidenceError("rescore_parent_analysis_mismatch")
    scores = {r["request_id"]: r["new_score"] for r in prev["rescore.json"]["changes"]}
    for row in requests:
        row["score"] = scores[row["request_id"]]
    return parent, requests


def _record_quality_observations(data: JSONRecord, rows: JSONRows, observations: Observations) -> None:
    by_id = {c["case_id"]: c for c in data["bundle"]["cases"]}
    for cat in sorted({r["category"] for r in rows}):
        sel = [r for r in rows if r["category"] == cat]
        quality_observations(observations, [by_id[r["case_id"]] for r in sel], sel, cat)


def _assemble_rescore_files(
    data: JSONRecord, original: JSONRecord, parent: JSONRecord,
    rows: JSONRows, record: JSONRecord, parent_evidence: dict[str, JSONRecord] | None,
) -> dict[str, JSONRecord]:
    aid = "rescore-" + digest(record)[:32]
    record["analysis_id"] = aid
    evidence = [{"path": n, "sha256": digest(v)} for n, v in (("rescore.json", record), ("parent-analysis.json", parent))]
    if parent_evidence is not None:
        evidence.append({"path": "parent-lineage.json", "sha256": record["parent_lineage_sha256"]})
    run_raw = deepcopy(data["run"])
    run: JSONRecord = run_raw if isinstance(run_raw, dict) else {}
    run["definition_versions"] = {**run["definition_versions"], "scoring": record["scorer_id"]}
    trial = next(t for t in data["plan"]["trials"] if t["trial_id"] == run["trial_id"])
    repeated = "duration" in data["summary"]
    observations = Observations(run, trial["workload_id"], evidence, complete=data["summary"]["completeness"] == "complete")
    if not repeated:
        _record_quality_observations(data, rows, observations)
    limitations = ["quality_only_revision_execution_unchanged", "same_frozen_tasks_and_answer_policy"]
    if repeated:
        limitations.append("duration_scores_are_repeated_probes_not_whole_bundle")
    analysis = {
        **original, "analysis_id": aid, "parent_analysis_id": parent["analysis_id"], "reason": record["reason"],
        "definition_versions": run["definition_versions"], "scorer_id": record["scorer_id"],
        "scorer_sha256": record["scorer_sha256"], "metrics": observations.items, "limitations": limitations,
    }
    require_core(analysis, "analysis")
    validate_document("analysis", analysis)
    files: dict[str, JSONRecord] = {"analysis.json": analysis, "rescore.json": record, "parent-analysis.json": parent}
    if parent_evidence is not None:
        lineage_doc: JSONRecord = {k: v for k, v in parent_evidence.items()}
        files["parent-lineage.json"] = lineage_doc
    return files


def _resolve_scorer_digest(saved_record: JSONRecord | None, context: ScoringContext, scorer_id: str) -> tuple[str, str | None]:
    if saved_record is None:
        return context.identity(scorer_id), None
    digest_val = saved_record.get("scorer_sha256")
    if not isinstance(digest_val, str) or not is_hex(digest_val):
        raise EvidenceError("rescore_scorer_identity_changed")
    return digest_val, digest_val


def build_rescore(
    root: Path, *, scorer_id: str, reason: str, options: _RescoreOptions | None = None,
) -> dict[str, JSONRecord]:
    opts = options or _RescoreOptions()
    context = opts.context or ScoringContext()
    resolve(scorer_id)
    if not reason or not reason.strip() or len(reason) > 500:
        raise EvidenceError("rescore_reason_required")
    producer = opts.producer or tool_source_hash()
    loaded = comparison_input(root) if opts.loaded is None else opts.loaded
    data, source = loaded
    if opts.saved_record is not None and opts.saved_record["source"] != source:
        raise EvidenceError("rescore_parent_source_mismatch")
    original, _ = trial_analysis(root, producer=producer, loaded=loaded)
    parent, requests = _prepare_rescore_parent(root, data, original, _RescoreOptions(**{**opts.__dict__, "loaded": loaded}), context)
    scorer_digest, recorded_identity = _resolve_scorer_digest(opts.saved_record, context, scorer_id)
    rows, changes = rescore_rows(
        data["bundle"]["cases"], requests, data["bundle"]["answer_policy"],
        context=context, version=scorer_id, recorded_identity=recorded_identity,
    )
    record: JSONRecord = {
        "schema_version": SCHEMA_VERSION, "format_version": 1, "source": source, "producer": producer,
        "scorer_id": scorer_id, "scorer_sha256": scorer_digest, "reason": reason,
        "parent_analysis_id": parent["analysis_id"], "changes": changes,
    }
    if opts.parent_evidence is not None:
        record["parent_lineage_sha256"] = digest(opts.parent_evidence)
    return _assemble_rescore_files(data, original, parent, rows, record, opts.parent_evidence)


def write_rescore(root: Path, out: Path, *, scorer_id: str, reason: str, parent_path: Path | None = None) -> JSONRecord:
    parent = read_json(parent_path) if parent_path else None
    lineage = read_revision(parent_path.parent) if parent_path and parent["parent_analysis_id"] is not None else None
    files = build_rescore(root, scorer_id=scorer_id, reason=reason, options=_RescoreOptions(parent=parent, parent_evidence=lineage))
    write_files(out, [root, *([parent_path.parent] if parent_path else [])], {n: json_bytes(v) for n, v in files.items()})
    return files["analysis.json"]


def read_revision(out):
    rec = read_json(local_file(out, "rescore.json"))
    if rec.get("schema_version") != SCHEMA_VERSION or rec.get("format_version") != 1:
        raise EvidenceError("unsupported_rescore_format")
    names = ["analysis.json", "rescore.json", "parent-analysis.json", *(["parent-lineage.json"] if "parent_lineage_sha256" in rec else [])]
    return {n: read_json(local_file(out, n)) for n in names}


def _check_saved_hashes(files):
    try:
        rec, analysis, parent = files["rescore.json"], files["analysis.json"], files["parent-analysis.json"]
        if any(type(v) is not dict for v in (rec, analysis, parent)) or type(analysis.get("metrics")) is not list:
            raise EvidenceError("rescore_parent_evidence_missing")
        aid = "rescore-" + digest({k: v for k, v in rec.items() if k != "analysis_id"})[:32]
        if rec["analysis_id"] != aid or analysis["analysis_id"] != aid:
            raise EvidenceError("rescore_recomputation_mismatch")
        if rec["parent_analysis_id"] != parent["analysis_id"]:
            raise EvidenceError("rescore_parent_analysis_mismatch")
        hashes = {n: digest(v) for n, v in files.items()}
        for m in analysis["metrics"]:
            if type(m) is not dict or type(m.get("evidence_refs")) is not list:
                raise EvidenceError("rescore_parent_evidence_missing")
            for ref in m["evidence_refs"]:
                if type(ref) is not dict or type(ref.get("path")) is not str or not is_hex(ref.get("sha256")):
                    raise EvidenceError("rescore_parent_evidence_missing")
                if ref["path"] in files and hashes[ref["path"]] != ref["sha256"]:
                    raise EvidenceError("rescore_parent_recomputation_mismatch")
        if "parent_lineage_sha256" in rec and digest(files["parent-lineage.json"]) != rec["parent_lineage_sha256"]:
            raise EvidenceError("rescore_parent_recomputation_mismatch")
        for doc in (analysis, parent):
            require_core(doc, "analysis")
            validate_document("analysis", doc)
    except (KeyError, TypeError, ContractError) as exc:
        raise EvidenceError("rescore_parent_evidence_missing") from exc


def verify_rescore(out: Path) -> JSONRecord:
    files = read_revision(out)
    rec = files["rescore.json"]
    _check_saved_hashes(files)
    expected = build_rescore(
        Path(rec["source"]["path"]), scorer_id=rec["scorer_id"], reason=rec["reason"],
        options=_RescoreOptions(
            parent=files["parent-analysis.json"], producer=rec["producer"],
            parent_evidence=files.get("parent-lineage.json"), saved_record=rec,
        ),
    )
    if any(local_file(out, n).read_bytes() != json_bytes(v) for n, v in expected.items()):
        raise EvidenceError("rescore_recomputation_mismatch")
    return {"verified": True, "analysis_id": expected["analysis.json"]["analysis_id"], "requests": len(rec["changes"])}
