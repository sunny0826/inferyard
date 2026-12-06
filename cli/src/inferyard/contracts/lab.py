"""Compatible v3 lab adapter fields and observation refusal rules."""

from pathlib import PureWindowsPath

from inferyard.contracts.json_digest import check_contracts, require_contract
from inferyard.contracts.lab_observation import (
    LabProtocolError,
    is_idle,
    parse_cancel,
    parse_lifecycle,
    parse_request,
)
from inferyard.contracts.validation import json_bytes
from inferyard.errors import ContractError

LAB_ENGINES = {"kvmem": "gguf", "ninfer": "ninfer"}
require = require_contract


def validate_config(config):
    engine, model = config["engine"], config["model"]
    ident = engine["adapter"]
    for key in engine.get("environment", {}):
        require(key in ("CUDA_VISIBLE_DEVICES", "CUDA_CACHE_DISABLE"), "config.engine.environment", "only CUDA device/cache overrides may be frozen here")
    if ident not in LAB_ENGINES:
        check_contracts((
            ("sha256" not in model, "config.model.sha256", "model weight sha256 is only supported for mock lab adapters"),
            (model.get("kind", "gguf") == "gguf", "config.model.kind", "legacy adapter requires GGUF"),
        ))
        return
    for key in ("kind", "bytes", "sha256"):
        require(key in model, f"config.model.{key}", "required for a lab adapter")
    suffix = ".gguf" if ident == "kvmem" else ".ninfer"
    check_contracts((
        (model["kind"] == LAB_ENGINES[ident], "config.model.kind", "engine/asset kind mismatch"),
        (PureWindowsPath(model["local_path"]).suffix.lower() == suffix, "config.model.local_path", "engine/asset extension mismatch"),
        (engine["backend"] in ("cpu", "cuda"), "config.engine.backend", "Windows CPU/CUDA only"),
        *(((k in engine), f"config.engine.{k}", "required for a lab adapter") for k in ("working_directory", "asset_manifest")),
        (PureWindowsPath(engine["working_directory"]).is_absolute(), "config.engine.working_directory", "requires an absolute Windows path"),
        *((((k in model), f"config.model.{k}", "required for a native container") for k in ("component_ledger_path", "component_ledger_sha256")) if ident == "ninfer" else ()),
        (config["generation"]["seed_support"] == "supported", "config.generation.seed_support", "seed support must be frozen"),
        (config["generation"]["reasoning_mode"] == "off", "config.generation.reasoning_mode", "serial text baseline requires reasoning off"),
        (config["conditions"]["cache_policy"] == "disabled", "config.conditions.cache_policy", "serial text baseline requires disabled cache"),
        (not engine.get("slots_debug", False), "config.engine.slots_debug", "legacy slots diagnostics do not apply"),
    ))
    entries = engine["asset_manifest"]
    names = [str(PureWindowsPath(e["path"])).casefold() for e in entries]
    check_contracts(
        (
            (len(entries) <= 256 and sum(e["bytes"] for e in entries) <= 64 * 1024**3, "manifest exceeds resource bounds"),
            (len(set(names)) == len(names), "duplicate asset path"),
            (all(PureWindowsPath(e["path"]).is_absolute() for e in entries), "requires absolute Windows asset paths"),
        ),
        "config.engine.asset_manifest",
    )
    bindings = [
        (model["local_path"], "model", model["sha256"], model["bytes"]),
        (engine["binary_path"], "engine", engine["binary_sha256"], None),
        (model["template_path"], "template", model["template_sha256"], None),
        *([(model["component_ledger_path"], "component_ledger", model["component_ledger_sha256"], None)] if ident == "ninfer" else []),
    ]
    for path, role, digest, size in bindings:
        matching = [e for e in entries if PureWindowsPath(e["path"]) == PureWindowsPath(path)]
        require(
            len(matching) == 1 and matching[0]["role"] == role and matching[0]["sha256"] == digest
            and (size is None or matching[0]["bytes"] == size),
            "config.engine.asset_manifest", "asset binding missing or inconsistent",
        )
    for role in ("model", "engine", "template", "component_ledger"):
        require(
            sum(e["role"] == role for e in entries) == (1 if role != "component_ledger" or ident == "ninfer" else 0),
            "config.engine.asset_manifest", "ambiguous asset role",
        )


def validate_event(kind, data):
    if kind == "lab_usage":
        for key, reason in data["usage_missing_reasons"].items():
            require((data[key] is None) == (reason == "not_reported"), "event.lab_usage", "missing usage requires an explicit reason")
            require(data[key] is None or reason is None, "event.lab_usage", "measured usage must not have a missing reason")
        for part, total in (("cached_tokens", "prompt_tokens"), ("reasoning_tokens", "completion_tokens")):
            require(data[part] is None or data[total] is None or data[part] <= data[total], "event.lab_usage", "usage detail exceeds total")
        return
    lab = data.get("lab_snapshot")
    if lab is None:
        require(data["source"] != "/lab/v1/lifecycle", "event.idle_observed", "lab source requires snapshot")
        return
    require(data["source"] == "/lab/v1/lifecycle" and set(lab) == {"lifecycle", "request", "cancellation"}, "event.idle_observed", "invalid lab snapshot envelope")
    try:
        inst = lab["lifecycle"]["server_instance_id"]
        life = parse_lifecycle(json_bytes(lab["lifecycle"]), expected_instance_id=inst)
        req, cancel = lab["request"], lab["cancellation"]
        if req is not None:
            parse_request(json_bytes(req), expected_instance_id=inst, expected_request_id=req["request_id"])
        if cancel is not None:
            require(req is not None, "event.idle_observed", "cancel needs request observation")
            parsed = parse_cancel(json_bytes(cancel), expected_instance_id=inst, expected_request_id=req["request_id"])
            require("error" not in parsed, "event.idle_observed", "cancel error is not release proof")
        idle = is_idle(life) and (req is None or req["phase"] == "released")
        require((data["state"] == "idle") == idle, "event.idle_observed", "idle label differs from snapshot")
    except (LabProtocolError, KeyError, TypeError, ValueError) as exc:
        if isinstance(exc, ContractError):
            raise
        raise ContractError("event.idle_observed", "invalid lab observation") from exc
