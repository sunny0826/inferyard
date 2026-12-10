"""JSON Schema definitions for the unified root models/ catalog and evidence contracts."""

from inferyard.contracts.schemas_common import (
    HASH,
    IDENTIFIER,
    LABEL,
    NAT,
    NUMBER,
    POS,
    STRING_LIST,
    TEXT,
    array,
    enum,
    nullable,
    obj,
)

LOCALIZED_TEXT = obj({"en": LABEL, "zh-Hans": LABEL})

PINNED_REV = {"type": "string", "pattern": r"^[a-f0-9]{40}$"}

REMOTE_REPO_SOURCE = obj(
    {"repo": LABEL, "revision": PINNED_REV, "path": LABEL},
    required=["repo", "revision"],
)

POLYSTRATA_GGUF_SOURCES = obj(
    {
        "huggingface_repo": LABEL,
        "modelscope_repo": LABEL,
        "filename": LABEL,
        "sha256": HASH,
        "draft_huggingface_repo": LABEL,
        "draft_modelscope_repo": LABEL,
        "draft_filename": LABEL,
        "draft_bytes": NAT,
        "draft_sha256": HASH,
    },
    required=["huggingface_repo", "filename"],
)

POLYSTRATA_SOURCE = obj(
    {
        "family": LABEL,
        "size": LABEL,
        "engine_core": enum("strata", "strata-poly"),
        "gguf_sources": POLYSTRATA_GGUF_SOURCES,
    },
    required=["family", "size", "engine_core"],
)

ARTIFACT_SOURCES = obj(
    {
        "hf": REMOTE_REPO_SOURCE,
        "modelscope": REMOTE_REPO_SOURCE,
        "polystrata": POLYSTRATA_SOURCE,
    },
    required=[],
)

POLYSTRATA_SIZING = obj(
    {
        "arena_bytes": NAT,
        "ram_needed_bytes": NAT,
        "vram_beside_gib": NUMBER,
        "mac_resident_bytes": NAT,
        "mac_pack_bytes": NAT,
        "avx512_conversion_bytes": NAT,
    },
    required=[],
)

PLATFORMS_MAP = {
    "type": "object",
    "propertyNames": enum("Darwin", "Windows", "Linux"),
    "additionalProperties": array(enum("metal", "cuda", "hip", "cpu"), minimum=1),
}

RUN_PROFILE = obj(
    {
        "engine": enum("llama-cpp", "mlx-lm", "vllm", "omlx", "ninfer", "strata", "strata-poly"),
        "platforms": PLATFORMS_MAP,
        "min_ram_bytes": NAT,
        "min_disk_bytes": NAT,
        "min_vram_bytes": NAT,
        "max_vram_bytes": NAT,
        "estimated_mem_bytes": NAT,
        "recommended_context": POS,
        "recommended_args": STRING_LIST,
        "cpu_recommended_args": STRING_LIST,
        "recommended_args_backends": array(enum("metal", "cuda", "hip", "cpu")),
        "quality_rank": NAT,
        "polystrata_sizing": POLYSTRATA_SIZING,
    },
    required=[
        "engine",
        "min_ram_bytes",
        "min_disk_bytes",
        "estimated_mem_bytes",
        "recommended_context",
        "quality_rank",
    ],
)

CATALOG_ARTIFACT = obj(
    {
        "id": IDENTIFIER,
        "legacy_pool": enum("polystrata_models", "mlx_models", "ninfer_models", "fallback_models"),
        "title": LOCALIZED_TEXT,
        "summary": LOCALIZED_TEXT,
        "note": LOCALIZED_TEXT,
        "format": enum("gguf", "directory", "ninfer", "strata_pack"),
        "quantization": TEXT,
        "publisher": LABEL,
        "platform": LABEL,
        "download_bytes": NAT,
        "sha256": HASH,
        "sources": ARTIFACT_SOURCES,
        "profiles": array(RUN_PROFILE, minimum=1),
    },
    required=[
        "id",
        "title",
        "summary",
        "format",
        "quantization",
        "publisher",
        "platform",
        "download_bytes",
        "sources",
        "profiles",
    ],
)

MODEL_FAMILY = obj(
    {
        "id": IDENTIFIER,
        "title": LABEL,
        "publisher": LABEL,
        "architecture": LABEL,
        "params": LABEL,
        "license": LABEL,
        "homepage_url": LABEL,
        "max_context": POS,
        "intents": array(enum("balanced", "coding", "fast", "quality", "long_context"), minimum=1),
        "capabilities": array(
            enum("moe", "reasoning", "coding", "tool_use", "lightweight", "long_context", "polystrata", "multilingual"),
            minimum=0,
        ),
        "featured_rank": NAT,
        "status": enum("active", "deprecated"),
        "summary": LOCALIZED_TEXT,
        "artifacts": array(CATALOG_ARTIFACT, minimum=1),
    },
    required=[
        "id",
        "title",
        "publisher",
        "architecture",
        "params",
        "max_context",
        "intents",
        "capabilities",
        "featured_rank",
        "status",
        "summary",
        "artifacts",
    ],
)

MODEL_CATALOG = obj(
    {
        "schema_version": {"type": "integer", "const": 1},
        "definition": {"type": "string", "const": "model-catalog.v1"},
        "models": array(MODEL_FAMILY, minimum=1),
    },
    required=["schema_version", "definition", "models"],
)

EVIDENCE_ENTRY = obj(
    {
        "engine": enum("llama-cpp", "mlx-lm", "vllm", "omlx", "ninfer", "strata", "strata-poly"),
        "backends": array(enum("metal", "cuda", "hip", "cpu"), minimum=1),
        "suite": LABEL,
        "reasoning_mode": enum("off", "on"),
        "bundle_version": LABEL,
        "scorer_version": LABEL,
        "passed": nullable(NAT),
        "total": nullable(POS),
        "pass_rate": nullable({"type": "number", "minimum": 0, "maximum": 1}),
        "speed_tps": nullable({"type": "number", "minimum": 0}),
        "speed_metric": nullable(enum("decode_tps", "output_tps")),
        "peak_mem_bytes": nullable(NAT),
        "hardware_label": TEXT,
        "measured_at": LABEL,
        "source_run_id": LABEL,
    },
    required=[
        "engine", "backends", "suite", "bundle_version", "scorer_version",
        "passed", "total", "pass_rate", "speed_tps", "speed_metric",
        "peak_mem_bytes", "hardware_label",
    ],
)

MODEL_EVIDENCE = obj(
    {
        "schema_version": {"type": "integer", "const": 1},
        "definition": {"type": "string", "const": "model-evidence.v1"},
        "artifact_id": IDENTIFIER,
        "entries": array(EVIDENCE_ENTRY, minimum=0),
    },
    required=["schema_version", "definition", "artifact_id", "entries"],
)
