"""Sealed, independently verifiable engine-fit runs, checkpoints, and portable comparisons."""

from pathlib import Path

from inferyard.analysis.engine_fit_artifacts import (
    DEFINITION,
    LEGACY_V2_DEFINITION,
    decode_json_bytes,
    load_manifest,
    manifest_document,
    manifest_present,
    observations,
    read_entry,
    require_directory,
    sha256_hex,
)
from inferyard.analysis.engine_fit_checkpoint import request_counts
from inferyard.analysis.engine_fit_validation import fields, require, validate_run
from inferyard.config.engine_fit import request_rows, validate_plan
from inferyard.contracts.validation import json_bytes
from inferyard.errors import ContractError, EvidenceError, UnsupportedFormat
from inferyard.evidence.storage import atomic_bytes

LIMITATIONS = [
    "diagnostic_only_no_performance_qualification",
    "client_timing_not_engine_compute_time",
    "endpoint_reported_tokens_not_independently_measured",
    "process_tree_rss_may_double_count_shared_pages_not_gpu_memory",
    "model_binding_does_not_prove_gpu_weight_residency",
    "effective_template_parameters_and_dependencies_not_fully_verified",
]


def read_partial(root):
    """Read-only recovery of durable diagnostic identity and request checkpoints."""
    root = require_directory(root)
    require(not manifest_present(root), "partial_has_manifest")
    plan = validate_plan(decode_json_bytes(read_entry(root, "plan.json")))
    rows = decode_json_bytes(read_entry(root, "requests.json"))
    require(
        type(rows) is list and all(type(r) is dict and type(r.get("status")) is str for r in rows),
        "checkpoint_rows",
    )
    if (root / "checkpoint.json").exists():
        checkpoint = decode_json_bytes(read_entry(root, "checkpoint.json"))
        fields(checkpoint, {"definition", "run"}, "checkpoint_fields")
        require(checkpoint["definition"] == "engine_fit_checkpoint.v1", "checkpoint_definition")
        run = checkpoint["run"]
        validate_run(plan, run, request_rows(plan))
        require(
            run["completeness"] == "incomplete" and run["stop_reason"] == "run_in_progress",
            "checkpoint_state",
        )
        run = {**run, "counts": request_counts(rows), "stop_reason": "interrupted_checkpoint"}
    else:
        run = decode_json_bytes(read_entry(root, "run.json"))
    validate_run(plan, run, rows)
    return {
        "kind": "engine_fit_run",
        "plan": plan,
        "run": run,
        "requests": rows,
        "integrity": "unsealed",
        "verified": False,
        "limitations": ["unsealed_checkpoint_not_final_run", "resources_only_as_saved"],
    }


def _verified_run(root, *, allow_legacy=False, verified=None):
    root = require_directory(root)
    manifest, blobs = verified if verified is not None else load_manifest(root)
    require(manifest["kind"] == "run", "run_required")
    try:
        plan = validate_plan(decode_json_bytes(blobs["plan.json"]))
    except ContractError as exc:
        raise EvidenceError("engine_fit_invalid_plan_evidence") from exc
    run, rows = decode_json_bytes(blobs["run.json"]), decode_json_bytes(blobs["requests.json"])
    validate_run(plan, run, rows)
    if manifest["definition"] == LEGACY_V2_DEFINITION and not allow_legacy:
        raise UnsupportedFormat("engine-fit manifest", manifest["definition"], (DEFINITION,))
    return {"kind": "engine_fit_run", "plan": plan, "run": run, "requests": rows, "manifest": manifest}, blobs


def _comparison(runs, source_hashes):
    require(len(runs) == 2, "comparison_run_count")
    plan, seen = runs[0]["plan"], set()
    for data in runs:
        require(data["plan"] == plan, "comparison_plan_mismatch")
        engine = data["run"]["engine"]
        require(engine not in seen, "duplicate_engine")
        seen.add(engine)
        require(
            data["run"]["service"]["measurement_source_sha256"]
            == runs[0]["run"]["service"]["measurement_source_sha256"],
            "comparison_measurement_source_mismatch",
        )
    return {
        "schema_version": 3,
        "definition": "engine_fit_comparison.v1",
        "diagnostic": True,
        "performance_comparison_qualified": False,
        "plan_id": plan["plan_id"],
        "model": plan["model"],
        "host": plan["host"],
        "source_runs": [
            {"path": f"sources/{index}", "manifest_sha256": digest}
            for index, digest in enumerate(source_hashes)
        ],
        "sides": [
            {
                "source_index": index,
                "run": data["run"],
                "requests": data["requests"],
                "observations": observations(data),
            }
            for index, data in enumerate(runs)
        ],
        "limitations": LIMITATIONS,
    }


def compare(paths, out):
    """Copy verified JSON bytes to a new bundle; source paths never become read authority."""
    paths, out = list(paths), Path(out)
    require(len(paths) == 2, "comparison_run_count")
    require(not out.exists() and not out.is_symlink(), "output_exists")
    require(
        all(not out.resolve().is_relative_to(Path(path).resolve()) for path in paths),
        "output_inside_source",
    )
    sources = [_verified_run(path) for path in paths]
    result = _comparison(
        [data for data, _ in sources], [sha256_hex(blobs["manifest.json"]) for _, blobs in sources]
    )
    try:
        out.mkdir(parents=True, mode=0o700)
        (out / "sources").mkdir(mode=0o700)
        for index, (_, blobs) in enumerate(sources):
            destination = out / "sources" / str(index)
            destination.mkdir(mode=0o700)
            for name, content in blobs.items():
                atomic_bytes(destination / name, content)
    except OSError as exc:
        raise EvidenceError("engine_fit_output_creation_failed") from exc
    blobs = {"comparison.json": json_bytes(result)}
    atomic_bytes(out / "comparison.json", blobs["comparison.json"])
    atomic_bytes(out / "manifest.json", json_bytes(manifest_document(blobs, "comparison")))
    return result


def _verified_comparison(root, manifest, blobs):
    saved = decode_json_bytes(blobs["comparison.json"])
    require(type(saved) is dict, "comparison_type")
    refs = saved.get("source_runs")
    require(type(refs) is list and len(refs) == 2, "comparison_sources")
    source_root = require_directory(root / "sources")
    runs, hashes = [], []
    for index, ref in enumerate(refs):
        fields(ref, {"path", "manifest_sha256"}, "source_reference")
        require(ref["path"] == f"sources/{index}", "unsafe_source_reference")
        data, source_blobs = _verified_run(source_root / str(index), allow_legacy=True)
        digest = sha256_hex(source_blobs["manifest.json"])
        require(ref["manifest_sha256"] == digest, "source_hash_mismatch")
        runs.append(data)
        hashes.append(digest)
    rebuilt = _comparison(runs, hashes)
    require(json_bytes(saved) == json_bytes(rebuilt), "comparison_rebuild_mismatch")
    return {"kind": "engine_fit_comparison", "comparison": rebuilt, "manifest": manifest}, [
        data["manifest"] for data in runs
    ]


def verify(path):
    """Verify hashes, plan/row semantics and copied source seals before version gates."""
    root = require_directory(path)
    if not manifest_present(root):
        return read_partial(root)
    manifest, blobs = load_manifest(root)
    if manifest["kind"] == "run":
        result, sources = _verified_run(root, allow_legacy=True, verified=(manifest, blobs))[0], []
    else:
        result, sources = _verified_comparison(root, manifest, blobs)
    for participant in (manifest, *sources):
        if participant["definition"] == LEGACY_V2_DEFINITION:
            raise UnsupportedFormat("engine-fit manifest", participant["definition"], (DEFINITION,))
    return result
