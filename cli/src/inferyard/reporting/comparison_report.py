"""Offline pair comparison JSON; raw source runs are never changed."""

from copy import deepcopy

from inferyard import SCHEMA_VERSION
from inferyard.analysis.comparison import compare_trials
from inferyard.analysis.comparison_input import comparison_input
from inferyard.contracts.format_versions import require_version
from inferyard.contracts.validation import json_bytes
from inferyard.errors import EvidenceError
from inferyard.evidence.formats import require_core
from inferyard.evidence.source_locations import (
    relative_comparison,
    resolve_source,
    retain_comparison_locations,
)
from inferyard.evidence.storage import local_file, read_json
from inferyard.reporting.export import require_only_files, write_files

FORMAT_VERSION = 6
_FORMAT_DEFINITIONS = {5: "phase2.v3", 6: "phase2.v4"}
SUPPORTED_FORMAT_VERSIONS = tuple(_FORMAT_DEFINITIONS)


def build_comparison(
    left_path,
    right_path,
    mode=None,
    *,
    left_overhead=None,
    right_overhead=None,
    loaded=None,
    format_version=FORMAT_VERSION,
    source_roots=(),
):
    require_version({"version": format_version}, "version", SUPPORTED_FORMAT_VERSIONS, "comparison")
    if (left_overhead is None) != (right_overhead is None):
        raise EvidenceError("both_performance_overhead_sources_required")
    loaded = (
        loaded
        if loaded is not None
        else [comparison_input(left_path), comparison_input(right_path)]
    )
    (left, left_ref), (right, right_ref) = loaded
    evidence = None
    if left_overhead is not None:
        from inferyard.reporting.total_applicability import load_performance_evidence_v3

        evidence = [
            load_performance_evidence_v3(
                root,
                target,
                data=data,
                reference=reference,
                legacy_source_binding=format_version == 5,
                **({"source_roots": source_roots} if source_roots else {}),
            )
            for root, target, (data, reference) in zip(
                (left_overhead, right_overhead), (left_path, right_path), loaded, strict=True
            )
        ]
        if any(
            proof["target_manifest_sha256"] != ref["manifest_sha256"]
            for proof, ref in zip(evidence, (left_ref, right_ref), strict=True)
        ):
            raise EvidenceError("performance_target_changed_during_read")
    result = compare_trials(
        left,
        right,
        mode=mode,
        performance_evidence=evidence,
        definition=_FORMAT_DEFINITIONS[format_version],
    )
    result.update(
        schema_version=SCHEMA_VERSION,
        format_version=format_version,
        requested_mode=mode,
        source_runs=[dict(left_ref), dict(right_ref)],
        difference_direction="right_minus_left",
        sides=[
            {
                "run_id": data["run"]["run_id"],
                **{
                    k: data["summary"][k]
                    for k in ("completeness", "counts", "completion_rate", "quality", "performance")
                },
            }
            for data in (left, right)
        ],
    )
    if evidence is not None:
        result["performance_evidence"] = evidence
    return result


def read_verified_comparison(root, *, loaded=None, source_roots=()):
    saved = read_json(local_file(root, "comparison.json"))
    if (
        type(saved) is not dict
        or saved.get("schema_version") != SCHEMA_VERSION
        or type(saved.get("schema_version")) is not int
        or type(saved.get("format_version")) is not int
        or saved.get("format_version") not in SUPPORTED_FORMAT_VERSIONS
    ):
        from inferyard.evidence.legacy_presentation_seal import legacy_index_bytes

        legacy_index_bytes(root)
    require_core(saved, "comparison")
    require_version(saved, "format_version", SUPPORTED_FORMAT_VERSIONS, "comparison")
    require_only_files(root, {"comparison.json"}, "comparison_format_invalid")
    try:
        sources = saved["source_runs"]
        if len(sources) != 2:
            raise EvidenceError("comparison_format_invalid")
        paths = [resolve_source(root, ref["path"], source_roots) for ref in sources]
        loaded = (
            loaded
            if loaded is not None
            else [comparison_input(path, bind_unsealed=True) for path in paths]
        )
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
            paths[0],
            paths[1],
            saved["requested_mode"],
            loaded=loaded,
            format_version=saved["format_version"],
            source_roots=source_roots,
            **options,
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
    """Write one comparison JSON document; no index, HTML or presentation seal."""
    source_metadata = {}
    loaded = [
        comparison_input(
            path, bind_unsealed=True, metadata=source_metadata.setdefault(path.resolve(), {})
        )
        for path in (request.left, request.right)
    ]
    result = build_comparison(
        request.left,
        request.right,
        request.comparison_mode,
        left_overhead=request.left_overhead,
        right_overhead=request.right_overhead,
        loaded=loaded,
        format_version=FORMAT_VERSION,
    )
    sources = [
        p
        for p in (request.left, request.right, request.left_overhead, request.right_overhead)
        if p is not None
    ]
    stored = deepcopy(result)
    relative_comparison(stored, request.out)
    write_files(request.out, sources, {"comparison.json": json_bytes(stored)})
    return result
