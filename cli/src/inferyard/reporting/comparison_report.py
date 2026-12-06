"""Offline pair comparison JSON and read-only repeat analysis reports."""

from copy import deepcopy
from pathlib import Path

from inferyard import SCHEMA_VERSION
from inferyard._io import sha256_bytes
from inferyard.analysis.comparison import compare_trials
from inferyard.analysis.comparison_input import comparison_input
from inferyard.analysis.repetition_metrics import make_analysis, repetition_metrics
from inferyard.config.plan_inputs import read_frozen_plan
from inferyard.contracts.json_digest import require_version
from inferyard.contracts.validation import json_bytes, validate_document
from inferyard.errors import EvidenceError
from inferyard.evidence.storage import (
    require_core, relative_comparison, resolve_source, retain_comparison_locations, local_file,
    read_json, sha256_file,
)
from inferyard.provenance import tool_source_hash
from inferyard.reporting.export import require_only_files, write_files
from inferyard.runtime.batch_state import history

FORMAT_VERSION = 6
_FORMAT_DEFINITIONS = {5: "phase2.v3", 6: "phase2.v4"}
SUPPORTED_FORMAT_VERSIONS = tuple(_FORMAT_DEFINITIONS)


def build_comparison(
    left_path, right_path, mode=None, *, left_overhead=None, right_overhead=None, loaded=None,
    format_version=FORMAT_VERSION, source_roots=(),
):
    require_version({"version": format_version}, "version", SUPPORTED_FORMAT_VERSIONS, "comparison")
    if (left_overhead is None) != (right_overhead is None):
        raise EvidenceError("both_performance_overhead_sources_required")
    loaded = loaded if loaded is not None else [comparison_input(left_path), comparison_input(right_path)]
    (left, left_ref), (right, right_ref) = loaded
    evidence = None
    if left_overhead is not None:
        from inferyard.reporting.total_applicability import load_performance_evidence_v3

        evidence = [
            load_performance_evidence_v3(
                root, target, data=data, reference=reference, legacy_source_binding=format_version == 5,
                **({"source_roots": source_roots} if source_roots else {}),
            )
            for root, target, (data, reference) in zip((left_overhead, right_overhead), (left_path, right_path), loaded, strict=True)
        ]
        if any(p["target_manifest_sha256"] != ref["manifest_sha256"] for p, ref in zip(evidence, (left_ref, right_ref), strict=True)):
            raise EvidenceError("performance_target_changed_during_read")
    result = compare_trials(left, right, mode=mode, performance_evidence=evidence, definition=_FORMAT_DEFINITIONS[format_version])
    result.update(
        schema_version=SCHEMA_VERSION, format_version=format_version, requested_mode=mode,
        source_runs=[dict(left_ref), dict(right_ref)], difference_direction="right_minus_left",
        sides=[
            {"run_id": d["run"]["run_id"], **{k: d["summary"][k] for k in ("completeness", "counts", "completion_rate", "quality", "performance")}}
            for d in (left, right)
        ],
    )
    if evidence is not None:
        result["performance_evidence"] = evidence
    return result


def read_verified_comparison(root, *, loaded=None, source_roots=()):
    saved = read_json(local_file(root, "comparison.json"))
    if (
        type(saved) is not dict or saved.get("schema_version") != SCHEMA_VERSION
        or type(saved.get("schema_version")) is not int or type(saved.get("format_version")) is not int
        or saved.get("format_version") not in SUPPORTED_FORMAT_VERSIONS
    ):
        from inferyard.evidence.storage import legacy_index_bytes

        legacy_index_bytes(root)
    require_core(saved, "comparison")
    require_version(saved, "format_version", SUPPORTED_FORMAT_VERSIONS, "comparison")
    require_only_files(root, {"comparison.json"}, "comparison_format_invalid")
    try:
        sources = saved["source_runs"]
        if len(sources) != 2:
            raise EvidenceError("comparison_format_invalid")
        paths = [resolve_source(root, ref["path"], source_roots) for ref in sources]
        loaded = loaded if loaded is not None else [comparison_input(path, bind_unsealed=True) for path in paths]
        if sources != [{**ref, "path": sources[i]["path"]} for i, (_, ref) in enumerate(loaded)]:
            raise EvidenceError("report_comparison_sources_or_order_mismatch")
        options = {}
        if "performance_evidence" in saved:
            proofs = saved["performance_evidence"]
            if len(proofs) != 2:
                raise EvidenceError("comparison_format_invalid")
            options = {
                key: resolve_source(root, proof["source"]["path"], source_roots)
                for key, proof in zip(("left_overhead", "right_overhead"), proofs, strict=True)
            }
        expected = build_comparison(
            paths[0], paths[1], saved["requested_mode"], loaded=loaded,
            format_version=saved["format_version"], source_roots=source_roots, **options,
        )
        retain_comparison_locations(expected, saved)
    except (KeyError, TypeError, IndexError) as exc:
        raise EvidenceError("comparison_format_invalid") from exc
    if json_bytes(saved) != json_bytes(expected):
        raise EvidenceError("comparison_recomputation_mismatch")
    return expected


def verify_comparison(root, *, source_roots=()):
    read_verified_comparison(root, source_roots=source_roots)
    return {"verified": True, "source_runs": 2}


def write_comparison(request):
    source_metadata = {}
    loaded = [
        comparison_input(path, bind_unsealed=True, metadata=source_metadata.setdefault(path.resolve(), {}))
        for path in (request.left, request.right)
    ]
    result = build_comparison(
        request.left, request.right, request.comparison_mode, left_overhead=request.left_overhead,
        right_overhead=request.right_overhead, loaded=loaded, format_version=FORMAT_VERSION,
    )
    sources = [p for p in (request.left, request.right, request.left_overhead, request.right_overhead) if p is not None]
    stored = deepcopy(result)
    relative_comparison(stored, request.out)
    write_files(request.out, sources, {"comparison.json": json_bytes(stored)})
    return result


def _run_manifest_sha256(run_data):
    manifest_path = run_data["path"] / "manifest.json"
    if not run_data.get("manifest_sealed") or not manifest_path.is_file():
        raise EvidenceError("original_evidence_unsealed")
    return sha256_file(manifest_path)


def _source_runs(root, runs):
    return [
        {
            "run_id": d["run"]["run_id"], "path": str(d["path"].relative_to(root)),
            "manifest_sha256": _run_manifest_sha256(d), "events_sha256": d["events_sha256"],
        }
        for d in runs
    ]


def _analysis_names(groups):
    return [f"analysis-{i:04}.json" for i, g in enumerate(groups) if any(g["run_ids"])]


def write_repetition_summary(root, out):
    plan, loaded = read_frozen_plan(local_file(root, "frozen-plan/plan.json"))
    metadata = read_json(local_file(root, "batch.json"))
    if metadata.get("schema_version") != SCHEMA_VERSION or metadata.get("plan_sha256") != plan["plan_sha256"]:
        raise EvidenceError("batch_plan_identity_mismatch")
    runs = history(root, plan, loaded, allow_tool_change=True, full_verification=True)
    groups = repetition_metrics(plan, runs)
    names = _analysis_names(groups)
    result = {
        "schema_version": SCHEMA_VERSION, "kind": "frozen_repeat_summary.phase2.v1",
        "tool_source_sha256": tool_source_hash(), "plan_sha256": plan["plan_sha256"],
        "source_batch": str(root.resolve()), "source_runs": _source_runs(root, runs),
        "groups": groups, "analysis_files": names,
        "limitations": ["derived_artifact_does_not_replace_source_runs", "performance_comparison_gate_pending"],
    }
    summary_bytes, plan_bytes = json_bytes(result), json_bytes(plan)
    refs = [{"path": n, "sha256": sha256_bytes(raw)} for n, raw in (("repetition-summary.json", summary_bytes), ("plan.json", plan_bytes))]
    files = {"repetition-summary.json": summary_bytes, "plan.json": plan_bytes}
    for name, group in zip(names, (g for g in groups if any(g["run_ids"])), strict=True):
        files[name] = json_bytes(make_analysis(group, runs, plan["experiment"]["definition_versions"], refs))
    write_files(out, [root], files)
    return result


def verify_repetition_summary(out):
    """Check saved analyses against the unchanged frozen batch, without writing."""
    saved = read_json(local_file(out, "repetition-summary.json"))
    root = Path(saved["source_batch"])
    plan, loaded = read_frozen_plan(local_file(root, "frozen-plan/plan.json"))
    if read_json(local_file(out, "plan.json")) != plan or saved["plan_sha256"] != plan["plan_sha256"]:
        raise EvidenceError("repeat_analysis_plan_mismatch")
    runs = history(root, plan, loaded, allow_tool_change=True, full_verification=True)
    groups = repetition_metrics(plan, runs)
    if groups != saved["groups"]:
        raise EvidenceError("repeat_analysis_groups_changed")
    if _source_runs(root, runs) != saved["source_runs"]:
        raise EvidenceError("repeat_analysis_sources_changed")
    refs = [{"path": n, "sha256": sha256_file(local_file(out, n))} for n in ("repetition-summary.json", "plan.json")]
    names = _analysis_names(groups)
    if names != saved["analysis_files"]:
        raise EvidenceError("repeat_analysis_inventory_changed")
    for name, group in zip(names, (g for g in groups if any(g["run_ids"])), strict=True):
        analysis = read_json(local_file(out, name))
        require_core(analysis, "analysis")
        validate_document("analysis", analysis)
        expected = make_analysis(group, runs, plan["experiment"]["definition_versions"], refs, producer=saved["tool_source_sha256"])
        if analysis != expected:
            raise EvidenceError("repeat_analysis_recomputation_mismatch")
    return {"verified": True, "analyses": len(names), "source_runs": len(runs)}
