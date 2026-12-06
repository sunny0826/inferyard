"""Command results for offline reporting, rescoring, export, public plans and comparison."""

from importlib import import_module

from inferyard.application.types import CommandResult

_SIMPLE_VERIFIERS = {
    "rescore-check": ("inferyard.reporting.rescore", "verify_rescore"),
    "export-check": ("inferyard.reporting.export", "verify_export"),
    "repeat-check": ("inferyard.reporting.repetition_report", "verify_repetition_summary"),
}


def _written(request, status, result):
    return 0, CommandResult(
        request.command,
        status,
        "complete",
        evidence_dir=str(request.out),
        limitations=tuple(result["limitations"]),
        details=result,
    )


def _public_plan(request):
    from inferyard.reporting.public_package import verify_public

    if request.command == "public-config-check":
        from inferyard.config.public_config_check import check_config

        result = check_config(request.run, request.config)
        passed = result["declared_configuration_matches"]
        return (0 if passed else 3), CommandResult(
            request.command,
            "matched" if passed else "mismatch",
            "incomplete",
            details=result,
            limitations=tuple(result["limitations"]),
        )
    from inferyard.config.public_plan import build_reproduction, read_candidate, require_declared_config
    from inferyard.contracts.scoring_version import SCORER_VERSION
    from inferyard.errors import EvidenceError

    verify_public(request.run)
    require_declared_config(request.run, request.config)
    candidate = read_candidate(request.run)
    if candidate.get("reproduction", {}).get("definitions", {}).get("scoring") != SCORER_VERSION:
        raise EvidenceError("public_plan_scorer_source_mismatch")
    result = build_reproduction(request.run, request.config, candidate, request.out)
    return 0, CommandResult(
        request.command, "planned", "incomplete", evidence_dir=str(request.out),
        details=result, limitations=tuple(result["limitations"]),
    )


def execute(request, *, options=None):
    cmd = request.command
    if cmd in _SIMPLE_VERIFIERS:
        mod, fn = _SIMPLE_VERIFIERS[cmd]
        return 0, CommandResult(cmd, "verified", "complete", details=getattr(import_module(mod), fn)(request.run))
    if cmd in ("compare-check", "engine-compare-check") and options is None:
        from inferyard.application.verification import verification_options

        options = verification_options(request)
    if cmd == "report":
        from inferyard.reporting.studio_report import write_studio_report

        document = write_studio_report(request.report_runs or [request.run], request.out)
        return 0, CommandResult(
            cmd, "generated", "complete", evidence_dir=str(request.out),
            limitations=("runs_are_not_pooled", "local_private_report_not_public_export"),
            details={"runs": len(document["runs"]), "report": str(request.out / "studio.json")},
        )
    if cmd == "rescore":
        from inferyard.reporting.rescore import write_rescore

        analysis = write_rescore(
            request.run, request.out,
            scorer_id=request.scorer_id, reason=request.revision_reason, parent_path=request.analysis_path,
        )
        return 0, CommandResult(
            cmd, "rescored", "complete", evidence_dir=str(request.out),
            limitations=tuple(analysis["limitations"]),
            details={"analysis_id": analysis["analysis_id"], "parent_analysis_id": analysis["parent_analysis_id"]},
        )
    if cmd == "export":
        from inferyard.reporting.export import write_export

        return _written(request, "exported", write_export(request.out, run=request.run, analysis_path=request.analysis_path))
    if cmd == "repeat-summary":
        from inferyard.reporting.repetition_report import write_repetition_summary

        return _written(request, "derived", write_repetition_summary(request.run, request.out))
    if cmd in ("public-check", "public-package"):
        from inferyard.reporting.public_package import LIMITS, verify_public, write_public

        is_check = cmd == "public-check"
        res = verify_public(request.run, request.from_run) if is_check else write_public(request.run, request.out)
        return 0, CommandResult(cmd, "verified" if is_check else "exported", "complete", details=res, limitations=tuple(LIMITS))
    if cmd in ("public-plan", "public-config-check"):
        return _public_plan(request)
    if cmd == "compare-plan":
        from inferyard.config.comparison_plan import freeze

        plan = freeze(
            request.left_configs or (), request.right_configs or (), request.bundles or (),
            experiment_id=request.comparison_experiment_id, destination=None if request.dry_run else request.out,
        )
        return 0, CommandResult(
            "compare-plan", "previewed" if request.dry_run else "frozen", "complete",
            evidence_dir=None if request.dry_run else str(request.out),
            limitations=tuple(plan["limitations"]), details=plan,
        )
    if cmd == "compare-check":
        from inferyard.reporting.comparison_report import verify_comparison

        return 0, CommandResult(cmd, "verified", "complete", details=verify_comparison(request.run, source_roots=options.source_roots))
    if cmd == "compare":
        from inferyard.reporting.comparison_report import write_comparison

        return _written(request, "compared", write_comparison(request))
    if cmd == "engine-compare-check":
        from inferyard.reporting.engine_comparison_v2_report import verify

        return 0, CommandResult(cmd, "verified", "complete", details=verify(request.run, options=options))
    if cmd == "compare-engines":
        from inferyard.reporting.engine_comparison_v2_report import write

        return _written(request, "derived", write(request))
    from inferyard.errors import ContractError

    raise ContractError("command", "unsupported command")
