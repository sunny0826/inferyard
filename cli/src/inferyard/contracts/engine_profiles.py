"""Explicit formal profiles, build/template matching, cache policy, backend labels, and engine tuning."""

from __future__ import annotations

import re

from inferyard._io import sha256_bytes
from inferyard.contracts.json_digest import JSONRecord, require_contract
from inferyard.errors import ContractError

LEGACY_DIAGNOSTIC_ENGINES = ("vllm",)
DIAGNOSTIC_ENGINES = (*LEGACY_DIAGNOSTIC_ENGINES, "llama-cpp", "mlx-lm", "omlx", "ollama", "polystrata", "strata")
LOCAL_ADAPTER = "local_openai_v1"
LOCAL_CONFIG = "local-engine-config.v1"
LOCAL_OBSERVATION = "local-engine-observation.v1"
LOCAL_FAMILIES = ("llama-cpp", "mlx-lm", "vllm", "omlx", "polystrata", "strata", "ninfer")
STRATA_SERVER_FAMILIES = ("polystrata", "strata")
DIRECTORY_FAMILIES = ("mlx-lm", "vllm", "omlx")
POLYSTRATA_SUPPORTED_GGUF_ARCHS = (
    "qwen4exp", "qwen35moe", "gemma4", "lfm2moe", "flint",
    "glm5-next", "glm5next", "deepseek4", "kolibri1", "clover_moe",
)
REASONING_MODES = ("off", "on")
TUNING_KEYS = ("flash_attention", "batch_size", "ubatch_size", "kv_cache_type_k", "kv_cache_type_v", "gpu_layers")
PROMPT_CACHE = ("enabled", "disabled")

PRISM_BUILD = "b10743-adfffbe41"
PRISM_TEMPLATE_PROFILE = "prism.adfffbe41.lexer_source.v1"
CACHE_PROTOCOL = "prism_prefix_reuse.v1"
_ACTUAL_BUILD_RE = re.compile(r"^b(\d+)-([0-9a-f]{7,40})$")
_DECLARED_RELEASE_RE = re.compile(r"^(?:prism-)?b(\d+)-([0-9a-f]{7,40})$")

_BACKEND_LABELS = (
    ("cuda", "GPU · CUDA"), ("rocm", "GPU · HIP"), ("hip", "GPU · HIP"),
    ("vulkan", "GPU · Vulkan"), ("sycl", "GPU · SYCL"), ("metal", "GPU · Metal"),
    ("gpu", "GPU"), ("cpu", "CPU"),
)
_BACKEND_EXACT = dict(_BACKEND_LABELS)

SAME_ASSET = frozenset(("mlx-lm", "omlx"))
CROSS_FORMAT = frozenset(("llama-cpp", "mlx-lm"))
CROSS_FORMAT_PAIRS = (frozenset(("llama-cpp", "mlx-lm")), frozenset(("llama-cpp", "omlx")))
SUPPORTED_PAIRS = (SAME_ASSET, *CROSS_FORMAT_PAIRS)
LEGACY_ENGINE_FIELDS = (
    "config.engine.release", "config.engine.binary_sha256",
    "identity.runtime_library_hashes", "config.conditions.cache_policy",
)
ENGINE_DIFFERENCES = (
    "config.engine.family", "config.engine.installation_sha256",
    "config.engine.startup_args", "identity.runtime_library_hashes",
)
MODEL_FORMAT_DIFFERENCES = (
    "config.model.kind", "config.model.local_path", "config.model.repo",
    "config.model.revision", "config.model.packing", "config.model.template_sha256",
)
PENDING = ("engine_verdict_requires_block_comparison",)

LLAMA_OPTIONS = {
    "flash_attention": ("-fa", "--flash-attn"), "batch_size": ("-b", "--batch-size"),
    "ubatch_size": ("-ub", "--ubatch-size"), "kv_cache_type_k": ("-ctk", "--cache-type-k"),
    "kv_cache_type_v": ("-ctv", "--cache-type-v"),
    "gpu_layers": ("-ngl", "--gpu-layers", "--n-gpu-layers"),
}
OBSERVABLE = {"llama-cpp": frozenset(TUNING_KEYS)}


def is_local(config):
    return config.get("definition") == LOCAL_CONFIG


def observes_before_idle(adapter):
    return adapter in ("kvmem", "ninfer", LOCAL_ADAPTER)


def matches_prism_build(declared_release: str, actual_build_info: object) -> bool:
    if not isinstance(actual_build_info, str):
        return False
    actual = _ACTUAL_BUILD_RE.fullmatch(actual_build_info)
    if actual is None or not isinstance(declared_release, str) or not declared_release.strip():
        return False
    declared = _DECLARED_RELEASE_RE.fullmatch(declared_release)
    if declared is None:
        return actual_build_info == PRISM_BUILD
    if declared.group(1) != actual.group(1):
        return False
    d_hex, a_hex = declared.group(2), actual.group(2)
    return a_hex.startswith(d_hex) or d_hex.startswith(a_hex)


def prism_source(source):
    norm = source.replace("\r\n", "\n").replace("\r", "\n")
    return norm[:-1] if source.endswith("\n") else norm


def matches_template(model, properties, binding=None):
    try:
        service = properties.get("chat_template")
        if not isinstance(service, str):
            return False
        if binding is None:
            return sha256_bytes(service.encode()) == model["template_sha256"]
        build_info = properties.get("build_info")
        if (
            not isinstance(binding, dict) or set(binding) != {"profile", "source"}
            or binding["profile"] != PRISM_TEMPLATE_PROFILE
            or not isinstance(build_info, str) or not build_info
            or not isinstance(binding["source"], str)
        ):
            return False
        source = binding["source"]
        if sha256_bytes(source.encode()) != model["template_sha256"]:
            return False
        return prism_source(source) == service or (build_info != PRISM_BUILD and source == service)
    except UnicodeEncodeError:
        return False


def disabled_startup(args):
    switches, values = {"--no-cache-prompt": 0, "--no-cache-idle-slots": 0}, []
    for index, argument in enumerate(args):
        name, separator, value = argument.partition("=")
        if name in ("--cache-prompt", "--cache-idle-slots"):
            return False
        if name in switches:
            if separator:
                return False
            switches[name] += 1
        if name in ("--cache-ram", "-cram"):
            values.append(value if separator else (args[index + 1] if index + 1 < len(args) else None))
    return all(count == 1 for count in switches.values()) and values == ["0"]


def validate_cache_inputs(workload, config):
    if "cache_protocol" not in workload:
        return
    if config["engine"]["adapter"] in ("kvmem", "ninfer"):
        raise ContractError("cache_protocol", "Prism prefix reuse requires a Prism adapter")
    args = config["engine"]["startup_args"]
    if (
        workload["protocol"]["kind"] != "fixed"
        or config["conditions"]["cache_policy"] not in ("disabled", "enabled")
        or not disabled_startup(args)
        or any(a.split("=", 1)[0] in ("--cache-reuse", "-cr") for a in args)
    ):
        raise ContractError("cache_protocol", "requires fixed known policy and isolated prefix reuse")


def request_value(config, phase, ordinal):
    _ = phase
    return config["conditions"]["cache_policy"] == "enabled" and ordinal != 1


def compute_backend_label(raw: object) -> str:
    value = str(raw or "").strip().lower()
    if not value:
        return ""
    if value in _BACKEND_EXACT:
        return _BACKEND_EXACT[value]
    return next((label for token, label in _BACKEND_LABELS if token in value), str(raw).strip())


def backend_from_loaded_config(loaded: object) -> str:
    cfg = getattr(loaded, "config", None)
    cfg = cfg.to_dict() if hasattr(cfg, "to_dict") else cfg
    engine = cfg.get("engine") if isinstance(cfg, dict) else None
    return str(engine.get("backend") or "").strip() if isinstance(engine, dict) else ""


def families(left, right):
    return frozenset(d["config"]["engine"].get("family") for d in (left, right))


def allowed_differences(left: JSONRecord, right: JSONRecord) -> tuple[str, ...]:
    return ENGINE_DIFFERENCES + MODEL_FORMAT_DIFFERENCES if families(left, right) in CROSS_FORMAT_PAIRS else ENGINE_DIFFERENCES


def engine_blockers(left: JSONRecord, right: JSONRecord) -> list[str]:
    if not all(is_local(d["config"]) for d in (left, right)):
        return ["engine_mode_requires_local_profile"]
    pair = families(left, right)
    blockers = (
        ["engine_family_did_not_change"] if len(pair) != 2
        else ["unsupported_engine_pair"] if pair not in SUPPORTED_PAIRS
        else []
    )
    if pair == SAME_ASSET and any(d["config"]["model"].get("kind") != "directory" for d in (left, right)):
        blockers.append("engine_mode_requires_directory_model")
    return blockers + list(PENDING)


def config_pair_blockers(left_config: JSONRecord, right_config: JSONRecord) -> list[str]:
    """Supported engine pairs for plan freezing and frozen-plan reading (ADR 056)."""
    left, right = {"config": left_config}, {"config": right_config}
    blockers = [b for b in engine_blockers(left, right) if b not in PENDING]
    if families(left, right) == SAME_ASSET and left_config["model"].get("local_path") != right_config["model"].get("local_path"):
        blockers.append("config.model.local_path:different")
    return blockers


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
    if (tuning := engine.get("tuning")) is None:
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
