"""Sanitized parser construction and lightweight command registration."""

import argparse

from inferyard.cli.commands import (
    assets,
    bundles,
    candidates,
    community,
    comparison,
    context_speed,
    discovery,
    engine,
    engine_fit,
    execution,
    exports,
    extensions,
    length,
    matrix,
    mcp,
    model,
    node,
    overhead,
    public,
    repetition,
    reporting,
    scoring,
    serve,
    service,
    verification,
)
from inferyard.cli.metadata import version_line
from inferyard.contracts.schemas import schemas_for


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


def parser() -> Parser:
    result = Parser(
        prog="inferyard",
        description="Cross-platform local LLM benchmark CLI",
    )
    metadata = result.add_mutually_exclusive_group()
    metadata.add_argument("--version", action="version", version=version_line())
    metadata.add_argument("--versions", action="store_true", help="export runtime/dependency JSON")
    metadata.add_argument(
        "--schema",
        choices=sorted(schemas_for()),
        help="export the active JSON Schema",
    )
    commands = result.add_subparsers(dest="command", title="commands")
    bundles.add_commands(commands)
    community.add_commands(commands)
    context_speed.add_commands(commands)
    discovery.add_commands(commands)
    verification.add_commands(commands)
    overhead.add_commands(commands)
    execution.add_commands(commands)
    repetition.add_commands(commands)
    length.add_commands(commands)
    scoring.add_commands(commands)
    exports.add_commands(commands)
    public.add_commands(commands)
    reporting.add_commands(commands)
    comparison.add_commands(commands)
    candidates.add_commands(commands)
    extensions.add_commands(commands)
    engine_fit.add_commands(commands)
    model.add_commands(commands)
    engine.add_commands(commands)
    assets.add_commands(commands)
    serve.add_commands(commands)
    matrix.add_commands(commands)
    mcp.add_commands(commands)
    service.add_commands(commands)
    node.add_commands(commands)
    return result
