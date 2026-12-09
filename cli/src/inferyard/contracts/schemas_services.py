"""Standalone service discovery and serve plan contracts; independent of live backends."""

from inferyard.contracts.engine_profiles import LOCAL_ADAPTER, LOCAL_FAMILIES
from inferyard.contracts.schemas_common import BOOL, LABEL, POS, TEXT, array, enum, nullable, obj

SERVE_FAMILIES = ("llama-cpp", "mlx-lm", "vllm", "omlx", "polystrata", "strata", "ninfer")
SERVE_ADAPTERS = (LOCAL_ADAPTER, "prism_llama_server_v1")
SERVE_MODEL_KINDS = ("gguf", "ninfer", "directory", "strata_pack")
_PORT_1_65535 = (
    r"(?:[1-9][0-9]{0,3}|[1-5][0-9]{4}|6[0-4][0-9]{3}|65[0-4][0-9]{2}|655[0-2][0-9]|6553[0-5])"
)
LOOPBACK_ENDPOINT = {
    "type": "string",
    "pattern": rf"^http://(127\.0\.0\.1|localhost|\[::1\]):{_PORT_1_65535}$",
}

SERVE_PLAN = obj(
    {
        "argv": array(LABEL, 1),
        "environment": {"type": "object", "additionalProperties": TEXT},
        "working_directory": LABEL,
        "endpoint": LOOPBACK_ENDPOINT,
        "model_path": LABEL,
        "model_kind": enum(*SERVE_MODEL_KINDS),
        "context_size": POS,
        "family": enum(*SERVE_FAMILIES),
        "adapter": enum(*SERVE_ADAPTERS),
        "local": BOOL,
    }
)

PROBE_REASONS = (
    "models_timeout",
    "models_unreachable",
    "models_http_1xx",
    "models_http_3xx",
    "models_http_4xx",
    "models_http_5xx",
    "models_invalid_response",
    "models_empty",
    "models_response_too_large",
    "health_timeout",
    "health_unreachable",
)
LIMITATIONS = (
    "listener_table_incomplete",
    "listener_ownership_incomplete",
    "process_identity_unavailable",
    "listener_enumeration_failed",
    "service_discovery_unsupported_platform",
    "service_discovery_error",
    "cancelled",
)
ENDPOINT = obj(
    {
        "url": LABEL,
        "health": nullable(enum("1xx", "2xx", "3xx", "4xx", "5xx")),
        "models": nullable(array(LABEL, minimum=1)),
        "reason": nullable(enum(*PROBE_REASONS)),
        "ambiguous_listener": BOOL,
        "engine_family": nullable(enum(*LOCAL_FAMILIES)),
        "loaded": nullable(BOOL),
        "max_context": nullable(POS),
    },
    required=["url", "health", "models", "reason", "ambiguous_listener"],
)
ENDPOINT["allOf"] = [
    {
        "if": {"properties": {"models": {"type": "null"}}},
        "then": {"properties": {"reason": enum(*PROBE_REASONS[:-2])}},
        "else": {"properties": {"reason": nullable(enum(*PROBE_REASONS[-2:]))}},
    }
]
DETAILS = obj(
    {
        "model_requests_sent": {"type": "integer", "const": 0},
        "services": array(
            obj(
                {
                    "pid": POS,
                    "process_name": LABEL,
                    "process_start_ticks": POS,
                    "endpoints": array(ENDPOINT, minimum=1),
                }
            )
        ),
    }
)
SERVICE_DISCOVERY = obj(
    {
        "command": enum("service discover"),
        "status": enum("discovered", "partial", "error", "interrupted"),
        "completeness": enum("complete", "incomplete"),
        "run_id": {"type": "null"},
        "evidence_dir": {"type": "null"},
        "limitations": array(enum(*LIMITATIONS)),
        "details": nullable(DETAILS),
    }
)
SERVICE_DISCOVERY["allOf"] = [
    {
        "if": {"properties": {"status": {"const": "interrupted"}}},
        "then": {
            "properties": {
                "completeness": {"const": "incomplete"},
                "details": {"type": "null"},
            }
        },
        "else": {"properties": {"details": DETAILS}},
    }
]
