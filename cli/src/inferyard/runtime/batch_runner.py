"""Serial fixed-plan controller; service changes remain explicit operator actions."""

import os
import sys
from dataclasses import dataclass, replace
from pathlib import Path

from inferyard.analysis.ledger import resume_selection
from inferyard.analysis.scoring import ScoringContext
from inferyard.contracts.comparison_types import JSONRecord
from inferyard.contracts.validation import Document
from inferyard.errors import EvidenceError, PreflightError
from inferyard.evidence.storage import read_json
from inferyard.provenance import tool_source_hash
from inferyard.registry import (
    WINDOWS_BATCH_ADAPTERS,
    adapter_collector_id,
    adapter_factory,
    collector_factory,
    registered_score,
    require_execution_support,
)
from inferyard.runtime.batch_state import (
    bind_service,
    history,
    open_batch,
    remaining_budget,
    require_replaced_service,
)
from inferyard.runtime.history_read import HistoryLoadOptions, load_plan_history
from inferyard.runtime.live_events import emit_live_event
from inferyard.runtime.trial_runner import TrialDependencies, run_trial

__all__ = ["history"]


@dataclass(frozen=True, slots=True)
class BatchOutcome:
    """Domain result of one fixed-plan batch step, before command presentation."""

    code: int
    root: Path
    plan: JSONRecord
    runs: list[JSONRecord]
    state: str
    next_trial: JSONRecord | None = None
    comparison_stop: JSONRecord | None = None


def _next(plan, runs):
    for trial in plan["trials"]:
        attempts = [d for d in runs if d["run"]["trial_id"] == trial["trial_id"]]
        if not attempts:
            return trial, None
        latest = attempts[-1]
        if ("duration" in latest["summary"] and not latest["summary"]["duration"]["window_completed"]) or any(
            r["execution_state"] == "not_executed" for r in latest["requests"]
        ):
            return trial, latest
    return None, None


def _capacity_scan_stopped(plan: JSONRecord, runs: list[JSONRecord]) -> bool:
    return plan["experiment"].get("capacity_stop") == "first_failed_request" and any(
        d["summary"]["stop_reason"] != "plan_finished"
        or any(r["execution_state"] != "completed" for r in d["requests"])
        for d in runs
    )


async def execute_async(request, dependencies: TrialDependencies | None = None) -> BatchOutcome:
    deps = dependencies or TrialDependencies(scorer=registered_score)
    scoring_context, source_identity = ScoringContext(), tool_source_hash()
    resume = request.command == "resume"
    root = request.from_run.parent.parent if resume else request.output_root
    if root is None:
        raise PreflightError("batch_output_root_required")
    root = root.resolve()
    with deps.lock() as lock:
        diagnostic = read_json(root / "batch.json")["diagnostic"] if resume else request.diagnostic
        plan, loaded = open_batch(
            root, None if resume else request.frozen_plan, diagnostic, source_identity=source_identity
        )
        require_execution_support(plan, loaded)
        if os.name == "nt" and dependencies is None and any(
            item.config.to_dict()["engine"]["adapter"] not in WINDOWS_BATCH_ADAPTERS for item in loaded.values()
        ):
            raise PreflightError("windows_phase2_live_not_supported")
        runs, comparison_stop = load_plan_history(
            root, plan, loaded, options=HistoryLoadOptions(source_identity, history)
        )
        if comparison_stop is not None:
            return BatchOutcome(3, root, plan, runs, "comparison_history_stopped", comparison_stop=comparison_stop)
        if _capacity_scan_stopped(plan, runs):
            return BatchOutcome(3, root, plan, runs, "capacity_scan_stopped")
        pending, interrupted = _next(plan, runs)
        if interrupted and "duration" in interrupted["summary"]:
            return BatchOutcome(3, root, plan, runs, "duration_requires_new_window", pending)
        if resume:
            source = next((d for d in runs if d["path"].resolve() == request.from_run.resolve()), None)
            if source is None or request.from_run.parent.resolve() != (root / "runs").resolve():
                raise EvidenceError("resume_source_not_in_batch")
            if pending is None or interrupted is None or source["run"]["run_id"] != interrupted["run"]["run_id"]:
                raise PreflightError("resume_requires_latest_unfinished_run")
            selection = resume_selection(source)
        else:
            source, selection = None, ()
            if pending is None:
                return BatchOutcome(0, root, plan, runs, "finished")
            if interrupted is not None:
                return BatchOutcome(
                    3, root, plan, runs, "resume_required",
                    {"trial_id": pending["trial_id"], "from_run": str(interrupted["path"])},
                )
        workload_id = pending["workload_id"]
        if request.workload_id is not None and request.workload_id != workload_id:
            raise PreflightError("workload_is_not_next_in_frozen_plan")
        base, previous = loaded[workload_id], runs[-1] if runs else None
        same_workload = previous is not None and any(
            t["trial_id"] == previous["run"]["trial_id"] and t["workload_id"] == workload_id
            for t in plan["trials"]
        )
        if source is not None or same_workload:
            config = (source or previous)["config"].copy()
            config["bundle"] = base.config.to_dict()["bundle"]
            base = replace(base, config=Document.parse("config", config))
        bound, binding = bind_service(
            base, request.endpoint_url, request.server_pid, request.api_key_env, request.service_binding_path
        )
        bound_cfg = bound.config.to_dict()
        fresh_process = bound_cfg["execution"].get("require_fresh_process", False)
        if previous is not None and (not same_workload or fresh_process):
            if not request.workload_id or not request.handoff_note or request.server_pid is None:
                return BatchOutcome(
                    3, root, plan, runs, "awaiting_handoff",
                    {
                        "trial_id": pending["trial_id"],
                        "workload_id": workload_id,
                        "required": ["--workload", "--endpoint-url", "--server-pid", "--handoff-note"],
                    },
                )
        if previous is not None:
            binding.update(
                transition=require_replaced_service(previous, bound_cfg, serial_continuation=same_workload),
                cache_state="unknown",
                warmup_count=bound_cfg["execution"]["warmup_count"],
                previous_drain=previous.get("service_drain"),
            )
        binding.update(
            workload_id=workload_id,
            note=request.handoff_note,
            previous_run_id=previous["run"]["run_id"] if previous else None,
        )
        if dependencies is None:
            adapter_name = bound_cfg["engine"]["adapter"]
            deps.adapter = adapter_factory(adapter_name)
            deps.sampler = collector_factory(adapter_collector_id(adapter_name, batch=True))
        selected_trials = (
            [pending] if resume else [
                t for t in plan["trials"]
                if t["workload_id"] == workload_id and t["repeat_index"] >= pending["repeat_index"]
            ]
        )
        if fresh_process:
            selected_trials = selected_trials[:1]
        for trial in selected_trials:
            if (wall := remaining_budget(plan, runs)) <= 0:
                return BatchOutcome(3, root, plan, runs, "budget_exhausted", trial)
            parent = source if resume else next(
                (
                    d for d in reversed(runs)
                    if any(t["trial_id"] == d["run"]["trial_id"] and t["workload_id"] == workload_id for t in plan["trials"])
                ),
                None,
            )
            print(f"trial {trial['repeat_index'] + 1}: {trial['trial_id']}", file=sys.stderr)
            code, data, path = await run_trial(
                plan, trial["trial_id"], bound, root / "runs", parent=parent,
                resume_case_ids=selection, diagnostic=diagnostic,
                recovery_confirm=request.recovery_confirm, recovery_note=request.recovery_note,
                dependencies=deps, host_lock=lock, service_binding=binding,
                wall_budget_seconds=wall, scoring_context=scoring_context, source_identity=source_identity,
            )
            data["path"] = path
            runs.append(data)
            emit_live_event({"kind": "batch_trial_sealed", "trial_id": trial["trial_id"], "completed": len(runs)})
            scoring_partial = (
                code == 3
                and data["summary"]["scope_complete"]
                and data["summary"]["stop_reason"] == "plan_finished"
                and any(r.get("quality_state") == "unscorable" for r in data["requests"])
            )
            if code and not scoring_partial:
                state = "interrupted" if code == 130 else "blocked" if code == 2 else "error"
                return BatchOutcome(code, root, plan, runs, state)
            request = replace(request, recovery_confirm=None, recovery_note=None)
        pending, _ = _next(plan, runs)
        status = "finished" if pending is None else "resumed_subset" if resume else "awaiting_handoff"
        return BatchOutcome(0 if pending is None or resume else 3, root, plan, runs, status, pending)
