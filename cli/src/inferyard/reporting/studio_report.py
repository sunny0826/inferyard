"""Project saved trial evidence into the single JSON document consumed by Studio."""

from pathlib import PureWindowsPath

from inferyard import SCHEMA_VERSION
from inferyard.analysis.comparison_input import comparison_input
from inferyard.analysis.performance import request_timing
from inferyard.contracts.validation import json_bytes, validate_document
from inferyard.errors import EvidenceError
from inferyard.evidence.storage import local_file, read_json
from inferyard.reporting.export import write_files
from inferyard.reporting.studio_dashboard import CATEGORIES, dashboard_view
from inferyard.reporting.studio_resources import memory_view
from inferyard.reporting.svg_extract import inspect_svg_content

KIND = "studio-report.v1"
_GENERIC_TITLES = frozenset({"hf", "unknown", "local", "模型"})


def _nonneg_int(value):
    return value if type(value) is int and value >= 0 else None


def _text(value):
    return value if type(value) is str and value else None


def _title(model):
    display = model["display_name"]
    if display.lower() not in _GENERIC_TITLES:
        return display
    stem = PureWindowsPath(model["local_path"]).stem
    packing = model["packing"]
    if stem.endswith("-" + packing):
        stem = stem[: -len(packing) - 1]
    return stem.replace("-", " ") or None


def profile_view(data):
    """Frozen profile projection; never inspects current hardware or weight files."""
    config, engine = data["config"], data["config"]["engine"]
    env = data.get("environment_start") or {}
    engine_doc = {
        "binary_path": _text(engine.get("binary_path")),
        "adapter": engine["adapter"],
        "backend": engine["backend"],
    }
    if (family := _text(engine.get("family"))) is not None:
        engine_doc["family"] = family
    return {
        "title": _title(config["model"]),
        "engine": engine_doc,
        "machine": {
            "cpu": _text(env.get("cpu_model")),
            "logical_cpus": _nonneg_int(env.get("logical_cpus")),
            "memory_total_bytes": _nonneg_int(env.get("memory_total_bytes")),
        },
    }


def _svg_outputs(data, prompts):
    return [
        {
            "case_id": req["case_id"],
            "prompt": prompts.get(req["case_id"], req["case_id"]),
            **inspect_svg_content(req.get("content")),
        }
        for req in data["requests"]
        if req["category"] == "svg"
    ]


def _request_view(request, prompts, reference_answers):
    row = {
        "case_id": request["case_id"],
        "category_label": CATEGORIES.get(request["category"], request["category"]),
        "state": request["execution_state"],
        "quality": (request.get("score") or {}).get("quality_state"),
        "latency_ms": request_timing(request)["L03"]["value"],
        "response": _text(request.get("content")),
    }
    if (prompt := _text(prompts.get(request["case_id"]))) is not None:
        row["prompt"] = prompt
    if (ref := _text(reference_answers.get(request["case_id"]))) is not None:
        row["reference_answer"] = ref
    return row


def _run_view(data, source):
    config, summary = data["config"], data["summary"]
    prompts = {case["case_id"]: case["prompt"] for case in data["bundle"]["cases"]}
    references = {
        case["case_id"]: case.get("reference_answer")
        for case in data["bundle"]["cases"]
        if case.get("category") not in ("performance", "svg")
    }
    run = {
        "source": {"run_id": source["run_id"], "path": source["path"]},
        "model": config["model"]["display_name"],
        "threads": _nonneg_int(config["conditions"].get("threads")),
        "diagnostic": data["run"]["diagnostic"],
        "facets": {"bundle_label": f"{data['bundle']['bundle_id']} · {data['bundle']['version']}"},
        "profile": profile_view(data),
        "summary": {
            "completion_rate": {
                k: summary["completion_rate"][k] for k in ("numerator", "denominator", "excluded")
            },
            "stop_reason": summary["stop_reason"],
        },
        "dashboard": dashboard_view(data, memory_view(data.get("samples") or [])),
        "requests": [_request_view(req, prompts, references) for req in data["requests"]],
    }
    ctx = config["conditions"].get("context_size")
    if type(ctx) is int and ctx >= 1:
        run["context_size"] = ctx
    if svg_outputs := _svg_outputs(data, prompts):
        run["svg_outputs"] = svg_outputs
    return run


def build_studio_report(roots, *, loaded=None, source_metadata=None):
    """Project sources into one document; nothing is written or re-scored here."""
    roots = list(roots)
    if not roots or len(roots) > 100:
        raise EvidenceError("report_requires_1_to_100_trials")
    source_metadata = {} if source_metadata is None else dict(source_metadata)
    inputs = (
        loaded
        if loaded is not None
        else (
            comparison_input(
                root, bind_unsealed=True, metadata=source_metadata.setdefault(root.resolve(), {})
            )
            for root in roots
        )
    )
    runs, ids = [], set()
    for data, source in inputs:
        if source["run_id"] in ids:
            raise EvidenceError("duplicate_report_run")
        ids.add(source["run_id"])
        runs.append(_run_view(data, source))
        del data, source
    document = {"schema_version": SCHEMA_VERSION, "kind": KIND, "runs": runs}
    validate_document("studio_report", document)
    return document


def write_studio_report(roots, out, *, loaded=None, source_metadata=None):
    roots = list(roots)
    document = build_studio_report(roots, loaded=loaded, source_metadata=source_metadata)
    write_files(out, roots, {"studio.json": json_bytes(document)})
    return document


def read_studio_report(root):
    """Read the saved structure only; sources are not re-read and nothing is verified."""
    document = read_json(local_file(root, "studio.json"))
    validate_document("studio_report", document)
    return document
