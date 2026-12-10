"""Explicit command dispatch with backends imported only for actual execution."""

import os
from dataclasses import replace
from importlib import import_module

from inferyard.application.types import CommandRequest, CommandResult
from inferyard.errors import ContractError, PreflightError

_ALIASES = {
    "probe": "check", "public package": "public-package", "public plan": "public-plan",
    "extension freeze": "extension-freeze", "extension run": "extension-run",
    "extension replay": "extension-replay",
}

_ROUTES = {
    "speed-results": "context_speed:execute",
    "service discover": "service_discovery:execute",
    "serve prepare": "preparation:execute_serve",
    "matrix run": "matrix:execute",
    "progress": "preparation:execute_progress",
    "memory-check": "memory_check:execute",
    "model acquire": "preparation:execute_model_source",
    "model acquire-polystrata": "preparation:execute_polystrata_model",
    "model resolve": "preparation:execute_model_resolve",
    **dict.fromkeys(
        ("catalog list", "catalog recommend", "catalog verify", "catalog refresh",
         "catalog pending", "catalog plan-matrix", "catalog import-evidence", "catalog add"),
        "catalog_cmd:execute",
    ),
    **dict.fromkeys(("auth login", "auth status", "auth logout", "submit"), "community_cmd:execute"),
    "engine acquire": "preparation:execute_engine_source",
    "engine prepare": "preparation:execute_engine_prepare",
    "engine prepare-polystrata": "preparation:execute_polystrata_prepare",
    "engine prepare-strata": "preparation:execute_strata_prepare",
    "engine prepare-venv": "preparation:execute_engine_prepare_venv",
    "assets scan": "asset_scan:execute",
    "engine check": "engine_check:execute",
    "engine detect": "engine_detect:execute",
    "engine init-installation": "engine_detect:execute",
    **dict.fromkeys(("init", "runtime prepare", "config assets", "config create", "config bind", "config describe"), "preparation:execute_community"),
    **dict.fromkeys(("engine-fit engines", "engine-fit plan", "engine-fit run", "engine-fit compare", "engine-fit verify"), "engine_fit:execute"),
    "verify": "verification:execute",
    "device-check": "device:execute",
    **dict.fromkeys(("extension-freeze", "extension-run", "extension-replay", "extension-check"), "extensions:execute"),
    **dict.fromkeys(
        ("public-plan", "public-config-check", "public-package", "public-check", "rescore", "rescore-check",
         "export", "export-check", "report", "compare-engines", "compare-plan", "compare", "compare-check",
         "repeat-summary", "repeat-check"),
        "reporting:execute",
    ),
    "filter-candidates": "candidates:execute",
    "overhead": "overhead:execute",
    "overhead-check": "overhead:execute",
    "check": "execution:execute",
    "run": "execution:execute",
    "resume": "execution:execute",
}


def default_backend(request: CommandRequest) -> tuple[int, CommandResult]:
    cmd = request.command
    if cmd in _ALIASES:
        code, result = default_backend(replace(request, command=_ALIASES[cmd]))
        return code, replace(result, command=cmd)
    if cmd == "plan" and request.preset:
        return import_module("inferyard.application.context_speed").execute(request)
    if cmd in ("bundles list", "bundles verify"):
        from inferyard.bundles.registry import list_bundles, verify_bundles

        if cmd == "bundles list":
            return 0, CommandResult(cmd, "listed", "complete", details=list_bundles())
        return 0, CommandResult(cmd, "verified", "complete", details=verify_bundles(request.bundle_target))
    if cmd == "prepare-length":
        if os.name == "nt":
            raise PreflightError("windows_phase2_live_not_supported")
        return import_module("inferyard.application.execution").execute(request)
    if cmd == "catalogue":
        from inferyard.registry import catalogue

        return 0, CommandResult("catalogue", "listed", "complete", details=catalogue(request.catalogue_kind))
    if cmd == "plan":
        from inferyard.config.planning import prepare_plan, write_plan

        plan = prepare_plan(request.experiment)[0] if request.dry_run else write_plan(request.experiment, request.out)
        return 0, CommandResult(
            "plan", "previewed" if request.dry_run else "frozen", "complete",
            evidence_dir=None if request.dry_run else str(request.out),
            limitations=tuple(plan["limitations"]), details=plan,
        )
    target = _ROUTES.get(cmd)
    if target is None:
        raise ContractError("command", "unsupported command")
    module_name, attr = target.split(":")
    return getattr(import_module(f"inferyard.application.{module_name}"), attr)(request)
