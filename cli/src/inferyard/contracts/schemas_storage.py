"""One sealed manifest and one summary shape across execution modes."""

from inferyard.contracts.schemas_common import (
    BOOL,
    EXECUTION,
    HASH,
    IDENTIFIER,
    LABEL,
    NAT,
    NUMBER,
    PHASE,
    POS,
    STRING_LIST,
    VERSION,
    array,
    enum,
    nullable,
    obj,
)
from inferyard.contracts.schemas_evidence_reference import EVIDENCE_REFERENCE
from inferyard.contracts.schemas_experiment import EXPERIMENT, METRIC_OBSERVATION
from inferyard.contracts.schemas_observation import OBSERVATION
from inferyard.contracts.schemas_summary_metrics import (
    DURATION,
    DURATION_QUALITY,
    FRACTION,
    IDLE_RSS,
    INPUT_LENGTHS,
    PERFORMANCE,
    POSITIONS,
    QUALITY,
    RATE,
    RESOURCES,
    TARGET_CHECK,
)

ENVIRONMENT = obj(
    {
        "cpu_policies": obj(
            {"complete_and_stable": BOOL, "reasons": STRING_LIST, "snapshot_count": NAT}
        ),
        "stable_observed_environment": BOOL,
        "reasons": STRING_LIST,
        "observation_count": NAT,
        "largest_request_gap_ns": nullable(NAT),
        "limitations": STRING_LIST,
        "comparison_eligible": {"type": "boolean", "const": False},
    }
)
SCHEDULE = obj(
    {
        **{
            key: NAT
            for key in (
                "periodic_samples",
                "boundary_samples",
                "work_exceeds_interval_count",
                "boundary_work_ns",
            )
        },
        "max_work_ns": nullable(NAT),
        "max_late_ns": nullable(NAT),
        "overhead_gate": enum("not_verified"),
        "limitations": STRING_LIST,
    }
)
EXTERNAL_CPU = obj(
    {
        "source": LABEL,
        "intervals": array(
            obj(
                {
                    "start_ns": nullable(NAT),
                    "end_ns": NAT,
                    "value_percent": nullable(NUMBER),
                    "missing_reason": nullable(LABEL),
                    "phase": PHASE,
                    "request_id": nullable(IDENTIFIER),
                }
            )
        ),
        "sample_count": NAT,
        "valid_intervals": NAT,
        "observed_max_percent": nullable(NUMBER),
        "comparison_eligible": {"type": "boolean", "const": False},
        "limitations": STRING_LIST,
    }
)
EXTERNAL_REQUESTS = obj(
    {
        "policy": nullable(EXPERIMENT["properties"]["performance_environment"]),
        "requests": array(
            obj(
                {
                    "request_id": nullable(IDENTIFIER),
                    "execution_state": EXECUTION,
                    "covered_ns": NAT,
                    "duration_ns": nullable(NAT),
                    "coverage_ratio": nullable(FRACTION),
                    "observed_max_percent": nullable(NUMBER),
                    "observed_intervals": NAT,
                    "eligible": BOOL,
                    "reasons": STRING_LIST,
                }
            )
        ),
        "all_requests_eligible": BOOL,
        "limitations": STRING_LIST,
    }
)
MEASUREMENT_CONTEXT = obj(
    {
        "environment_qualification": obj(
            {
                "definition": enum("observed_environment_qualification.v1"),
                "eligible": BOOL,
                "reasons": STRING_LIST,
                "request_count": NAT,
                "limitations": STRING_LIST,
            }
        ),
        "external_cpu": EXTERNAL_CPU,
        "external_cpu_requests": EXTERNAL_REQUESTS,
        "environment": ENVIRONMENT,
        "collector_schedule": SCHEDULE,
        "evidence_refs": array(EVIDENCE_REFERENCE),
        "performance_comparison_eligible": {"type": "boolean", "const": False},
    }
)
CACHE = obj(
    {
        "definition": enum("observed_prefix_reuse_sequence.v1"),
        "rows": array(
            obj(
                {
                    "ordinal": nullable(NAT),
                    "request_id": nullable(IDENTIFIER),
                    "phase": PHASE,
                    "case_id": nullable(IDENTIFIER),
                    "execution_state": enum(*EXECUTION["enum"], "unfinished"),
                    "requested_reuse": BOOL,
                    "cached_prompt_tokens": nullable(NAT),
                    "processed_prompt_tokens": nullable(NAT),
                    "reuse_observed": nullable(BOOL),
                    "policy_consistent": nullable(BOOL),
                    "missing_reason": nullable(LABEL),
                    "source": LABEL,
                }
            )
        ),
        **{
            key: NAT
            for key in (
                "planned_formal_requests",
                "started_requests",
                "observed_requests",
                "missing_requests",
            )
        },
        "policy_consistent": nullable(BOOL),
        "initial_no_reuse_observed": nullable(BOOL),
        "comparison_eligible": {"type": "boolean", "const": False},
        "limitations": STRING_LIST,
    }
)

MANIFEST = obj(
    {
        "schema_version": VERSION,
        "evidence_layout_version": {"type": "integer", "const": 2},
        "run_id": IDENTIFIER,
        "sealed": {"type": "boolean", "const": True},
        "files": {
            "type": "object",
            "additionalProperties": obj(
                {
                    "sha256": HASH,
                    "bytes": NAT,
                    "derived": BOOL,
                }
            ),
        },
        "kind": enum("check", "run"),
        "execution_mode": enum("single", "experiment"),
        "origin": enum("measured", "migrated"),
        "experiment_id": IDENTIFIER,
        "trial_id": IDENTIFIER,
    },
    ["schema_version", "run_id", "sealed", "files"],
)
COUNTS = obj(
    {
        "planned": nullable(NAT),
        "executed": NAT,
        "valid_executed": NAT,
        **{key: NAT for key in EXECUTION["enum"]},
        "budget_exhausted": NAT,
        "budget_exhausted_completed": NAT,
        "budget_exhausted_other_diagnostic": NAT,
        "request_limit": POS,
    },
    [
        "planned",
        "executed",
        "valid_executed",
        *EXECUTION["enum"],
        "budget_exhausted",
        "budget_exhausted_completed",
        "budget_exhausted_other_diagnostic",
    ],
)
SUMMARY = obj(
    {
        "schema_version": VERSION,
        "run_id": IDENTIFIER,
        "trial_id": IDENTIFIER,
        "experiment_id": IDENTIFIER,
        "protocol_kind": enum("fixed", "duration"),
        "completeness": enum("complete", "incomplete"),
        "scope_complete": BOOL,
        "evidence_complete": BOOL,
        "stop_reason": LABEL,
        "execution_parameters": obj(
            {
                "request_timeout_seconds": {"type": "number", "exclusiveMinimum": 0},
                "output_budget_tokens": POS,
            }
        ),
        "counts": COUNTS,
        "completion_rate": RATE,
        "quality": {"oneOf": [QUALITY, DURATION_QUALITY]},
        "performance": PERFORMANCE,
        "limitations": STRING_LIST,
        "metric_observations": array(METRIC_OBSERVATION),
        "resources": RESOURCES,
        "input_target_check": TARGET_CHECK,
        "input_lengths": INPUT_LENGTHS,
        "measurement_context": MEASUREMENT_CONTEXT,
        "duration": DURATION,
        "idle_rss": IDLE_RSS,
        "positions": POSITIONS,
        "cache_observations": CACHE,
    },
    [
        "schema_version",
        "run_id",
        "trial_id",
        "experiment_id",
        "protocol_kind",
        "completeness",
        "scope_complete",
        "evidence_complete",
        "stop_reason",
        "execution_parameters",
        "counts",
        "completion_rate",
        "quality",
        "performance",
        "limitations",
        "metric_observations",
        "resources",
        "input_target_check",
        "input_lengths",
        "measurement_context",
    ],
)

MANIFEST["properties"]["engine_observation"] = OBSERVATION
SUMMARY["properties"]["engine_observation"] = OBSERVATION
