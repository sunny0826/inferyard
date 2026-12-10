"""Discovery, bundles, verification, reporting, comparison, export and public command registration."""

from __future__ import annotations

from pathlib import Path
from typing import TYPE_CHECKING

from inferyard.cli.commands import add_dry_run_or_out, add_out, add_sub

if TYPE_CHECKING:
    import argparse

    type _SubParsers = argparse._SubParsersAction[argparse.ArgumentParser]


def _add_discovery_commands(commands: _SubParsers) -> None:
    bundle_actions = commands.add_parser("bundles", help="list or verify benchmark bundles").add_subparsers(required=True)
    add_sub(bundle_actions, "list", "bundles list", "list registered benchmark bundles and metadata")
    add_sub(
        bundle_actions, "verify", "bundles verify",
        "verify registered benchmarks/ or a local bundle JSON file/directory",
    ).add_argument(
        "bundle_target", nargs="?", type=Path, default=None,
        help="optional local bundle JSON file or directory; omit to verify benchmarks/",
    )

    progress = commands.add_parser("progress", help="read onboarding progress without writing files")
    progress.add_argument("--workspace", type=Path, required=True)
    progress.add_argument("--results", dest="results_root", type=Path)
    progress.add_argument("--reports", dest="reports_root", type=Path)

    memory = commands.add_parser("memory-check", help="inspect macOS/Windows process memory")
    memory.add_argument("--protect-pid", type=int, action="append", dest="protect_pids")
    add_out(memory, required=False, help="save diagnostic JSON to a new directory")

    device = commands.add_parser("device-check", help="inspect macOS/Linux/Windows hardware (human output by default)")
    device.add_argument("--models-root", action="append", type=Path, dest="models_roots")
    device.add_argument("--no-models-roots", action="store_true", dest="no_models_roots", help="skip default models scan roots")
    device.add_argument("--disk-path", type=Path, dest="disk_path", help="inspect free disk space for this path")
    device.add_argument("--model", type=Path, dest="model_path", help="inspect an existing local GGUF")
    add_out(device, required=False, help="save JSON to a new directory, including blocked results")
    fmt = device.add_mutually_exclusive_group()
    fmt.add_argument("--format", choices=("human", "json"), default="human", dest="device_format", help="stdout format (default: human)")
    fmt.add_argument("--json", action="store_const", const="json", dest="device_format", help="Machine-readable JSON output; alias for --format json")

    commands.add_parser("catalogue", help="list methods or proposed metric definitions").add_argument(
        "--kind", dest="catalogue_kind", choices=("methods", "metrics", "components"), required=True
    )


def _add_reporting_commands(commands: _SubParsers) -> None:
    plan = commands.add_parser("plan", help="preview or freeze an offline experiment plan")
    source = plan.add_mutually_exclusive_group(required=True)
    source.add_argument("--experiment", type=Path)
    source.add_argument("--preset", choices=("context-speed",))
    plan.add_argument("--config", type=Path)
    add_dry_run_or_out(plan)

    verify = commands.add_parser("verify", help="verify an existing offline artifact")
    verify.add_argument("--path", dest="run", type=Path, required=True)
    verify.add_argument("--source-run", dest="from_run", type=Path)
    verify.add_argument("--config", type=Path)
    verify.add_argument("--target-run", type=Path)
    verify.add_argument("--source-root", dest="source_roots", action="append", metavar="OLD=NEW")

    commands.add_parser("speed-results", help="read verified long-context speed evidence").add_argument(
        "--batch", type=Path, required=True
    )

    repeats = commands.add_parser("repeat-summary", help="derive frozen repeat consistency offline")
    repeats.add_argument("--run", type=Path, required=True)
    add_out(repeats)

    report = commands.add_parser("report", help="write saved trials as one Studio JSON")
    report.add_argument("--runs", dest="report_runs", nargs="+", type=Path, required=True)
    add_out(report)

    rescore = commands.add_parser("rescore", help="rescore saved answers into a separate analysis")
    rescore.add_argument("--run", type=Path, required=True)
    add_out(rescore)
    rescore.add_argument("--scorer", dest="scorer_id", required=True)
    rescore.add_argument("--reason", dest="revision_reason", required=True)
    rescore.add_argument("--parent-analysis", dest="analysis_path", type=Path)

    export = commands.add_parser("export", help="export analysis as JSON, CSV and Markdown")
    exp_source = export.add_mutually_exclusive_group(required=True)
    exp_source.add_argument("--run", type=Path)
    exp_source.add_argument("--analysis", dest="analysis_path", type=Path)
    add_out(export)


def _add_comparison_commands(commands: _SubParsers) -> None:
    pub_actions = commands.add_parser("public", help="package or plan a public candidate offline").add_subparsers(
        dest="public_action", required=True
    )
    for name, help_text, needs_cfg in (
        ("package", "create a redacted local candidate summary", False),
        ("plan", "freeze all repeats of a public candidate offline", True),
    ):
        sub = add_sub(pub_actions, name, f"public {name}", help_text)
        sub.add_argument("--run", type=Path, required=True)
        add_out(sub)
        if needs_cfg:
            sub.add_argument("--config", type=Path, required=True)

    comparison = commands.add_parser("compare", help="compare frozen trial evidence offline")
    comparison.add_argument("--left", type=Path, required=True)
    comparison.add_argument("--right", type=Path, required=True)
    add_out(comparison)
    comparison.add_argument("--left-overhead", type=Path)
    comparison.add_argument("--right-overhead", type=Path)
    comparison.add_argument("--mode", dest="comparison_mode", choices=("model", "config", "side-by-side", "engine"))

    engines = commands.add_parser("compare-engines", help="derive engine-comparison.v2 from one plan and batch")
    engines.add_argument("--plan", dest="frozen_plan", type=Path, required=True)
    engines.add_argument("--batch", type=Path, required=True)
    add_out(engines)

    comp_plan = commands.add_parser("compare-plan", help="freeze one six-block engine comparison plan offline")
    comp_plan.add_argument("--left-config", dest="left_configs", type=Path, action="append", required=True)
    comp_plan.add_argument("--right-config", dest="right_configs", type=Path, action="append", required=True)
    comp_plan.add_argument("--bundle", dest="bundles", action="append", help="bundle name or path per side; defaults to zh-core")
    comp_plan.add_argument("--experiment-id", dest="comparison_experiment_id")
    add_dry_run_or_out(comp_plan)

    candidates = commands.add_parser("filter-candidates", help="filter saved trials by explicit metric thresholds")
    candidates.add_argument("--spec", dest="filter_spec", type=Path, required=True)
    add_out(candidates)


def _add_community_commands(commands: _SubParsers) -> None:
    auth = commands.add_parser("auth", help="manage Local AI Club GitHub OAuth account")
    auth_actions = auth.add_subparsers(dest="auth_action", required=True)
    login = auth_actions.add_parser("login", help="sign in with GitHub via browser loopback PKCE")
    login.set_defaults(command="auth login")
    login.add_argument("--timeout-seconds", dest="timeout_seconds", type=float, default=180.0)
    status = auth_actions.add_parser("status", help="show active community account status")
    status.set_defaults(command="auth status")
    logout_p = auth_actions.add_parser("logout", help="remove stored local community credentials")
    logout_p.set_defaults(command="auth logout")

    submit = commands.add_parser("submit", help="submit a sealed benchmark run to Local AI Club")
    submit.set_defaults(command="submit")
    submit.add_argument("--run", type=Path, required=True, help="sealed run directory containing manifest.json")
    submit.add_argument("--artifact-id", dest="catalog_artifact_id", help="optional catalog artifact_id override")
    submit.add_argument("--visibility", dest="submit_visibility", choices=("public", "anonymous"), default="public")
    submit.add_argument("--note", dest="submit_note", default="", help="optional private environment note (<=280 chars)")
    submit.add_argument("--models-dir", dest="catalog_models_dir", type=Path)
    submit.add_argument("--dry-run", action="store_true", help="preview sanitized community-submission.v1 without uploading")


def add_commands(commands: _SubParsers) -> None:
    _add_discovery_commands(commands)
    _add_reporting_commands(commands)
    _add_comparison_commands(commands)
    _add_community_commands(commands)
