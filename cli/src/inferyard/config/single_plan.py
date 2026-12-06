"""Compile single-service execution into the same frozen trial contract."""

import hashlib
import uuid

from inferyard import SCHEMA_VERSION
from inferyard.config.comparison_plan_safety import comparison_overhead
from inferyard.config.planning import (
    DEFAULT_DEFINITION_VERSIONS,
    FIXED_SERIAL_EXECUTION,
    compile_plan,
)
from inferyard.contracts.validation import Document, json_bytes, validated_dict


def local_safety(safety):
    return {**safety, "max_external_cpu_percent": None}


def _doc_and_sha(kind: str, value):
    sha = value.sha256() if type(value) is Document and value.kind == kind else None
    parsed = validated_dict(kind, value)
    return parsed, sha or hashlib.sha256(json_bytes(parsed)).hexdigest()


def compile_single_plan(config, bundle, *, experiment_id=None):
    """Freeze an in-memory single workload before any service request is sent."""
    config, config_sha = _doc_and_sha("config", config)
    bundle, bundle_sha = _doc_and_sha("bundle", bundle)
    count, timeout = len(bundle["cases"]), config["execution"]["timeout_seconds"]
    overhead = comparison_overhead(config, count)
    workload = {
        "workload_id": "single",
        "purpose": "performance" if bundle.get("task_protocol") == "performance" else "quality",
        "config": {"path": "config.frozen.json", "sha256": config_sha},
        "bundle": {"path": "bundle.json", "sha256": bundle_sha},
        "protocol": {"kind": "fixed", "case_ids": [c["case_id"] for c in bundle["cases"]]},
        "repeats": 1,
        "timeout_seconds": timeout,
        "overhead_budget_seconds": overhead,
        "input_target_tokens": None,
        "output_budget_tokens": config["generation"]["max_tokens"],
    }
    return compile_plan(
        {
            "schema_version": SCHEMA_VERSION,
            "experiment_id": experiment_id or "single-" + uuid.uuid4().hex,
            "name": "Single service measurement",
            "definition_versions": dict(DEFAULT_DEFINITION_VERSIONS),
            "execution": dict(FIXED_SERIAL_EXECUTION),
            "comparison": {"mode": "side-by-side", "factor": None},
            **({"safety": local_safety(config["safety"])} if config.get("definition") == "local-engine-config.v1" else {}),
            **(
                {"environment_admission": config["conditions"]["environment_admission"]}
                if "environment_admission" in config["conditions"]
                else {}
            ),
            "budget": {
                "max_requests": count,
                "max_wall_seconds": count * timeout + overhead,
                "min_disk_bytes": config["output"]["min_disk_bytes"],
                "min_available_memory_bytes": config["output"]["min_available_memory_bytes"],
            },
            "workloads": [workload],
        }
    )
