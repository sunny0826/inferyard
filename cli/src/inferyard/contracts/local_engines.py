"""Semantic rules for local-engine profiles, environments, fixed-output, position cases, and model lineage."""

from __future__ import annotations

import re
from pathlib import Path, PurePosixPath, PureWindowsPath

from inferyard._io import sha256_bytes
from inferyard.contracts.engine_profiles import (
    DIRECTORY_FAMILIES, LOCAL_ADAPTER, LOCAL_CONFIG, STRATA_SERVER_FAMILIES, validate_tuning,
)
from inferyard.contracts.json_digest import check_contracts, require_contract
from inferyard.contracts.schemas_lineage import (
    CONVERSION as CONVERSION, LINEAGE as LINEAGE, QUANTIZATION as QUANTIZATION,
    RAW_RECORD as RAW_RECORD, RECORDS as RECORDS, REVISION as REVISION,
)
from inferyard.contracts.validation import json_bytes, strict_json_loads, validate_value
from inferyard.errors import ContractError

require = require_contract
FIXED_OUTPUT_MODE = "strict_fixed_length"
_ENV_NAME = re.compile(r"^[A-Za-z_][A-Za-z0-9_]*\Z")
_SECRET_KEY_PATTERN = re.compile(
    r"(?:PASSWORD|PASSWD|SECRET|API_?KEY|ACCESS_KEY|PRIVATE_KEY|AUTH_KEY|BEARER|MYSQL_PWD)|(?:^|_)TOKEN(?:$|_)"
)
_URL_AUTHORITY_PATTERN = re.compile(r'[A-Za-z][A-Za-z0-9+.-]*://([^\s/?#"]+)')
_REC_PATH = "experiment.workloads.model_lineage_records"


def has_embedded_url_credentials(value: str) -> bool:
    return any("@" in m.group(1) for m in _URL_AUTHORITY_PATTERN.finditer(value))


def parse_absolute_path(value: str) -> PurePosixPath | PureWindowsPath | None:
    if not isinstance(value, str) or not value:
        return None
    if value.startswith("/"):
        p = PurePosixPath(value)
        return p if p.is_absolute() and str(p) == value and ".." not in p.parts else None
    w = PureWindowsPath(value)
    return w if w.is_absolute() and bool(w.drive) and ".." not in w.parts else None


def is_absolute_path(value: str) -> bool:
    return parse_absolute_path(value) is not None


def _validate_env_map(environment) -> None:
    require_contract(isinstance(environment, dict), "installation.environment", "invalid declared process environment")
    for k, v in environment.items():
        require_contract(
            isinstance(k, str) and _ENV_NAME.fullmatch(k) is not None and isinstance(v, str) and "\x00" not in v,
            "installation.environment", "invalid declared process environment",
        )
        require_contract(
            not ((_SECRET_KEY_PATTERN.search(k.upper()) is not None and v.strip()) or has_embedded_url_credentials(v)),
            "installation.environment", "plaintext credentials are not allowed in declared process environment",
        )
    if "PROMETHEUS_MULTIPROC_DIR" in environment:
        require_contract(is_absolute_path(environment["PROMETHEUS_MULTIPROC_DIR"]), "installation.environment", "invalid declared process environment")


def validate_root_environment(family, environment, working_directory) -> None:
    _ = family, working_directory
    _validate_env_map(environment)


def validate_installation_environment(declaration):
    root = declaration["environment"]
    validate_root_environment(declaration["family"], root, declaration["working_directory"])
    worker = declaration.get("worker_environment", root)
    if "worker_environment" in declaration:
        _validate_env_map(worker)
    return worker


def validate_config(config):
    engine, model = config["engine"], config["model"]
    family = engine["family"]
    allowed_kinds = (
        ("directory",) if family in DIRECTORY_FAMILIES
        else ("gguf", "directory", "strata") if family in STRATA_SERVER_FAMILIES
        else ("gguf",)
    )
    is_strata = family in STRATA_SERVER_FAMILIES
    check_contracts((
        (config.get("definition") == LOCAL_CONFIG, "config.definition", "unsupported definition"),
        (engine["adapter"] == LOCAL_ADAPTER, "config.engine.adapter", "profile mismatch"),
        (model["kind"] in allowed_kinds, "config.model.kind", "engine/model kind mismatch"),
        (model["kind"] != "gguf" or Path(model["local_path"]).suffix.lower() == ".gguf", "config.model.local_path", "single GGUF required"),
        (model["kind"] != "strata" or Path(model["local_path"]).suffix.lower() == ".strata", "config.model.local_path", "single Strata model required"),
        (is_strata == ("polystrata_config_path" in engine), "config.engine.polystrata_config_path", "polystrata_config_path is required for polystrata and strata only"),
        (is_strata == ("polystrata_config_sha256" in engine), "config.engine.polystrata_config_sha256", "polystrata_config_sha256 is required for polystrata and strata only"),
        ("polystrata_config_path" not in engine or is_absolute_path(engine["polystrata_config_path"]), "config.engine.polystrata_config_path", "absolute path required"),
        (family in (*STRATA_SERVER_FAMILIES, "llama-cpp") or engine["backend"] == "metal", "config.engine.backend", "non-polystrata local profiles require metal backend"),
        (("binding_path" in config["endpoint"]) == ("binding_sha256" in config["endpoint"]), "config.endpoint", "binding path and hash must occur together"),
    ))
    validate_tuning(engine)
    validate_root_environment(family, engine["environment"], engine["working_directory"])
    check_contracts((
        (config["conditions"]["model_loaded"] is True, "config.conditions.model_loaded", "formal binding requires a loaded local model"),
        (config["generation"]["max_tokens"] <= config["conditions"]["context_size"], "config.generation.max_tokens", "exceeds total context size"),
    ))


def fixed_output_enabled(workload) -> bool:
    return workload.get("output_mode") == FIXED_OUTPUT_MODE


def validate_fixed_output(workload, config, bundle) -> None:
    if not fixed_output_enabled(workload):
        return
    if config.get("engine", {}).get("adapter") in ("kvmem", "ninfer"):
        raise ContractError("output_mode", "lab adapters support natural serial text only")
    if workload["purpose"] != "performance" or workload["protocol"]["kind"] != "fixed":
        raise ContractError("output_mode", "strict output requires fixed performance workload")
    if config["generation"]["stop"]:
        raise ContractError("output_mode", "strict output requires empty explicit stop sequences")
    selected = set(workload["protocol"]["case_ids"])
    for case in bundle["cases"]:
        if case["case_id"] in selected and (
            case["category"] != "performance"
            or case["rules"].get("output_target_tokens") not in (None, workload["output_budget_tokens"])
        ):
            raise ContractError("output_mode", "requires performance cases with consistent target")


def validate_position_cases(workload, bundle):
    records = workload.get("position_cases", [])
    if workload["purpose"] != "position":
        require_contract(not records, "position_cases", "requires position purpose")
        return {}
    selected = workload["protocol"]["case_ids"]
    require_contract(len(records) == len(selected) and {r["case_id"] for r in records} == set(selected), "position_cases", "must cover each frozen case exactly once")
    cases, families = {c["case_id"]: c for c in bundle["cases"]}, {}
    for rec in records:
        case = cases[rec["case_id"]]
        prompt, start, end = case["prompt"], rec["body_start"], rec["body_end"]
        require_contract(case["category"] not in ("performance", "svg"), "position_cases", "requires a quality-scored case")
        require_contract(sha256_bytes(prompt.encode()) == rec["prompt_sha256"], "position_cases.prompt_sha256", "differs from frozen text")
        require_contract(0 <= start < end <= len(prompt), "position_cases.body", "invalid character bounds")
        spans = rec["evidence_spans"]
        require_contract(len(spans) == (1 if rec["task_kind"] == "retrieval" else 2), "position_cases.evidence_spans", "wrong evidence count")
        prev = start
        for span in spans:
            require_contract(prev <= span["start"] < span["end"] <= end, "position_cases.evidence_spans", "unordered or overlapping spans")
            require_contract(sha256_bytes(prompt[span["start"] : span["end"]].encode()) == span["sha256"], "position_cases.evidence_spans", "evidence text hash mismatch")
            prev = span["end"]
        sig = json_bytes({
            "category": case["category"], "rules": case["rules"], "reference_answer": case.get("reference_answer", ""),
            "answer_policy": bundle.get("answer_policy"), "prefix": prompt[:start], "suffix": prompt[end:],
            "kind": rec["task_kind"], "evidence": [s["sha256"] for s in spans],
        })
        require_contract(families.setdefault(rec["family_id"], sig) == sig, "position_cases.family_id", "family changes evidence or scoring rules")
    return families


def register_position_families(workload, bundle, families) -> None:
    """A family retains question, evidence and scoring across every workload."""
    for family, sig in validate_position_cases(workload, bundle).items():
        require_contract(families.setdefault(family, sig) == sig, "position_cases.family_id", "family changes question, evidence or scoring across workloads")


def parse_record(raw, schema):
    require_contract(sha256_bytes(raw["text"].encode("utf-8")) == raw["sha256"], _REC_PATH, "record bytes differ from hash")
    try:
        record = strict_json_loads(raw["text"])
    except (ValueError, RecursionError) as exc:
        raise ContractError(_REC_PATH, "invalid receipt JSON") from exc
    validate_value(record, schema, _REC_PATH)
    return record


def validate_records(workload) -> None:
    if (records := workload.get("model_lineage_records")) is None:
        return
    lineage = workload.get("model_lineage")
    require_contract(lineage is not None, _REC_PATH, "receipts require lineage declaration")
    conv, quant = parse_record(records["conversion"], CONVERSION), parse_record(records["quantization"], QUANTIZATION)
    require_contract(all(conv[k] == lineage[k] for k in ("base_repo", "base_revision", "tokenizer_sha256")), _REC_PATH, "conversion source differs from declaration")
    arts = conv["base_artifacts"]
    require_contract(
        len({a["name"] for a in arts}) == len(arts)
        and sorted(arts, key=lambda a: a["name"]) == sorted(lineage["base_artifacts"], key=lambda a: a["name"]),
        _REC_PATH, "conversion artifacts differ from declaration",
    )
    for stage, rec in (("conversion", conv), ("quantization", quant)):
        require_contract(all(rec[f] == lineage[f"{stage}_{f}"] for f in ("tool_sha256", "recipe_sha256")), _REC_PATH, "tool or recipe differs from declaration")
    require_contract(quant["input_sha256"] == conv["output_sha256"], _REC_PATH, "conversion and quantization chain broken")
    require_contract(all(quant[f] == lineage[f] for f in ("output_sha256", "packing")), _REC_PATH, "quantized output differs from declaration")


def validate_lineage(workload, config) -> None:
    validate_records(workload)
    if (lineage := workload.get("model_lineage")) is None:
        return
    model = config["model"]
    require_contract(
        lineage["packing"] == model["packing"] and ("sha256" not in model or lineage["output_sha256"] == model["sha256"]),
        "experiment.workloads.model_lineage", "output differs from config",
    )
    names = [a["name"] for a in lineage["base_artifacts"]]
    require_contract(len(names) == len(set(names)), "experiment.workloads.model_lineage", "duplicate base artifact name")
