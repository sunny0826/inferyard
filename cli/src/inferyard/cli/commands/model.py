"""Lightweight model preparation arguments; no network backend imports."""

from pathlib import Path


def add_commands(commands):
    model = commands.add_parser(
        "model", help="resolve or acquire pinned remote GGUF, .ninfer, or directory models"
    )
    actions = model.add_subparsers(required=True)
    acquire = actions.add_parser(
        "acquire",
        help="download a pinned Hugging Face or ModelScope GGUF, .ninfer, or directory model",
    )
    acquire.set_defaults(command="model acquire")
    acquire.add_argument("--source", dest="model_source_url", required=True)
    acquire.add_argument("--out", type=Path, required=True)
    acquire.add_argument(
        "--token-env", dest="model_token_env", help="environment variable name only"
    )
    acquire.add_argument(
        "--timeout-seconds",
        dest="model_timeout_seconds",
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
    acquire.add_argument(
        "--kind",
        dest="model_kind",
        choices=("auto", "gguf", "ninfer", "directory"),
        default="auto",
        help="model format to acquire (default: auto)",
    )
    resolve = actions.add_parser(
        "resolve",
        help="resolve one HF/ModelScope GGUF, .ninfer, or directory URL to a pinned revision",
    )
    resolve.set_defaults(command="model resolve")
    resolve.add_argument("--source", dest="model_source_url", required=True)
    resolve.add_argument(
        "--token-env", dest="model_token_env", help="environment variable name only"
    )
    resolve.add_argument(
        "--timeout-seconds",
        dest="model_timeout_seconds",
        type=float,
        default=30,
        help="positive finite seconds per network operation (default: 30)",
    )
    resolve.add_argument(
        "--proxy-origin",
        dest="proxy_origin",
        help="explicit http(s) proxy origin (scheme://host[:port])",
    )
    resolve.add_argument(
        "--kind",
        dest="model_kind",
        choices=("auto", "gguf", "ninfer", "directory"),
        default="auto",
        help="model format to resolve (default: auto)",
    )
    acquire_ps = actions.add_parser(
        "acquire-polystrata",
        help="acquire a PolyStrata Pack model using an installed PolyStrata engine",
    )
    acquire_ps.set_defaults(command="model acquire-polystrata")
    acquire_ps.add_argument("--installation", type=Path, required=True)
    acquire_ps.add_argument("--family", required=True)
    acquire_ps.add_argument("--model", dest="polystrata_model", required=True)
    acquire_ps.add_argument("--data-dir", dest="data_dir", type=Path)
    acquire_ps.add_argument("--context", dest="context_size", type=int)
    acquire_ps.add_argument(
        "--backend",
        dest="polystrata_backend",
        choices=("auto", "cuda", "hip", "metal"),
    )
    acquire_ps.add_argument(
        "--model-source",
        dest="polystrata_model_source",
        choices=("auto", "huggingface", "modelscope"),
    )
    acquire_ps.add_argument("--gguf-path", dest="gguf_path", type=Path)
    acquire_ps.add_argument(
        "--proxy-origin",
        dest="proxy_origin",
        help="explicit http(s) proxy origin (scheme://host[:port])",
    )
    acquire_ps.add_argument(
        "--progress-stream",
        dest="progress_stream",
        action="store_true",
        help="emit single-line JSON transfer progress events on stderr",
    )
    acquire_ps.add_argument(
        "--timeout-seconds",
        dest="model_timeout_seconds",
        type=float,
        default=3600,
        help="positive finite timeout in seconds (default: 3600)",
    )
