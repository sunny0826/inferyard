"""Explicit formal profiles and frozen template/build identity matching."""

import hashlib
import re

LEGACY_DIAGNOSTIC_ENGINES = ("vllm",)
DIAGNOSTIC_ENGINES = (*LEGACY_DIAGNOSTIC_ENGINES, "llama-cpp", "mlx-lm", "lmstudio", "ollama", "polystrata", "strata")
LOCAL_ADAPTER = "local_openai_v1"
LOCAL_CONFIG = "local-engine-config.v1"
LOCAL_OBSERVATION = "local-engine-observation.v1"
LOCAL_FAMILIES = ("llama-cpp", "mlx-lm", "vllm", "lmstudio", "polystrata", "strata", "ninfer")
STRATA_SERVER_FAMILIES = ("polystrata", "strata")
DIRECTORY_FAMILIES = ("mlx-lm", "vllm")
POLYSTRATA_SUPPORTED_GGUF_ARCHS = (
    "qwen4exp", "qwen35moe", "gemma4", "lfm2moe", "flint",
    "glm5-next", "glm5next", "deepseek4", "kolibri1", "clover_moe",
)
REASONING_MODES = ("off", "on")
TUNING_KEYS = ("flash_attention", "batch_size", "ubatch_size", "kv_cache_type_k", "kv_cache_type_v", "gpu_layers")
PROMPT_CACHE = ("enabled", "disabled")

PRISM_BUILD = "b10743-adfffbe41"
PRISM_TEMPLATE_PROFILE = "prism.adfffbe41.lexer_source.v1"
_ACTUAL_BUILD_RE = re.compile(r"^b(\d+)-([0-9a-f]{7,40})$")
_DECLARED_RELEASE_RE = re.compile(r"^(?:prism-)?b(\d+)-([0-9a-f]{7,40})$")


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
            return hashlib.sha256(service.encode()).hexdigest() == model["template_sha256"]
        build_info = properties.get("build_info")
        if (
            not isinstance(binding, dict) or set(binding) != {"profile", "source"}
            or binding["profile"] != PRISM_TEMPLATE_PROFILE
            or not isinstance(build_info, str) or not build_info
            or not isinstance(binding["source"], str)
        ):
            return False
        source = binding["source"]
        if hashlib.sha256(source.encode()).hexdigest() != model["template_sha256"]:
            return False
        return prism_source(source) == service or (build_info != PRISM_BUILD and source == service)
    except UnicodeEncodeError:
        return False
