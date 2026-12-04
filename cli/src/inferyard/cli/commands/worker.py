"""CLI registration for the persistent warm worker (--stdio and --daemon-sock)."""

from __future__ import annotations

from pathlib import Path


def add_commands(commands) -> None:
    sub = commands.add_parser(
        "worker",
        help="run a persistent pre-warmed CLI worker over stdio or a local Unix socket",
    )
    mode = sub.add_mutually_exclusive_group(required=True)
    mode.add_argument(
        "--stdio",
        action="store_true",
        help="communicate via newline-delimited JSON frames over stdin/stdout",
    )
    mode.add_argument(
        "--daemon-sock",
        type=Path,
        help="listen as an auto-expiring local warm daemon on a private Unix socket",
    )
    sub.add_argument(
        "--idle-timeout",
        type=float,
        default=180.0,
        help="idle timeout in seconds for --daemon-sock mode (default: 180)",
    )
