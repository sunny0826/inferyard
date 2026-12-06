"""Sanitized parser construction with on-demand subcommand registration."""

from __future__ import annotations

import argparse
from collections.abc import Sequence
from importlib import import_module

from inferyard.contracts.schema_names import SCHEMA_NAMES

_ALL_MODULES: tuple[str, ...] = ("analysis", "provisioning", "execution", "daemons")

_COMMAND_MODULE_MAP: dict[str, str] = {
    **dict.fromkeys(
        (
            "bundles",
            "progress",
            "memory-check",
            "device-check",
            "catalogue",
            "plan",
            "verify",
            "speed-results",
            "repeat-summary",
            "report",
            "rescore",
            "export",
            "public",
            "compare",
            "compare-engines",
            "compare-plan",
            "filter-candidates",
        ),
        "analysis",
    ),
    **dict.fromkeys(
        ("assets", "init", "runtime", "config", "engine", "model", "serve"),
        "provisioning",
    ),
    **dict.fromkeys(
        ("probe", "run", "resume", "overhead", "prepare-length", "extension", "engine-fit", "matrix", "service"),
        "execution",
    ),
    **dict.fromkeys(("join", "agent", "worker", "mcp"), "daemons"),
}


class ArgumentError(ValueError):
    def __init__(self, message: str, *, detail: str | None = None):
        super().__init__(message)
        self.detail = detail


class Parser(argparse.ArgumentParser):
    def __init__(self, *args, **kwargs):
        kwargs.setdefault("allow_abbrev", False)
        super().__init__(*args, **kwargs)

    def error(self, message):
        raise ArgumentError("invalid CLI arguments; use --help", detail=message)


class _LazyVersionAction(argparse.Action):
    def __init__(self, option_strings, dest=argparse.SUPPRESS, default=argparse.SUPPRESS, **kwargs):
        super().__init__(option_strings=option_strings, dest=dest, default=default, nargs=0, **kwargs)

    def __call__(self, parser_obj, namespace, values, option_string=None):
        import sys

        from inferyard.cli.metadata import version_line

        parser_obj._print_message(version_line() + "\n", sys.stdout)
        parser_obj.exit()


def _select_modules(argv: Sequence[str] | None) -> tuple[str, ...]:
    if argv is None:
        return _ALL_MODULES
    if not argv:
        return ()
    first = argv[0]
    if first in ("-h", "--help"):
        return _ALL_MODULES
    if first.startswith("-"):
        for token in argv[1:]:
            if token in _COMMAND_MODULE_MAP:
                return (_COMMAND_MODULE_MAP[token],)
        return _ALL_MODULES if ("-h" in argv or "--help" in argv) else ()
    target = _COMMAND_MODULE_MAP.get(first)
    return (target,) if target is not None else _ALL_MODULES


def parser(argv: Sequence[str] | None = None) -> Parser:
    result = Parser(prog="inferyard", description="Cross-platform local LLM benchmark CLI")
    metadata = result.add_mutually_exclusive_group()
    metadata.add_argument(
        "--version", action=_LazyVersionAction, help="show program's version number and exit"
    )
    metadata.add_argument("--versions", action="store_true", help="export runtime/dependency JSON")
    metadata.add_argument("--schema", choices=SCHEMA_NAMES, help="export the active JSON Schema")
    commands = result.add_subparsers(dest="command", title="commands")
    for mod_name in _select_modules(argv):
        import_module(f"inferyard.cli.commands.{mod_name}").add_commands(commands)
    return result
