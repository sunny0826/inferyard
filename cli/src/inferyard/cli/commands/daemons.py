"""Remote node agent, warm worker, and MCP server command registration."""

from __future__ import annotations

import argparse
from pathlib import Path

from inferyard.cli.commands import add_json_flag


def _add_state(parser) -> None:
    parser.add_argument("--state-dir", type=Path, help="node credential and runtime state directory")


def add_commands(commands) -> None:
    join = commands.add_parser("join", help="pair this machine with an InferYard Studio hub")
    join.set_defaults(command="join")
    join.add_argument("pair_code", nargs="?", metavar="CODE", help="six-digit one-time pairing code")
    join.add_argument("--code", dest="code", help="six-digit one-time pairing code")
    join.add_argument("--hub", dest="hubs", action="append", help="optional Studio hub host:port")
    join.add_argument("--ca-sha256", help="optional pinned root CA SPKI SHA-256 fingerprint")
    join.add_argument("--discover-port", type=int, help=argparse.SUPPRESS)
    _add_state(join)
    join.add_argument("--no-autostart", action="store_true")
    join.add_argument("--source-hint", choices=("Tailscale", "LAN", "SSH"))
    add_json_flag(join)

    agent = commands.add_parser("agent", help="run or manage the paired InferYard node agent")
    actions = agent.add_subparsers(required=True)
    run = actions.add_parser("run", help="run the resident mTLS control agent")
    run.set_defaults(command="agent run")
    _add_state(run)
    run.add_argument("--hub", dest="hubs", action="append")
    add_json_flag(run)
    for name in ("install-autostart", "uninstall-autostart"):
        action = actions.add_parser(name, help=f"{name.replace('-', ' ')} for this user")
        action.set_defaults(command=f"agent {name}")
        _add_state(action)
        add_json_flag(action)

    worker = commands.add_parser(
        "worker", help="run a persistent pre-warmed CLI worker over stdio or a local Unix socket"
    )
    mode = worker.add_mutually_exclusive_group(required=True)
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
    worker.add_argument(
        "--idle-timeout",
        type=float,
        default=180.0,
        help="idle timeout in seconds for --daemon-sock mode (default: 180)",
    )

    mcp = commands.add_parser(
        "mcp", help="serve matrix tools to a local agent over MCP (stdio JSON-RPC)"
    )
    mcp.set_defaults(command="mcp")
