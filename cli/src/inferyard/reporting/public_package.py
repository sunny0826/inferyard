"""Local, allowlisted public candidate summary and metric projection/validation."""

import re
from collections.abc import Callable, Set

from inferyard._io import sha256_bytes
from inferyard.analysis.comparison_input import comparison_input
from inferyard.config.public_recipe import reproduction_recipe
from inferyard.contracts.json_digest import digest as json_digest, is_finite, is_hex, is_nonneg_int, require_version
from inferyard.contracts.validation import json_bytes
from inferyard.errors import EvidenceError
from inferyard.evidence.storage import local_file, read_json, sha256_file
from inferyard.registry import catalogue
from inferyard.reporting.export import require_only_files, write_files

from collections.abc import Mapping, Sequence

type JsonScalar = str | int | float | bool | None
type JsonNode = JsonScalar | Sequence[JsonNode] | Mapping[str, JsonNode]
type JsonObject = dict[str, JsonNode]
type Number = Callable[[int | float | None], int | float | None]

POLICY = "public-summary.v5"
REMOVED = [
    "local_paths", "endpoint_and_credentials", "process_and_host_identifiers",
    "raw_prompts_answers_and_events", "free_text_labels_and_notes",
    "per_request_metrics_and_sensor_sources", "source_file_references",
]
LIMITS = [
    "candidate_summary_only_not_full_evidence_package",
    "integrity_hashes_are_not_source_authentication",
    "raw_evidence_required_for_independent_score_recomputation",
    "no_performance_comparison_or_automatic_recommendation",
]
README = """# Public candidate summary

This package is generated locally. No upload or publication is performed.
Verify with: inferyard verify --path PACKAGE_DIRECTORY

Match engine, template, bundle and scorer hashes in candidate.json before
reproduction. Obtain those artifacts separately; the package contains no model,
prompts, answers, credentials, endpoint, local paths or raw execution evidence.
Use the numeric recipe with your own local paths, endpoint and bound service PID.
Freeze a new plan, preflight the service and run the same approved bundle. Preserve
failed requests in denominators. This summary does not replace the frozen plan or
the original raw evidence and cannot independently reproduce the original scores.

redactions.json enumerates omitted sections. manifest.json hashes every payload.
Hashes detect changes, not publisher identity or truth of model measurements.
"""
_INSTRUCTIONS = (
    README
    + "\n## Reproduction conditions\n\n"
    "The reproduction section includes cache/reasoning mode, power policy, "
    "execution and telemetry settings, workload timing, order and budgets, "
    "and the frozen goodput thresholds when the experiment declared them. "
    "Absence means no thresholds were preregistered, not a default. "
    "case_order uses zero-based indices into the hash-matched bundle; verify "
    "each case_sha256 using canonical JSON before running.\n\n"
    "locally_required_sha256 lists redacted values that must be supplied from "
    "local artifacts. Null policy labels mean undisclosed/unknown, not default. "
    "A missing safety section means no periodic safety policy was frozen. "
    "Do not treat this as a ready-to-run configuration or infer equivalence "
    "when any required local value is unavailable.\n"
    "\n## Local binding check\n\n"
    "Run: inferyard verify --path PACKAGE_DIRECTORY --config LOCAL_CONFIG\n\n"
    "Model/template paths and loopback host/port can change. The portable startup "
    "fingerprint retains all other arguments and their order; duplicate local "
    "bindings are rejected. Artifact hashes remain bound separately. This checks "
    "declared configuration only, not artifact bytes or a running service. "
    "A match still requires a new frozen plan and runtime preflight.\n"
    "\n## Freeze the reproduced workload\n\n"
    "Run: inferyard public plan --run PACKAGE_DIRECTORY --config LOCAL_CONFIG "
    "--out NEW_PRIVATE_DIRECTORY\n\n"
    "This creates a private input snapshot and frozen/plan.json, with all repeats "
    "and exact per-repeat case orders for the selected workload. Other workloads "
    "from the original experiment are not included. No generation is performed. "
    "Local model files, service preparation and live preflight are still required; "
    "run the frozen plan only after those checks. The private output contains "
    "local configuration and task text; it is not a public package.\n"
    "\n## Public metric observations\n\n"
    "metrics preserves every source observation and numeric value, null, denominator, "
    "sample count and exclusion. Text descriptors contain value, sha256 and redacted; "
    "unknown labels and sensor paths are hashed, never silently combined. A redacted "
    "missing reason is distinct from no missing reason. Request/workload identities "
    "are hashed; absolute clocks and raw evidence references are omitted. Hashes "
    "are linkable and do not guarantee anonymity. Source eligibility does not authorize "
    "public performance comparisons. Source-backed verification requires "
    "original evidence.\n"
).encode()
_OMITTED = [
    *(item for item in REMOVED if item != "per_request_metrics_and_sensor_sources"),
    "unreviewed_metric_labels_and_sensor_source_text",
    "absolute_sample_clocks_and_raw_request_identifiers",
]
_MISSING_REASONS = frozenset("quality_unscorable latency_missing failed arrival_capture_missing not_streaming insufficient_blocks".split())
_MISSING_LIMIT = re.compile(r"missing:([a-z_]+):([0-9]+)\Z")
_VOCABULARY = frozenset(
    "instruction extraction qa math classification structured performance "
    "observed derived missing not_applicable experiment request engine process system "
    "completion_rate timeout_rate failure_type_rate output_budget_exhaustion_rate "
    "pass_rate whole_case_pass_rate macro_f1 request_value failed_first_event "
    "min p50 p95 max within_request_min within_request_p50 within_request_p95 "
    "within_request_max observed_max observed_min none_observed total_timeout "
    "ratio count seconds ms ns bytes tokens tokens/s percent celsius Hz "
    "phase2.v1 phase2.v2 zero_denominator no_samples insufficient_samples "
    "no_valid_completed_samples request_not_completed sensor_evidence_unavailable "
    "request_not_validly_executed source_changed no_sensor_samples_in_window "
    "performance_task_without_quality_score client_monotonic_events "
    "decoded_delta_arrivals performance_comparison_gate_pending "
    "incomplete_trial_subset_only no_throttling_inference "
    "sampled_extremum_not_instantaneous_peak "
    "coverage_is_sample_span_not_continuous_observation nearest_rank.phase2.v1 "
    "exploratory_p95 not_token_itl repeated_probes_not_independent_cases "
    "requests_per_second goodput_per_second output_tokens_per_second token_itl "
    "service_queue_delay pooled_min pooled_p50 pooled_p95 pooled_max "
    "no_formal_requests terminal_window_unavailable no_completed_requests "
    "output_token_counts_incomplete goodput_indeterminable quality_not_applicable "
    "thresholds_not_preregistered arrival_capture_missing not_streaming "
    "insufficient_blocks latency_missing quality_unscorable "
    "no_token_level_event_source no_server_side_queue_events "
    "throughput_comparison_gate_pending serial_trial_no_concurrency "
    "sample_unit_is_block_interval_not_request arrival_timestamps_batched "
    "endpoint.usage/completion_tokens_over_batch_window".split()
)
_NUMERIC = ("value", "sample_count", "numerator", "denominator", "excluded", "coverage_ratio")
_TEXT = ("metric_id", "definition_version", "statistic", "unit", "layer", "source", "status", "missing_reason")
_ROW_KEYS = set(_NUMERIC) | set(_TEXT) | {
    "observation_index", "request_identity_sha256", "group", "limitations",
    "source_comparison_eligible", "public_comparison_authorized", "sampled_span_ns",
}


def _is_reviewed(value: str, vocabulary: Set[str]) -> bool:
    if value in vocabulary:
        return True
    match = _MISSING_LIMIT.fullmatch(value)
    return bool(match and match[1] in _MISSING_REASONS)


def _vocabulary() -> Set[str]:
    return _VOCABULARY | {m[k] for m in catalogue("metrics")["items"] for k in ("metric_id", "unit", "layer", "source")}


def _public_label(value: str | None, vocabulary: Set[str]) -> dict[str, str | bool | None] | None:
    if value is None:
        return None
    reviewed = _is_reviewed(value, vocabulary)
    return {"value": value if reviewed else None, "sha256": json_digest(value), "redacted": not reviewed}


def project_metrics(rows: list[JsonObject], number_fn: Number) -> JsonObject:
    vocab = _vocabulary()
    result = [
        {
            "observation_index": i,
            **{k: number_fn(row[k]) for k in _NUMERIC},
            **{k: _public_label(row[k], vocab) for k in _TEXT},
            "request_identity_sha256": json_digest(row["request_id"]) if row["request_id"] is not None else None,
            "group": {
                "workload_identity_sha256": json_digest(row["group"]["workload_id"]) if row["group"]["workload_id"] is not None else None,
                "category": _public_label(row["group"]["category"], vocab),
                "error_category": _public_label(row["group"]["error_category"], vocab),
            },
            "limitations": [_public_label(v, vocab) for v in row["limitations"]],
            "source_comparison_eligible": row["comparison_eligible"],
            "public_comparison_authorized": False,
            "sampled_span_ns": number_fn(row["sampled_end_ns"] - row["sampled_start_ns"])
            if row["sampled_start_ns"] is not None and row["sampled_end_ns"] is not None else None,
        }
        for i, row in enumerate(rows)
    ]
    return {
        "projection_version": "public-metrics.v1", "observation_count": len(result), "observations": result,
        "limitations": [
            "labels_outside_reviewed_vocabulary_are_redacted_with_hash",
            "hashes_are_linkable_not_anonymity_guarantees",
            "absolute_clock_values_and_raw_evidence_references_omitted",
            "source_eligibility_is_not_public_pair_comparison_authorization",
        ],
    }


def _require_metric(condition: bool) -> None:
    if not condition:
        raise EvidenceError("public_metrics_inconsistent")


def _validate_label(value: JsonNode, vocab: Set[str]) -> None:
    if value is None:
        return
    _require_metric(isinstance(value, dict) and set(value) == {"value", "sha256", "redacted"})
    _require_metric(is_hex(value["sha256"]) and type(value["redacted"]) is bool)
    if value["redacted"]:
        _require_metric(value["value"] is None)
    else:
        _require_metric(isinstance(value["value"], str) and _is_reviewed(value["value"], vocab) and value["sha256"] == json_digest(value["value"]))


def validate_metrics(metrics: JsonObject) -> None:
    vocab = _vocabulary()
    _require_metric(isinstance(metrics, dict) and metrics.get("projection_version") == "public-metrics.v1")
    rows = metrics.get("observations")
    _require_metric(isinstance(rows, list) and type(metrics.get("observation_count")) is int and metrics["observation_count"] == len(rows))
    for i, row in enumerate(rows):
        _require_metric(isinstance(row, dict) and set(row) == _ROW_KEYS and type(row["observation_index"]) is int and row["observation_index"] == i)
        _require_metric(all(row[k] is None or is_finite(row[k]) for k in (*_NUMERIC, "sampled_span_ns")))
        _require_metric(all(is_nonneg_int(row[k]) for k in ("sample_count", "excluded")))
        _require_metric(all(row[k] is None or is_nonneg_int(row[k]) for k in ("numerator", "denominator", "sampled_span_ns")))
        _require_metric(row["coverage_ratio"] is None or 0 <= row["coverage_ratio"] <= 1)
        for k in _TEXT:
            _validate_label(row[k], vocab)
            if k != "missing_reason":
                _require_metric(row[k] is not None)
        status = row["status"]["value"]
        _require_metric(status in ("observed", "derived", "missing", "not_applicable"))
        missing = status in ("missing", "not_applicable")
        _require_metric(missing == (row["value"] is None) and missing == (row["missing_reason"] is not None))
        _require_metric(type(row["source_comparison_eligible"]) is bool and row["public_comparison_authorized"] is False)
        _require_metric(not missing or not row["source_comparison_eligible"])
        _require_metric(row["request_identity_sha256"] is None or is_hex(row["request_identity_sha256"]))
        group = row["group"]
        _require_metric(isinstance(group, dict) and set(group) == {"workload_identity_sha256", "category", "error_category"})
        _require_metric(group["workload_identity_sha256"] is None or is_hex(group["workload_identity_sha256"]))
        _validate_label(group["category"], vocab)
        _validate_label(group["error_category"], vocab)
        _require_metric(isinstance(row["limitations"], list))
        for lim in row["limitations"]:
            _require_metric(lim is not None)
            _validate_label(lim, vocab)


def number(value):
    if value is not None and not is_finite(value):
        raise EvidenceError("invalid_public_numeric_field")
    return value


def digest(value):
    if not is_hex(value):
        raise EvidenceError("invalid_public_identity_hash")
    return value


def projection(data, source, *, policy=POLICY):
    require_version({"policy": policy}, "policy", (POLICY,), "public-summary")
    config, summary = data["config"], data["summary"]
    if config.get("definition") == "local-engine-config.v1":
        raise EvidenceError("local_engine_public_export_not_supported")
    counts = {k: number(summary["counts"].get(k)) for k in ("planned", "completed", "failed", "invalid", "cancelled", "not_executed")}
    q01 = summary.get("quality", {}).get("Q01", {})
    quality = {
        cat: {k: number(q01[cat]["rate"].get(k)) for k in ("numerator", "denominator", "excluded", "value")}
        for cat in ("instruction", "extraction", "qa", "math", "classification", "structured") if q01.get(cat) is not None
    }
    candidate = {
        "format_version": int(policy.rsplit("v", 1)[1]), "policy": policy,
        "source_manifest_sha256": digest(source["manifest_sha256"]),
        "identities": {
            "engine_sha256": digest(config["engine"]["binary_sha256"]),
            "template_sha256": digest(config["model"]["template_sha256"]),
            "bundle_sha256": digest(data["selection"]["bundle_sha256"]),
            "scorer_sha256": digest(data["selection"]["scorer_sha256"]),
        },
        "recipe": {
            "generation": {k: number(config["generation"][k]) for k in ("seed", "temperature", "top_k", "top_p", "min_p", "max_tokens", "presence_penalty", "repeat_penalty")},
            "conditions": {k: number(config["conditions"][k]) for k in ("threads", "threads_batch", "context_size", "slots")},
        },
        "scope_complete": summary.get("scope_complete") is True, "counts": counts, "quality_Q01": quality,
        "limitations": LIMITS, "reproduction": reproduction_recipe(data, number),
        "metrics": project_metrics(summary["metric_observations"], number),
    }
    candidate["candidate_id"] = "candidate-" + json_digest(candidate)[:32]
    return candidate


def payloads(candidate):
    return {
        "candidate.json": json_bytes(candidate),
        "redactions.json": json_bytes({"policy": candidate["policy"], "omitted_sections": _OMITTED}),
        "REPRODUCE.md": _INSTRUCTIONS,
    }


def write_public(root, out):
    data, source = comparison_input(root)
    candidate = projection(data, source)
    files = payloads(candidate)
    manifest = {"policy": POLICY, "candidate_id": candidate["candidate_id"], "files": {n: sha256_bytes(c) for n, c in files.items()}}
    write_files(out, [root], {**files, "manifest.json": json_bytes(manifest)})
    return manifest


def verify_public(out, source_root=None):
    saved = read_json(local_file(out, "manifest.json"))
    expected_names = {"candidate.json", "redactions.json", "REPRODUCE.md"}
    if type(saved) is not dict or type(saved.get("files")) is not dict or set(saved["files"]) != expected_names:
        raise EvidenceError("public_inventory_mismatch")
    require_only_files(out, expected_names | {"manifest.json"}, "public_unlisted_files")
    if any(sha256_file(local_file(out, name)) != h for name, h in saved["files"].items()):
        raise EvidenceError("public_hash_mismatch")
    candidate = read_json(local_file(out, "candidate.json"))
    if (
        type(candidate) is not dict or type(saved.get("policy")) is not str
        or not re.fullmatch(r"public-summary\.v[0-9]+", saved["policy"])
        or candidate.get("policy") != saved["policy"]
        or type(candidate.get("format_version")) is not int
        or candidate["format_version"] != int(saved["policy"].rsplit("v", 1)[1])
    ):
        raise EvidenceError("public_policy_mismatch")
    identity = candidate.get("candidate_id")
    body = {k: v for k, v in candidate.items() if k != "candidate_id"}
    if type(identity) is not str or type(saved.get("candidate_id")) is not str or identity != "candidate-" + json_digest(body)[:32] or identity != saved["candidate_id"]:
        raise EvidenceError("public_candidate_identity_mismatch")
    require_version(saved, "policy", (POLICY,), "public-summary")
    require_version(candidate, "format_version", (5,), "public-summary")
    if any(local_file(out, name).read_bytes() != content for name, content in payloads(candidate).items() if name != "candidate.json"):
        raise EvidenceError("public_policy_payload_mismatch")
    validate_metrics(candidate.get("metrics"))
    result = {"integrity_verified": True, "policy_consistency_verified": True, "candidate_id": identity, "source_authenticated": False}
    if source_root is not None:
        data, source = comparison_input(source_root)
        expected = payloads(projection(data, source, policy=saved["policy"]))
        if any(local_file(out, name).read_bytes() != content for name, content in expected.items()):
            raise EvidenceError("public_source_projection_mismatch")
        result["source_projection_verified"] = True
    return result
