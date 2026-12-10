"""Unattended multi-trial matrix plan and node summary contracts."""

from inferyard.contracts.schemas_common import BOOL, LABEL, NAT, POS, array, enum, nullable, obj
from inferyard.contracts.schemas_services import SERVE_FAMILIES

SLUG = {"type": "string", "pattern": r"^[A-Za-z0-9][A-Za-z0-9_.-]{0,63}$"}
BUNDLE_ID = {"type": "string", "pattern": r"^[A-Za-z0-9._-]{1,128}$"}
GIB = {"type": "number", "minimum": 0}
RATE = {"type": "number", "minimum": 0}

PREFLIGHT = obj(
    {
        "min_available_ram_gib": GIB,
        "min_free_vram_gib": GIB,
        "forbid_processes": array(LABEL),
    },
    [],
)

MATRIX_GROUP = obj(
    {
        "id": SLUG,
        "engines": array(
            obj({"name": LABEL, "path": LABEL, "family": enum(*SERVE_FAMILIES)}, ["name", "path"]),
            1,
        ),
        "models": array(obj({"name": LABEL, "path": LABEL}), 1),
        "context_sizes": array(POS, 1),
        "variants": array(obj({"label": SLUG, "args": array(LABEL)}), 1),
        "gpu_layers": {"type": "integer", "minimum": -1},
        "min_speed_tps": {"type": "number", "exclusiveMinimum": 0},
        "preflight": PREFLIGHT,
    },
    ["id", "engines", "models", "context_sizes"],
)

MATRIX_PLAN = obj(
    {
        "run_id": SLUG,
        "node": LABEL,
        "expected_version": LABEL,
        "suite": BUNDLE_ID,
        "reasoning_mode": enum("off", "on"),
        "smoke": obj(
            {"suite": BUNDLE_ID, "min_pass_rate": {"type": "number", "minimum": 0, "maximum": 1}}
        ),
        "preflight": PREFLIGHT,
        "groups": array(MATRIX_GROUP, 1),
    },
    ["run_id", "node", "suite", "groups"],
)

TRIAL_STATUS = ("pending", "running", "done", "failed", "smoke_blocked")

MATRIX_TRIAL = obj(
    {
        "trial_id": LABEL,
        "group": SLUG,
        "engine": LABEL,
        "model": LABEL,
        "context_size": POS,
        "variant": SLUG,
        "extra_args": array(LABEL),
        "suite": BUNDLE_ID,
        "status": enum(*TRIAL_STATUS),
        "reason": nullable(LABEL),
        "passed": nullable(NAT),
        "total": nullable(NAT),
        "decode_tokens_per_second": nullable(RATE),
        "output_tokens_per_second": nullable(RATE),
        "speed_metric": nullable(enum("decode_tokens_per_second", "output_tokens_per_second")),
        "below_speed_floor": nullable(BOOL),
        "peak_rss_bytes": nullable(RATE),
        "run_path": nullable(LABEL),
    }
)

MATRIX_SMOKE = obj(
    {
        "engine": LABEL,
        "model": LABEL,
        "suite": BUNDLE_ID,
        "status": enum("passed", "failed"),
        "reason": nullable(LABEL),
        "passed": nullable(NAT),
        "total": nullable(NAT),
        "run_path": nullable(LABEL),
    }
)

MATRIX_SUMMARY = obj(
    {
        "run_id": SLUG,
        "node": LABEL,
        "platform": LABEL,
        "inferyard_version": LABEL,
        "reasoning_mode": enum("off", "on"),
        "status": enum("complete", "partial", "blocked"),
        "blocked_reason": nullable(LABEL),
        "studio_report": nullable(LABEL),
        "started_at": LABEL,
        "finished_at": LABEL,
        "smoke": array(MATRIX_SMOKE),
        "trials": array(MATRIX_TRIAL),
    },
    [
        "run_id",
        "node",
        "platform",
        "inferyard_version",
        "status",
        "blocked_reason",
        "studio_report",
        "started_at",
        "finished_at",
        "smoke",
        "trials",
    ],
)
