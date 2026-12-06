"""Gates for the engine comparison mode (ADR 056)."""

from inferyard.contracts.comparison_types import JSONRecord
from inferyard.contracts.engine_profiles import is_local

SAME_ASSET = frozenset(("llama-cpp", "lmstudio"))
CROSS_FORMAT = frozenset(("llama-cpp", "mlx-lm"))
SUPPORTED_PAIRS = (SAME_ASSET, CROSS_FORMAT)
LEGACY_ENGINE_FIELDS = (
    "config.engine.release",
    "config.engine.binary_sha256",
    "identity.runtime_library_hashes",
    "config.conditions.cache_policy",
)
ENGINE_DIFFERENCES = (
    "config.engine.family",
    "config.engine.installation_sha256",
    "config.engine.startup_args",
    "identity.runtime_library_hashes",
)
MODEL_FORMAT_DIFFERENCES = (
    "config.model.kind",
    "config.model.local_path",
    "config.model.repo",
    "config.model.revision",
    "config.model.packing",
    "config.model.template_sha256",
)
PENDING = ("engine_verdict_requires_block_comparison",)


def families(left, right):
    return frozenset(d["config"]["engine"].get("family") for d in (left, right))


def allowed_differences(left, right):
    return ENGINE_DIFFERENCES + MODEL_FORMAT_DIFFERENCES if families(left, right) == CROSS_FORMAT else ENGINE_DIFFERENCES


def config_pair_blockers(left_config: JSONRecord, right_config: JSONRecord) -> list[str]:
    """Supported engine pairs for plan freezing and frozen-plan reading (ADR 056)."""
    left, right = {"config": left_config}, {"config": right_config}
    blockers = [b for b in engine_blockers(left, right) if b not in PENDING]
    if families(left, right) == SAME_ASSET and left_config["model"].get("local_path") != right_config["model"].get("local_path"):
        blockers.append("config.model.local_path:different")
    return blockers


def engine_blockers(left, right):
    if not all(is_local(d["config"]) for d in (left, right)):
        return ["engine_mode_requires_local_profile"]
    pair = families(left, right)
    blockers = (
        ["engine_family_did_not_change"] if len(pair) != 2
        else ["unsupported_engine_pair"] if pair not in SUPPORTED_PAIRS
        else []
    )
    if pair == SAME_ASSET and any(d["config"]["model"].get("kind") != "gguf" for d in (left, right)):
        blockers.append("engine_mode_requires_single_gguf")
    return blockers + list(PENDING)
