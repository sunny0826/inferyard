"""Lightweight engine preparation arguments; no network backend imports."""

from pathlib import Path

from inferyard.cli.commands.engine_detect import add_detect_subcommands


def add_commands(commands):
    engine = commands.add_parser(
        "engine", help="acquire one pinned engine archive or verify a local engine read-only"
    )
    actions = engine.add_subparsers(required=True)
    acquire = actions.add_parser("acquire", help="download one engine file from a URL")
    acquire.set_defaults(command="engine acquire")
    acquire.add_argument("--source", dest="engine_source_url", required=True)
    acquire.add_argument("--out", type=Path, required=True)
    acquire.add_argument(
        "--timeout-seconds",
        dest="engine_timeout_seconds",
        type=float,
        default=1800,
        help="positive finite seconds per network operation (default: 1800)",
    )
    acquire.add_argument(
        "--progress-stream",
        dest="progress_stream",
        action="store_true",
        help="emit single-line JSON transfer progress events on stderr",
    )
    acquire.add_argument(
        "--resume",
        dest="resume_transfer",
        action="store_true",
        help="resume an incomplete .part download when present",
    )
    acquire.add_argument(
        "--proxy-origin",
        dest="proxy_origin",
        help="explicit http(s) proxy origin (scheme://host[:port])",
    )
    prepare = actions.add_parser(
        "prepare",
        help="download, verify, and unpack one engine archive into a new directory",
    )
    prepare.set_defaults(command="engine prepare")
    prepare.add_argument("--source", dest="engine_source_url", required=True)
    prepare.add_argument("--out", type=Path, required=True)
    prepare.add_argument("--expected-sha256")
    prepare.add_argument("--profile", dest="runtime_profile")
    prepare.add_argument("--runtime-source", dest="runtime_source_url", action="append")
    prepare.add_argument("--runtime-expected-sha256", action="append")
    prepare.add_argument(
        "--timeout-seconds",
        dest="engine_timeout_seconds",
        type=float,
        default=1800,
        help="positive finite seconds per network operation (default: 1800)",
    )
    prepare.add_argument(
        "--progress-stream",
        dest="progress_stream",
        action="store_true",
        help="emit single-line JSON transfer progress events on stderr",
    )
    prepare.add_argument(
        "--resume",
        dest="resume_transfer",
        action="store_true",
        help="resume an incomplete .part download when present",
    )
    prepare.add_argument(
        "--proxy-origin",
        dest="proxy_origin",
        help="explicit http(s) proxy origin (scheme://host[:port])",
    )
    prepare_ps = actions.add_parser(
        "prepare-polystrata",
        help="run managed PolyStrata setup with preflight, streaming progress, and installation.json",
    )
    prepare_ps.set_defaults(command="engine prepare-polystrata")
    prepare_ps.add_argument("--out", type=Path, required=True)
    prepare_ps.add_argument("--data-dir", dest="data_dir", type=Path)
    prepare_ps.add_argument("--family")
    prepare_ps.add_argument("--model", dest="polystrata_model")
    prepare_ps.add_argument("--context", dest="context_size", type=int)
    prepare_ps.add_argument(
        "--backend",
        dest="polystrata_backend",
        choices=("auto", "cuda", "hip", "metal"),
    )
    prepare_ps.add_argument(
        "--model-source",
        dest="polystrata_model_source",
        choices=("auto", "huggingface", "modelscope"),
    )
    prepare_ps.add_argument("--gguf-path", dest="gguf_path", type=Path)
    prepare_ps.add_argument(
        "--python",
        dest="polystrata_python",
        help="explicit Python 3.10-3.13 executable to create PolyStrata's .venv",
    )
    prepare_ps.add_argument("--source", dest="engine_source_url")
    prepare_ps.add_argument("--expected-sha256")
    prepare_ps.add_argument(
        "--engine-only",
        dest="polystrata_engine_only",
        action="store_true",
        help="install or upgrade only PolyStrata runtime, .venv, and prebuilt strata-poly without downloading models",
    )
    prepare_ps.add_argument(
        "--prebuilt-source",
        dest="polystrata_prebuilt_source",
        help="prebuilt strata-poly archive URL or local path for --engine-only",
    )
    prepare_ps.add_argument(
        "--prebuilt-expected-sha256",
        dest="polystrata_prebuilt_expected_sha256",
        help="optional SHA-256 digest for --prebuilt-source",
    )
    prepare_ps.add_argument(
        "--proxy-origin",
        dest="proxy_origin",
        help="explicit http(s) proxy origin (scheme://host[:port])",
    )
    prepare_ps.add_argument(
        "--resume",
        dest="resume_transfer",
        action="store_true",
        help="resume an incomplete PolyStrata setup or runtime download when present",
    )
    prepare_ps.add_argument(
        "--progress-stream",
        dest="progress_stream",
        action="store_true",
        help="emit single-line JSON transfer progress events on stderr",
    )
    prepare_ps.add_argument(
        "--timeout-seconds",
        dest="engine_timeout_seconds",
        type=float,
        default=3600,
        help="positive finite timeout in seconds for network and setup operations (default: 3600)",
    )
    prepare_strata = actions.add_parser(
        "prepare-strata",
        help="install the official Strata Terminal with checksum, signed-feed check, and installation.json",
    )
    prepare_strata.set_defaults(command="engine prepare-strata")
    prepare_strata.add_argument("--out", type=Path, required=True)
    prepare_strata.add_argument("--data-dir", dest="data_dir", type=Path)
    prepare_strata.add_argument(
        "--terminal", dest="engine_source_url", help="Strata Terminal archive URL or local path"
    )
    prepare_strata.add_argument("--expected-sha256")
    prepare_strata.add_argument(
        "--feed", dest="strata_feed", help="signed Strata release feed folder URL"
    )
    prepare_strata.add_argument(
        "--release-version",
        dest="strata_release_version",
        help="Strata release tag the Terminal belongs to",
    )
    prepare_strata.add_argument(
        "--skip-engine",
        dest="strata_skip_engine",
        action="store_true",
        help="install only the Terminal without the q4_lite engine component",
    )
    prepare_strata.add_argument(
        "--proxy-origin",
        dest="proxy_origin",
        help="explicit http(s) proxy origin (scheme://host[:port])",
    )
    prepare_strata.add_argument(
        "--resume",
        dest="resume_transfer",
        action="store_true",
        help="reuse an extracted Terminal that matches the expected checksum",
    )
    prepare_strata.add_argument(
        "--progress-stream",
        dest="progress_stream",
        action="store_true",
        help="emit single-line JSON transfer progress events on stderr",
    )
    prepare_strata.add_argument(
        "--timeout-seconds",
        dest="engine_timeout_seconds",
        type=float,
        default=3600,
        help="positive finite timeout in seconds for network and setup operations (default: 3600)",
    )
    prepare_venv = actions.add_parser(
        "prepare-venv",
        help="create or upgrade a managed Python venv engine with installation.json and receipt",
    )
    prepare_venv.set_defaults(command="engine prepare-venv")
    prepare_venv.add_argument("--family", choices=("mlx-lm", "vllm"), required=True)
    prepare_venv.add_argument("--out", type=Path, required=True)
    prepare_venv.add_argument(
        "--package",
        action="append",
        dest="venv_packages",
        help="package requirement passed to `uv pip install` (repeatable)",
    )
    prepare_venv.add_argument(
        "--wheel-url",
        action="append",
        dest="venv_wheel_urls",
        help="wheel URL or local wheel path passed to `uv pip install` (repeatable)",
    )
    prepare_venv.add_argument(
        "--python",
        dest="venv_python",
        default="3.12",
        help="Python version or interpreter passed to `uv venv` (default: 3.12)",
    )
    prepare_venv.add_argument(
        "--version",
        dest="engine_version",
        help="optional explicit version fallback recorded in the managed engine receipt",
    )
    prepare_venv.add_argument(
        "--release-id",
        dest="engine_release_id",
        help="optional catalog release identifier recorded in the managed engine receipt",
    )
    prepare_venv.add_argument(
        "--build-id",
        dest="engine_build_id",
        help="optional catalog build identifier recorded in the managed engine receipt",
    )
    prepare_venv.add_argument(
        "--upgrade",
        dest="upgrade_venv",
        action="store_true",
        help="upgrade an existing managed venv engine directory in place",
    )
    prepare_venv.add_argument(
        "--proxy-origin",
        dest="proxy_origin",
        help="explicit http(s) proxy origin (scheme://host[:port])",
    )
    prepare_venv.add_argument(
        "--progress-stream",
        dest="progress_stream",
        action="store_true",
        help="emit single-line JSON installation progress events on stderr",
    )
    check = actions.add_parser(
        "check",
        help="read-only engine or installation.json verification; runs --version (30s); no writes",
    )
    check.set_defaults(command="engine check")
    source = check.add_mutually_exclusive_group(required=True)
    source.add_argument("--engine", dest="engine_path", type=Path)
    source.add_argument("--runtime-receipt", type=Path)
    source.add_argument("--installation", type=Path)
    add_detect_subcommands(actions)
