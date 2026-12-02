"""Project saved trial evidence into the single JSON document consumed by Studio."""

from inferyard import SCHEMA_VERSION
from inferyard.analysis.performance import request_timing
from inferyard.contracts.validation import json_bytes, validate_document
from inferyard.errors import EvidenceError
from inferyard.evidence.storage import atomic_bytes, local_file, new_output, read_json
from inferyard.analysis.comparison_input import comparison_input
from inferyard.reporting.studio_dashboard import CATEGORIES, dashboard_view
from inferyard.reporting.studio_profile import profile_view
from inferyard.reporting.studio_resources import memory_view
from inferyard.reporting.svg_extract import inspect_svg_content

KIND = "studio-report.v1"


def _threads(value):
    return value if type(value) is int and value >= 0 else None


def _positive_int(value):
    return value if type(value) is int and value >= 1 else None


def _svg_outputs(data):
    prompts = {case["case_id"]: case["prompt"] for case in data["bundle"]["cases"]}
    items = []
    for request in data["requests"]:
        if request["category"] != "svg":
            continue
        inspected = inspect_svg_content(request.get("content"))
        items.append(
            {
                "case_id": request["case_id"],
                "prompt": prompts.get(request["case_id"], request["case_id"]),
                "status": inspected["status"],
                "svg": inspected["svg"],
                "bytes": inspected["bytes"],
            }
        )
    return items


def _request_view(request, prompts, reference_answers):
    row = {
        "case_id": request["case_id"],
        "category_label": CATEGORIES.get(request["category"], request["category"]),
        "state": request["execution_state"],
        "quality": (request.get("score") or {}).get("quality_state"),
        "latency_ms": request_timing(request)["L03"]["value"],
    }
    prompt = prompts.get(request["case_id"])
    if isinstance(prompt, str) and prompt:
        row["prompt"] = prompt
    content = request.get("content")
    row["response"] = content if isinstance(content, str) and content else None
    reference_answer = reference_answers.get(request["case_id"])
    if isinstance(reference_answer, str) and reference_answer:
        row["reference_answer"] = reference_answer
    return row


def _run_view(data, source):
    config, summary = data["config"], data["summary"]
    prompts = {case["case_id"]: case["prompt"] for case in data["bundle"]["cases"]}
    reference_answers = {
        case["case_id"]: case.get("reference_answer")
        for case in data["bundle"]["cases"]
        if case.get("category") not in ("performance", "svg")
    }
    run = {
        "source": {"run_id": source["run_id"], "path": source["path"]},
        "model": config["model"]["display_name"],
        "threads": _threads(config["conditions"].get("threads")),
        "diagnostic": data["run"]["diagnostic"],
        "facets": {
            "bundle_label": f"{data['bundle']['bundle_id']} · {data['bundle']['version']}"
        },
        "profile": profile_view(data),
        "summary": {
            "completion_rate": {
                key: summary["completion_rate"][key]
                for key in ("numerator", "denominator", "excluded")
            },
            "stop_reason": summary["stop_reason"],
        },
        "dashboard": dashboard_view(data, memory_view(data.get("samples") or [])),
        "requests": [
            _request_view(request, prompts, reference_answers) for request in data["requests"]
        ],
    }
    if (context_size := _positive_int(config["conditions"].get("context_size"))) is not None:
        run["context_size"] = context_size
    svg_outputs = _svg_outputs(data)
    if svg_outputs:
        run["svg_outputs"] = svg_outputs
    return run


def build_studio_report(roots, *, loaded=None, source_metadata=None):
    """Project sources into one document; nothing is written or re-scored here."""
    roots = list(roots)
    if not roots or len(roots) > 100:
        raise EvidenceError("report_requires_1_to_100_trials")
    source_metadata = {} if source_metadata is None else dict(source_metadata)

    def read(root):
        metadata = source_metadata.setdefault(root.resolve(), {})
        return comparison_input(root, bind_unsealed=True, metadata=metadata)

    inputs = loaded if loaded is not None else (read(root) for root in roots)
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
    new_output(out, roots)
    atomic_bytes(out / "studio.json", json_bytes(document))
    return document


def read_studio_report(root):
    """Read the saved structure only; sources are not re-read and nothing is verified."""
    document = read_json(local_file(root, "studio.json"))
    validate_document("studio_report", document)
    return document
