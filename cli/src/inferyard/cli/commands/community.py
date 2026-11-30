"""Installed preparation commands; registration never imports live platform backends."""

from pathlib import Path


def add_commands(commands):
    init = commands.add_parser(
        "init", help="export an offline starter workspace into a new directory"
    )
    init.add_argument("--out", type=Path, required=True)
    init.add_argument(
        "--bundle",
        dest="community_bundles",
        action="append",
        default=None,
        help="registered bundle name or local bundle JSON path (repeatable); omit for default bundles",
    )
    runtime = commands.add_parser("runtime", help="prepare existing, pinned local engine archives")
    actions = runtime.add_subparsers(required=True)
    prepare = actions.add_parser(
        "prepare",
        help="Windows only: verify/extract local archives; runs --version (10s); no download",
    )
    prepare.set_defaults(command="runtime prepare")
    prepare.add_argument("--profile", dest="runtime_profile", required=True)
    prepare.add_argument("--archive", type=Path, required=True)
    prepare.add_argument("--runtime-archive", type=Path)
    prepare.add_argument("--out", type=Path, required=True)
    config = commands.add_parser(
        "config", help="prepare assets, create candidates or bind a service"
    )
    actions = config.add_subparsers(required=True)
    assets = actions.add_parser(
        "assets", help="Linux: export GGUF template and local file identities"
    )
    assets.set_defaults(command="config assets")
    assets.add_argument("--model", dest="model_path", type=Path, required=True)
    assets.add_argument("--engine", dest="engine_path", type=Path, required=True)
    assets.add_argument("--out", type=Path, required=True)
    create = actions.add_parser(
        "create",
        help="create an unbound candidate from an explicit local installation or legacy engine",
    )
    create.set_defaults(command="config create")
    create.add_argument("--profile", dest="benchmark_profile", choices=("context-speed",))
    create.add_argument("--context-size", type=int)
    create.add_argument("--workspace", type=Path)
    create.add_argument("--preflight", type=Path)
    create.add_argument(
        "--bundle",
        dest="bundle_paths",
        action="append",
        type=Path,
        required=True,
        help="bundle JSON path or registered name (repeatable with matching --out)",
    )
    create.add_argument("--results", dest="output_root", type=Path)
    engine = create.add_mutually_exclusive_group(required=True)
    engine.add_argument("--engine", dest="engine_path", type=Path)
    engine.add_argument("--runtime-receipt", type=Path)
    engine.add_argument("--installation", type=Path)
    create.add_argument("--model", dest="model_path", type=Path)
    create.add_argument("--served-model")
    create.add_argument("--max-tokens", type=int)
    create.add_argument("--timeout-seconds", type=float)
    create.add_argument(
        "--prompt-cache",
        choices=("disabled",),
        help="llama-cpp only: freeze engine.tuning.prompt_cache and send cache_prompt=false",
    )
    create.add_argument(
        "--reasoning-effort",
        choices=("none", "low", "medium", "high"),
        help="polystrata only: freeze generation.reasoning_effort",
    )
    create.add_argument(
        "--reasoning-mode",
        choices=("off", "on"),
        help="non-polystrata engines: freeze generation.reasoning_mode (off or on)",
    )
    create.add_argument("--service-pid", dest="server_pid", type=int)
    create.add_argument(
        "--out",
        dest="out_paths",
        action="append",
        type=Path,
        required=True,
        help="candidate output directory (repeatable, one per --bundle)",
    )
    create.add_argument("--port", type=int, default=48857)
    create.add_argument(
        "--model-repo", help="repository declaration (default: local, or source record)"
    )
    create.add_argument("--model-revision")
    create.add_argument(
        "--model-source",
        dest="model_source_record",
        type=Path,
        help="explicit source.json; checked against the selected local file",
    )
    bind = actions.add_parser(
        "bind", help="bind an already running external service without requests"
    )
    bind.set_defaults(command="config bind")
    bind.add_argument("--candidate", type=Path, required=True)
    bind.add_argument("--pid", dest="server_pid", type=int, required=True)
    bind.add_argument("--endpoint", dest="endpoint_url", required=True)
    bind.add_argument("--out", type=Path, required=True)
    describe = actions.add_parser("describe", help="describe a frozen local engine candidate")
    describe.set_defaults(command="config describe")
    describe.add_argument("--candidate", type=Path, required=True)
