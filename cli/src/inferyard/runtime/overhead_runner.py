"""Execute a bounded ABBA preflight through the normal trial lifecycle."""

import asyncio
import hashlib
import time
from dataclasses import replace
from importlib import import_module

from inferyard import SCHEMA_VERSION
from inferyard.contracts.validation import json_bytes
from inferyard.errors import EvidenceError
from inferyard.evidence.journal import trial_for
from inferyard.evidence.storage import atomic_bytes, sha256_file
from inferyard.platforms.boundary_observer import BoundaryOnlySampler
from inferyard.platforms.environment_observer import EnvironmentOnlySampler
from inferyard.platforms.resources import ResourceSampler, resource_collector_id
from inferyard.platforms.telemetry import Sampler
from inferyard.provenance import tool_source_hash
from inferyard.registry import adapter_factory
from inferyard.runtime.overhead_binding import (
    ORDER,
    assess_overhead,
    bind_target,
    freeze_protocol,
    sealed_observation,
    validate_protocol,
    workload_identity,
)
from inferyard.runtime.trial_runner import TrialDependencies, run_trial


class ResourceOffSampler(Sampler):
    """Disable periodic resource/environment sampling and boundary collection."""

    def __init__(self, store, config):
        super().__init__(store, config)
        store.observe(
            "collector",
            {"schema_version": SCHEMA_VERSION, "collector": "resource_off", "scope": "periodic_and_boundary_collection_disabled"},
            stage="prepare",
        )

    def collect(self, pid, ticks):
        return []

    async def run(self):
        while not self.stopped:
            await asyncio.sleep(self.config["telemetry"]["interval_ms"] / 1000)


def request_projection(row, *, first_events=False, engine_rates=False, block_gaps=False):
    left, right = row.get("t_send_ns"), row.get("t_terminal_ns")
    payload = {k: row.get(k) for k in ("content", "reasoning", "completion_tokens", "token_source", "token_scope")}
    known = (
        type(row.get("completion_tokens")) is int
        and row["completion_tokens"] >= 0
        and bool(row.get("token_source"))
        and bool(row.get("token_scope"))
    )
    result = {
        "case_id": row["case_id"],
        "execution_state": row["execution_state"],
        "duration_ns": right - left if left is not None and right is not None else None,
        "output_identity": hashlib.sha256(json_bytes(payload)).hexdigest() if known else None,
    }
    for enabled, field, mod_name in (
        (first_events, "first_event_ns", "first_event_overhead"),
        (engine_rates, "engine_rates", "engine_overhead"),
        (block_gaps, "block_gaps", "block_overhead"),
    ):
        if enabled:
            result[field] = import_module(f"inferyard.analysis.{mod_name}").projection(row)
    return result


def _project_requests(rows, protocol):
    return [
        request_projection(
            r,
            first_events="first_event_contract" in protocol,
            engine_rates="engine_rate_contract" in protocol,
            block_gaps="block_gap_contract" in protocol,
        )
        for r in rows
    ]


async def run_overhead(
    plan, trial_id, loaded, output_root, *, tolerance_ratio, max_wall_seconds,
    dependencies=None, common_observer=False, boundary_observer=False,
    first_event_tolerance_ratio=None, engine_rate_tolerance_ratio=None, block_gap_tolerance_ms=None,
):
    """New output directory required; interruption never retries a slot implicitly."""
    from inferyard.analysis.scoring import ScoringContext

    source_identity, scoring_context = tool_source_hash(), ScoringContext()
    config, bundle = loaded.config.to_dict(), loaded.bundle.to_dict()
    deps = dependencies or TrialDependencies(adapter=adapter_factory(config["engine"]["adapter"]))
    trial = trial_for(plan, trial_id)
    workload = next(w for w in plan["experiment"]["workloads"] if w["workload_id"] == trial["workload_id"])
    if workload["protocol"]["kind"] != "fixed":
        raise EvidenceError("overhead_requires_fixed_workload")
    protocol = freeze_protocol(
        case_ids=trial["case_order"], interval_ms=config["telemetry"]["interval_ms"],
        tolerance_ratio=tolerance_ratio, max_wall_seconds=max_wall_seconds,
        config_sha256=hashlib.sha256(json_bytes(config)).hexdigest(),
        bundle_sha256=hashlib.sha256(json_bytes(bundle)).hexdigest(),
        tool_source_sha256=source_identity, common_observer=common_observer,
        boundary_observer=boundary_observer, first_event_tolerance_ratio=first_event_tolerance_ratio,
        engine_rate_tolerance_ratio=engine_rate_tolerance_ratio,
        block_gap_tolerance_ms=block_gap_tolerance_ms, resource_collector=resource_collector_id(),
    )
    output_root.mkdir(parents=True, exist_ok=False)
    atomic_bytes(output_root / "protocol.json", json_bytes(protocol))
    trials: list[dict] = []
    atomic_bytes(output_root / "trials.json", json_bytes(trials))
    code, began = 0, time.monotonic()
    off_sampler = BoundaryOnlySampler if boundary_observer else EnvironmentOnlySampler if common_observer else ResourceOffSampler
    try:
        with deps.lock() as lock:
            for index, mode in enumerate(ORDER):
                if (remaining := max_wall_seconds - (time.monotonic() - began)) <= 0:
                    break
                local_deps = replace(deps, sampler=ResourceSampler if mode == "on" else off_sampler)
                code, data, path = await run_trial(
                    plan, trial_id, loaded, output_root / f"{index + 1:02}-{mode}",
                    diagnostic=True, dependencies=local_deps, host_lock=lock,
                    wall_budget_seconds=remaining, source_identity=source_identity,
                    scoring_context=scoring_context,
                )
                trials.append({
                    "mode": mode, "protocol_sha256": protocol["protocol_sha256"],
                    "run_id": data["run"]["run_id"],
                    "completed": code == 0 and data["summary"]["stop_reason"] == "plan_finished",
                    "path": str(path.relative_to(output_root)),
                    "manifest_sha256": sha256_file(path / "manifest.json"),
                    "requests": _project_requests(data["requests"], protocol),
                })
                atomic_bytes(output_root / "trials.json", json_bytes(trials), overwrite=True)
                if code != 0:
                    break
    finally:
        result = assess_overhead(protocol, trials)
        result.update(execution_exit_code=code, elapsed_seconds=time.monotonic() - began, performance_comparison_eligible=False)
        atomic_bytes(output_root / "result.json", json_bytes(result))
    return result


def read_overhead(root, *, target=None, target_data=None, legacy_source_binding=False):
    """Recompute from sealed trials; do not trust cached request projections/results."""
    from inferyard.analysis.ledger import read_trial
    from inferyard.analysis.overhead_environment import assess_environments, environment_record
    from inferyard.evidence.storage import local_file, read_json
    from inferyard.evidence.trial_evidence import TrialEvidence, verify_reference

    protocol = read_json(local_file(root, "protocol.json"))
    validate_protocol(protocol)
    index = read_json(local_file(root, "trials.json"))
    trials, seen, environments, arm_identity, arm_tool_version = [], set(), [], None, None
    off_collector = {
        "collector_overhead_abba.v2": "environment-only.v1",
        "collector_overhead_abba.v3": "boundary-only.v1",
    }.get(protocol["kind"], "resource_off")
    is_v3 = protocol["kind"] == "collector_overhead_abba.v3"
    for entry in index:
        path, metadata = local_file(root, entry["path"]), {}
        data = read_trial(path, metadata=metadata)
        evidence = metadata["evidence"]
        if target is not None:
            environments.append(environment_record(path, data, require_boundary=is_v3, reads=evidence))
        identity = workload_identity(data)
        if arm_identity is not None and identity != arm_identity:
            raise EvidenceError("overhead_arm_workload_mismatch")
        arm_identity = identity
        tool_version = data["run"].get("tool_version")
        if not tool_version or (arm_tool_version is not None and tool_version != arm_tool_version):
            raise EvidenceError("overhead_tool_mismatch")
        arm_tool_version = tool_version
        if data["config"]["telemetry"]["interval_ms"] != protocol["interval_ms"]:
            raise EvidenceError("overhead_interval_mismatch")
        run_id = data["run"]["run_id"]
        if run_id in seen or run_id != entry["run_id"]:
            raise EvidenceError("overhead_duplicate_or_mismatched_run")
        seen.add(run_id)
        if sha256_file(path / "manifest.json") != entry["manifest_sha256"]:
            raise EvidenceError("overhead_manifest_mismatch")
        if data["run"].get("tool_source_sha256") != protocol["tool_source_sha256"]:
            raise EvidenceError("overhead_tool_mismatch")
        for name in ("config", "bundle"):
            verify_reference(path, evidence.input_reference(name), reads=evidence)
            if evidence.input_digest(name) != protocol[name + "_sha256"]:
                raise EvidenceError("overhead_frozen_input_mismatch")
        collector = sealed_observation(evidence, "collector")
        if is_v3 and sealed_observation(evidence, "boundary_observer") != protocol["boundary_observer"]:
            raise EvidenceError("overhead_boundary_observer_mismatch")
        if protocol["kind"] == "collector_overhead_abba.v2" and sealed_observation(evidence, "observer") != protocol["observer"]:
            raise EvidenceError("overhead_observer_mismatch")
        mode = "off" if collector["collector"] == off_collector else "on"
        if collector["collector"] not in (off_collector, protocol.get("resource_collector", "linux-resource.v2")) or mode != entry["mode"]:
            raise EvidenceError("overhead_collector_mismatch")
        if (mode == "off" and data["samples"]) or (mode == "on" and not data["samples"]):
            raise EvidenceError("overhead_off_arm_has_samples" if mode == "off" else "overhead_on_arm_missing_samples")
        trials.append({
            **entry,
            "completed": data["summary"]["stop_reason"] == "plan_finished",
            "requests": _project_requests(data["requests"], protocol),
        })
    result = assess_overhead(protocol, trials)
    result["performance_comparison_eligible"] = False
    if target is not None:
        metadata = {}
        data = target_data if target_data is not None else read_trial(target, metadata=metadata)
        evidence = metadata["evidence"] if metadata else TrialEvidence(target)
        result["target_binding"] = bind_target(
            target, data, protocol, arm_identity, trials[0]["requests"] if trials else [],
            result, sealed_observation(evidence, "collector"),
            reads=evidence, arm_tool_version=arm_tool_version, legacy_source_binding=legacy_source_binding,
        )
        result["environment_binding"] = assess_environments(
            environments, environment_record(target, data, require_boundary=is_v3, reads=evidence)
        )
    return result
