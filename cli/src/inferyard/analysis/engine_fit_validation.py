"""Semantic checks for independent diagnostic engine-fit evidence across all platforms."""

from __future__ import annotations

import ipaddress
import math
import re
from collections import Counter
from collections.abc import Sequence
from typing import TYPE_CHECKING
from urllib.parse import urlsplit

from inferyard.contracts.json_digest import (
    WINDOWS_LIMITATIONS, WINDOWS_LISTENER_SOURCE, WINDOWS_SCOPE, WINDOWS_START_SOURCE,
    is_hex, require_version,
)
from inferyard.errors import EvidenceError
from inferyard.evidence.storage import require_core

if TYPE_CHECKING:
    from inferyard.contracts.json_digest import JSONRecord, JSONValue

STATUSES = ("completed", "failed", "cancelled", "invalid", "not_executed")
RUN_FIELDS = frozenset("schema_version definition run_id plan_id engine diagnostic performance_comparison_qualified completeness stop_reason binding service resources counts limitations".split())
RESPONSE_FIELDS = frozenset("text finish_reason elapsed_ms first_content_ms prompt_tokens completion_tokens usage_missing_reason".split())
RESOURCE_FIELDS = frozenset("phase memory_available_bytes process_tree_rss_bytes process_tree_cpu_seconds process_count scope missing_reasons".split())
TEMPERATURE_FIELDS = frozenset({"temperature_samples", "temperature_missing_reason"})
TEMP_SAMPLE_FIELDS = frozenset("collector server_pid process_start_ticks phase request_id metric_name source unit semantics raw_value value missing_reason read_started_ns read_finished_ns".split())
_IDLE_REQUIRED = {
    "vllm": ("vllm:num_requests_running", "vllm:num_requests_waiting"),
    "llama-cpp": ("llamacpp:requests_processing", "llamacpp:requests_deferred"),
    "mlx-lm": ("engine_fit:num_requests_running", "engine_fit:num_requests_waiting", "engine_fit:poisoned"),
}
_PLAN_DEFS = {"engine_fit_run.v1": "engine_fit_plan.v1", "engine_fit_run.v2": "engine_fit_plan.v1", "engine_fit_run.v3": "engine_fit_plan.v2", "engine_fit_run.v5": "engine_fit_plan.v4"}
_VERSION_SOURCES = {"vllm": "/version", "llama-cpp": "/props", "mlx-lm": "/version"}
_WIN_GPU_RE = re.compile(r"nvidia-smi:gpu:(?:0|[1-9][0-9]{0,4}):temperature\.gpu")


def require(condition, reason):
    if not condition:
        raise EvidenceError("engine_fit_" + reason)


def fields(value, names, reason):
    require(type(value) is dict and value.keys() == names, reason)


def text(value):
    return type(value) is str and bool(value.strip())


def number(value, *, integer=False):
    return type(value) in ((int,) if integer else (int, float)) and value >= 0 and (value <= 2**63 - 1 if type(value) is int else math.isfinite(value))


_RESOURCE_MEASURES = RESOURCE_FIELDS - {"phase", "scope", "missing_reasons"}
_RESOURCE_MAX_KEYS = RESOURCE_FIELDS | TEMPERATURE_FIELDS | {"idle", "disk_free_bytes"}


def _binding_expected_keys(
    value: JSONValue, engine: str, *, macos: bool, windows: bool
) -> set[str]:
    keys: set[str] = set(
        "pid start_ticks origin address port executable_sha256 argv_sha256 listener_inode model_binding".split()
    )
    if macos or windows:
        keys |= {"listener_identity", "listener_source", "cwd_sha256"}
    if windows:
        keys.add("process_start_source")
    if engine == "mlx-lm" and isinstance(value, dict) and "entrypoint_sha256" in value:
        keys.add("entrypoint_sha256")
    return keys


def _validate_binding_listener(value: JSONRecord, *, macos: bool, windows: bool) -> None:
    if macos or windows:
        require(is_hex(value["cwd_sha256"]), "cwd_hash")
        require(value["listener_inode"] is None, "listener_inode")
        expected_src = WINDOWS_LISTENER_SOURCE if windows else "lsof:TCP:LISTEN:pid"
        require(value["listener_source"] == expected_src, "listener_source")
        prefix = "windows" if windows else "macos"
        expected_id = f"{prefix}:tcp:{value['address']}:{value['port']}:pid:{value['pid']}"
        require(value["listener_identity"] == expected_id, "listener_identity")
    else:
        require(text(value["listener_inode"]) and value["listener_inode"].isdigit(), "listener_inode")
    if windows:
        require(value["process_start_source"] == WINDOWS_START_SOURCE, "process_start_source")


def _validate_binding_origin(value: JSONRecord) -> None:
    require(text(value["origin"]) and text(value["address"]), "binding_origin")
    raw_addr, raw_origin = str(value["address"]), str(value["origin"])
    try:
        addr, origin = ipaddress.ip_address(raw_addr), urlsplit(raw_origin)
    except ValueError:
        require(False, "binding_origin")
        return
    has_extra = any((origin.username, origin.password, origin.path, origin.query, origin.fragment))
    valid = (
        addr.is_loopback
        and origin.scheme in ("http", "https")
        and origin.hostname == raw_addr
        and origin.port == value["port"]
        and not has_extra
    )
    require(valid, "binding_origin")


def _validate_model_binding(
    model: JSONRecord, plan: JSONRecord, engine: str, *, windows: bool
) -> None:
    fields(model, {"engine", "path", "device", "inode", "source"}, "model_binding")
    require(model["engine"] == engine and model["path"] == plan["model"]["path"], "model_binding")
    expected_src = (
        "verified_startup_file_identity" if engine == "llama-cpp" else "verified_startup_directory_identity"
    )
    require(model["source"] == expected_src, "model_binding_source")
    if windows:
        dev_ok = type(model["device"]) is int and 0 <= model["device"] <= 2**64 - 1
        ino_ok = type(model["inode"]) is int and 0 <= model["inode"] <= 2**128 - 1
        require(dev_ok and ino_ok, "model_binding_identity")
    else:
        require(
            number(model["device"], integer=True) and number(model["inode"], integer=True),
            "model_binding_identity",
        )


def _validate_binding(
    value: JSONRecord, plan: JSONRecord, engine: str, *, macos: bool, windows: bool = False
) -> None:
    fields(value, _binding_expected_keys(value, engine, macos=macos, windows=windows), "binding")
    for key in ("pid", "start_ticks", "port"):
        require(number(value[key], integer=True) and value[key] > 0, "binding_" + key)
    require(value["port"] <= 65535, "binding_port")
    require(is_hex(value["executable_sha256"]) and is_hex(value["argv_sha256"]), "binding_hash")
    _validate_binding_listener(value, macos=macos, windows=windows)
    _validate_binding_origin(value)
    _validate_model_binding(value["model_binding"], plan, engine, windows=windows)
    if engine == "mlx-lm" and "entrypoint_sha256" in value:
        require(is_hex(value["entrypoint_sha256"]), "entrypoint_hash")


def _response(value):
    fields(value, RESPONSE_FIELDS, "response_fields")
    require(type(value["text"]) is str, "response_text")
    require(value["finish_reason"] in ("stop", "length"), "response_finish")
    require(number(value["elapsed_ms"]), "response_elapsed")
    first = value["first_content_ms"]
    require(first is None or (number(first) and first <= value["elapsed_ms"]), "response_first_content")
    require(bool(value["text"]) == (first is not None), "response_content_timing")
    tokens = (value["prompt_tokens"], value["completion_tokens"])
    require(all(t is None or number(t, integer=True) for t in tokens), "response_usage")
    require(text(value["usage_missing_reason"]) if any(t is None for t in tokens) else value["usage_missing_reason"] is None, "response_usage_reason")


def _temperatures(value, *, macos, windows=False):
    samples = value["temperature_samples"]
    require(type(samples) is list and (not windows or bool(samples)), "temperature_samples")
    expected_collector, expected_semantics = (
        ("windows-nvidia-temperature.v1", "gpu_temperature_reported") if windows
        else ("macos-smc.v1", "smc_key_reported") if macos
        else ("linux-sensors.v2", "thermal_zone_reported")
    )
    observed, seen = False, set()
    for sample in samples:
        fields(sample, TEMP_SAMPLE_FIELDS, "temperature_sample")
        source = sample["source"]
        require(sample["metric_name"] == "temperature" and sample["unit"] == "celsius", "temperature_unit")
        source_ok = (type(source) is str and (source == "nvidia-smi:unavailable" or _WIN_GPU_RE.fullmatch(source) is not None)) if windows else (text(source) and (not macos or source.startswith("AppleSMC:")))
        require(sample["collector"] == expected_collector and sample["semantics"] == expected_semantics and source_ok, "temperature_source")
        if windows:
            require(source not in seen, "temperature_duplicate_source")
            seen.add(source)
        require(sample["server_pid"] is None and sample["process_start_ticks"] is None and sample["request_id"] is None and sample["phase"] == "engine_fit", "temperature_attribution")
        require(number(sample["read_started_ns"], integer=True) and number(sample["read_finished_ns"], integer=True) and sample["read_finished_ns"] >= sample["read_started_ns"], "temperature_clock")
        raw, measure = sample["raw_value"], sample["value"]
        if measure is None:
            require(raw is None and text(sample["missing_reason"]), "temperature_missing")
        else:
            if windows:
                require(source != "nvidia-smi:unavailable" and type(raw) in (int, float) and type(measure) in (int, float) and number(abs(measure)) and -273.15 <= measure <= 200 and raw == measure, "temperature_value")
            else:
                require(type(measure) in (int, float) and number(abs(measure)), "temperature_value")
                if macos:
                    require(type(raw) in (int, float) and -273.15 <= raw <= 200 and measure == raw, "temperature_conversion")
                else:
                    require(type(raw) is int and -273150 <= raw <= 2**63 - 1 and measure == raw * 0.001, "temperature_conversion")
            require(sample["missing_reason"] is None, "temperature_reason")
            observed = True
    if windows and "nvidia-smi:unavailable" in seen:
        require(len(samples) == 1, "temperature_source")
    reason = value["temperature_missing_reason"]
    require(reason is None if observed else text(reason), "temperature_missing_reason")


def _idle(value: JSONRecord, engine: str) -> None:
    fields(value, {"idle", "source", "values"}, "idle_fields")
    require(type(value["idle"]) is bool and value["source"] == "/metrics", "idle_source")
    required = _IDLE_REQUIRED[engine]
    allowed = (*required, "vllm:num_requests_swapped") if engine == "vllm" else required
    require(type(value["values"]) is list, "idle_values")
    identities, labels_by_metric, numbers = set(), {}, []
    for row in value["values"]:
        fields(row, {"metric", "labels", "value"}, "idle_metric_fields")
        metric = row["metric"]
        require(type(metric) is str and metric in allowed, "idle_metric")
        require(type(row["labels"]) is dict and all(text(k) and type(v) is str for k, v in row["labels"].items()), "idle_labels")
        labels = tuple(sorted(row["labels"].items()))
        require((metric, labels) not in identities, "idle_duplicate_series")
        identities.add((metric, labels))
        labels_by_metric.setdefault(metric, set()).add(labels)
        observed = row["value"]
        require(number(observed) and observed == int(observed), "idle_metric_value")
        numbers.append(observed)
    require(all(labels_by_metric.get(m) for m in required), "idle_missing_metrics")
    require(all(labels_by_metric[required[0]] == labels_by_metric[k] for k in required[1:]), "idle_series_mismatch")
    require(value["idle"] == all(n == 0 for n in numbers), "idle_value_mismatch")


def _validate_resource_measures(value: JSONRecord) -> None:
    reasons = value["missing_reasons"]
    require(type(reasons) is dict, "resource_reasons")
    require(set(reasons) <= _RESOURCE_MEASURES, "resource_reason_fields")
    for key in _RESOURCE_MEASURES:
        observed = value[key]
        require(
            observed is None or number(observed, integer=key != "process_tree_cpu_seconds"),
            "resource_value",
        )
        if observed is None:
            require(text(reasons.get(key)), "resource_missing_reason")
        else:
            require(reasons.get(key) is None, "resource_unexpected_reason")


def _validate_windows_resource(value: JSONRecord, scope: JSONRecord) -> None:
    require(scope == WINDOWS_SCOPE, "windows_resource_scope")
    require(TEMPERATURE_FIELDS <= value.keys(), "temperature_fields")
    pt_missing = [
        value[k] is None for k in ("process_tree_rss_bytes", "process_tree_cpu_seconds", "process_count")
    ]
    require(all(pt_missing) or not any(pt_missing), "windows_partial_process_tree")
    if not any(pt_missing):
        require(value["process_count"] >= 1, "windows_process_count")


def _validate_resource_entry(
    value: JSONRecord, phases: set[str], engine: str, *, macos: bool, windows: bool
) -> None:
    require(
        type(value) is dict and RESOURCE_FIELDS <= value.keys() <= _RESOURCE_MAX_KEYS,
        "resource_fields",
    )
    require(type(value["phase"]) is str and value["phase"] in phases, "resource_phase")
    scope = value["scope"]
    scope_ok = (
        type(scope) is dict
        and bool(scope)
        and all(text(k) and (text(v) or number(v, integer=True)) for k, v in scope.items())
    )
    require(scope_ok, "resource_scope")
    _validate_resource_measures(value)
    if windows:
        _validate_windows_resource(value, scope)
    if TEMPERATURE_FIELDS & value.keys():
        require(TEMPERATURE_FIELDS <= value.keys(), "temperature_fields")
        _temperatures(value, macos=macos, windows=windows)
    if "idle" in value:
        _idle(value["idle"], engine)
    if "disk_free_bytes" in value:
        require(number(value["disk_free_bytes"], integer=True), "disk_free_bytes")


def _resources(
    values: Sequence[JSONRecord],
    request_ids: Sequence[str],
    engine: str,
    *,
    macos: bool,
    windows: bool = False,
) -> None:
    require(type(values) is list, "resources_type")
    phases = {"before_run"} | {f"{p}:{r}" for p in ("before", "after", "stop") for r in request_ids}
    for value in values:
        _validate_resource_entry(value, phases, engine, macos=macos, windows=windows)


def _validate_run_platform(plan: JSONRecord, run: JSONRecord) -> tuple[bool, bool, bool]:
    require_version(run, "definition", (*_PLAN_DEFS, "engine_fit_run.v6"), "engine-fit run")
    modern = run["definition"] in ("engine_fit_run.v3", "engine_fit_run.v5", "engine_fit_run.v6")
    fields(run, RUN_FIELDS | ({"platform"} if modern else set()), "run_fields")
    windows = run["definition"] == "engine_fit_run.v6"
    if windows:
        require(plan["definition"] in ("engine_fit_plan.v2", "engine_fit_plan.v4"), "run_plan_definition")
        win_ok = (
            run["platform"] == "Windows"
            and run["engine"] == "llama-cpp"
            and plan["model"].get("kind") == "gguf"
        )
        require(win_ok, "windows_engine_platform")
    else:
        require(plan["definition"] == _PLAN_DEFS[run["definition"]], "run_plan_definition")
    if modern:
        allowed_plat = ("Windows",) if windows else ("Darwin", "Linux")
        require(
            run["platform"] in allowed_plat and run["platform"] == plan["host"].get("platform"),
            "run_platform",
        )
    macos = run["definition"] == "engine_fit_run.v2" or (modern and run["platform"] == "Darwin")
    if macos:
        require(plan["host"].get("platform") == "Darwin", "run_platform")
    return modern, macos, windows


def _validate_run_metadata(
    plan: JSONRecord, run: JSONRecord, *, macos: bool, windows: bool
) -> dict[str, str]:
    checks = (
        (run["diagnostic"] is True, "diagnostic_required"),
        (run["performance_comparison_qualified"] is False, "performance_not_qualified"),
        (text(run["run_id"]), "run_id"),
        (run["plan_id"] == plan["plan_id"], "plan_mismatch"),
        (run["engine"] in plan["engines"], "engine_mismatch"),
        (run["engine"] != "ollama", "engine_execution_unavailable"),
        (run["engine"] != "mlx-lm" or macos, "engine_platform"),
        (run["completeness"] in ("complete", "incomplete"), "completeness"),
        (run["stop_reason"] is None or text(run["stop_reason"]), "stop_reason"),
        (type(run["limitations"]) is list and all(text(i) for i in run["limitations"]), "limitations"),
    )
    for cond, reason in checks:
        require(cond, reason)
    if windows:
        win_lim_ok = (
            set(WINDOWS_LIMITATIONS) <= set(run["limitations"])
            and "model_binding_is_startup_directory_not_observed_gpu_residency" not in run["limitations"]
        )
        require(win_lim_ok, "windows_limitations")
    mem_reasons = ("memory_safety_threshold_reached", "system_memory_unavailable")
    disabled = plan["parameters"].get("memory_stop_override_reason") is not None
    require(("memory_stop_explicitly_disabled" in run["limitations"]) == disabled, "memory_override")
    if disabled:
        require(run["stop_reason"] not in mem_reasons, "memory_override")
        return dict.fromkeys(mem_reasons, "memory")
    return {}


def _validate_run_service(run: JSONRecord, *, modern: bool) -> None:
    svc = run["service"]
    svc_keys = {
        "engine", "version", "served_model", "version_source", "measurement_source_sha256", "idle_before",
    } | ({"version_missing_reason"} if modern else set())
    fields(svc, svc_keys, "service")
    require(svc["engine"] == run["engine"], "service_engine")
    skip_text = ("idle_before", "version", "version_missing_reason")
    require(all(text(v) for k, v in svc.items() if k not in skip_text), "service_identity")
    require(text(svc["version"]), "service_version")
    require(svc.get("version_missing_reason") is None, "service_version_reason")
    require(is_hex(svc["measurement_source_sha256"]), "measurement_source")
    require(svc["version_source"] == _VERSION_SOURCES[run["engine"]], "version_source")
    _idle(svc["idle_before"], run["engine"])
    require(svc["idle_before"]["idle"] is True, "service_not_initially_idle")


def _validate_run_rows_and_counts(
    run: JSONRecord,
    rows: Sequence[JSONRecord],
    expected: Sequence[JSONRecord],
    disabled_reasons: dict[str, str],
) -> None:
    for row, frozen in zip(rows, expected, strict=True):
        fields(row, {"request_id", "case_id", "status", "reason", "response"}, "row_fields")
        require(row["request_id"] == frozen["request_id"], "request_order")
        require(row["case_id"] == frozen["case_id"], "case_order")
        require(type(row["status"]) is str and row["status"] in STATUSES, "request_status")
        if row["status"] == "completed":
            require(row["reason"] is None, "completed_reason")
            _response(row["response"])
        else:
            require(text(row["reason"]), "request_missing_reason")
            require(row["response"] is None, "noncompleted_response")
        require(row["reason"] not in disabled_reasons, disabled_reasons.get(row["reason"], "") + "_override")
    counts, actual = run["counts"], Counter(row["status"] for row in rows)
    fields(counts, {*STATUSES, "planned"}, "counts_fields")
    require(all(number(v, integer=True) for v in counts.values()), "counts_type")
    require(counts["planned"] == len(rows), "counts_planned")
    require(all(counts[s] == actual[s] for s in STATUSES), "counts_mismatch")
    if run["completeness"] == "complete":
        require(counts["completed"] == len(rows), "false_complete")
        require(run["stop_reason"] is None, "complete_stop_reason")
    else:
        require(text(run["stop_reason"]), "incomplete_stop_reason")


def validate_run(plan: JSONRecord, run: JSONRecord, rows: Sequence[JSONRecord]) -> None:
    """Reject plausible-looking summaries that disagree with their frozen rows."""
    from inferyard.config.engine_fit import request_rows

    require(type(run) is dict, "run_fields")
    require_core(run, "engine-fit run")
    modern, macos, windows = _validate_run_platform(plan, run)
    disabled_reasons = _validate_run_metadata(plan, run, macos=macos, windows=windows)
    _validate_binding(run["binding"], plan, run["engine"], macos=macos, windows=windows)
    _validate_run_service(run, modern=modern)
    require(type(rows) is list and len(rows) == plan["request_count"], "request_count")
    expected = request_rows(plan)
    _resources(run["resources"], [r["request_id"] for r in expected], run["engine"], macos=macos, windows=windows)
    _validate_run_rows_and_counts(run, rows, expected, disabled_reasons)
