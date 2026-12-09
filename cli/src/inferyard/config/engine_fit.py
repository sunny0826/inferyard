"""Frozen diagnostic plans; independent of the formal single-file model contract."""

from __future__ import annotations

import math
import re
from collections.abc import Sequence
from pathlib import PurePosixPath, PureWindowsPath
from typing import TYPE_CHECKING

from inferyard.contracts.engine_profiles import DIAGNOSTIC_ENGINES, LEGACY_DIAGNOSTIC_ENGINES
from inferyard.contracts.json_digest import digest
from inferyard.contracts.validation import json_bytes
from inferyard.errors import ContractError, UnsupportedFormat
from inferyard.evidence.storage import atomic_bytes, read_json

if TYPE_CHECKING:
    from inferyard.application.types import CommandRequest
    from inferyard.contracts.json_digest import JSONRecord, JSONValue

LEGACY_ENGINES = LEGACY_DIAGNOSTIC_ENGINES
ENGINES = DIAGNOSTIC_ENGINES
DEFAULT_CASES: list[JSONRecord] = [
    {"id": "arithmetic", "prompt": "What is 17 + 25? Reply with only the integer."},
    {"id": "json", "prompt": 'Return only valid JSON with key "status" and value "ok".'},
    {"id": "chinese", "prompt": "请用一句中文解释什么是本地推理。"},
]


def _require(condition, field="plan"):
    if not condition:
        raise ContractError("engine_fit." + field, "invalid diagnostic input")


def _keys(value, keys, field):
    _require(isinstance(value, dict) and set(value) == set(keys.split()), field)


def _integer(value, low, high):
    return type(value) is int and low <= value <= high


def _sha(value):
    return isinstance(value, str) and re.fullmatch(r"[0-9a-f]{64}", value) is not None


def _override_reason(value, field="memory_stop_override_reason"):
    _require(isinstance(value, str) and bool(value.strip()), field)
    try:
        _require(len(value.encode("utf-8")) <= 1024, field)
    except UnicodeEncodeError as exc:
        raise ContractError("engine_fit." + field, "invalid diagnostic input") from exc


def validate_cases(cases):
    _require(isinstance(cases, list) and 1 <= len(cases) <= 1000, "cases")
    identifiers = []
    for case in cases:
        _keys(case, "id prompt", "case")
        _require(isinstance(case["id"], str) and re.fullmatch(r"[A-Za-z0-9][A-Za-z0-9_.-]{0,63}", case["id"]), "case.id")
        _require(isinstance(case["prompt"], str) and 0 < len(case["prompt"].encode("utf-8")) <= 65536, "case.prompt")
        identifiers.append(case["id"])
    _require(len(set(identifiers)) == len(identifiers), "case.id")


def _validate_plan_model(
    model: JSONRecord, engines: Sequence[str], *, modern: bool
) -> None:
    from inferyard.contracts.json_digest import require_version
    from inferyard.platforms.model_assets import DEFINITION as MODEL_ASSETS_DEFINITION

    model_keys = "path files kind" if modern else "path files"
    if modern and model.get("kind") == "directory" and "definition" not in model:
        raise UnsupportedFormat("model-assets", "unversioned", (MODEL_ASSETS_DEFINITION,))
    if "definition" in model:
        _require(modern and model.get("kind") == "directory", "model.definition")
        require_version(model, "definition", (MODEL_ASSETS_DEFINITION,), "model-assets")
        model_keys += " definition"
    _keys(model, model_keys, "model")
    if modern:
        _require(model["kind"] in ("directory", "gguf"), "model.kind")
        allowed = ("llama-cpp", "ollama") if model["kind"] == "gguf" else (*LEGACY_ENGINES, "mlx-lm", "omlx")
        _require(all(engine in allowed for engine in engines), "engine_asset_kind")
    path_ok = isinstance(model["path"], str) and (
        PurePosixPath(model["path"]).is_absolute() or PureWindowsPath(model["path"]).is_absolute()
    )
    _require(path_ok, "model.path")


def _is_valid_relative_model_file(name: JSONValue) -> bool:
    return (
        isinstance(name, str)
        and bool(name)
        and "\\" not in name
        and not PurePosixPath(name).is_absolute()
        and all(p not in ("", ".", "..") for p in name.split("/"))
    )


def _validate_plan_model_files(model: JSONRecord, *, modern: bool) -> None:
    files = model["files"]
    _require(isinstance(files, list) and files, "model.files")
    names = []
    for entry in files:
        _keys(entry, "path size mtime_ns", "model.file")
        name = entry["path"]
        _require(_is_valid_relative_model_file(name), "model.file.path")
        _require(_integer(entry["size"], 0, 2**63 - 1) and _integer(entry["mtime_ns"], 0, 2**63 - 1), "model.file")
        names.append(name)
    _require(names == sorted(set(names)), "model.files")
    if modern and model["kind"] == "gguf":
        path_type = PurePosixPath if PurePosixPath(model["path"]).is_absolute() else PureWindowsPath
        gguf_ok = (
            len(files) == 1
            and names == [path_type(model["path"]).name]
            and path_type(model["path"]).suffix.lower() == ".gguf"
        )
        _require(gguf_ok, "model.file")


def _validate_plan_parameters(plan: JSONRecord, *, memory_override: bool) -> None:
    parameters = plan["parameters"]
    param_keys = (
        "max_tokens temperature repetitions request_timeout_seconds min_free_memory_bytes min_free_disk_bytes"
        + (" memory_stop_override_reason" if memory_override else "")
    )
    _keys(parameters, param_keys, "parameters")
    _require(_integer(parameters["max_tokens"], 1, 8192), "max_tokens")
    _require(type(parameters["temperature"]) is int and parameters["temperature"] == 0)
    _require(_integer(parameters["repetitions"], 1, 1000), "repetitions")
    timeout = parameters["request_timeout_seconds"]
    _require(type(timeout) in (float, int) and math.isfinite(timeout) and 0 < timeout <= 600, "request_timeout_seconds")
    if memory_override:
        _override_reason(parameters["memory_stop_override_reason"], "memory_stop_override_reason")
        _require(parameters["min_free_memory_bytes"] is None, "memory_safety")
    else:
        _require(_integer(parameters["min_free_memory_bytes"], 64 * 2**20, 2**63 - 1), "memory")
    _require(_integer(parameters["min_free_disk_bytes"], 64 * 2**20, 2**63 - 1), "disk")
    count = len(plan["cases"]) * parameters["repetitions"]
    _require(_integer(plan["request_count"], 1, 1000) and plan["request_count"] == count, "request_count")
    budget = plan["max_request_wall_seconds"]
    _require(type(budget) in (int, float) and math.isfinite(budget) and budget == count * timeout, "max_request_wall_seconds")


def validate_plan(plan: JSONRecord) -> JSONRecord:
    _keys(plan, "schema_version definition plan_id model host engines cases parameters request_count max_request_wall_seconds", "plan")
    from inferyard.contracts.json_digest import require_version
    from inferyard.evidence.storage import require_core

    body = {k: v for k, v in plan.items() if k != "plan_id"}
    _require(_sha(plan["plan_id"]) and plan["plan_id"] == digest(body), "plan_id")
    require_core(plan, "engine-fit plan")
    require_version(plan, "definition", ("engine_fit_plan.v1", "engine_fit_plan.v2", "engine_fit_plan.v4"), "engine-fit plan")
    memory_override, modern = plan["definition"] == "engine_fit_plan.v4", plan["definition"] != "engine_fit_plan.v1"

    engines, supported = plan["engines"], ENGINES if modern else LEGACY_ENGINES
    engines_ok = (
        isinstance(engines, list)
        and 1 <= len(engines) <= len(ENGINES)
        and all(isinstance(e, str) and e in supported for e in engines)
        and len(set(engines)) == len(engines)
    )
    _require(engines_ok, "engines")
    _validate_plan_model(plan["model"], engines, modern=modern)
    _validate_plan_model_files(plan["model"], modern=modern)
    _require(isinstance(plan["host"], dict) and _sha(plan["host"].get("sha256")), "host")
    validate_cases(plan["cases"])
    _validate_plan_parameters(plan, memory_override=memory_override)
    return plan


def load_plan(path):
    return validate_plan(read_json(path))


def request_rows(plan):
    return [
        {"request_id": f"r{index:06d}", "case_id": case["id"], "status": "not_executed", "reason": "not_started", "response": None}
        for index, case in enumerate(plan["cases"] * plan["parameters"]["repetitions"], 1)
    ]


def _validate_prepare_request(
    request: CommandRequest,
) -> tuple[list[JSONRecord], list[str], str | None]:
    _require(not request.out.exists() and not request.out.is_symlink(), "out")
    cases = read_json(request.fit_prompts) if request.fit_prompts else DEFAULT_CASES
    validate_cases(cases)
    _require(_integer(request.fit_max_tokens, 1, 8192), "max_tokens")
    reps_ok = _integer(request.fit_repetitions, 1, 1000) and len(cases) * request.fit_repetitions <= 1000
    _require(reps_ok, "repetitions")
    timeout_ok = (
        type(request.fit_timeout) in (int, float)
        and math.isfinite(request.fit_timeout)
        and 0 < request.fit_timeout <= 600
    )
    _require(timeout_ok, "request_timeout")
    _require(_integer(request.fit_min_memory_mib, 64, 2**40), "min_free_memory_mib")
    memory_reason = request.fit_memory_stop_override_reason
    if memory_reason is not None:
        _override_reason(memory_reason, "memory_stop_override_reason")
    default_engines = list(LEGACY_ENGINES) if request.model_path.is_dir() else ["llama-cpp"]
    engines = request.fit_engines or default_engines
    _require(len(set(engines)) == len(engines) and all(e in ENGINES for e in engines), "engines")
    _require(not request.out.resolve().is_relative_to(request.model_path.resolve()), "out_inside_model")
    return cases, engines, memory_reason


def prepare(request: CommandRequest) -> JSONRecord:
    from inferyard.platforms.engine_fit import host_identity, model_manifest
    from inferyard.platforms.model_asset_manifest import model_asset_manifest

    cases, engines, memory_reason = _validate_prepare_request(request)
    model_path = request.model_path
    modern = (
        memory_reason is not None
        or not model_path.is_dir()
        or any(e not in LEGACY_ENGINES for e in engines)
    )
    definition = (
        "engine_fit_plan.v4"
        if memory_reason is not None
        else ("engine_fit_plan.v2" if modern else "engine_fit_plan.v1")
    )
    count = len(cases) * request.fit_repetitions
    parameters = {
        "max_tokens": request.fit_max_tokens,
        "temperature": 0,
        "repetitions": request.fit_repetitions,
        "request_timeout_seconds": request.fit_timeout,
        "min_free_memory_bytes": None if memory_reason is not None else request.fit_min_memory_mib * 2**20,
        "min_free_disk_bytes": 256 * 2**20,
    }
    if memory_reason is not None:
        parameters["memory_stop_override_reason"] = memory_reason
    plan = {
        "schema_version": 3,
        "definition": definition,
        "model": model_asset_manifest(model_path) if modern else model_manifest(model_path),
        "host": host_identity(),
        "engines": engines,
        "cases": cases,
        "parameters": parameters,
        "request_count": count,
        "max_request_wall_seconds": count * request.fit_timeout,
    }
    plan["plan_id"] = digest(plan)
    validate_plan(plan)
    request.out.mkdir(parents=True, mode=0o700)
    atomic_bytes(request.out / "plan.json", json_bytes(plan))
    return plan


def capabilities() -> JSONRecord:
    from importlib.resources import files
    from pathlib import Path

    mlx_script = Path(str(files("inferyard").joinpath("data/engine_fit/mlx_server.py")))
    return {
        "schema_version": 3, "definition": "engine_fit_capabilities.v1",
        "diagnostic": True, "performance_comparison_qualified": False,
        "engines": [
            {"id": "vllm", "platforms": ["Linux", "Darwin"], "model_kind": "directory", "execution": "available", "idle_source": "/metrics"},
            {"id": "llama-cpp", "platforms": ["Linux", "Darwin", "Windows"], "model_kind": "gguf", "execution": "available", "idle_source": "/metrics", "requirement": "externally_started_single_model_llama_server_with_metrics"},
            {"id": "mlx-lm", "platforms": ["Darwin"], "model_kind": "directory", "execution": "controlled_service_required", "idle_source": "/metrics", "server_script": str(mlx_script), "requirement": "operator_starts_installed_script_in_separate_mlx_environment"},
            {"id": "ollama", "platforms": [], "model_kind": "gguf", "execution": "blocked", "idle_source": None, "reason": "ollama_service_idle_observation_unavailable", "scope": "tool_observation_gap_not_hardware_or_model_incompatibility"},
        ],
    }
