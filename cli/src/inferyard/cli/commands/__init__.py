"""Lightweight command argument registration and shared option helpers; no workflow imports."""

from pathlib import Path


def add_sub(actions, name: str, command: str, help: str):
    sub = actions.add_parser(name, help=help)
    sub.set_defaults(command=command)
    return sub


def add_out(parser, *, required: bool = True, help: str | None = None) -> None:
    parser.add_argument("--out", type=Path, required=required, **({"help": help} if help else {}))


def add_json_flag(parser) -> None:
    parser.add_argument(
        "--json", action="store_const", const="json", default="json",
        dest="device_format", help="emit JSON result (default)",
    )


def add_engine_source(parser) -> None:
    group = parser.add_mutually_exclusive_group(required=True)
    group.add_argument("--engine", dest="engine_path", type=Path)
    group.add_argument("--runtime-receipt", type=Path)
    group.add_argument("--installation", type=Path)


def add_dry_run_or_out(parser) -> None:
    output = parser.add_mutually_exclusive_group(required=True)
    output.add_argument("--dry-run", action="store_true")
    output.add_argument("--out", type=Path)


def add_transfer_options(
    parser,
    *,
    timeout_dest: str | None = None,
    timeout_default: float = 1800,
    timeout_help: str | None = None,
    resume: bool = False,
    resume_help: str = "resume an incomplete .part download when present",
    progress: bool = False,
    progress_help: str = "emit single-line JSON transfer progress events on stderr",
) -> None:
    parser.add_argument(
        "--proxy-origin", dest="proxy_origin", help="explicit http(s) proxy origin (scheme://host[:port])"
    )
    if resume:
        parser.add_argument("--resume", dest="resume_transfer", action="store_true", help=resume_help)
    if progress:
        parser.add_argument("--progress-stream", dest="progress_stream", action="store_true", help=progress_help)
    if timeout_dest is not None:
        parser.add_argument(
            "--timeout-seconds", dest=timeout_dest, type=float, default=timeout_default,
            help=timeout_help or f"positive finite seconds per network operation (default: {int(timeout_default)})",
        )


def add_polystrata_options(parser, *, model_required: bool = False) -> None:
    parser.add_argument("--data-dir", dest="data_dir", type=Path)
    parser.add_argument("--model", dest="polystrata_model", required=model_required)
    parser.add_argument("--context", dest="context_size", type=int)
    parser.add_argument("--backend", dest="polystrata_backend", choices=("auto", "cuda", "hip", "metal"))
    parser.add_argument(
        "--model-source", dest="polystrata_model_source", choices=("auto", "huggingface", "modelscope")
    )
    parser.add_argument("--gguf-path", dest="gguf_path", type=Path)
