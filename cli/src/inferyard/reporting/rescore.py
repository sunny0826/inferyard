"""Offline scoring revisions preserve execution history and original analyses."""

from copy import deepcopy
from pathlib import Path

from inferyard import SCHEMA_VERSION
from inferyard.analysis.comparison_input import comparison_input
from inferyard.analysis.observations import Observations, quality_observations
from inferyard.analysis.scoring import ScoringContext, resolve, score_case, scorer_hash, unscorable
from inferyard.contracts.json_digest import digest, is_hex
from inferyard.contracts.validation import json_bytes, validate_document
from inferyard.errors import ContractError, EvidenceError
from inferyard.evidence.storage import require_core, local_file, read_json
from inferyard.provenance import tool_source_hash
from inferyard.reporting.export import trial_analysis, write_files


def rescore_rows(
    cases, requests, policy, *, scorer=score_case, identity=scorer_hash, missing=unscorable,
    context=None, version="phase2.v1", recorded_identity=None,
):
    context = context or ScoringContext()
    funcs = resolve(version)
    builtin = scorer is funcs[0] and identity in (scorer_hash, funcs[1]) and missing in (unscorable, funcs[2])
    selected = {r["case_id"] for r in requests if r["execution_state"] == "completed"}
    if builtin:
        context.prepare([c for c in cases if c["case_id"] in selected])
        identity_val = context.identity(version)
        missing_fn = lambda cat, reason: context.missing(cat, reason, version)  # noqa: E731
    else:
        identity_val = context.identity() if identity is scorer_hash else identity()
        missing_fn = context.missing if missing is unscorable else missing
    by_id, rows, changes = {c["case_id"]: c for c in cases}, [], []
    for req in requests:
        row, old = deepcopy(req), req.get("score")
        row["score"] = None
        if row["execution_state"] == "completed":
            if (old or {}).get("reason") == "redacted_scoring_input" or "[REDACTED]" in row["content"]:
                new = missing_fn(row["category"], "redacted_scoring_input")
            else:
                try:
                    if builtin:
                        new = context.score(
                            row["case_id"], row["content"], policy, version,
                            finish_reason=row.get("raw_finish_reason"),
                        )
                    else:
                        new = scorer(by_id[row["case_id"]], row["content"], policy)
                        validate_document("score", new)
                except EvidenceError, OSError:
                    raise
                except Exception:
                    new = missing_fn(row["category"], "scorer_exception")
                if new["category"] != row["category"] or new["scorer_sha256"] != identity_val:
                    raise EvidenceError("rescore_scorer_identity_mismatch")
            if recorded_identity is not None:
                new["scorer_sha256"] = recorded_identity
            row["score"] = new
        changes.append({
            "request_id": row["request_id"], "case_id": row["case_id"],
            "execution_state": row["execution_state"], "old_score": old, "new_score": row["score"],
        })
        rows.append(row)
    return rows, changes


def replay_lineage(root, files, depth, *, context=None, loaded=None):
    if depth > 16:
        raise EvidenceError("rescore_lineage_depth_exceeded")
    if type(files) is not dict or not {"analysis.json", "rescore.json", "parent-analysis.json"} <= files.keys():
        raise EvidenceError("rescore_parent_evidence_missing")
    rec = files["rescore.json"]
    _check_saved_hashes(files)
    expected = build_rescore(
        root, scorer_id=rec["scorer_id"], reason=rec["reason"], parent=files["parent-analysis.json"],
        producer=rec["producer"], parent_evidence=files.get("parent-lineage.json"),
        depth=depth, context=context, loaded=loaded, saved_record=rec,
    )
    if files != expected:
        raise EvidenceError("rescore_parent_recomputation_mismatch")
    return expected


def build_rescore(
    root, *, scorer_id, reason, parent=None, producer=None,
    parent_evidence=None, depth=0, context=None, loaded=None, saved_record=None,
):
    context = context or ScoringContext()
    scorer, identity, missing = resolve(scorer_id)
    if not reason or not reason.strip() or len(reason) > 500:
        raise EvidenceError("rescore_reason_required")
    producer = producer or tool_source_hash()
    loaded = comparison_input(root) if loaded is None else loaded
    data, source = loaded
    if saved_record is not None and saved_record["source"] != source:
        raise EvidenceError("rescore_parent_source_mismatch")
    original, _ = trial_analysis(root, producer=producer, loaded=loaded)
    parent = original if parent is None else deepcopy(parent)
    if parent_evidence is not None:
        _check_saved_hashes(parent_evidence)
    require_core(parent, "analysis")
    validate_document("analysis", parent)
    if parent["source_runs"] != original["source_runs"]:
        raise EvidenceError("rescore_parent_source_mismatch")
    requests = deepcopy(data["requests"])
    if parent_evidence is None:
        if parent != original:
            raise EvidenceError("rescore_parent_evidence_required")
    else:
        prev = replay_lineage(root, parent_evidence, depth + 1, context=context, loaded=loaded)
        if parent != prev["analysis.json"]:
            raise EvidenceError("rescore_parent_analysis_mismatch")
        scores = {r["request_id"]: r["new_score"] for r in prev["rescore.json"]["changes"]}
        for row in requests:
            row["score"] = scores[row["request_id"]]
    if saved_record is not None and not is_hex(saved_record.get("scorer_sha256")):
        raise EvidenceError("rescore_scorer_identity_changed")
    scorer_digest = saved_record["scorer_sha256"] if saved_record is not None else context.identity(scorer_id)
    rows, changes = rescore_rows(
        data["bundle"]["cases"], requests, data["bundle"]["answer_policy"],
        scorer=scorer, identity=identity, missing=missing, context=context, version=scorer_id,
        recorded_identity=saved_record["scorer_sha256"] if saved_record is not None else None,
    )
    record = {
        "schema_version": SCHEMA_VERSION, "format_version": 1, "source": source, "producer": producer,
        "scorer_id": scorer_id, "scorer_sha256": scorer_digest, "reason": reason,
        "parent_analysis_id": parent["analysis_id"], "changes": changes,
        **({"parent_lineage_sha256": digest(parent_evidence)} if parent_evidence is not None else {}),
    }
    aid = "rescore-" + digest(record)[:32]
    record["analysis_id"] = aid
    evidence = [
        {"path": n, "sha256": digest(v)}
        for n, v in (("rescore.json", record), ("parent-analysis.json", parent))
    ] + ([{"path": "parent-lineage.json", "sha256": record["parent_lineage_sha256"]}] if parent_evidence is not None else [])
    run = deepcopy(data["run"])
    run["definition_versions"]["scoring"] = scorer_id
    trial = next(t for t in data["plan"]["trials"] if t["trial_id"] == run["trial_id"])
    repeated = "duration" in data["summary"]
    observations = Observations(run, trial["workload_id"], evidence, complete=data["summary"]["completeness"] == "complete")
    if not repeated:
        by_id = {c["case_id"]: c for c in data["bundle"]["cases"]}
        for cat in sorted({r["category"] for r in rows}):
            sel = [r for r in rows if r["category"] == cat]
            quality_observations(observations, [by_id[r["case_id"]] for r in sel], sel, cat)
    analysis = {
        **original, "analysis_id": aid, "parent_analysis_id": parent["analysis_id"], "reason": reason,
        "definition_versions": run["definition_versions"], "scorer_id": scorer_id, "scorer_sha256": scorer_digest,
        "metrics": observations.items,
        "limitations": [
            "quality_only_revision_execution_unchanged", "same_frozen_tasks_and_answer_policy",
            *(["duration_scores_are_repeated_probes_not_whole_bundle"] if repeated else []),
        ],
    }
    require_core(analysis, "analysis")
    validate_document("analysis", analysis)
    return {
        "analysis.json": analysis, "rescore.json": record, "parent-analysis.json": parent,
        **({"parent-lineage.json": parent_evidence} if parent_evidence is not None else {}),
    }


def write_rescore(root, out, *, scorer_id, reason, parent_path=None):
    parent = read_json(parent_path) if parent_path else None
    lineage = read_revision(parent_path.parent) if parent_path and parent["parent_analysis_id"] is not None else None
    files = build_rescore(root, scorer_id=scorer_id, reason=reason, parent=parent, parent_evidence=lineage)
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


def verify_rescore(out):
    files = read_revision(out)
    rec = files["rescore.json"]
    _check_saved_hashes(files)
    expected = build_rescore(
        Path(rec["source"]["path"]), scorer_id=rec["scorer_id"], reason=rec["reason"],
        parent=files["parent-analysis.json"], producer=rec["producer"],
        parent_evidence=files.get("parent-lineage.json"), saved_record=rec,
    )
    if any(local_file(out, n).read_bytes() != json_bytes(v) for n, v in expected.items()):
        raise EvidenceError("rescore_recomputation_mismatch")
    return {"verified": True, "analysis_id": expected["analysis.json"]["analysis_id"], "requests": len(rec["changes"])}
