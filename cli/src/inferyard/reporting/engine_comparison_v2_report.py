"""Public engine-comparison.v2 derivation and sealed JSON verification."""

from __future__ import annotations

from pathlib import Path

from inferyard.analysis.engine_comparison_v2 import DEFINITION, bundle_comparisons
from inferyard.contracts.comparison_types import JSONRecord, JSONValue
from inferyard.contracts.format_versions import require_version
from inferyard.contracts.json_digest import is_hex
from inferyard.contracts.validation import json_bytes, strict_json_loads
from inferyard.errors import ContractError, EvidenceError, UnsupportedFormat
from inferyard.evidence.formats import require_core
from inferyard.evidence.legacy_presentation_seal import check_seal
from inferyard.evidence.source_locations import relative_source, resolve_source
from inferyard.evidence.storage import local_file
from inferyard.evidence.verification_options import VerificationOptions
from inferyard.reporting.export import require_only_files, write_files
from inferyard.runtime.comparison_v2_read import derive_comparison_v2

RESULT = "engine-comparison.json"
HTML = "report.html"
FORMAT_VERSION = 2
V1_DEFINITION = "engine-comparison.v1"
LEGACY_PRODUCER = frozenset({"tool_source_sha256", "template_sha256"})
CURRENT_PRODUCER = frozenset({"tool_source_sha256"})


def _source_data(
    document: JSONRecord, runs: list[JSONRecord], out: Path
) -> tuple[dict[str, JSONRecord], list[JSONRecord]]:
    from inferyard.analysis.comparison_input import comparison_input
    from inferyard.analysis.first_body import attach_first_body

    by_run_id = {entry["run"]["run_id"]: entry for entry in runs}
    data, refs = {}, []
    for row in document["handoff"]["slots"]:
        run_id = row.get("run_id")
        if run_id is None or run_id not in by_run_id:
            continue
        metadata = {}
        trial, reference = comparison_input(
            by_run_id[run_id]["path"], bind_unsealed=True, metadata=metadata
        )
        attach_first_body(trial, metadata["evidence"].jsonl("events.jsonl")[0])
        data[run_id] = trial
        refs.append(
            {"trial_id": row["trial_id"], **reference, "path": relative_source(reference["path"], out)}
        )
    return data, refs


def _empty_metrics(comparisons: JSONRecord) -> list[JSONRecord]:
    return [
        {"bundle": bundle, "metric": metric, "value": None, "reason": result["blockers"][0]}
        for bundle, result in comparisons.items()
        if result.get("eligible") is False
        for metric, row in result.get("verdicts", {}).items()
        if row.get("verdict") == "not_eligible"
    ]


def build(
    plan_path: Path, batch_root: Path, out: Path, *, producer: JSONRecord | None = None
) -> JSONRecord:
    """Derive v2 from one frozen plan and one complete batch without measuring."""
    from inferyard.provenance import tool_source_hash

    out, plan_path, batch_root = out.resolve(), plan_path.resolve(), batch_root.resolve()
    document, runs = derive_comparison_v2(plan_path, batch_root)
    data, source_runs = _source_data(document, runs, out)
    comparisons = bundle_comparisons(document, data) if document["bundles"] else {}
    comparison_blockers = {b for c in comparisons.values() for b in c.get("blockers", [])}
    eligible = (
        bool(comparisons)
        and document["eligible"]
        and all(c["eligible"] for c in comparisons.values())
    )
    limits = {item for c in comparisons.values() for item in c.get("limitations", [])}
    if not eligible:
        limits.add("comparison_output_blocked_no_metrics")
    return {
        "schema_version": 3,
        "definition": DEFINITION,
        "format_version": FORMAT_VERSION,
        "plan": {"path": relative_source(plan_path, out), "sha256": document["plan"]["sha256"]},
        "batch": {
            "path": relative_source(batch_root, out),
            "plan_sha256": document["plan"]["sha256"],
        },
        "run_set": document["run_set"],
        "handoff": document["handoff"],
        "history_stop": document["history_stop"],
        "bundles": document["bundles"],
        "comparisons": comparisons,
        "source_runs": source_runs,
        "diagnostics": document["diagnostics"],
        "eligible": eligible,
        "blockers": sorted({row["reason"] for row in document["diagnostics"]} | comparison_blockers),
        "empty_metrics": _empty_metrics(comparisons),
        "limitations": sorted(limits),
        "producer": producer or {"tool_source_sha256": tool_source_hash()},
    }


def _producer_valid(saved: JSONRecord, keys: frozenset[str]) -> bool:
    producer = saved.get("producer")
    return (
        type(producer) is dict
        and set(producer) == keys
        and all(is_hex(v) for v in producer.values())
    )


def _metadata_valid(saved: JSONRecord) -> bool:
    return (
        type(saved.get("plan")) is dict
        and type(saved.get("batch")) is dict
        and type(saved.get("source_runs")) is list
        and type(saved.get("comparisons")) is dict
        and all(type(ref.get("path")) is str and bool(ref["path"]) for ref in (saved["plan"], saved["batch"]))
    )


def _decode(raw: bytes) -> JSONRecord:
    try:
        saved = strict_json_loads(raw.decode("utf-8"))
    except (UnicodeError, ContractError) as exc:
        raise EvidenceError("engine_comparison_format_invalid") from exc
    if type(saved) is not dict:
        raise EvidenceError("engine_comparison_format_invalid")
    return saved


def _reject_legacy(saved: JSONRecord) -> None:
    """Identify retired v1 or legacy v2 artifacts by metadata without recomputing them."""
    if saved.get("definition") == V1_DEFINITION:
        if (
            type(saved.get("source_runs")) is not list
            or not saved["source_runs"]
            or any(type(ref) is not dict for ref in saved["source_runs"])
            or not _producer_valid(saved, LEGACY_PRODUCER)
        ):
            raise EvidenceError("engine_comparison_format_invalid")
        raise UnsupportedFormat("engine-comparison", 1, (FORMAT_VERSION,))
    if (
        saved.get("definition") != DEFINITION
        or not _metadata_valid(saved)
        or not _producer_valid(saved, LEGACY_PRODUCER)
        or not saved["source_runs"]
        or any(
            type(row) is not dict or type(row.get("run_id")) is not str
            for row in saved["source_runs"]
        )
    ):
        raise EvidenceError("engine_comparison_format_invalid")
    raise UnsupportedFormat("engine-comparison", None, (FORMAT_VERSION,))


def _restore_paths(expected: JSONValue, saved: JSONValue) -> None:
    """Keep saved path strings when only the source root moved."""
    if type(expected) is dict and type(saved) is dict:
        for key, value in expected.items():
            if key not in saved:
                continue
            if key == "path" and type(value) is str and type(saved[key]) is str:
                expected[key] = saved[key]
            else:
                _restore_paths(value, saved[key])
    elif type(expected) is list and type(saved) is list and len(expected) == len(saved):
        for item, original in zip(expected, saved, strict=True):
            _restore_paths(item, original)


def verify(root: Path, *, options: VerificationOptions) -> JSONRecord:
    """Verify one JSON artifact by rebuilding it from the referenced plan/batch."""
    check_seal(root, (RESULT, HTML))
    saved = _decode(local_file(root, RESULT).read_bytes())
    if saved.get("definition") != DEFINITION or "format_version" not in saved:
        _reject_legacy(saved)
    require_core(saved, "engine-comparison")
    require_version(saved, "format_version", (FORMAT_VERSION,), "engine-comparison")
    if (
        saved.get("definition") != DEFINITION
        or not _metadata_valid(saved)
        or not _producer_valid(saved, CURRENT_PRODUCER)
        or any(
            type(row) is not dict or type(row.get("run_id")) is not str
            for row in saved["source_runs"]
        )
    ):
        raise EvidenceError("engine_comparison_format_invalid")
    require_only_files(root, {RESULT}, "engine_comparison_format_invalid")
    plan_path = resolve_source(root, saved["plan"]["path"], options.source_roots)
    batch_path = resolve_source(root, saved["batch"]["path"], options.source_roots)
    expected = build(plan_path, batch_path, root, producer=saved["producer"])
    _restore_paths(expected, saved)
    for ref, stored in zip(expected["source_runs"], saved["source_runs"], strict=False):
        if ref.get("run_id") != stored.get("run_id"):
            raise EvidenceError("engine_comparison_sources_mismatch")
    if json_bytes(expected) != json_bytes(saved):
        raise EvidenceError("engine_comparison_recomputation_mismatch")
    return {
        "verified": True,
        "source_runs": len(saved["source_runs"]),
        "sources_verified": True,
        "semantic_verified": True,
    }


def write(request):
    if request.frozen_plan is None or request.batch is None or request.out is None:
        raise ContractError(
            "compare_engines.input", "compare-engines requires --plan, --batch and --out"
        )
    plan_path, batch_root, out = request.frozen_plan, request.batch, request.out
    result = build(plan_path, batch_root, out)
    inputs = [plan_path.parent if plan_path.is_file() else plan_path, batch_root]
    write_files(out, inputs, {RESULT: json_bytes(result)})
    return result
