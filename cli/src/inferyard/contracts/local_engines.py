"""Semantic rules for explicitly selected local-engine formal profiles."""

from pathlib import Path

from inferyard.contracts.engine_profiles import (
    DIRECTORY_FAMILIES,
    LOCAL_ADAPTER,
    LOCAL_CONFIG,
    STRATA_SERVER_FAMILIES,
)
from inferyard.contracts.engine_tuning import validate_tuning
from inferyard.contracts.json_digest import check_contracts, require_contract
from inferyard.contracts.local_environment import is_absolute_path, validate_root_environment

require = require_contract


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
