"""Lightweight matrix command registration; no live backend imports."""

from pathlib import Path


def add_commands(commands):
    matrix = commands.add_parser(
        "matrix", help="run an unattended engine × model × configuration matrix on this machine"
    )
    actions = matrix.add_subparsers(required=True)
    run = actions.add_parser(
        "run",
        help="execute a matrix plan: preflight, smoke gate, trials, verified Studio report",
    )
    run.set_defaults(command="matrix run")
    run.add_argument("--plan", dest="matrix_plan", type=Path, required=True)
    run.add_argument(
        "--out", type=Path, required=True, help="new directory, or the same one to resume"
    )
    run.add_argument(
        "--json",
        action="store_const",
        const="json",
        default="json",
        dest="device_format",
        help="emit JSON result (default)",
    )
