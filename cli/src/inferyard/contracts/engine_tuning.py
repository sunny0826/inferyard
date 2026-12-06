"""Frozen engine tuning for the engine comparison mode (ADR 056)."""

from inferyard.contracts.engine_profiles import TUNING_KEYS
from inferyard.contracts.json_digest import require_contract
from inferyard.errors import ContractError

LLAMA_OPTIONS = {
    "flash_attention": ("-fa", "--flash-attn"),
    "batch_size": ("-b", "--batch-size"),
    "ubatch_size": ("-ub", "--ubatch-size"),
    "kv_cache_type_k": ("-ctk", "--cache-type-k"),
    "kv_cache_type_v": ("-ctv", "--cache-type-v"),
    "gpu_layers": ("-ngl", "--gpu-layers", "--n-gpu-layers"),
}
OBSERVABLE = {"llama-cpp": frozenset(TUNING_KEYS), "lmstudio": frozenset()}


def llama_arguments(args):
    """Return the last value given for each tuning option; absent options are omitted."""
    observed = {}
    for index, arg in enumerate(args):
        name, _, inline = arg.partition("=")
        for key, spellings in LLAMA_OPTIONS.items():
            if name not in spellings:
                continue
            if inline:
                observed[key] = inline
            elif index + 1 < len(args):
                observed[key] = args[index + 1]
            else:
                raise ContractError("config.engine.startup_args", f"{key} without value")
    return observed


def validate_tuning(engine):
    tuning = engine.get("tuning")
    if tuning is None:
        return
    family = engine["family"]
    declared = {k: v for k, v in tuning.items() if k != "prompt_cache"}
    require_contract(family in OBSERVABLE and set(declared) <= OBSERVABLE[family], "config.engine.tuning", f"tuning not observable for {family}")
    require_contract("prompt_cache" not in tuning or family == "llama-cpp", "config.engine.tuning.prompt_cache", f"not controllable for {family}")
    if family == "llama-cpp":
        observed = llama_arguments(engine["startup_args"])
        for key, value in declared.items():
            require_contract(observed.get(key) == value, f"config.engine.tuning.{key}", "differs from startup_args")


def observe(config):
    """Each key maps to an observed value or None with a missing reason."""
    family = config["engine"].get("family")
    observed = llama_arguments(config["engine"]["startup_args"]) if family == "llama-cpp" else {}
    return {
        key: (
            {"value": observed.get(key, "engine_default"), "source": "verified_startup_args", "missing_reason": None}
            if family == "llama-cpp"
            else {"value": None, "source": None, "missing_reason": f"{family}_load_parameters_not_exposed"}
        )
        for key in TUNING_KEYS
    }


def prompt_cache_disabled(config):
    tuning = config["engine"].get("tuning") or {}
    return config["engine"].get("family") == "llama-cpp" and tuning.get("prompt_cache") == "disabled"
