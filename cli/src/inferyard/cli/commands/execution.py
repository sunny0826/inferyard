"""Execution, overhead, length, extension, engine-fit, matrix and service command registration."""

import argparse
from pathlib import Path

from inferyard.cli.commands import add_json_flag, add_out, add_sub
from inferyard.contracts.engine_profiles import DIAGNOSTIC_ENGINES as ENGINES


def _add_engine_fit(commands) -> None:
    actions = commands.add_parser(
        "engine-fit", help="plan, run and compare local inference engine diagnostics"
    ).add_subparsers(dest="fit_action", required=True)
    add_sub(actions, "engines", "engine-fit engines", "list engine capabilities and requirements offline")

    plan = add_sub(actions, "plan", "engine-fit plan", "freeze a local model directory or single GGUF")
    plan.add_argument("--model", dest="model_path", type=Path, required=True)
    plan.add_argument("--engines", dest="fit_engines", nargs="+", choices=ENGINES)
    plan.add_argument("--prompts", dest="fit_prompts", type=Path)
    plan.add_argument("--max-tokens", dest="fit_max_tokens", type=int, default=128)
    plan.add_argument("--request-timeout", dest="fit_timeout", type=float, default=60.0)
    plan.add_argument("--repetitions", dest="fit_repetitions", type=int, default=1)
    memory = plan.add_mutually_exclusive_group()
    memory.add_argument("--min-free-memory-mib", dest="fit_min_memory_mib", type=int, default=512)
    memory.add_argument(
        "--skip-memory-stop", dest="fit_memory_stop_override_reason", metavar="REASON",
        help="freeze a reason to disable memory stopping; still collect memory and missing reasons",
    )
    add_out(plan)

    run = add_sub(actions, "run", "engine-fit run", "diagnose an externally started Linux/macOS service")
    run.add_argument("--plan", dest="frozen_plan", type=Path, required=True)
    run.add_argument("--engine", dest="fit_engine", choices=ENGINES, required=True)
    run.add_argument("--endpoint-url", required=True)
    run.add_argument("--server-pid", type=int, required=True)
    run.add_argument("--served-model", dest="fit_served_model", required=True)
    run.add_argument("--api-key-env")
    run.add_argument("--lms-path", dest="fit_lms_path", type=Path)
    run.add_argument("--models-root", dest="fit_models_root", type=Path)
    run.add_argument("--recovery-confirm")
    run.add_argument("--recovery-note")
    add_out(run)

    compare = add_sub(actions, "compare", "engine-fit compare", "compare sealed diagnostics offline")
    compare.add_argument("--runs", dest="report_runs", nargs="+", type=Path, required=True)
    add_out(compare)

    add_sub(actions, "verify", "engine-fit verify", "verify diagnostic or comparison evidence offline").add_argument(
        "--path", dest="run", type=Path, required=True
    )


def add_commands(commands) -> None:
    probe = commands.add_parser("probe", help="probe the service and save diagnostic evidence")
    probe.add_argument("--config", required=True, type=Path)

    run = commands.add_parser("run", help="execute a serial measurement")
    origin = run.add_mutually_exclusive_group(required=True)
    origin.add_argument("--config", type=Path)
    origin.add_argument("--rerun-from", dest="from_run", type=Path)
    origin.add_argument("--plan", dest="frozen_plan", type=Path)
    run.add_argument("--diagnostic", action="store_true")
    run.add_argument("--output-root", type=Path)

    resume = commands.add_parser("resume", help="execute only unexecuted cases from a saved run")
    resume.add_argument("--from-run", type=Path, required=True)
    for cmd in (run, resume):
        cmd.add_argument("--workload", dest="workload_id")
        cmd.add_argument("--handoff-note")
        cmd.add_argument("--service-binding", dest="service_binding_path", type=Path)
        cmd.add_argument("--endpoint-url")
        cmd.add_argument("--server-pid", type=int)
        cmd.add_argument("--api-key-env")
    for cmd in (probe, run, resume):
        cmd.add_argument("--recovery-confirm")
        cmd.add_argument("--recovery-note")

    oh = commands.add_parser("overhead", help="run a frozen diagnostic ABBA collector preflight")
    oh.add_argument("--plan", dest="frozen_plan", type=Path, required=True)
    oh.add_argument("--trial", dest="trial_id", required=True)
    oh.add_argument("--tolerance-ratio", type=float, required=True)
    oh.add_argument("--first-event-tolerance-ratio", type=float)
    oh.add_argument("--engine-rate-tolerance-ratio", type=float)
    oh.add_argument("--block-gap-tolerance-ms", type=float)
    oh.add_argument("--max-wall-seconds", type=float, required=True)
    oh.add_argument("--output-root", type=Path, required=True)
    obs = oh.add_mutually_exclusive_group()
    obs.add_argument("--common-observer", action="store_true", help="keep environment observer in both arms; measures incremental resource cost only")
    obs.add_argument("--boundary-observer", action="store_true", help="use outside-request guards in both arms; disable all in-request sampling in off arms")

    length = commands.add_parser("prepare-length", help="construct measured model-specific performance text")
    length.add_argument("--config", type=Path, required=True)
    length.add_argument("--spec", dest="length_spec", type=Path, required=True)
    length.add_argument("--endpoint-url")
    length.add_argument("--server-pid", type=int)
    add_out(length)

    ext_actions = commands.add_parser("extension", help="freeze, run or replay an extension protocol").add_subparsers(
        dest="extension_action", required=True
    )
    for action, spec_flag in (("freeze", "--spec"), ("run", "--plan"), ("replay", "--packet")):
        cmd = add_sub(ext_actions, action, f"extension {action}", f"{action} the separate extension protocol")
        cmd.add_argument(spec_flag, dest="extension_spec", type=Path, required=True)
        add_out(cmd)
        if action != "replay":
            cmd.add_argument("--config", type=Path, required=True)

    _add_engine_fit(commands)

    matrix_run = add_sub(
        commands.add_parser("matrix", help="run an unattended engine × model × configuration matrix on this machine").add_subparsers(required=True),
        "run", "matrix run", "execute a matrix plan: preflight, smoke gate, trials, verified Studio report",
    )
    matrix_run.add_argument("--plan", dest="matrix_plan", type=Path, required=True)
    add_out(matrix_run, help="new directory, or the same one to resume")
    add_json_flag(matrix_run)

    add_sub(
        commands.add_parser("service", help="inspect existing local services").add_subparsers(required=True),
        "discover", "service discover", "discover loopback listeners; GET /health and /v1/models (2s each)",
    )

    join = commands.add_parser("join", help="pair this machine with an InferYard Studio hub")
    join.set_defaults(command="join")
    join.add_argument("pair_code", nargs="?", metavar="CODE", help="six-digit one-time pairing code")
    join.add_argument("--code", dest="code", help="six-digit one-time pairing code")
    join.add_argument("--hub", dest="hubs", action="append", help="optional Studio hub host:port")
    join.add_argument("--ca-sha256", help="optional pinned root CA SPKI SHA-256 fingerprint")
    join.add_argument("--discover-port", type=int, help=argparse.SUPPRESS)
    join.add_argument("--state-dir", type=Path, help="node credential and runtime state directory")
    join.add_argument("--no-autostart", action="store_true")
    join.add_argument("--source-hint", choices=("Tailscale", "LAN", "SSH"))
    add_json_flag(join)

    actions = commands.add_parser("agent", help="run or manage the paired InferYard node agent").add_subparsers(required=True)
    run = actions.add_parser("run", help="run the resident mTLS control agent")
    run.set_defaults(command="agent run")
    run.add_argument("--state-dir", type=Path, help="node credential and runtime state directory")
    run.add_argument("--hub", dest="hubs", action="append")
    add_json_flag(run)
    for name in ("install-autostart", "uninstall-autostart"):
        action = actions.add_parser(name, help=f"{name.replace('-', ' ')} for this user")
        action.set_defaults(command=f"agent {name}")
        action.add_argument("--state-dir", type=Path, help="node credential and runtime state directory")
        add_json_flag(action)

    worker = commands.add_parser("worker", help="run a persistent pre-warmed CLI worker over stdio or a local Unix socket")
    mode = worker.add_mutually_exclusive_group(required=True)
    mode.add_argument("--stdio", action="store_true", help="communicate via newline-delimited JSON frames over stdin/stdout")
    mode.add_argument("--daemon-sock", type=Path, help="listen as an auto-expiring local warm daemon on a private Unix socket")
    worker.add_argument("--idle-timeout", type=float, default=180.0, help="idle timeout in seconds for --daemon-sock mode (default: 180)")

    mcp = commands.add_parser("mcp", help="serve matrix tools to a local agent over MCP (stdio JSON-RPC)")
    mcp.set_defaults(command="mcp")
