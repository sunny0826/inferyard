"""Public preset and offline result handlers; no report or model calls."""

from dataclasses import asdict, replace

from inferyard.application.types import CommandResult
from inferyard.contracts.context_speed import validate_response
from inferyard.errors import ContractError, EvidenceError, UnsupportedFormat


class NotSpeed(ValueError):
    pass


def read_inputs(root):
    from inferyard.config.context_speed_profile import classify_verified_inputs
    from inferyard.config.plan_inputs import read_frozen_plan
    from inferyard.evidence.storage import local_file
    from inferyard.runtime.batch_state import history

    plan, loaded = read_frozen_plan(local_file(root, "frozen-plan/plan.json"))
    profiles = [
        classify_verified_inputs(plan, item.config.to_dict(), item.bundle.to_dict())
        for item in loaded.values()
    ]
    if not any(profiles):
        raise NotSpeed("context_speed_batch_required")
    runs = history(root, plan, loaded, allow_tool_change=True, full_verification=True)
    if len({d["run"]["trial_id"] for d in runs}) != len(runs):
        raise EvidenceError("context_speed_repeated_trial")
    for data in runs:
        if data["run"]["relation"] == "resume" or len(data["requests"]) != 1:
            raise EvidenceError("context_speed_trial_scope_mismatch")
        if data["requests"][0]["execution_state"] == "not_executed":
            raise EvidenceError("context_speed_not_executed_with_run")
    return plan, loaded, runs


def execute(request):
    if request.command == "plan":
        from inferyard.config.context_speed_plan import freeze

        plan = freeze(request.config, None if request.dry_run else request.out)
        return 0, CommandResult(
            "plan",
            "previewed" if request.dry_run else "frozen",
            "complete",
            evidence_dir=None if request.dry_run else str(request.out),
            limitations=tuple(plan["limitations"]),
            details=plan,
        )
    try:
        from inferyard.analysis.context_speed import project
        from inferyard.analysis.ledger import plan_progress
        from inferyard.application.raw_verification import execute as verify

        verify(replace(request, run=request.batch), "batch")
        plan, loaded, runs = read_inputs(request.batch)
        details = project(request.batch, plan, loaded, runs)
        complete = (
            bool(runs)
            and all(d["manifest_sealed"] for d in runs)
            and all(t["status"] == "complete" for t in plan_progress(plan, runs))
        )
        code = 0 if complete else 3
        result = CommandResult(
            "speed-results",
            "finished" if complete else "partial",
            "complete" if complete else "incomplete",
            evidence_dir=str(request.batch),
            details=details,
        )
    except NotSpeed:
        code, result = error(2, "context_speed_batch_required")
    except UnsupportedFormat:
        code, result = error(2, "unsupported_format")
    except ContractError, EvidenceError, OSError, ValueError, KeyError, TypeError, IndexError:
        code, result = error(4, "context_speed_evidence_invalid")
    response = asdict(result)
    response["limitations"] = list(result.limitations)
    validate_response(response, code)
    return code, result


def error(code, reason):
    return code, CommandResult(
        "speed-results",
        "error",
        details={
            "schema_version": 3,
            "kind": "context_speed_result.v1",
            "read_state": "error",
            "error": {"code": reason, "source_path": None},
        },
    )
